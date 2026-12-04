package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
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

func TestStoreSQLiteDirectAndUOW(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(otdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("migrations %s: %v %v", eng, entries, err)
		}
	}
	if _, err := otdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "otdb.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ot": otdb.MigrationsFor(d.Engine)}), 4800003, 5000000)
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ot", Directory: "ot"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := otdb.NewStore(res.Pool(), d)
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	now := time.Now().UTC().Truncate(time.Microsecond)
	ctx := scopedCtx(t, "t1")

	t1 := objecttags.Tag{ID: "tg1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Name: "One", NormalizedName: "one", Extra: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}
	t2 := objecttags.Tag{ID: "tg2", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Name: "Two", NormalizedName: "two", Extra: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}
	if err := st.CreateTag(ctx, t1); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTag(ctx, t1); !errors.Is(err, objecttags.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if err := st.CreateTag(ctx, t2); err != nil {
		t.Fatal(err)
	}
	t2Dup := t2
	t2Dup.NormalizedName = "one"
	if err := st.UpdateTag(ctx, t2Dup); !errors.Is(err, objecttags.ErrConflict) {
		t.Fatalf("expected update conflict, got %v", err)
	}
	missing := t2
	missing.ID = "missing"
	if err := st.UpdateTag(ctx, missing); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatalf("expected update not found, got %v", err)
	}
	if err := st.UpdateTag(ctx, t2); err != nil {
		t.Fatal(err)
	}
	if _, found, err := st.GetTag(ctx, owner, "missing"); err != nil || found {
		t.Fatal("expected not found")
	}
	if list, err := st.ListTags(ctx, owner, "o"); err != nil || len(list) != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if err := st.AssignLinks(ctx, owner, "doc", "d1", []string{"tg1", "tg2"}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.UnassignLinks(ctx, owner, "doc", "d1", []string{"tg2"}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceLinks(ctx, owner, "doc", "d1", []string{"tg1", "tg2"}, now); err != nil {
		t.Fatal(err)
	}
	if m, err := st.BatchTagsForObjects(ctx, owner, "doc", []string{"d1"}); err != nil || len(m["d1"]) != 2 {
		t.Fatalf("batch: %+v %v", m, err)
	}
	if ids, err := st.FindObjectsByTags(ctx, owner, "doc", []string{"tg1", "tg2"}, objecttags.MatchAllOf); err != nil || len(ids) != 1 {
		t.Fatalf("allOf: %v %v", ids, err)
	}
	if ids, err := st.FindObjectsByTags(ctx, owner, "doc", []string{"tg1"}, objecttags.MatchAnyOf); err != nil || len(ids) != 1 {
		t.Fatalf("anyOf: %v %v", ids, err)
	}
	if imp, err := st.TagImpact(ctx, owner, "tg1"); err != nil || len(imp) != 1 || imp[0].Count != 1 {
		t.Fatalf("impact: %+v %v", imp, err)
	}
	if linked, err := st.ListLinkedObjectIDs(ctx, owner, "doc"); err != nil || len(linked) != 1 {
		t.Fatalf("linked: %v %v", linked, err)
	}
	if del, err := st.DeleteLinksForObjects(ctx, owner, "doc", nil); err != nil || del != 0 {
		t.Fatal(err)
	}
	if del, err := st.DeleteLinksForObjects(ctx, owner, "doc", []string{"d1"}); err != nil || del != 2 {
		t.Fatalf("del links: %d %v", del, err)
	}

	// Exercise UOW executor path inside Within.
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := st.ReplaceLinks(uctx, owner, "doc", "d2", []string{"tg1"}, now); err != nil {
			return err
		}
		if _, err := st.ListTags(uctx, owner, ""); err != nil {
			return err
		}
		if _, _, err := st.GetTag(uctx, owner, "tg1"); err != nil {
			return err
		}
		if err := st.DeleteTagCascade(uctx, owner, "tg1"); err != nil {
			return err
		}
		if err := st.DeleteTagCascade(uctx, owner, "missing"); !errors.Is(err, objecttags.ErrNotFound) {
			return errors.New("expected not found")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteTagCascade(ctx, owner, "tg2"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteTagCascade(ctx, owner, "missing"); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatal(err)
	}
	// Closed DB exercises SQL error branches cleanly.
	_ = res.Pool().Close()
	if _, _, err := st.GetTag(ctx, owner, "x"); err == nil {
		t.Fatal("expected error on closed db")
	}
	if _, err := st.ListTags(ctx, owner, ""); err == nil {
		t.Fatal("expected error on closed db")
	}
	if err := st.DeleteTagCascade(ctx, owner, "x"); err == nil {
		t.Fatal("expected error on closed db")
	}
	if err := st.ReplaceLinks(ctx, owner, "doc", "d1", []string{"x"}, now); err == nil {
		t.Fatal("expected error on closed db")
	}
	if _, err := st.BatchTagsForObjects(ctx, owner, "doc", []string{"d1"}); err == nil {
		t.Fatal("expected error on closed db")
	}
	if _, err := st.FindObjectsByTags(ctx, owner, "doc", []string{"x"}, objecttags.MatchAnyOf); err == nil {
		t.Fatal("expected error on closed db")
	}
	if _, err := st.TagImpact(ctx, owner, "x"); err == nil {
		t.Fatal("expected error on closed db")
	}
	if _, err := st.ListLinkedObjectIDs(ctx, owner, "doc"); err == nil {
		t.Fatal("expected error on closed db")
	}
}
