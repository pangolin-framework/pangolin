package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/approval"
	apdb "github.com/pangolin-framework/pangolin/modules/approval/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestApprovalStoreSQLiteCRUDAndDelegations(t *testing.T) {
	ctx := context.Background()
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(apdb.MigrationsFor(eng), "."); err != nil || len(entries) != 3 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	if _, err := apdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, approval.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ap.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"ap": apdb.MigrationsFor(dbport.EngineSQLite)}), 4960010, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "ap", Directory: "ap"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := apdb.NewStore(res.Pool(), dbport.SQLiteDialect)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	carol := scope.PrincipalRef{Kind: "user", ID: "carol"}
	req := approval.Request{
		ID: "apr-1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		WorkflowInstanceID: "wfi-1", ResourceType: "po", ResourceID: "po-1",
		SnapshotHash: "abc", Maker: scope.PrincipalRef{Kind: "user", ID: "alice"},
		CurrentStage: "mgr", QuorumMode: approval.QuorumAny, QuorumRequired: 1,
		Status: "pending", Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.InsertRequest(uCtx, req); err != nil {
			return err
		}
		if err := st.InsertTask(uCtx, approval.Task{ID: "t-1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", RequestID: "apr-1", Stage: "mgr", Assignee: bob, State: "pending", CreatedAt: now}); err != nil {
			return err
		}
		if err := st.InsertTask(uCtx, approval.Task{ID: "t-2", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", RequestID: "apr-1", Stage: "mgr", Assignee: carol, State: "pending", CreatedAt: now}); err != nil {
			return err
		}
		if err := st.InsertDelegation(uCtx, approval.Delegation{ID: "d-1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", DelegatorID: "bob", DelegateeID: "dave", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), CreatedAt: now}); err != nil {
			return err
		}
		if err := st.CompleteTask(uCtx, "t-1", "approved", "dave", "bob", "ok", now); err != nil {
			return err
		}
		if err := st.CompleteTask(uCtx, "t-1", "rejected", "bob", "", "dup", now); !errors.Is(err, approval.ErrConflict) {
			t.Fatalf("double CompleteTask = %v", err)
		}
		if err := st.CancelPendingTasks(uCtx, "apr-1", "mgr", now); err != nil {
			return err
		}
		if err := st.UpdateRequestStatus(uCtx, "apr-1", "approved", 99, now); !errors.Is(err, approval.ErrConflict) {
			t.Fatalf("stale UpdateRequestStatus = %v", err)
		}
		return st.UpdateRequestStatus(uCtx, "apr-1", "approved", 1, now)
	}); err != nil {
		t.Fatal(err)
	}
	gotReq, ok, err := st.GetRequest(aCtx, "apr-1")
	if err != nil || !ok || gotReq.Status != "approved" || gotReq.Version != 2 {
		t.Fatalf("GetRequest = (%+v, %v, %v)", gotReq, ok, err)
	}
	if _, ok, err := st.GetRequest(aCtx, "missing"); err != nil || ok {
		t.Fatal(err)
	}
	gotTask, ok, err := st.GetTask(aCtx, "t-1")
	if err != nil || !ok || gotTask.ActedByID != "dave" || gotTask.ActedAt == nil {
		t.Fatalf("GetTask = (%+v, %v, %v)", gotTask, ok, err)
	}
	stageTasks, err := st.ListTasksByRequestStage(aCtx, "apr-1", "mgr")
	if err != nil || len(stageTasks) != 2 {
		t.Fatalf("ListTasksByRequestStage = (%+v, %v)", stageTasks, err)
	}
	pending, err := st.ListPendingTasksForAssignee(aCtx, carol, 0)
	if err != nil || len(pending) != 0 {
		t.Fatalf("ListPendingTasksForAssignee = (%+v, %v)", pending, err)
	}
	dels, err := st.ListActiveDelegations(aCtx, now)
	if err != nil || len(dels) != 1 || dels[0].DelegateeID != "dave" {
		t.Fatalf("ListActiveDelegations = (%+v, %v)", dels, err)
	}
	// Active UOW reads, missing scope, outside UOW, missing task, closed UOW, closed DB.
	var closedCtx context.Context
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		if _, _, err := st.GetRequest(uCtx, "apr-1"); err != nil {
			return err
		}
		if _, _, err := st.GetTask(uCtx, "t-1"); err != nil {
			return err
		}
		if _, err := st.ListTasksByRequestStage(uCtx, "apr-1", "mgr"); err != nil {
			return err
		}
		if _, err := st.ListPendingTasksForAssignee(uCtx, carol, 10); err != nil {
			return err
		}
		if _, err := st.ListActiveDelegations(uCtx, now); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.GetTask(aCtx, "missing-t"); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := st.InsertRequest(aCtx, req); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.GetRequest(ctx, "apr-1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.UpdateRequestStatus(ctx, "apr-1", "x", 1, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.UpdateRequestStatus(aCtx, "apr-1", "x", 1, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.InsertTask(aCtx, approval.Task{}); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.GetTask(ctx, "t-1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.ListTasksByRequestStage(ctx, "apr-1", "mgr"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.ListPendingTasksForAssignee(ctx, carol, 5); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.CompleteTask(ctx, "t-1", "approved", "x", "", "", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.CompleteTask(aCtx, "t-1", "approved", "x", "", "", now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.CancelPendingTasks(ctx, "apr-1", "mgr", now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.CancelPendingTasks(aCtx, "apr-1", "mgr", now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.InsertDelegation(aCtx, approval.Delegation{}); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.ListActiveDelegations(ctx, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := st.GetRequest(closedCtx, "apr-1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := st.ListTasksByRequestStage(closedCtx, "apr-1", "mgr"); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	// TaskAdminStore: ReassignTask & UpdateRequestStage (happy path, conflicts, scope/UOW errors).
	if err := st.ReassignTask(ctx, "t-r", carol, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.ReassignTask(aCtx, "t-r", carol, "x"); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.UpdateRequestStage(ctx, "apr-r", "s2", 1, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.UpdateRequestStage(aCtx, "apr-r", "s2", 1, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		reqR := req
		reqR.ID = "apr-r"
		if err := st.InsertRequest(uCtx, reqR); err != nil {
			return err
		}
		if err := st.InsertTask(uCtx, approval.Task{ID: "t-r", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", RequestID: "apr-r", Stage: "mgr", Assignee: bob, State: "pending", CreatedAt: now}); err != nil {
			return err
		}
		if err := st.ReassignTask(uCtx, "missing", carol, "x"); !errors.Is(err, approval.ErrConflict) {
			t.Fatal(err)
		}
		if err := st.ReassignTask(uCtx, "t-r", carol, "delegated"); err != nil {
			return err
		}
		if err := st.UpdateRequestStage(uCtx, "apr-r", "prep", 99, now); !errors.Is(err, approval.ErrConflict) {
			t.Fatal(err)
		}
		if err := st.UpdateRequestStage(uCtx, "missing", "prep", 1, now); !errors.Is(err, approval.ErrConflict) {
			t.Fatal(err)
		}
		if err := st.UpdateRequestStage(uCtx, "apr-r", "prep", 1, now); err != nil {
			return err
		}
		if err := st.UpdateRequestQuorum(uCtx, "apr-r", 99, 99, now); !errors.Is(err, approval.ErrConflict) {
			t.Fatalf("stale UpdateRequestQuorum = %v", err)
		}
		if err := st.UpdateRequestQuorum(uCtx, "apr-r", 3, 2, now); err != nil {
			return err
		}
		if err := st.UpdateRequestStageRound(uCtx, "apr-r", "finance", 3, 2, 99, now); !errors.Is(err, approval.ErrConflict) {
			t.Fatalf("stale UpdateRequestStageRound = %v", err)
		}
		if err := st.UpdateRequestStageRound(uCtx, "apr-r", "finance", 3, 2, 3, now); err != nil {
			return err
		}
		if err := st.InsertTask(uCtx, approval.Task{ID: "t-r3", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", RequestID: "apr-r", Stage: "finance", StageRound: 3, Assignee: carol, State: "pending", CreatedAt: now}); err != nil {
			return err
		}
		roundTasks, err := st.ListTasksByRequestStageRound(uCtx, "apr-r", "finance", 3)
		if err != nil || len(roundTasks) != 1 || roundTasks[0].ID != "t-r3" {
			t.Fatalf("ListTasksByRequestStageRound = (%+v, %v)", roundTasks, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRequestQuorum(ctx, "apr-r", 2, 1, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound UpdateRequestQuorum = %v", err)
	}
	if err := st.UpdateRequestQuorum(aCtx, "apr-r", 2, 1, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("no-uow UpdateRequestQuorum = %v", err)
	}
	if err := st.UpdateRequestStageRound(ctx, "apr-r", "f", 2, 1, 1, now); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound UpdateRequestStageRound = %v", err)
	}
	if err := st.UpdateRequestStageRound(aCtx, "apr-r", "f", 2, 1, 1, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("no-uow UpdateRequestStageRound = %v", err)
	}
	if _, err := st.ListTasksByRequestStageRound(ctx, "apr-r", "finance", 3); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound ListTasksByRequestStageRound = %v", err)
	}
	_ = res.Pool().Close()
	if _, _, err := st.GetRequest(aCtx, "apr-1"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := st.ListActiveDelegations(aCtx, now); err == nil {
		t.Fatal("expected closed DB error")
	}
}
