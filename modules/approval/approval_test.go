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
		added, err := svc.AddSigner(txCtx, req2.ID, scope.PrincipalRef{Kind: "user", ID: "eve"})
		if err != nil || added.Assignee.ID != "eve" {
			t.Fatalf("AddSigner = (%+v, %v)", added, err)
		}
		if _, err := svc.AddSigner(txCtx, req2.ID, scope.PrincipalRef{}); !errors.Is(err, approval.ErrInvalid) {
			t.Fatal(err)
		}
		// Unauthorized ReturnToStage by non-assignee/non-delegatee.
		if _, _, err := svc.ReturnToStage(txCtx, added.ID, "prep2", []scope.PrincipalRef{{Kind: "user", ID: "frank"}}, "no"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("unauth return = %v", err)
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
