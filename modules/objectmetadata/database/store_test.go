package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/objectmetadata"
	omdb "github.com/pangolin-framework/pangolin/modules/objectmetadata/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestObjectMetadataStoreSQLiteCRUDIsolationAndUsage(t *testing.T) {
	ctx := context.Background()
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(omdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("MigrationsFor(%s): %v %v", eng, entries, err)
		}
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "om.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	r, _ := migration.New(res.Pool(), dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{"om": omdb.MigrationsFor(dbport.EngineSQLite)}), 4960004, 5000000)
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "om", Directory: "om"}}); err != nil {
		t.Fatal(err)
	}
	reg := objectmetadata.NewRegistry()
	if err := reg.Register(objectmetadata.NamespaceDefinition{
		Namespace:        "app.custom",
		AppliesTo:        []string{"doc"},
		MaxKeysPerObject: 2,
		MaxBatchSize:     2,
		Keys: map[string]objectmetadata.KeyDefinition{
			"color": {Kind: objectmetadata.KindString},
			"size":  {Kind: objectmetadata.KindInt},
			"tier":  {Kind: objectmetadata.KindEnum, Enum: []string{"gold", "silver"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	if _, err := omdb.NewStore(nil, dbport.SQLiteDialect, reg, clk); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	st, err := omdb.NewStore(res.Pool(), dbport.SQLiteDialect, reg, clk)
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idA := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	idB := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "bob"}, "t2", true
	}
	regA, _ := scope.NewRegistry(idA, scope.TenantScopeProvider{Identity: idA})
	regB, _ := scope.NewRegistry(idB, scope.TenantScopeProvider{Identity: idB})
	ctxA, _ := regA.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	ctxB, _ := regB.Bind(ctx, scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"})

	// Guardrails: missing scope, unregistered namespace, batch too large, keys exceeded.
	if err := st.Set(ctx, "doc", "d1", "app.custom", "color", "red"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.Set(ctxA, "doc", "d1", "missing.ns", "k", "v"); !errors.Is(err, objectmetadata.ErrUnregistered) {
		t.Fatal(err)
	}
	if err := st.SetBatch(ctxA, "doc", "d1", "app.custom", map[string]string{"color": "red", "size": "1", "tier": "gold"}); !errors.Is(err, objectmetadata.ErrLimitExceed) {
		t.Fatal(err)
	}

	// Write + overwrite + read + batch lookup + list by namespace + usage + purge orphans + delete.
	if err := mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.Set(uCtx, "doc", "d1", "app.custom", "color", "red"); err != nil {
			return err
		}
		if err := st.SetBatch(uCtx, "doc", "d1", "app.custom", map[string]string{"color": "blue", "size": "42"}); err != nil {
			return err
		}
		// Third key exceeds MaxKeysPerObject=2.
		if err := st.Set(uCtx, "doc", "d1", "app.custom", "tier", "gold"); !errors.Is(err, objectmetadata.ErrLimitExceed) {
			return errors.New("expected ErrLimitExceed")
		}
		if err := st.Set(uCtx, "doc", "d2", "app.custom", "color", "green"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	e, ok, err := st.Get(ctxA, "doc", "d1", "app.custom", "color")
	if err != nil || !ok || e.Value != "blue" {
		t.Fatalf("Get = (%+v, %v, %v)", e, ok, err)
	}
	if _, ok, err := st.Get(ctxB, "doc", "d1", "app.custom", "color"); err != nil || ok {
		t.Fatalf("cross-tenant Get leaked: %v %v", ok, err)
	}
	if _, ok, err := st.Get(ctxA, "doc", "d1", "app.custom", "missing"); err != nil || ok {
		t.Fatalf("missing Get = (%v, %v)", ok, err)
	}
	batch, err := st.BatchLookup(ctxA, "doc", []string{"d1", "d2"}, "app.custom")
	if err != nil || len(batch["d1"]) != 2 || len(batch["d2"]) != 1 {
		t.Fatalf("BatchLookup = (%+v, %v)", batch, err)
	}
	if empty, err := st.BatchLookup(ctxA, "doc", nil); err != nil || len(empty) != 0 {
		t.Fatal(err)
	}
	listed, err := st.ListForObject(ctxA, "doc", "d1")
	if err != nil || len(listed) != 2 {
		t.Fatalf("ListForObject = (%+v, %v)", listed, err)
	}
	byNS, err := st.ListByNamespace(ctxA, "doc", "app.custom", 0, -1)
	if err != nil || len(byNS) != 3 {
		t.Fatalf("ListByNamespace = (%+v, %v)", byNS, err)
	}
	usage, err := st.GetUsage(ctxA, "doc")
	if err != nil || len(usage) != 2 || usage[0].Count != 2 {
		t.Fatalf("GetUsage = (%+v, %v)", usage, err)
	}
	// Delete + PurgeOrphans.
	if err := mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		if err := st.Delete(uCtx, "doc", "d1", "app.custom", "size"); err != nil {
			return err
		}
		purged, err := st.PurgeOrphans(uCtx, "doc", []string{"d1"})
		if err != nil || purged != 1 {
			return errors.New("expected 1 orphan purged")
		}
		purgedAll, err := st.PurgeOrphans(uCtx, "doc", nil)
		if err != nil || purgedAll != 1 {
			return errors.New("expected remaining row purged")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Exercise MySQL dialect branch on upsert.
	mySt, _ := omdb.NewStore(res.Pool(), dbport.MySQLDialect, reg, clk)
	_ = mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_ = mySt.Set(uCtx, "doc", "d3", "app.custom", "color", "black")
		return nil
	})
	// Active UOW reads (covers readExec UOW branch), closed UOW, invalid inputs, missing scopes, undeclared usage, corrupt timestamp.
	if err := st.SetBatch(ctxA, "doc", "", "app.custom", map[string]string{"color": "r"}); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	if err := st.SetBatch(ctxA, "doc", "d1", "app.custom", nil); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	if err := st.SetBatch(ctxA, "doc", "d1", "app.custom", map[string]string{"color": "r"}); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, _, err := st.Get(ctxA, "doc", "", "app.custom", "k"); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := st.Get(ctx, "doc", "d1", "app.custom", "k"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.Delete(ctxA, "doc", "", "app.custom", "k"); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, "doc", "d1", "app.custom", "k"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := st.Delete(ctxA, "doc", "d1", "app.custom", "k"); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	if _, err := st.BatchLookup(ctxA, "doc", []string{""}); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := st.BatchLookup(ctx, "doc", []string{"d1"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.ListByNamespace(ctxA, "BAD", "app.custom", 10, 0); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := st.ListByNamespace(ctx, "doc", "app.custom", 10, 0); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.GetUsage(ctxA, "BAD"); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := st.GetUsage(ctx, "doc"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.PurgeOrphans(ctxA, "BAD", nil); !errors.Is(err, objectmetadata.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := st.PurgeOrphans(ctx, "doc", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := st.PurgeOrphans(ctxA, "doc", nil); !errors.Is(err, uow.ErrRequired) {
		t.Fatal(err)
	}
	// Seed undeclared namespace and undeclared key rows, plus test invalid value in SetBatch & UOW reads & limit > 500.
	_, _ = res.Pool().ExecContext(ctx, `INSERT INTO pangolin_objectmetadata_entries (tenant_id, scope_kind, scope_id, object_type, object_id, namespace, meta_key, meta_value, updated_by, updated_at) VALUES ('t1','tenant','t1','doc','u1','unknown.ns','k1','v1','alice','2026-12-25T00:00:00Z'), ('t1','tenant','t1','doc','u2','app.custom','undeclared_k','v2','alice','2026-12-25T00:00:00Z')`)
	var closedCtx context.Context
	if err := mgr.Within(ctxA, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		closedCtx = uCtx
		if err := st.SetBatch(uCtx, "doc", "d1", "app.custom", map[string]string{"size": "not-an-int"}); err == nil {
			t.Fatal("expected invalid int error")
		}
		if _, _, err := st.Get(uCtx, "doc", "u1", "unknown.ns", "k1"); err != nil {
			return err
		}
		if _, err := st.ListByNamespace(uCtx, "doc", "app.custom", 999, 0); err != nil {
			return err
		}
		stats, err := st.GetUsage(uCtx, "doc")
		if err != nil || len(stats) != 2 || !stats[0].Undeclared || !stats[1].Undeclared {
			t.Fatalf("expected 2 undeclared stats: %+v %v", stats, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Get(closedCtx, "doc", "u1", "unknown.ns", "k1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := st.BatchLookup(closedCtx, "doc", []string{"u1"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := st.ListByNamespace(closedCtx, "doc", "app.custom", 10, 0); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := st.GetUsage(closedCtx, "doc"); !errors.Is(err, uow.ErrClosed) {
		t.Fatal(err)
	}
	// Corrupt timestamp triggers scanEntry parse error.
	_, _ = res.Pool().ExecContext(ctx, `UPDATE pangolin_objectmetadata_entries SET updated_at = 'bad-ts' WHERE object_id = 'u1'`)
	if _, _, err := st.Get(ctxA, "doc", "u1", "unknown.ns", "k1"); err == nil {
		t.Fatal("expected corrupt updated_at error")
	}
	_ = res.Pool().Close()
	if _, err := st.BatchLookup(ctxA, "doc", []string{"u1"}); err == nil {
		t.Fatal("expected closed DB error")
	}
}
