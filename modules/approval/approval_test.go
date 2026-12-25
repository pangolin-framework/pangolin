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
		r, dErr := svc.Decide(txCtx, tasks[1].ID, true, snap, "ok")
		if dErr != nil || r.Status != "approved" {
			t.Fatalf("after 2/2 = (%+v, %v)", r, dErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
