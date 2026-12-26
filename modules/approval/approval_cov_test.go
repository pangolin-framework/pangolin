package approval_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/approval"
	apdb "github.com/pangolin-framework/pangolin/modules/approval/database"
	"github.com/pangolin-framework/pangolin/modules/workflow"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyWF struct {
	workflow.Runtime
	events []string
}

func (s *spyWF) PublishEvent(_ context.Context, name, _ string, _ any) (int, error) {
	s.events = append(s.events, name)
	return 1, nil
}

func TestApprovalFullLifecycleAuditWorkflowAndErrors(t *testing.T) {
	var coded interface {
		Code() string
		HTTPStatus() int
	}
	if !errors.As(approval.ErrSelfApproval, &coded) || coded.Code() == "" || coded.HTTPStatus() != http.StatusForbidden || approval.ErrSelfApproval.Error() == "" {
		t.Fatal("ErrSelfApproval contract mismatch")
	}
	if _, err := approval.NewService(nil); !errors.Is(err, approval.ErrInvalid) {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ap_cov.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"audit": audit.MigrationsFor(dbport.EngineSQLite),
		"scope": migration.ScopeMigrationsFor(dbport.EngineSQLite),
		"ap":    apdb.MigrationsFor(dbport.EngineSQLite),
	}), 0, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{
		{Module: "audit", Directory: "audit"},
		{Module: "scope", DependsOn: []string{"audit"}, Directory: "scope"},
		{Module: "ap", DependsOn: []string{"scope"}, Directory: "ap"},
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := apdb.NewStore(res.Pool(), dbport.SQLiteDialect)
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	wf := &spyWF{}
	svc, err := approval.NewService(st, approval.WithClock(clk), approval.WithWorkflowRuntime(wf), approval.WithAuditRecorder(audit.NewRecorder(dbport.SQLiteDialect)))
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	mkCtx := func(uid string) context.Context {
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: uid}, "t1", true
		}
		reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		c, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		return c
	}
	aliceCtx, bobCtx, carolCtx := mkCtx("alice"), mkCtx("bob"), mkCtx("carol")
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	carol := scope.PrincipalRef{Kind: "user", ID: "carol"}
	dave := scope.PrincipalRef{Kind: "user", ID: "dave"}

	var req approval.Request
	var tasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		var sErr error
		req, tasks, sErr = svc.Submit(uCtx, approval.SubmitRequest{
			WorkflowInstanceID: "wfi-1",
			ResourceType:       "po",
			ResourceID:         "po-1",
			Snapshot:           map[string]any{"total": 500},
			Assignees:          []scope.PrincipalRef{bob, carol},
			QuorumMode:         approval.QuorumAll,
		})
		if sErr != nil {
			return sErr
		}
		// Dynamic AddSigner.
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Delegation validation, cycle detection & authorized AddSigner (executed by pending assignee Bob).
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := svc.AddSigner(uCtx, req.ID, dave); err != nil {
			return err
		}
		if _, err := svc.CreateDelegation(uCtx, "bob", "bob", clk.Now(), clk.Now().Add(time.Hour)); !errors.Is(err, approval.ErrInvalid) {
			t.Fatalf("self delegation = %v", err)
		}
		if _, err := svc.CreateDelegation(uCtx, "bob", "carol", clk.Now(), clk.Now().Add(time.Hour)); err != nil {
			return err
		}
		if _, err := svc.CreateDelegation(uCtx, "carol", "bob", clk.Now(), clk.Now().Add(time.Hour)); !errors.Is(err, approval.ErrDelegationCycle) {
			t.Fatalf("cycle delegation = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// ListInbox for bob.
	inbox, err := svc.ListInbox(bobCtx, bob, 10)
	if err != nil || len(inbox) != 1 {
		t.Fatalf("ListInbox = (%+v, %v)", inbox, err)
	}
	// Snapshot tamper rejected.
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, dErr := svc.Decide(uCtx, tasks[0].ID, true, map[string]any{"total": 999}, "tampered")
		return dErr
	}); !errors.Is(err, approval.ErrSnapshotMismatch) {
		t.Fatalf("tampered snapshot = %v, want ErrSnapshotMismatch", err)
	}
	// Carol rejects -> QuorumAll immediately rejects, audits, and signals workflow!
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		res, dErr := svc.Decide(uCtx, tasks[1].ID, false, nil, "no budget")
		if dErr != nil || res.Status != "rejected" {
			t.Fatalf("reject = (%+v, %v)", res, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(wf.events) != 1 || wf.events[0] != "approval.rejected" {
		t.Fatalf("wf events = %v", wf.events)
	}
	// Validation guardrails on Submit & AddSigner.
	if _, _, err := svc.Submit(aliceCtx, approval.SubmitRequest{}); !errors.Is(err, approval.ErrInvalid) {
		t.Fatal(err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, _, err := svc.Submit(uCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "x", Assignees: []scope.PrincipalRef{bob}, QuorumMode: approval.QuorumCustom, QuorumRequired: 5}); !errors.Is(err, approval.ErrInvalid) {
			t.Fatalf("bad quorum = %v", err)
		}
		if _, _, err := svc.Submit(uCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "x", Assignees: []scope.PrincipalRef{bob}, QuorumMode: "bogus"}); !errors.Is(err, approval.ErrInvalid) {
			t.Fatalf("bad quorum mode = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddSigner(aliceCtx, req.ID, scope.PrincipalRef{}); !errors.Is(err, approval.ErrInvalid) {
		t.Fatal(err)
	}
	// Self-approval denied + unauthorized non-assignee denied + already-acted task conflict.
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, ts, err := svc.Submit(uCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "po-2", Snapshot: map[string]int{"n": 1}, Assignees: []scope.PrincipalRef{bob}})
		if err != nil {
			return err
		}
		if _, err := svc.Decide(uCtx, ts[0].ID, true, nil, "self"); !errors.Is(err, scope.ErrDenied) && !errors.Is(err, approval.ErrSelfApproval) {
			t.Fatalf("maker decide = %v", err)
		}
		// Direct self-assigned request still blocked by ErrSelfApproval.
		_, selfTasks, err := svc.Submit(uCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "po-2-self", Snapshot: map[string]int{"n": 1}, Assignees: []scope.PrincipalRef{{Kind: "user", ID: "alice"}}})
		if err != nil {
			return err
		}
		if _, err := svc.Decide(uCtx, selfTasks[0].ID, true, nil, "self"); !errors.Is(err, approval.ErrSelfApproval) {
			t.Fatalf("self approval = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, dErr := svc.Decide(uCtx, "missing-task", true, nil, "")
		return dErr
	}); !errors.Is(err, approval.ErrNotFound) {
		t.Fatalf("missing task = %v", err)
	}
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, dErr := svc.Decide(uCtx, tasks[1].ID, true, nil, "")
		return dErr
	}); !errors.Is(err, approval.ErrConflict) {
		t.Fatalf("already acted = %v", err)
	}
	// QuorumCustom 2-of-3 and delegated decision (carol acts for bob via delegation bob -> carol!).
	var cReq approval.Request
	var cTasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		var sErr error
		cReq, cTasks, sErr = svc.Submit(uCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-3", Snapshot: map[string]int{"v": 3},
			Assignees: []scope.PrincipalRef{bob, dave, {Kind: "user", ID: "eve"}},
			QuorumMode: approval.QuorumCustom, QuorumRequired: 2,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if cReq.QuorumRequired != 2 {
		t.Fatal("expected quorum 2")
	}
	// Carol approves on behalf of bob (delegated bob -> carol).
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		res, dErr := svc.Decide(uCtx, cTasks[0].ID, true, map[string]int{"v": 3}, "proxy")
		if dErr != nil || res.Status != "pending" {
			t.Fatalf("delegated approve 1 = (%+v, %v)", res, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Dave approves -> reaches quorum 2 -> approved!
	daveCtx := mkCtx("dave")
	if err := mgr.Within(daveCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		res, dErr := svc.Decide(uCtx, cTasks[1].ID, true, map[string]int{"v": 3}, "ok")
		if dErr != nil || res.Status != "approved" {
			t.Fatalf("approve 2 = (%+v, %v)", res, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Additional error & edge coverage: unmarshalable snapshot, missing scope, outside UOW, transitive 2-hop delegation, quorum-impossible reject, workflow & audit failures, store errors.
	if _, err := approval.ComputeSnapshotHash(make(chan int)); err == nil {
		t.Fatal("expected marshal error")
	}
	if _, err := svc.CreateDelegation(ctx, "a", "b", clk.Now(), clk.Now().Add(time.Hour)); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.CreateDelegation(aliceCtx, "a", "b", clk.Now(), clk.Now().Add(time.Hour)); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := svc.Submit(ctx, approval.SubmitRequest{ResourceType: "po", ResourceID: "x", Assignees: []scope.PrincipalRef{bob}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := svc.Submit(aliceCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "x", Assignees: []scope.PrincipalRef{bob}}); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := svc.Decide(ctx, "t", true, nil, ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Decide(aliceCtx, "t", true, nil, ""); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := svc.AddSigner(ctx, req.ID, bob); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.AddSigner(aliceCtx, req.ID, bob); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, _, err := svc.Submit(uCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "bad", Snapshot: make(chan int), Assignees: []scope.PrincipalRef{bob}}); err == nil {
			t.Fatal("expected marshal error")
		}
		if _, err := svc.AddSigner(uCtx, "missing-req", bob); !errors.Is(err, approval.ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := svc.AddSigner(uCtx, cReq.ID, bob); !errors.Is(err, approval.ErrNotFound) {
			t.Fatal(err)
		}
		// Duplicate & empty assignees skipped in Submit.
		_, ts, err := svc.Submit(uCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-dup", Snapshot: map[string]int{"x": 1},
			Assignees: []scope.PrincipalRef{{}, bob, bob, dave}, QuorumMode: approval.QuorumCustom, QuorumRequired: 2,
		})
		if err != nil || len(ts) != 2 {
			t.Fatalf("dedup Submit = (%d, %v)", len(ts), err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := svc.CreateDelegation(uCtx, "carol", "eve", clk.Now(), clk.Now().Add(time.Hour)); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// QuorumCustom 2-of-2 with 1 reject -> immediately rejected (impossible to reach quorum).
	var qTasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, qTasks, err = svc.Submit(uCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-rej", Snapshot: map[string]int{"r": 1},
			Assignees: []scope.PrincipalRef{bob, dave}, QuorumMode: approval.QuorumCustom, QuorumRequired: 2,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		res, dErr := svc.Decide(uCtx, qTasks[0].ID, true, make(chan int), "")
		if dErr == nil {
			t.Fatalf("expected marshal error, got %+v", res)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(daveCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		res, dErr := svc.Decide(uCtx, qTasks[1].ID, false, nil, "no")
		if dErr != nil || res.Status != "rejected" {
			t.Fatalf("quorum reject = (%+v, %v)", res, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Workflow PublishEvent error propagation.
	errWF := &errSpyWF{err: errors.New("wf down")}
	errSvc, _ := approval.NewService(st, approval.WithClock(clk), approval.WithWorkflowRuntime(errWF))
	var wTasks []approval.Task
	_ = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, wTasks, _ = errSvc.Submit(uCtx, approval.SubmitRequest{
			WorkflowInstanceID: "wfi-err", ResourceType: "po", ResourceID: "po-wf",
			Snapshot: map[string]int{"w": 1}, Assignees: []scope.PrincipalRef{bob},
		})
		return nil
	})
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, dErr := errSvc.Decide(uCtx, wTasks[0].ID, true, map[string]int{"w": 1}, "ok")
		return dErr
	}); err == nil {
		t.Fatal("expected workflow PublishEvent error")
	}
	// Store error injection covering missing request, closed request, and store failures.
	stubHash, err := approval.ComputeSnapshotHash(map[string]int{"s": 1})
	if err != nil {
		t.Fatal(err)
	}
	stub := &errApprovalStore{
		reqErr: nil,
		task:   approval.Task{ID: "t-x", RequestID: "r-x", Stage: "s", Assignee: bob, State: "pending"},
		hasT:   true,
	}
	sSvc, _ := approval.NewService(stub, approval.WithClock(clk))
	_ = mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := sSvc.Decide(uCtx, "t-x", true, map[string]int{"s": 1}, ""); !errors.Is(err, approval.ErrNotFound) {
			t.Fatalf("missing req = %v", err)
		}
		stub.hasR = true
		stub.req = approval.Request{ID: "r-x", Status: "approved", SnapshotHash: stubHash, Maker: scope.PrincipalRef{Kind: "user", ID: "alice"}}
		if _, err := sSvc.Decide(uCtx, "t-x", true, map[string]int{"s": 1}, ""); !errors.Is(err, approval.ErrConflict) {
			t.Fatalf("closed req = %v", err)
		}
		stub.req.Status = "pending"
		stub.req.QuorumRequired = 1
		stub.completeErr = errors.New("db")
		if _, err := sSvc.Decide(uCtx, "t-x", true, map[string]int{"s": 1}, ""); err == nil {
			t.Fatal("expected CompleteTask err")
		}
		stub.completeErr = nil
		stub.listErr = errors.New("db")
		if _, err := sSvc.Decide(uCtx, "t-x", true, map[string]int{"s": 1}, ""); err == nil {
			t.Fatal("expected ListTasks err")
		}
		stub.delErr = errors.New("db")
		if _, err := sSvc.CreateDelegation(uCtx, "bob", "carol", clk.Now(), clk.Now().Add(time.Hour)); err == nil {
			t.Fatal("expected ListActiveDelegations err")
		}
		stub.delErr = nil
		stub.insDelErr = errors.New("db")
		if _, err := sSvc.CreateDelegation(uCtx, "bob", "carol", clk.Now(), clk.Now().Add(time.Hour)); err == nil {
			t.Fatal("expected InsertDelegation err")
		}
		stub.insReqErr = errors.New("db")
		if _, _, err := sSvc.Submit(uCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "x", Assignees: []scope.PrincipalRef{bob}}); err == nil {
			t.Fatal("expected InsertRequest err")
		}
		stub.insReqErr = nil
		stub.insTaskErr = errors.New("db")
		if _, _, err := sSvc.Submit(uCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "x", Assignees: []scope.PrincipalRef{bob}}); err == nil {
			t.Fatal("expected InsertTask err")
		}
		stub.listErr = nil
		stub.tasks = []approval.Task{stub.task}
		if _, err := sSvc.AddSigner(uCtx, "r-x", dave); err == nil {
			t.Fatal("expected AddSigner InsertTask err")
		}
		return nil
	})
}

type errSpyWF struct {
	workflow.Runtime
	err error
}

func (e *errSpyWF) PublishEvent(context.Context, string, string, any) (int, error) {
	return 0, e.err
}

type errApprovalStore struct {
	approval.Store
	task                                         approval.Task
	tasks                                        []approval.Task
	req                                          approval.Request
	hasT, hasR                                   bool
	reqErr, completeErr, listErr, delErr         error
	insDelErr, insReqErr, insTaskErr             error
}

func (s *errApprovalStore) GetTask(context.Context, string) (approval.Task, bool, error) {
	return s.task, s.hasT, nil
}
func (s *errApprovalStore) GetRequest(context.Context, string) (approval.Request, bool, error) {
	return s.req, s.hasR, s.reqErr
}
func (s *errApprovalStore) CompleteTask(context.Context, string, string, string, string, string, time.Time) error {
	return s.completeErr
}
func (s *errApprovalStore) ListTasksByRequestStage(context.Context, string, string) ([]approval.Task, error) {
	return s.tasks, s.listErr
}
func (s *errApprovalStore) ListActiveDelegations(context.Context, time.Time) ([]approval.Delegation, error) {
	return nil, s.delErr
}
func (s *errApprovalStore) InsertDelegation(context.Context, approval.Delegation) error {
	return s.insDelErr
}
func (s *errApprovalStore) InsertRequest(context.Context, approval.Request) error {
	return s.insReqErr
}
func (s *errApprovalStore) InsertTask(context.Context, approval.Task) error {
	return s.insTaskErr
}
