package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "saga"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestProcessManagerStoreSQLiteAndUOW(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(pmdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("migrations %s: %v %v", eng, entries, err)
		}
	}
	if _, err := pmdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, processmanager.ErrInvalid) {
		t.Fatal(err)
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "pmdb.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"pm": pmdb.MigrationsFor(d.Engine)}), 4800006, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "pm", Directory: "pm"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := pmdb.NewStore(res.Pool(), d)
	ctx := scopedCtx(t, "t1")
	now := time.Now().UTC().Truncate(time.Microsecond)

	inst := processmanager.Instance{
		ID: "p1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		ProcessType: "order", CorrelationID: "c1", State: "init",
		Version: 1, Data: json.RawMessage(`{"a":1}`), CreatedAt: now, UpdatedAt: now,
	}
	if err := st.Insert(ctx, inst); err != nil {
		t.Fatal(err)
	}
	if err := st.Insert(ctx, inst); !errors.Is(err, processmanager.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if _, ok, err := st.GetByCorrelation(ctx, "t1", "order", "missing"); err != nil || ok {
		t.Fatal("expected missing")
	}
	if got, ok, err := st.GetByCorrelation(ctx, "t1", "order", "c1"); err != nil || !ok || got.ID != "p1" {
		t.Fatalf("get: %+v %v %v", got, ok, err)
	}
	inst.Version = 2
	inst.State = "paid"
	if err := st.Update(ctx, inst, 99); !errors.Is(err, processmanager.ErrConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
	if err := st.Update(ctx, inst, 1); err != nil {
		t.Fatal(err)
	}
	if list, err := st.List(ctx, "t1", "order", "paid"); err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}

	// Exercise UOW executor path.
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if _, ok, err := st.GetByCorrelation(uctx, "t1", "order", "c1"); err != nil || !ok {
			return errors.New("uow get failed")
		}
		if _, err := st.List(uctx, "t1", "order", ""); err != nil {
			return err
		}
		inst.Version = 3
		return st.Update(uctx, inst, 2)
	}); err != nil {
		t.Fatal(err)
	}

	// Closed DB exercises SQL error branches.
	_ = res.Pool().Close()
	_, _, _ = st.GetByCorrelation(ctx, "t1", "order", "c1")
	_, _ = st.List(ctx, "t1", "order", "")
}
