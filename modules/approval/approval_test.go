package approval_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/approval"
	apdb "github.com/pangolin-framework/pangolin/modules/approval/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestApprovalAntiSelfDelegationQuorumAndSnapshotHash(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "appr.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"ap": apdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960010, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "ap", Directory: "ap"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := apdb.NewStore(db, dbport.SQLiteDialect)
	clk := clock.NewFake(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	svc, err := approval.NewService(store, approval.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	bindAs := func(user string) context.Context {
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: user}, "t-alpha", true
		}
		sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		c, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		return c
	}

	aliceCtx := bindAs("alice")
	bobCtx := bindAs("bob")
	carolCtx := bindAs("carol")
	snap := map[string]any{"amount": 50000}

	// Bob delegates to Alice (maker); cycle back to Bob rejected!
	err = mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, err := svc.CreateDelegation(txCtx, "bob", "alice", clk.Now().Add(-time.Hour), clk.Now().Add(24*time.Hour))
		if err != nil {
			return err
		}
		if _, err := svc.CreateDelegation(txCtx, "alice", "bob", clk.Now(), clk.Now().Add(time.Hour)); !errors.Is(err, approval.ErrDelegationCycle) {
			t.Fatalf("cycle delegation = %v, want ErrDelegationCycle", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Alice submits quorum 2-of-2 approval assigned to Bob and Carol.
	var tasks []approval.Task
	err = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		_, tasks, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType:   "po",
			ResourceID:     "po-1",
			Snapshot:       snap,
			Assignees:      []scope.PrincipalRef{{Kind: "user", ID: "bob"}, {Kind: "user", ID: "carol"}},
			QuorumMode:     approval.QuorumCustom,
			QuorumRequired: 2,
		})
		return sErr
	})
	if err != nil || len(tasks) != 2 {
		t.Fatalf("Submit = (%d tasks, %v)", len(tasks), err)
	}

	// Alice tries to approve Bob's task via proxy delegation -> BLOCKED (Maker != Checker)!
	err = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, dErr := svc.Decide(txCtx, tasks[0].ID, true, snap, "self proxy")
		return dErr
	})
	if !errors.Is(err, approval.ErrSelfApproval) {
		t.Fatalf("proxy self-approval = %v, want ErrSelfApproval", err)
	}

	// Tampered snapshot rejected!
	err = mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, dErr := svc.Decide(txCtx, tasks[0].ID, true, map[string]any{"amount": 999999}, "tampered")
		return dErr
	})
	if !errors.Is(err, approval.ErrSnapshotMismatch) {
		t.Fatalf("tampered snapshot = %v, want ErrSnapshotMismatch", err)
	}

	// Bob approves -> still pending (1/2). Carol approves -> approved (2/2).
	err = mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		r, dErr := svc.Decide(txCtx, tasks[0].ID, true, snap, "ok")
		if dErr != nil || r.Status != "pending" {
			t.Fatalf("after 1/2 = (%+v, %v)", r, dErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, dErr := svc.Decide(txCtx, tasks[1].ID, true, nil, "missing snapshot"); !errors.Is(dErr, approval.ErrSnapshotMismatch) {
			t.Fatalf("nil snapshot approval = %v, want ErrSnapshotMismatch", dErr)
		}
		r, dErr := svc.Decide(txCtx, tasks[1].ID, true, snap, "ok")
		if dErr != nil || r.Status != "approved" {
			t.Fatalf("after 2/2 = (%+v, %v)", r, dErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Reassign & ReturnToStage on a fresh request.
	var req2 approval.Request
	var tasks2 []approval.Task
	err = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		req2, tasks2, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po",
			ResourceID:   "po-2",
			Snapshot:     snap,
			Stage:        "finance",
			Assignees:    []scope.PrincipalRef{{Kind: "user", ID: "bob"}},
			QuorumMode:   approval.QuorumAny,
		})
		return sErr
	})
	if err != nil || len(tasks2) != 1 || req2.CurrentStage != "finance" {
		t.Fatalf("Submit po-2 = (%+v, %v, %v)", req2, tasks2, err)
	}
	daveCtx := bindAs("dave")
	otherCtx := bindAs("other")
	err = mgr.Within(otherCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, rErr := svc.Reassign(txCtx, tasks2[0].ID, scope.PrincipalRef{Kind: "user", ID: "other"}, "hijack"); !errors.Is(rErr, scope.ErrDenied) {
			t.Fatalf("unrelated principal reassign = %v, want ErrDenied", rErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Active delegatee of Bob may reassign Bob's task (while reassigning to Maker stays blocked).
	err = mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, dErr := svc.CreateDelegation(txCtx, "bob", "carol", clk.Now().Add(-time.Hour), clk.Now().Add(time.Hour))
		return dErr
	})
	if err != nil {
		t.Fatal(err)
	}
	err = mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, rErr := svc.Reassign(txCtx, tasks2[0].ID, scope.PrincipalRef{Kind: "user", ID: "alice"}, "bad"); !errors.Is(rErr, approval.ErrSelfApproval) {
			t.Fatalf("delegatee reassign to maker = %v, want ErrSelfApproval", rErr)
		}
		reassigned, rErr := svc.Reassign(txCtx, tasks2[0].ID, scope.PrincipalRef{Kind: "user", ID: "dave"}, "delegate ooo")
		if rErr != nil || reassigned.Assignee.ID != "dave" {
			t.Fatalf("delegatee Reassign = (%+v, %v)", reassigned, rErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Assign back to Bob via Dave to preserve subsequent ReturnToStage check.
	err = mgr.Within(daveCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		retReq, retTasks, rErr := svc.ReturnToStage(txCtx, tasks2[0].ID, "prep", []scope.PrincipalRef{{Kind: "user", ID: "carol"}, {Kind: "user", ID: "carol"}}, "fix memo")
		if rErr != nil || retReq.CurrentStage != "prep" || len(retTasks) != 1 || retTasks[0].Assignee.ID != "carol" {
			t.Fatalf("ReturnToStage = (%+v, %+v, %v)", retReq, retTasks, rErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Additional error/branch coverage for NewService, CreateDelegation, Submit, AddSigner, ListInbox, Reassign, ReturnToStage.
	if _, err := approval.NewService(nil); !errors.Is(err, approval.ErrInvalid) {
		t.Fatal(err)
	}
	plainSvc, _ := approval.NewService(plainApprovalStore{store}, approval.WithClock(clk))
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := svc.CreateDelegation(txCtx, "bob", "bob", clk.Now(), clk.Now().Add(time.Hour)); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, _, err := svc.Submit(txCtx, approval.SubmitRequest{}); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, _, err := svc.Submit(txCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "x", Assignees: []scope.PrincipalRef{{Kind: "user", ID: "carol"}}, QuorumMode: approval.QuorumCustom, QuorumRequired: 5}); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, _, err := svc.Submit(txCtx, approval.SubmitRequest{ResourceType: "po", ResourceID: "x", Assignees: []scope.PrincipalRef{{Kind: "user", ID: "carol"}}, QuorumMode: "bogus"}); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, err := svc.Reassign(txCtx, "", scope.PrincipalRef{Kind: "user", ID: "carol"}, "x"); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, err := plainSvc.Reassign(txCtx, tasks[0].ID, scope.PrincipalRef{Kind: "user", ID: "carol"}, "x"); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, err := svc.Reassign(txCtx, "missing", scope.PrincipalRef{Kind: "user", ID: "carol"}, "x"); !errors.Is(err, approval.ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := svc.Reassign(txCtx, tasks[0].ID, scope.PrincipalRef{Kind: "user", ID: "carol"}, "x"); !errors.Is(err, approval.ErrConflict) {
			t.Fatal(err)
		}
		if _, _, err := svc.ReturnToStage(txCtx, "", "s", []scope.PrincipalRef{{Kind: "user", ID: "carol"}}, "x"); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, _, err := plainSvc.ReturnToStage(txCtx, tasks[0].ID, "s", []scope.PrincipalRef{{Kind: "user", ID: "carol"}}, "x"); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, _, err := svc.ReturnToStage(txCtx, "missing", "s", []scope.PrincipalRef{{Kind: "user", ID: "carol"}}, "x"); !errors.Is(err, approval.ErrNotFound) {
			t.Fatal(err)
		}
		if _, _, err := svc.ReturnToStage(txCtx, tasks[0].ID, "s", []scope.PrincipalRef{{Kind: "user", ID: "carol"}}, "x"); !errors.Is(err, approval.ErrConflict) {
			t.Fatal(err)
		}
		inbox, err := svc.ListInbox(txCtx, scope.PrincipalRef{Kind: "user", ID: "carol"}, 10)
		if err != nil || len(inbox) == 0 {
			t.Fatalf("ListInbox = (%+v, %v)", inbox, err)
		}
		if _, err := svc.AddSigner(txCtx, req2.ID, scope.PrincipalRef{Kind: "user", ID: "eve"}); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("non-assignee AddSigner = %v, want scope.ErrDenied", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		inbox, err := svc.ListInbox(txCtx, scope.PrincipalRef{Kind: "user", ID: "carol"}, 10)
		if err != nil || len(inbox) == 0 {
			t.Fatalf("carol inbox = (%+v, %v)", inbox, err)
		}
		added, err := svc.AddSigner(txCtx, req2.ID, scope.PrincipalRef{Kind: "user", ID: "eve"})
		if err != nil || added.Assignee.ID != "eve" {
			t.Fatalf("carol AddSigner = (%+v, %v)", added, err)
		}
		if _, err := svc.AddSigner(txCtx, req2.ID, scope.PrincipalRef{}); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		if _, err := svc.AddSigner(txCtx, req2.ID, scope.PrincipalRef{Kind: "user", ID: "eve"}); !errors.Is(err, approval.ErrConflict) {
			t.Fatalf("duplicate AddSigner = %v, want ErrConflict", err)
		}
		if _, err := svc.AddSigner(txCtx, req2.ID, scope.PrincipalRef{Kind: "user", ID: "alice"}); !errors.Is(err, approval.ErrSelfApproval) {
			t.Fatalf("maker AddSigner = %v, want ErrSelfApproval", err)
		}
		// Unauthorized ReturnToStage by non-assignee/non-delegatee.
		if _, _, err := svc.ReturnToStage(txCtx, added.ID, "prep2", []scope.PrincipalRef{{Kind: "user", ID: "frank"}}, "no"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("unauth return = %v", err)
		}
		// Invalid empty assignees list after skipping empty IDs.
		if _, _, err := svc.ReturnToStage(txCtx, inbox[0].ID, "prep2", []scope.PrincipalRef{{Kind: "user", ID: ""}}, "no"); !errors.Is(err, approval.ErrInvalid) {
			t.Fatalf("empty assignee return = %v", err)
		}
		// Valid self-return rejection when maker tries to act via delegation/self.
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Self-approval guard on ReturnToStage + rejection quorum outcome.
	err = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, tSelf, err := svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-self", Snapshot: snap,
			Assignees: []scope.PrincipalRef{{Kind: "user", ID: "alice"}}, QuorumMode: approval.QuorumAny,
		})
		if err != nil {
			return err
		}
		if _, _, err := svc.ReturnToStage(txCtx, tSelf[0].ID, "prep", []scope.PrincipalRef{{Kind: "user", ID: "carol"}}, "no"); !errors.Is(err, approval.ErrSelfApproval) {
			t.Fatalf("self return = %v, want ErrSelfApproval", err)
		}
		if _, err := svc.Decide(txCtx, tSelf[0].ID, false, snap, "no"); !errors.Is(err, approval.ErrSelfApproval) {
			t.Fatalf("self decide = %v, want ErrSelfApproval", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Unauthorized Decide + rejection outcome path.
	var rejTasks []approval.Task
	err = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, rejTasks, err = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-rej", Snapshot: snap,
			Assignees: []scope.PrincipalRef{{Kind: "user", ID: "bob"}, {Kind: "user", ID: "carol"}}, QuorumMode: approval.QuorumAll,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = mgr.Within(daveCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := svc.Decide(txCtx, rejTasks[1].ID, false, snap, "unauth"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("unauth decide = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		r, err := svc.Decide(txCtx, rejTasks[1].ID, false, snap, "reject")
		if err != nil || r.Status != "rejected" {
			t.Fatalf("reject = (%+v, %v)", r, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Missing scope / outside UOW checks.
	if _, err := svc.Reassign(ctx, "t", scope.PrincipalRef{Kind: "user", ID: "bob"}, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Reassign(bobCtx, "t", scope.PrincipalRef{Kind: "user", ID: "bob"}, "x"); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := svc.ReturnToStage(ctx, "t", "s", []scope.PrincipalRef{{Kind: "user", ID: "bob"}}, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := svc.ReturnToStage(bobCtx, "t", "s", []scope.PrincipalRef{{Kind: "user", ID: "bob"}}, "x"); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	// Reassign & ReturnToStage on closed/rejected request + audit/workflow hook path on Decide/Reassign/ReturnToStage.
	err = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		req3, t3, err := svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-3", Snapshot: snap,
			Assignees: []scope.PrincipalRef{{Kind: "user", ID: "bob"}}, QuorumMode: approval.QuorumAll,
		})
		if err != nil {
			return err
		}
		if err := store.UpdateRequestStatus(txCtx, req3.ID, "rejected", req3.Version, clk.Now()); err != nil {
			return err
		}
		if _, err := svc.Reassign(txCtx, t3[0].ID, scope.PrincipalRef{Kind: "user", ID: "carol"}, "x"); !errors.Is(err, approval.ErrConflict) {
			t.Fatalf("reassign closed req = %v", err)
		}
		if _, _, err := svc.ReturnToStage(txCtx, t3[0].ID, "prep", []scope.PrincipalRef{{Kind: "user", ID: "carol"}}, "x"); !errors.Is(err, approval.ErrConflict) {
			t.Fatalf("return closed req = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

type plainApprovalStore struct{ approval.Store }

type plainAdminApprovalStore struct {
	approval.Store
	admin approval.TaskAdminStore
}

func (s plainAdminApprovalStore) ReassignTask(ctx context.Context, id string, newAssignee scope.PrincipalRef, comment string) error {
	return s.admin.ReassignTask(ctx, id, newAssignee, comment)
}

func (s plainAdminApprovalStore) UpdateRequestStage(ctx context.Context, id, stage string, expectedVersion int64, updatedAt time.Time) error {
	return s.admin.UpdateRequestStage(ctx, id, stage, expectedVersion, updatedAt)
}

type delegationAuthz map[string]bool

func (a delegationAuthz) Authorize(_ context.Context, perm string) error {
	if a[perm] {
		return nil
	}
	return scope.ErrDenied
}

func TestApprovalCreateDelegationAuthz(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "appr-authz.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"ap": apdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960010, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "ap", Directory: "ap"}}); err != nil {
		t.Fatal(err)
	}
	store, err := apdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	bindAs := func(user string) context.Context {
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: user}, "t-alpha", true
		}
		sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		if err != nil {
			t.Fatal(err)
		}
		c, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	svc, err := approval.NewService(store, approval.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx := bindAs("alice")
	otherCtx := bindAs("other")
	var tasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		_, tasks, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po",
			ResourceID:   "po-authz",
			Snapshot:     map[string]any{"amount": 100},
			Assignees:    []scope.PrincipalRef{{Kind: "user", ID: "bob"}},
			QuorumMode:   approval.QuorumAny,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}

	if err := mgr.Within(otherCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, dErr := svc.CreateDelegation(txCtx, "bob", "other", clk.Now().Add(-time.Hour), clk.Now().Add(time.Hour)); !errors.Is(dErr, scope.ErrDenied) {
			t.Fatalf("other self-delegation for bob = %v, want scope.ErrDenied", dErr)
		}
		if _, dErr := svc.CreateDelegation(txCtx, "bob", "carol", clk.Now().Add(-time.Hour), clk.Now().Add(time.Hour)); !errors.Is(dErr, scope.ErrDenied) {
			t.Fatalf("other third-party delegation = %v, want scope.ErrDenied", dErr)
		}
		if _, rErr := svc.Reassign(txCtx, tasks[0].ID, scope.PrincipalRef{Kind: "user", ID: "other"}, "hijack"); !errors.Is(rErr, scope.ErrDenied) {
			t.Fatalf("other reassign = %v, want scope.ErrDenied", rErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pangolin_approval_delegations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 delegations persisted after denied attempts, got %d", count)
	}

	denyAdminSvc, err := approval.NewService(store, approval.WithClock(clk), approval.WithDelegationAuthorizer(delegationAuthz{}))
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := bindAs("admin")
	if err := mgr.Within(adminCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, dErr := denyAdminSvc.CreateDelegation(txCtx, "bob", "dave", clk.Now().Add(-time.Hour), clk.Now().Add(time.Hour)); !errors.Is(dErr, scope.ErrDenied) {
			t.Fatalf("denied admin delegation = %v, want scope.ErrDenied", dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	allowAdminSvc, err := approval.NewService(store, approval.WithClock(clk), approval.WithDelegationAuthorizer(delegationAuthz{
		approval.PermissionDelegationManage: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(adminCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		del, dErr := allowAdminSvc.CreateDelegation(txCtx, "bob", "dave", clk.Now().Add(-time.Hour), clk.Now().Add(time.Hour))
		if dErr != nil || del.DelegatorID != "bob" || del.DelegateeID != "dave" {
			t.Fatalf("authorized admin delegation = (%+v, %v)", del, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalSignerAuthzQuorumAllAndStageRounds(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "appr-r3.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"ap": apdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960010, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "ap", Directory: "ap"}}); err != nil {
		t.Fatal(err)
	}
	store, err := apdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	bindAs := func(user string) context.Context {
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: user}, "t-alpha", true
		}
		sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		if err != nil {
			t.Fatal(err)
		}
		c, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	user := func(id string) scope.PrincipalRef { return scope.PrincipalRef{Kind: "user", ID: id} }
	aliceCtx := bindAs("alice")
	bobCtx := bindAs("bob")
	carolCtx := bindAs("carol")
	daveCtx := bindAs("dave")
	adminCtx := bindAs("admin")
	snap := map[string]any{"amount": 50000}

	svc, err := approval.NewService(store, approval.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unrelated carol cannot AddSigner herself to bob's QuorumAny request.
	var r1 approval.Request
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		r1, _, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-selfadd", Snapshot: snap, Stage: "finance",
			Assignees: []scope.PrincipalRef{user("bob")}, QuorumMode: approval.QuorumAny,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, aErr := svc.AddSigner(txCtx, r1.ID, user("carol")); !errors.Is(aErr, scope.ErrDenied) {
			t.Fatalf("unrelated carol AddSigner = %v, want scope.ErrDenied", aErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, aErr := svc.AddSigner(txCtx, r1.ID, user("carol")); !errors.Is(aErr, scope.ErrDenied) {
			t.Fatalf("maker AddSigner without perm = %v, want scope.ErrDenied", aErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Explicit WithAuthorizer + PermissionSignerManage allows admin AddSigner.
	adminSvc, err := approval.NewService(store, approval.WithClock(clk), approval.WithAuthorizer(delegationAuthz{
		approval.PermissionSignerManage: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(adminCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		added, aErr := adminSvc.AddSigner(txCtx, r1.ID, user("dave"))
		if aErr != nil || added.Assignee.ID != "dave" {
			t.Fatalf("admin AddSigner = (%+v, %v)", added, aErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 2. QuorumAll AddSigner bumps quorum_required so Bob alone remains pending.
	var rAll approval.Request
	var tAll []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		rAll, tAll, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-all-add", Snapshot: snap, Stage: "finance",
			Assignees: []scope.PrincipalRef{user("bob")}, QuorumMode: approval.QuorumAll,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	var addedCarol approval.Task
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var aErr error
		addedCarol, aErr = svc.AddSigner(txCtx, rAll.ID, user("carol"))
		return aErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		resReq, dErr := svc.Decide(txCtx, tAll[0].ID, true, snap, "ok")
		if dErr != nil || resReq.Status != "pending" {
			t.Fatalf("QuorumAll after AddSigner + 1/2 vote = (%+v, %v), want pending", resReq, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		resReq, dErr := svc.Decide(txCtx, addedCarol.ID, true, snap, "ok")
		if dErr != nil || resReq.Status != "approved" {
			t.Fatalf("QuorumAll after 2/2 vote = (%+v, %v), want approved", resReq, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Submit QuorumAll deduplicates assignees BEFORE setting QuorumRequired.
	var rDup approval.Request
	var tDup []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		rDup, tDup, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-dup-all", Snapshot: snap, Stage: "finance",
			Assignees: []scope.PrincipalRef{user("bob"), user("bob")}, QuorumMode: approval.QuorumAll,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if rDup.QuorumRequired != 1 || len(tDup) != 1 {
		t.Fatalf("dedup QuorumAll = (required=%d, tasks=%d), want 1/1", rDup.QuorumRequired, len(tDup))
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		resReq, dErr := svc.Decide(txCtx, tDup[0].ID, true, snap, "ok")
		if dErr != nil || resReq.Status != "approved" {
			t.Fatalf("dedup QuorumAll vote = (%+v, %v), want approved", resReq, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 4. Re-entering a previously visited stage isolates rounds (no stale Round 1 votes).
	var tRound []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		_, tRound, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-rounds", Snapshot: snap, Stage: "finance",
			Assignees: []scope.PrincipalRef{user("bob"), user("carol")}, QuorumMode: approval.QuorumAll,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		resReq, dErr := svc.Decide(txCtx, tRound[0].ID, true, snap, "r1-ok")
		if dErr != nil || resReq.Status != "pending" {
			t.Fatalf("round 1 bob vote = (%+v, %v)", resReq, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var prepTasks []approval.Task
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var rErr error
		_, prepTasks, rErr = svc.ReturnToStage(txCtx, tRound[1].ID, "prep", []scope.PrincipalRef{user("dave")}, "redo")
		return rErr
	}); err != nil {
		t.Fatal(err)
	}
	var r2Tasks []approval.Task
	if err := mgr.Within(daveCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var rErr error
		_, r2Tasks, rErr = svc.ReturnToStage(txCtx, prepTasks[0].ID, "finance", []scope.PrincipalRef{user("carol"), user("ellen")}, "resubmit")
		return rErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(carolCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		resReq, dErr := svc.Decide(txCtx, r2Tasks[0].ID, true, snap, "r2-ok")
		if dErr != nil || resReq.Status != "pending" {
			t.Fatalf("round 2 carol vote must stay pending, got (%+v, %v)", resReq, dErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 5. Additional branch coverage: stale-round Decide/ReturnToStage, delegatee AddSigner,
	// empty filtered Submit assignees, QuorumCustom ReturnToStage too few, and non-StageRoundStore fallback.
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, _, sErr := svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-empty", Snapshot: snap,
			Assignees: []scope.PrincipalRef{{}}, QuorumMode: approval.QuorumAny,
		}); !errors.Is(sErr, approval.ErrInvalid) {
			t.Fatalf("all-empty assignees Submit = %v, want ErrInvalid", sErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, dErr := svc.Decide(txCtx, r2Tasks[0].ID, true, snap, "acted"); !errors.Is(dErr, approval.ErrConflict) {
			t.Fatalf("already-acted decide = %v, want ErrConflict", dErr)
		}
		_, dErr := svc.CreateDelegation(txCtx, "bob", "dave", clk.Now().Add(-time.Hour), clk.Now().Add(time.Hour))
		return dErr
	}); err != nil {
		t.Fatal(err)
	}
	var delReq approval.Request
	var delTasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		delReq, delTasks, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-del-add", Snapshot: snap, Stage: "s1",
			Assignees: []scope.PrincipalRef{user("bob"), user("carol")}, QuorumMode: approval.QuorumCustom, QuorumRequired: 2,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(daveCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, aErr := svc.AddSigner(txCtx, delReq.ID, user("ellen")); aErr != nil {
			t.Fatalf("delegatee AddSigner = %v", aErr)
		}
		if _, rErr := svc.Reassign(txCtx, delTasks[0].ID, user("frank"), "delegate move"); rErr != nil {
			t.Fatalf("delegatee Reassign = %v", rErr)
		}
		if _, _, rErr := svc.ReturnToStage(txCtx, delTasks[1].ID, "s0", []scope.PrincipalRef{user("carol")}, "no"); !errors.Is(rErr, scope.ErrDenied) {
			t.Fatalf("unauth ReturnToStage = %v, want scope.ErrDenied", rErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Delegatee of Bob (via bob->dave) attempting ReturnToStage with too few assignees for QuorumCustom -> ErrInvalid.
	var customTasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		_, customTasks, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-custom-ret", Snapshot: snap, Stage: "s1",
			Assignees: []scope.PrincipalRef{user("bob"), user("carol")}, QuorumMode: approval.QuorumCustom, QuorumRequired: 2,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, _, rErr := svc.ReturnToStage(txCtx, customTasks[0].ID, "s0", []scope.PrincipalRef{user("carol")}, "too few"); !errors.Is(rErr, approval.ErrInvalid) {
			t.Fatalf("QuorumCustom ReturnToStage too few = %v, want ErrInvalid", rErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Non-StageRoundStore wrapper (implements TaskAdminStore) exercises listCurrentRoundTasks and ReturnToStage fallback branches.
	plainSvc, err := approval.NewService(plainAdminApprovalStore{Store: store, admin: store}, approval.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	var pReq approval.Request
	var pTasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		pReq, pTasks, sErr = plainSvc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-plain", Snapshot: snap, Stage: "s1",
			Assignees: []scope.PrincipalRef{user("bob")}, QuorumMode: approval.QuorumAll,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, aErr := plainSvc.AddSigner(txCtx, pReq.ID, user("carol")); aErr != nil {
			t.Fatalf("plain AddSigner = %v", aErr)
		}
		if _, _, rErr := plainSvc.ReturnToStage(txCtx, pTasks[0].ID, "s1", []scope.PrincipalRef{user("dave")}, "retry"); rErr != nil {
			t.Fatalf("plain ReturnToStage = %v", rErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Verify non-StageRoundStore listCurrentRoundTasks filters out stale round 1 tasks on Decide.
	var pRound2 []approval.Task
	if err := mgr.Within(daveCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		pRound2, err = plainSvc.ListInbox(txCtx, user("dave"), 20)
		if err != nil {
			return err
		}
		for _, pt := range pRound2 {
			if pt.RequestID == pReq.ID {
				if _, dErr := plainSvc.Decide(txCtx, pt.ID, true, snap, "ok"); dErr != nil {
					return dErr
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Audit recorder failure during AddSigner fails closed with ErrConflict.
	failAuditSvc, err := approval.NewService(store, approval.WithClock(clk), approval.WithAuditRecorder(audit.NewRecorder(dbport.SQLiteDialect)))
	if err != nil {
		t.Fatal(err)
	}
	var aReq approval.Request
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		aReq, _, sErr = failAuditSvc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-audit-fail", Snapshot: snap, Stage: "s1",
			Assignees: []scope.PrincipalRef{user("bob")}, QuorumMode: approval.QuorumAny,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, aErr := failAuditSvc.AddSigner(txCtx, aReq.ID, user("carol"))
		return aErr
	}); !errors.Is(err, approval.ErrConflict) {
		t.Fatalf("AddSigner without audit table = %v, want ErrConflict", err)
	}
	// Stale round task rejected by Decide & ReturnToStage.
	var srTasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		_, srTasks, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-stale", Snapshot: snap, Stage: "s1",
			Assignees: []scope.PrincipalRef{user("bob")}, QuorumMode: approval.QuorumAny,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE pangolin_approval_tasks SET stage_round = 1 WHERE id = ?", srTasks[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE pangolin_approval_requests SET current_stage_round = 2 WHERE id = ?", srTasks[0].RequestID); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, dErr := svc.Decide(txCtx, srTasks[0].ID, true, snap, "old"); !errors.Is(dErr, approval.ErrConflict) {
			t.Fatalf("stale-round Decide = %v, want ErrConflict", dErr)
		}
		if _, _, rErr := svc.ReturnToStage(txCtx, srTasks[0].ID, "s0", []scope.PrincipalRef{user("carol")}, "old"); !errors.Is(rErr, approval.ErrConflict) {
			t.Fatalf("stale-round ReturnToStage = %v, want ErrConflict", rErr)
		}
		if _, rErr := svc.Reassign(txCtx, srTasks[0].ID, user("carol"), "old"); !errors.Is(rErr, approval.ErrConflict) {
			t.Fatalf("stale-round Reassign = %v, want ErrConflict", rErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Reassign rejects target who already holds a non-cancelled task in the same round (QuorumAll deadlock prevention).
	var dupReassignTasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		_, dupReassignTasks, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-dup-reassign", Snapshot: snap, Stage: "s1",
			Assignees: []scope.PrincipalRef{user("bob"), user("carol")}, QuorumMode: approval.QuorumAll,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, rErr := svc.Reassign(txCtx, dupReassignTasks[0].ID, user("carol"), "dup target"); !errors.Is(rErr, approval.ErrConflict) {
			t.Fatalf("duplicate-assignee Reassign = %v, want ErrConflict", rErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Optimistic conflict in UpdateRequestQuorum / UpdateRequestStageRound must not leave orphan tasks or cancel pending tasks.
	var ordReq approval.Request
	var ordTasks []approval.Task
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var sErr error
		ordReq, ordTasks, sErr = svc.Submit(txCtx, approval.SubmitRequest{
			ResourceType: "po", ResourceID: "po-cas-order", Snapshot: snap, Stage: "s1",
			Assignees: []scope.PrincipalRef{user("bob")}, QuorumMode: approval.QuorumAll,
		})
		return sErr
	}); err != nil {
		t.Fatal(err)
	}
	casStore := &casConflictApprovalStore{Store: store, admin: store, rounds: store}
	casSvc, err := approval.NewService(casStore, approval.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, aErr := casSvc.AddSigner(txCtx, ordReq.ID, user("carol")); !errors.Is(aErr, approval.ErrConflict) {
			t.Fatalf("CAS-conflict AddSigner = %v, want ErrConflict", aErr)
		}
		if _, _, rErr := casSvc.ReturnToStage(txCtx, ordTasks[0].ID, "s0", []scope.PrincipalRef{user("carol")}, "cas"); !errors.Is(rErr, approval.ErrConflict) {
			t.Fatalf("CAS-conflict ReturnToStage = %v, want ErrConflict", rErr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var afterTasks []approval.Task
	if err := mgr.Within(bobCtx, uow.Options{Mode: uow.ReadOnly}, func(roCtx context.Context) error {
		var lErr error
		afterTasks, lErr = store.ListTasksByRequestStageRound(roCtx, ordReq.ID, "s1", 1)
		return lErr
	}); err != nil {
		t.Fatal(err)
	}
	if len(afterTasks) != 1 || afterTasks[0].State != "pending" {
		t.Fatalf("CAS conflicts mutated tasks: %+v", afterTasks)
	}
}

type casConflictApprovalStore struct {
	approval.Store
	admin  approval.TaskAdminStore
	rounds approval.StageRoundStore
}

func (s *casConflictApprovalStore) ReassignTask(ctx context.Context, id string, newAssignee scope.PrincipalRef, comment string) error {
	return s.admin.ReassignTask(ctx, id, newAssignee, comment)
}

func (s *casConflictApprovalStore) UpdateRequestStage(ctx context.Context, id, stage string, expectedVersion int64, updatedAt time.Time) error {
	return approval.ErrConflict
}

func (s *casConflictApprovalStore) UpdateRequestStageRound(ctx context.Context, id, stage string, stageRound int64, quorumRequired int, expectedVersion int64, updatedAt time.Time) error {
	return approval.ErrConflict
}

func (s *casConflictApprovalStore) UpdateRequestQuorum(ctx context.Context, id string, quorumRequired int, expectedVersion int64, updatedAt time.Time) error {
	return approval.ErrConflict
}

func (s *casConflictApprovalStore) ListTasksByRequestStageRound(ctx context.Context, requestID, stage string, stageRound int64) ([]approval.Task, error) {
	return s.rounds.ListTasksByRequestStageRound(ctx, requestID, stage, stageRound)
}
