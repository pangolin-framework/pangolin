package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestObjectVersioningStoreSQLiteAndUOW(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(ovdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("migrations %s: %v %v", eng, entries, err)
		}
	}
	if _, err := ovdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatal(err)
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ovdb.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800004, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := ovdb.NewStore(res.Pool(), d)
	ctx := scopedCtx(t, "t1")
	now := time.Now().UTC().Truncate(time.Microsecond)

	v1 := objectversioning.Version{
		ID: "v1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		ObjectType: "doc", ObjectID: "d1", Number: 1,
		Content: `{"a":1}`, ContentHash: "h1", EffectiveFrom: &now, ActorID: "u1", CreatedAt: now,
	}
	if err := st.InsertVersion(ctx, v1); err != nil {
		t.Fatal(err)
	}
	// Duplicate version number => ErrVersionConflict (409).
	v1Dup := v1
	v1Dup.ID = "v1-dup"
	if err := st.InsertVersion(ctx, v1Dup); !errors.Is(err, objectversioning.ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
	if _, ok, err := st.GetLatestVersion(ctx, "t1", "doc", "missing"); err != nil || ok {
		t.Fatal("expected not found")
	}
	if got, ok, err := st.GetLatestVersion(ctx, "t1", "doc", "d1"); err != nil || !ok || got.ID != "v1" {
		t.Fatalf("latest: %+v %v %v", got, ok, err)
	}
	if got, ok, err := st.GetVersionByID(ctx, "t1", "v1"); err != nil || !ok || got.ID != "v1" {
		t.Fatalf("byID: %+v %v %v", got, ok, err)
	}
	if list, err := st.ListVersions(ctx, "t1", "doc", "d1"); err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if got, ok, err := st.GetAsOf(ctx, "t1", "doc", "d1", now); err != nil || !ok || got.ID != "v1" {
		t.Fatalf("asOf: %+v %v %v", got, ok, err)
	}
	if _, ok, err := st.GetAsOf(ctx, "t1", "doc", "d1", now.Add(-time.Hour)); err != nil || ok {
		t.Fatal("expected no version before effective_from")
	}

	// Labels insert + update.
	lbl := objectversioning.Label{TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", ObjectType: "doc", ObjectID: "d1", Label: "pub", VersionID: "v1", UpdatedAt: now}
	if err := st.UpsertLabel(ctx, lbl); err != nil {
		t.Fatal(err)
	}
	lbl.UpdatedAt = now.Add(time.Minute)
	if err := st.UpsertLabel(ctx, lbl); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := st.GetLabel(ctx, "t1", "doc", "d1", "pub"); err != nil || !ok || got.VersionID != "v1" {
		t.Fatalf("GetLabel: %+v %v %v", got, ok, err)
	}
	if _, ok, err := st.GetLabel(ctx, "t1", "doc", "d1", "missing"); err != nil || ok {
		t.Fatal("expected missing label")
	}
	if ls, err := st.ListLabels(ctx, "t1", "doc", "d1"); err != nil || len(ls) != 1 {
		t.Fatalf("ListLabels: %+v %v", ls, err)
	}

	// Pins.
	pin := objectversioning.Pin{TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", VersionID: "v1", Holder: "h1", CreatedAt: now}
	if err := st.InsertPin(ctx, pin); err != nil {
		t.Fatal(err)
	}
	if m, err := st.ListPinnedVersionIDs(ctx, "t1", nil); err != nil || len(m) != 0 {
		t.Fatal(err)
	}
	if m, err := st.ListPinnedVersionIDs(ctx, "t1", []string{"v1"}); err != nil || !m["v1"] {
		t.Fatalf("pinned: %+v %v", m, err)
	}
	if err := st.DeletePin(ctx, "t1", "v1", "h1"); err != nil {
		t.Fatal(err)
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
		if _, err := st.ListVersions(uctx, "t1", "doc", "d1"); err != nil {
			return err
		}
		if _, _, err := st.GetVersionByID(uctx, "t1", "v1"); err != nil {
			return err
		}
		return st.DeleteVersion(uctx, "t1", "v1")
	}); err != nil {
		t.Fatal(err)
	}

	// Closed DB exercises error paths.
	_ = res.Pool().Close()
	if _, _, err := st.GetLatestVersion(ctx, "t1", "doc", "d1"); err == nil {
		t.Fatal("expected err")
	}
	if _, _, err := st.GetVersionByID(ctx, "t1", "v1"); err == nil {
		t.Fatal("expected err")
	}
	if _, err := st.ListVersions(ctx, "t1", "doc", "d1"); err == nil {
		t.Fatal("expected err")
	}
	if _, _, err := st.GetAsOf(ctx, "t1", "doc", "d1", now); err == nil {
		t.Fatal("expected err")
	}
	if _, _, err := st.GetLabel(ctx, "t1", "doc", "d1", "pub"); err == nil {
		t.Fatal("expected err")
	}
	if _, err := st.ListLabels(ctx, "t1", "doc", "d1"); err == nil {
		t.Fatal("expected err")
	}
	if _, err := st.ListPinnedVersionIDs(ctx, "t1", []string{"v1"}); err == nil {
		t.Fatal("expected err")
	}
}
