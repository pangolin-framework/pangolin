package database_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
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
		if entries, err := fs.ReadDir(ovdb.MigrationsFor(eng), "."); err != nil || len(entries) != 2 {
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
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800010, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := ovdb.NewStore(res.Pool(), d)
	ctx := scopedCtx(t, "t1")
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	otherScope := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-2"}
	now := time.Now().UTC().Truncate(time.Microsecond)

	v1 := objectversioning.Version{
		ID: "v1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		ObjectType: "doc", ObjectID: "d1", Number: 1,
		Content: `{"a":1}`, ContentHash: "h1", EffectiveFrom: &now, ActorID: "u1", CreatedAt: now,
	}
	if err := st.InsertVersion(ctx, v1); err != nil {
		t.Fatal(err)
	}
	// Duplicate version number in same owner => ErrVersionConflict (409).
	v1Dup := v1
	v1Dup.ID = "v1-dup"
	if err := st.InsertVersion(ctx, v1Dup); !errors.Is(err, objectversioning.ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
	// Same tenant, different scope can use Number 1 on the same (object_type, object_id) cleanly!
	v1OtherScope := v1
	v1OtherScope.ID = "v1-org2"
	v1OtherScope.ScopeKind = otherScope.Kind
	v1OtherScope.ScopeID = otherScope.ID
	if err := st.InsertVersion(ctx, v1OtherScope); err != nil {
		t.Fatalf("different scope same number should succeed: %v", err)
	}
	if _, ok, err := st.GetVersionByID(ctx, otherScope, "v1"); err != nil || ok {
		t.Fatal("otherScope must not see tenant-scope version")
	}

	if _, ok, err := st.GetLatestVersion(ctx, owner, "doc", "missing"); err != nil || ok {
		t.Fatal("expected not found")
	}
	if got, ok, err := st.GetLatestVersion(ctx, owner, "doc", "d1"); err != nil || !ok || got.ID != "v1" {
		t.Fatalf("latest: %+v %v %v", got, ok, err)
	}
	if got, ok, err := st.GetVersionByID(ctx, owner, "v1"); err != nil || !ok || got.ID != "v1" {
		t.Fatalf("byID: %+v %v %v", got, ok, err)
	}
	if list, err := st.ListVersions(ctx, owner, "doc", "d1"); err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if got, ok, err := st.GetAsOf(ctx, owner, "doc", "d1", now); err != nil || !ok || got.ID != "v1" {
		t.Fatalf("asOf: %+v %v %v", got, ok, err)
	}
	if _, ok, err := st.GetAsOf(ctx, owner, "doc", "d1", now.Add(-time.Hour)); err != nil || ok {
		t.Fatal("expected no version before effective_from")
	}

	// Labels atomic upsert: insert + update.
	lbl := objectversioning.Label{TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", ObjectType: "doc", ObjectID: "d1", Label: "pub", VersionID: "v1", UpdatedAt: now}
	if err := st.UpsertLabel(ctx, lbl); err != nil {
		t.Fatal(err)
	}
	lbl.UpdatedAt = now.Add(time.Minute)
	if err := st.UpsertLabel(ctx, lbl); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := st.GetLabel(ctx, owner, "doc", "d1", "pub"); err != nil || !ok || got.VersionID != "v1" {
		t.Fatalf("GetLabel: %+v %v %v", got, ok, err)
	}
	if _, ok, err := st.GetLabel(ctx, otherScope, "doc", "d1", "pub"); err != nil || ok {
		t.Fatal("otherScope must not see tenant-scope label")
	}
	if _, ok, err := st.GetLabel(ctx, owner, "doc", "d1", "missing"); err != nil || ok {
		t.Fatal("expected missing label")
	}
	if ls, err := st.ListLabels(ctx, owner, "doc", "d1"); err != nil || len(ls) != 1 {
		t.Fatalf("ListLabels: %+v %v", ls, err)
	}

	// Pins + chunked IN (>500 IDs).
	pin := objectversioning.Pin{TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", VersionID: "v1", Holder: "h1", CreatedAt: now}
	if err := st.InsertPin(ctx, pin); err != nil {
		t.Fatal(err)
	}
	pin600 := objectversioning.Pin{TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", VersionID: "vid-550", Holder: "h1", CreatedAt: now}
	if err := st.InsertPin(ctx, pin600); err != nil {
		t.Fatal(err)
	}
	if m, err := st.ListPinnedVersionIDs(ctx, owner, nil); err != nil || len(m) != 0 {
		t.Fatal(err)
	}
	manyIDs := make([]string, 600)
	manyIDs[0] = "v1"
	for i := 1; i < 600; i++ {
		manyIDs[i] = fmt.Sprintf("vid-%d", i)
	}
	if m, err := st.ListPinnedVersionIDs(ctx, owner, manyIDs); err != nil || !m["v1"] || !m["vid-550"] || len(m) != 2 {
		t.Fatalf("chunked pinned: %+v %v", m, err)
	}
	if err := st.DeletePin(ctx, owner, "v1", "h1"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePin(ctx, owner, "vid-550", "h1"); err != nil {
		t.Fatal(err)
	}

	// Guarded DeleteVersion checks: protected rows return (false, nil), unprotected older row returns (true, nil).
	v2 := objectversioning.Version{
		ID: "v2", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		ObjectType: "doc", ObjectID: "d1", Number: 2,
		Content: `{"a":2}`, ContentHash: "h2", ActorID: "u1", CreatedAt: now,
	}
	v3 := objectversioning.Version{
		ID: "v3", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		ObjectType: "doc", ObjectID: "d1", Number: 3,
		Content: `{"a":3}`, ContentHash: "h3", ActorID: "u1", CreatedAt: now,
	}
	if err := st.InsertVersion(ctx, v2); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertVersion(ctx, v3); err != nil {
		t.Fatal(err)
	}
	// v1 has EffectiveFrom + label -> protected.
	if del, err := st.DeleteVersion(ctx, owner, "v1"); err != nil || del {
		t.Fatalf("expected v1 protected, got del=%v err=%v", del, err)
	}
	// v3 is latest -> protected.
	if del, err := st.DeleteVersion(ctx, owner, "v3"); err != nil || del {
		t.Fatalf("expected latest v3 protected, got del=%v err=%v", del, err)
	}
	// Pin v2 -> protected.
	_ = st.InsertPin(ctx, objectversioning.Pin{TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", VersionID: "v2", Holder: "h2", CreatedAt: now})
	if del, err := st.DeleteVersion(ctx, owner, "v2"); err != nil || del {
		t.Fatalf("expected pinned v2 protected, got del=%v err=%v", del, err)
	}
	_ = st.DeletePin(ctx, owner, "v2", "h2")

	// Exercise UOW executor path & capture ended UOW context to verify fail-closed DB-UOW behavior!
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	var closedUOWCtx context.Context
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		closedUOWCtx = uctx
		if _, err := st.ListVersions(uctx, owner, "doc", "d1"); err != nil {
			return err
		}
		if _, _, err := st.GetVersionByID(uctx, owner, "v2"); err != nil {
			return err
		}
		if err := st.UpsertLabel(uctx, lbl); err != nil {
			return err
		}
		del, err := st.DeleteVersion(uctx, owner, "v2")
		if err != nil || !del {
			return fmt.Errorf("expected v2 deleted, got del=%v err=%v", del, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// DB-UOW: closed UOW context MUST fail closed with uow.ErrClosed (never fall back to s.DB)!
	if err := st.InsertVersion(closedUOWCtx, v2); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("InsertVersion on closed UOW expected ErrClosed, got %v", err)
	}
	if _, _, err := st.GetLatestVersion(closedUOWCtx, owner, "doc", "d1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("GetLatestVersion on closed UOW expected ErrClosed, got %v", err)
	}
	if _, _, err := st.GetVersionByID(closedUOWCtx, owner, "v1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("GetVersionByID on closed UOW expected ErrClosed, got %v", err)
	}
	if _, err := st.ListVersions(closedUOWCtx, owner, "doc", "d1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("ListVersions on closed UOW expected ErrClosed, got %v", err)
	}
	if _, _, err := st.GetAsOf(closedUOWCtx, owner, "doc", "d1", now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("GetAsOf on closed UOW expected ErrClosed, got %v", err)
	}
	if _, err := st.DeleteVersion(closedUOWCtx, owner, "v1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("DeleteVersion on closed UOW expected ErrClosed, got %v", err)
	}
	if err := st.UpsertLabel(closedUOWCtx, lbl); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("UpsertLabel on closed UOW expected ErrClosed, got %v", err)
	}
	if _, _, err := st.GetLabel(closedUOWCtx, owner, "doc", "d1", "pub"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("GetLabel on closed UOW expected ErrClosed, got %v", err)
	}
	if _, err := st.ListLabels(closedUOWCtx, owner, "doc", "d1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("ListLabels on closed UOW expected ErrClosed, got %v", err)
	}
	if err := st.InsertPin(closedUOWCtx, pin); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("InsertPin on closed UOW expected ErrClosed, got %v", err)
	}
	if err := st.DeletePin(closedUOWCtx, owner, "v1", "h1"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("DeletePin on closed UOW expected ErrClosed, got %v", err)
	}
	if _, err := st.ListPinnedVersionIDs(closedUOWCtx, owner, []string{"v1"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("ListPinnedVersionIDs on closed UOW expected ErrClosed, got %v", err)
	}

	// Corrupted timestamps must return parse errors rather than zero time.
	_, _ = res.Pool().Exec("UPDATE pangolin_objectversioning_versions SET created_at = 'not-a-time' WHERE id = 'v3'")
	if _, _, err := st.GetVersionByID(ctx, owner, "v3"); err == nil {
		t.Fatal("expected timestamp parse error on bad created_at")
	}
	_, _ = res.Pool().Exec("UPDATE pangolin_objectversioning_versions SET effective_from = 'not-a-time' WHERE id = 'v1'")
	if _, _, err := st.GetVersionByID(ctx, owner, "v1"); err == nil {
		t.Fatal("expected timestamp parse error on bad effective_from")
	}
	_, _ = res.Pool().Exec("UPDATE pangolin_objectversioning_labels SET updated_at = 'not-a-time' WHERE label = 'pub'")
	if _, _, err := st.GetLabel(ctx, owner, "doc", "d1", "pub"); err == nil {
		t.Fatal("expected timestamp parse error on GetLabel")
	}
	if _, err := st.ListLabels(ctx, owner, "doc", "d1"); err == nil {
		t.Fatal("expected timestamp parse error on ListLabels")
	}

	// Closed DB exercises error paths.
	_ = res.Pool().Close()
	if _, _, err := st.GetLatestVersion(ctx, owner, "doc", "d1"); err == nil {
		t.Fatal("expected err")
	}
	if _, _, err := st.GetVersionByID(ctx, owner, "v1"); err == nil {
		t.Fatal("expected err")
	}
	if _, err := st.ListVersions(ctx, owner, "doc", "d1"); err == nil {
		t.Fatal("expected err")
	}
	if _, _, err := st.GetAsOf(ctx, owner, "doc", "d1", now); err == nil {
		t.Fatal("expected err")
	}
	if _, _, err := st.GetLabel(ctx, owner, "doc", "d1", "pub"); err == nil {
		t.Fatal("expected err")
	}
	if _, err := st.ListLabels(ctx, owner, "doc", "d1"); err == nil {
		t.Fatal("expected err")
	}
	if _, err := st.ListPinnedVersionIDs(ctx, owner, []string{"v1"}); err == nil {
		t.Fatal("expected err")
	}
}

func TestV051MigrationPreservesExistingRows(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "upgrade.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	ctx := context.Background()

	// Step 1: Apply only 4800004_objectversioning.sql (v0.5.0 schema).
	v050SQL, err := fs.ReadFile(ovdb.MigrationsFor(d.Engine), "4800004_objectversioning.sql")
	if err != nil {
		t.Fatal(err)
	}
	v050FS := fstest.MapFS{"4800004_objectversioning.sql": &fstest.MapFile{Data: v050SQL}}
	mig1, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": v050FS}), 4800004, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig1.Apply(ctx, []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}

	// Seed existing data directly as written by v0.5.0 before upgrading to v0.5.1.
	st, _ := ovdb.NewStore(res.Pool(), d)
	owner1 := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-1"}
	owner2 := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-2"}
	now := time.Now().UTC().Truncate(time.Microsecond)
	ts := dbport.TimestampParam(d, now)
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_objectversioning_versions (id, tenant_id, scope_kind, scope_id, object_type, object_id, number, content, content_hash, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)",
		"v-old", owner1.TenantID, owner1.Kind, owner1.ID, "doc", "d1", 1, `{"a":1}`, "h1", ts,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_objectversioning_labels (tenant_id, scope_kind, scope_id, object_type, object_id, label, version_id, updated_at) VALUES (?,?,?,?,?,?,?,?)",
		owner1.TenantID, owner1.Kind, owner1.ID, "doc", "d1", "pub", "v-old", ts,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_objectversioning_pins (tenant_id, scope_kind, scope_id, version_id, holder, created_at) VALUES (?,?,?,?,?,?)",
		owner1.TenantID, owner1.Kind, owner1.ID, "v-old", "h1", ts,
	); err != nil {
		t.Fatal(err)
	}

	// Step 2: Apply full migrations (runs 4800010_objectversioning_v051.sql).
	mig2, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800010, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig2.Apply(ctx, []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	if err := mig2.CheckCompatibility(ctx); err != nil {
		t.Fatal(err)
	}

	// Verify existing rows survived upgrade AND owner2 can now independently store Number 1 / label "pub"!
	if v, ok, err := st.GetVersionByID(ctx, owner1, "v-old"); err != nil || !ok || v.Number != 1 {
		t.Fatalf("existing version lost: %+v %v %v", v, ok, err)
	}
	if l, ok, err := st.GetLabel(ctx, owner1, "doc", "d1", "pub"); err != nil || !ok || l.VersionID != "v-old" {
		t.Fatalf("existing label lost: %+v %v %v", l, ok, err)
	}
	if pins, err := st.ListPinnedVersionIDs(ctx, owner1, []string{"v-old"}); err != nil || !pins["v-old"] {
		t.Fatalf("existing pin lost: %+v %v", pins, err)
	}
	if err := st.InsertVersion(ctx, objectversioning.Version{
		ID: "v-org2", TenantID: owner2.TenantID, ScopeKind: owner2.Kind, ScopeID: owner2.ID,
		ObjectType: "doc", ObjectID: "d1", Number: 1, Content: `{"a":2}`, ContentHash: "h2", CreatedAt: now,
	}); err != nil {
		t.Fatalf("post-upgrade scope isolation insert failed: %v", err)
	}
	if err := st.UpsertLabel(ctx, objectversioning.Label{
		TenantID: owner2.TenantID, ScopeKind: owner2.Kind, ScopeID: owner2.ID,
		ObjectType: "doc", ObjectID: "d1", Label: "pub", VersionID: "v-org2", UpdatedAt: now,
	}); err != nil {
		t.Fatalf("post-upgrade scope isolation label upsert failed: %v", err)
	}
}
