package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectlocking"
	oldb "github.com/pangolin-framework/pangolin/modules/objectlocking/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestObjectLockingStoreSQLiteLifecycleExpiryAndBreak(t *testing.T) {
	ctx := context.Background()
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(oldb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	if _, err := oldb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, objectlocking.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ol.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"ol": oldb.MigrationsFor(dbport.EngineSQLite)}), 4960005, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "ol", Directory: "ol"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := oldb.NewStore(res.Pool(), dbport.SQLiteDialect)
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	idB := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "bob"}, "t2", true
	}
	regA, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	regB, _ := scope.NewRegistry(idB, scope.TenantScopeProvider{Identity: idB})
	ctxA, _ := regA.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	ctxB, _ := regB.Bind(ctx, scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"})

	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	tgt := objectlocking.Target{ObjectType: "doc", ObjectID: "d1"}
	l1 := objectlocking.Lock{
		TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", ObjectType: "doc", ObjectID: "d1",
		TokenHash: "h1", Holder: scope.PrincipalRef{Kind: "user", ID: "alice"},
		AcquiredAt: now, ExpiresAt: now.Add(5 * time.Minute), Reason: "edit",
	}
	l2 := l1
	l2.TokenHash = "h2"

	if err := mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		ok, err := st.Acquire(uCtx, l1, now)
		if err != nil || !ok {
			t.Fatalf("Acquire 1: %v %v", ok, err)
		}
		// Competing acquire while active fails.
		ok2, err := st.Acquire(uCtx, l2, now.Add(time.Minute))
		if err != nil || ok2 {
			t.Fatalf("Acquire 2 active should fail: %v %v", ok2, err)
		}
		// Takeover succeeds once expired!
		l2.AcquiredAt = now.Add(6 * time.Minute)
		l2.ExpiresAt = now.Add(11 * time.Minute)
		ok3, err := st.Acquire(uCtx, l2, now.Add(6*time.Minute))
		if err != nil || !ok3 {
			t.Fatalf("Acquire 2 after expiry: %v %v", ok3, err)
		}
		// Wrong token Refresh fails.
		if _, err := st.Refresh(uCtx, tgt, "wrong", now.Add(7*time.Minute), now.Add(12*time.Minute)); !errors.Is(err, objectlocking.ErrLocked) {
			t.Fatalf("bad Refresh = %v", err)
		}
		// Right token Refresh succeeds.
		refreshed, err := st.Refresh(uCtx, tgt, "h2", now.Add(7*time.Minute), now.Add(20*time.Minute))
		if err != nil || !refreshed.ExpiresAt.Equal(now.Add(20*time.Minute)) {
			t.Fatalf("Refresh = (%+v, %v)", refreshed, err)
		}
		// Release with right token clears lock.
		if err := st.Release(uCtx, tgt, "h2"); err != nil {
			return err
		}
		if _, found, err := st.Get(uCtx, tgt); err != nil || found {
			t.Fatalf("expected released: %v %v", found, err)
		}
		// Re-acquire and ForceBreak.
		if ok, err := st.Acquire(uCtx, l1, now); err != nil || !ok {
			t.Fatal(err)
		}
		broken, had, err := st.ForceBreak(uCtx, tgt)
		if err != nil || !had || broken.TokenHash != "h1" {
			t.Fatalf("ForceBreak = (%+v, %v, %v)", broken, had, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Cross-tenant isolation outside UOW.
	if _, found, err := st.Get(ctxB, tgt); err != nil || found {
		t.Fatalf("cross-tenant Get = (%v, %v)", found, err)
	}
	if _, _, err := st.Get(ctx, tgt); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	// MySQL dialect branch check.
	mySt, _ := oldb.NewStore(res.Pool(), dbport.MySQLDialect)
	_ = mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, _ = mySt.Acquire(uCtx, l1, now)
		return nil
	})
	// Missing scope, outside UOW, read-only UOW, missing ForceBreak target, closed UOW, corrupt timestamps, closed DB.
	if _, err := st.Acquire(ctxA, l1, now); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.Refresh(ctx, tgt, "h1", now, now.Add(time.Minute)); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.Refresh(ctxA, tgt, "h1", now, now.Add(time.Minute)); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if err := st.Release(ctx, tgt, "h1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.Release(ctxA, tgt, "h1"); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.ForceBreak(ctx, tgt); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := st.ForceBreak(ctxA, tgt); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	var closedCtx context.Context
	_ = mgr.Within(ctxA, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		if _, err := st.Acquire(uCtx, l1, now); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatal(err)
		}
		if _, err := st.Refresh(uCtx, tgt, "h1", now, now.Add(time.Minute)); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatal(err)
		}
		if err := st.Release(uCtx, tgt, "h1"); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatal(err)
		}
		if _, _, err := st.ForceBreak(uCtx, tgt); !errors.Is(err, uow.ErrReadOnly) {
			t.Fatal(err)
		}
		return nil
	})
	if err := mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, had, err := st.ForceBreak(uCtx, objectlocking.Target{ObjectType: "doc", ObjectID: "missing"}); err != nil || had {
			t.Fatalf("missing ForceBreak = (%v, %v)", had, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Get(closedCtx, tgt); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := st.Acquire(closedCtx, l1, now); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := st.Refresh(closedCtx, tgt, "h1", now, now.Add(time.Minute)); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if err := st.Release(closedCtx, tgt, "h1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, _, err := st.ForceBreak(closedCtx, tgt); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	// Corrupt timestamp rows cover ParseTimestamp error paths.
	_, _ = res.Pool().ExecContext(ctx, `INSERT INTO pangolin_objectlocking_locks (tenant_id, scope_kind, scope_id, object_type, object_id, token_hash, holder_principal_kind, holder_principal_id, acquired_at, expires_at, reason) VALUES ('t1','tenant','t1','doc','bad1','h','user','alice','not-a-time','2026-12-25T00:00:00Z','')`)
	if _, _, err := st.Get(ctxA, objectlocking.Target{ObjectType: "doc", ObjectID: "bad1"}); err == nil {
		t.Fatal("expected acquired_at parse error")
	}
	_, _ = res.Pool().ExecContext(ctx, `INSERT INTO pangolin_objectlocking_locks (tenant_id, scope_kind, scope_id, object_type, object_id, token_hash, holder_principal_kind, holder_principal_id, acquired_at, expires_at, reason) VALUES ('t1','tenant','t1','doc','bad2','h','user','alice','2026-12-25T00:00:00Z','not-a-time','')`)
	if _, _, err := st.Get(ctxA, objectlocking.Target{ObjectType: "doc", ObjectID: "bad2"}); err == nil {
		t.Fatal("expected expires_at parse error")
	}
	// Drop table to cover Exec error paths in Acquire and Refresh.
	if _, err := res.Pool().ExecContext(ctx, `DROP TABLE pangolin_objectlocking_locks`); err != nil {
		t.Fatal(err)
	}
	_ = mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := st.Acquire(uCtx, l1, now); err == nil {
			t.Fatal("expected Acquire Exec error")
		}
		return nil
	})
	_ = mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if _, err := st.Refresh(uCtx, tgt, "h1", now, now.Add(time.Minute)); err == nil {
			t.Fatal("expected Refresh Exec error")
		}
		return nil
	})
	_ = res.Pool().Close()
	if _, _, err := st.Get(ctxA, tgt); err == nil {
		t.Fatal("expected closed DB Get error")
	}
}
