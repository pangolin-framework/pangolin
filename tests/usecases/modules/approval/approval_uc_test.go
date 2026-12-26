package approval_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/approval"
	apdb "github.com/pangolin-framework/pangolin/modules/approval/database"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_APR_01_MakerCheckerReassignReturnAndDynamicWorkflow(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.WorkflowMigration(env.Engine),
			ucharness.ApprovalMigration(env.Engine),
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
		apStore, err := apdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		wfStore, err := wfdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		wfEng, err := workflow.NewEngine(wfStore, workflow.WithClock(clk), workflow.WithUOWManager(mgr))
		if err != nil {
			t.Fatal(err)
		}
		actReg := workflow.NewActivityRegistry()
		if err := actReg.Register("noop", func(context.Context, *workflow.StepContext) error { return nil }); err != nil {
			t.Fatal(err)
		}
		rec := audit.NewRecorder(env.Dialect)
		rec.Clock = clk
		svc, err := approval.NewService(apStore,
			approval.WithClock(clk),
			approval.WithAuditRecorder(rec),
			approval.WithWorkflowRuntime(wfEng),
		)
		if err != nil {
			t.Fatal(err)
		}
		bind := func(user string) context.Context {
			idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
				return scope.PrincipalRef{Kind: "user", ID: user}, "t-alpha", true
			}
			sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
			c, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			return c
		}
		aliceCtx := bind("alice")
		bobCtx := bind("bob")
		carolCtx := bind("carol")
		snap := map[string]any{"amount": 12000}

		t.Run("negative-maker-checker-and-reassign-self-approval-denied", func(t *testing.T) {
			var task approval.Task
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, tasks, sErr := svc.Submit(txCtx, approval.SubmitRequest{
					ResourceType: "po", ResourceID: "po-uc-1", Snapshot: snap, Stage: "finance",
					Assignees: []scope.PrincipalRef{{Kind: "user", ID: "bob"}}, QuorumMode: approval.QuorumAny,
				})
				if sErr == nil {
					task = tasks[0]
				}
				return sErr
			}); err != nil {
				t.Fatal(err)
			}
			if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				if _, rErr := svc.Reassign(txCtx, task.ID, scope.PrincipalRef{Kind: "user", ID: "alice"}, "bad"); !errors.Is(rErr, approval.ErrSelfApproval) {
					return fmt.Errorf("reassign to maker = %v, want ErrSelfApproval", rErr)
				}
				_, dErr := svc.CreateDelegation(txCtx, "bob", "alice", clk.Now().Add(-time.Hour), clk.Now().Add(time.Hour))
				return dErr
			}); err != nil {
				t.Fatalf("setup delegation/reassign check: %v", err)
			}
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, dErr := svc.Decide(txCtx, task.ID, true, snap, "self-via-delegation")
				return dErr
			}); !errors.Is(err, approval.ErrSelfApproval) {
				t.Fatalf("maker self-approval via delegation = %v, want ErrSelfApproval", err)
			}
		})

		t.Run("happy-reassign-and-return-to-stage-cancels-pending", func(t *testing.T) {
			var req approval.Request
			var task approval.Task
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				var sErr error
				var tasks []approval.Task
				req, tasks, sErr = svc.Submit(txCtx, approval.SubmitRequest{
					ResourceType: "po", ResourceID: "po-uc-2", Snapshot: snap, Stage: "finance",
					Assignees: []scope.PrincipalRef{{Kind: "user", ID: "bob"}}, QuorumMode: approval.QuorumAny,
				})
				if sErr == nil {
					task = tasks[0]
				}
				return sErr
			}); err != nil {
				t.Fatal(err)
			}
			if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, err := svc.Reassign(txCtx, task.ID, scope.PrincipalRef{Kind: "user", ID: "carol"}, "ooo")
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				retReq, retTasks, err := svc.ReturnToStage(txCtx, task.ID, "prep", []scope.PrincipalRef{{Kind: "user", ID: "bob"}}, "attach invoice")
				if err != nil {
					return err
				}
				if retReq.CurrentStage != "prep" || len(retTasks) != 1 {
					return fmt.Errorf("unexpected return result: %+v %+v", retReq, retTasks)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			cancelledCnt := env.Observer.Count(t, env.Observer.Table("pangolin_approval", "tasks"),
				fmt.Sprintf("tenant_id = %s AND request_id = %s AND stage = %s AND state = %s",
					env.Dialect.Placeholder(1), env.Dialect.Placeholder(2), env.Dialect.Placeholder(3), env.Dialect.Placeholder(4)),
				"t-alpha", req.ID, "finance", "cancelled",
			)
			if cancelledCnt != 1 {
				t.Fatalf("observer cancelled finance tasks = %d, want 1", cancelledCnt)
			}
			auditCnt := env.Observer.Count(t, env.Observer.Table("pangolin_audit", "records"),
				fmt.Sprintf("tenant_id = %s AND action = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2)),
				"t-alpha", "approval.returned",
			)
			if auditCnt != 1 {
				t.Fatalf("observer approval.returned audit count = %d, want 1", auditCnt)
			}
		})

		t.Run("boundary-dynamic-workflow-spec-compilation-and-cycle-guard", func(t *testing.T) {
			if _, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
				Name: "po_dynamic", Version: 1, FirstStep: "wait",
				Steps: []workflow.StepSpec{
					{Name: "wait", Kind: "wait_event", EventName: "approval.approved", NextStep: "finish"},
					{Name: "finish", Kind: "task", Activity: "noop"},
				},
			}, actReg); err != nil {
				t.Fatalf("valid dynamic spec failed: %v", err)
			}
			if _, err := workflow.CompileDefinitionSpec(workflow.DefinitionSpec{
				Name: "bad_cycle", Version: 1, FirstStep: "a",
				Steps: []workflow.StepSpec{
					{Name: "a", Kind: "task", Activity: "noop", NextStep: "b"},
					{Name: "b", Kind: "task", Activity: "noop", NextStep: "a"},
				},
			}, actReg); !errors.Is(err, workflow.ErrInvalid) {
				t.Fatalf("sync cycle = %v, want ErrInvalid", err)
			}
		})
	})
}
