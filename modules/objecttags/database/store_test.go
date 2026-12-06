package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func TestV051AuditRegressionsObjectTagsStore(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ot_v051.db"), MaxOpen: 2})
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
	ctx := scopedCtx(t, "t1")
	now := time.Now().UTC().Truncate(time.Microsecond)

	// 1. LIKE wildcard escaping ('%', '_', '!').
	special := objecttags.Tag{ID: "t-spec", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Name: "100%_!deal", NormalizedName: "100%_!deal", Extra: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}
	plain := objecttags.Tag{ID: "t-plain", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Name: "100xx!deal", NormalizedName: "100xx!deal", Extra: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}
	if err := st.CreateTag(ctx, special); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTag(ctx, plain); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ListTags(ctx, owner, "%"); err != nil || len(got) != 1 || got[0].ID != "t-spec" {
		t.Fatalf("LIKE %% escape failed: %+v %v", got, err)
	}
	if got, err := st.ListTags(ctx, owner, "_"); err != nil || len(got) != 1 || got[0].ID != "t-spec" {
		t.Fatalf("LIKE _ escape failed: %+v %v", got, err)
	}
	if got, err := st.ListTags(ctx, owner, "_!"); err != nil || len(got) != 1 || got[0].ID != "t-spec" {
		t.Fatalf("LIKE ! escape failed: %+v %v", got, err)
	}

	// 2. Chunked IN (>500 items) on BatchTagsForObjects, UnassignLinks, FindObjectsByTags (AnyOf + AllOf), DeleteLinksForObjects!
	const nItems = 550
	tagIDs := make([]string, nItems)
	objIDs := make([]string, nItems)
	for i := 0; i < nItems; i++ {
		tid := fmt.Sprintf("tg-%04d", i)
		tagIDs[i] = tid
		objIDs[i] = fmt.Sprintf("obj-%04d", i)
		if err := st.CreateTag(ctx, objecttags.Tag{
			ID: tid, TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			Name: tid, NormalizedName: tid, Extra: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Assign ALL 550 tags to obj-0000 and 1 tag (tg-0549) to obj-0549.
	if err := st.AssignLinks(ctx, owner, "doc", "obj-0000", tagIDs, now); err != nil {
		t.Fatal(err)
	}
	if err := st.AssignLinks(ctx, owner, "doc", "obj-0549", []string{"tg-0549"}, now); err != nil {
		t.Fatal(err)
	}
	bm, err := st.BatchTagsForObjects(ctx, owner, "doc", objIDs)
	if err != nil || len(bm["obj-0000"]) != nItems || len(bm["obj-0549"]) != 1 || len(bm["obj-0001"]) != 0 {
		t.Fatalf("chunked BatchTagsForObjects: obj0=%d obj549=%d err=%v", len(bm["obj-0000"]), len(bm["obj-0549"]), err)
	}
	anyHits, err := st.FindObjectsByTags(ctx, owner, "doc", tagIDs, objecttags.MatchAnyOf)
	if err != nil || len(anyHits) != 2 {
		t.Fatalf("chunked FindObjectsByTags AnyOf: %v %v", anyHits, err)
	}
	allHits, err := st.FindObjectsByTags(ctx, owner, "doc", tagIDs, objecttags.MatchAllOf)
	if err != nil || len(allHits) != 1 || allHits[0] != "obj-0000" {
		t.Fatalf("chunked FindObjectsByTags AllOf: %v %v", allHits, err)
	}
	if err := st.UnassignLinks(ctx, owner, "doc", "obj-0000", tagIDs); err != nil {
		t.Fatal(err)
	}
	if del, err := st.DeleteLinksForObjects(ctx, owner, "doc", objIDs); err != nil || del != 1 {
		t.Fatalf("chunked DeleteLinksForObjects: del=%d err=%v", del, err)
	}

	// 3. DB-UOW: closed UOW context MUST fail closed with uow.ErrClosed (never fall back to s.DB)!
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	var closedCtx context.Context
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		closedCtx = uctx
		uTag := objecttags.Tag{ID: "t-uow", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1", Name: "UOW", NormalizedName: "uow", Extra: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}
		if err := st.CreateTag(uctx, uTag); err != nil {
			return err
		}
		if err := st.UpdateTag(uctx, uTag); err != nil {
			return err
		}
		if err := st.AssignLinks(uctx, owner, "doc", "uow-d1", []string{"t-uow"}, now); err != nil {
			return err
		}
		if err := st.UnassignLinks(uctx, owner, "doc", "uow-d1", []string{"t-uow"}); err != nil {
			return err
		}
		if _, err := st.DeleteLinksForObjects(uctx, owner, "doc", []string{"uow-d1"}); err != nil {
			return err
		}
		return st.DeleteTagCascade(uctx, owner, "t-uow")
	}); err != nil {
		t.Fatal(err)
	}
	// Empty slice no-op paths & MatchAllOf empty intersection across chunks.
	if err := st.AssignLinks(ctx, owner, "doc", "d", nil, now); err != nil {
		t.Fatal(err)
	}
	if err := st.UnassignLinks(ctx, owner, "doc", "d", nil); err != nil {
		t.Fatal(err)
	}
	if m, err := st.BatchTagsForObjects(ctx, owner, "doc", nil); err != nil || len(m) != 0 {
		t.Fatal(err)
	}
	if ids, err := st.FindObjectsByTags(ctx, owner, "doc", nil, objecttags.MatchAnyOf); err != nil || len(ids) != 0 {
		t.Fatal(err)
	}
	if ids, err := st.FindObjectsByTags(ctx, owner, "doc", tagIDs, objecttags.MatchAllOf); err != nil || len(ids) != 0 {
		t.Fatalf("expected empty AllOf across chunks after unassign, got %v %v", ids, err)
	}
	if err := st.CreateTag(closedCtx, special); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("CreateTag closed UOW: %v", err)
	}
	if err := st.UpdateTag(closedCtx, special); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("UpdateTag closed UOW: %v", err)
	}
	if _, _, err := st.GetTag(closedCtx, owner, "t-spec"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("GetTag closed UOW: %v", err)
	}
	if _, err := st.ListTags(closedCtx, owner, ""); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("ListTags closed UOW: %v", err)
	}
	if err := st.DeleteTagCascade(closedCtx, owner, "t-spec"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("DeleteTagCascade closed UOW: %v", err)
	}
	if err := st.AssignLinks(closedCtx, owner, "doc", "d1", []string{"t-spec"}, now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("AssignLinks closed UOW: %v", err)
	}
	if err := st.UnassignLinks(closedCtx, owner, "doc", "d1", []string{"t-spec"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("UnassignLinks closed UOW: %v", err)
	}
	if err := st.ReplaceLinks(closedCtx, owner, "doc", "d1", []string{"t-spec"}, now); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("ReplaceLinks closed UOW: %v", err)
	}
	if _, err := st.BatchTagsForObjects(closedCtx, owner, "doc", []string{"d1"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("BatchTagsForObjects closed UOW: %v", err)
	}
	if _, err := st.FindObjectsByTags(closedCtx, owner, "doc", []string{"t-spec"}, objecttags.MatchAnyOf); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("FindObjectsByTags closed UOW: %v", err)
	}
	if _, err := st.TagImpact(closedCtx, owner, "t-spec"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("TagImpact closed UOW: %v", err)
	}
	if _, err := st.ListLinkedObjectIDs(closedCtx, owner, "doc"); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("ListLinkedObjectIDs closed UOW: %v", err)
	}
	if _, err := st.DeleteLinksForObjects(closedCtx, owner, "doc", []string{"d1"}); !errors.Is(err, uow.ErrClosed) {
		t.Fatalf("DeleteLinksForObjects closed UOW: %v", err)
	}

	// 4. Corrupted timestamp returns parse error.
	_ = st.AssignLinks(ctx, owner, "doc", "d-ts", []string{"t-spec"}, now)
	_, _ = res.Pool().Exec("UPDATE pangolin_objecttags_tags SET created_at = 'bad-ts' WHERE id = 't-spec'")
	if _, _, err := st.GetTag(ctx, owner, "t-spec"); err == nil {
		t.Fatal("expected parse timestamp error on GetTag")
	}
	if _, err := st.BatchTagsForObjects(ctx, owner, "doc", []string{"d-ts"}); err == nil {
		t.Fatal("expected parse timestamp error on BatchTagsForObjects")
	}
}
