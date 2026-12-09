package objecttags_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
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

func openStore(t *testing.T) (*otdb.Store, *sqlite.Resource, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ot.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ot": otdb.MigrationsFor(d.Engine)}), 4800003, 5000000)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ot", Directory: "ot"}}); err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	st, err := otdb.NewStore(res.Pool(), d)
	if err != nil {
		res.Pool().Close()
		t.Fatal(err)
	}
	return st, res, func() { _ = res.Pool().Close() }
}

func TestPredicateSQLAndPermissions(t *testing.T) {
	b := policy.NewDefinitionBuilder()
	if err := objecttags.RegisterPermissions(b); err != nil {
		t.Fatal(err)
	}
	if err := objecttags.RegisterPermissions(nil); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if objecttags.ErrConflict.Code() != "OBJECTTAGS_CONFLICT" || objecttags.ErrConflict.HTTPStatus() != 409 {
		t.Fatal("err meta")
	}

	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	sqlAny, argsAny, err := objecttags.PredicateSQL(dbport.PostgresDialect, objecttags.MatchAnyOf, "book", `"b"."id"`, owner, []string{"tg1", "tg2", "tg1"}, 1)
	if err != nil || !strings.Contains(sqlAny, "EXISTS (SELECT 1 FROM") || len(argsAny) != 6 {
		t.Fatalf("AnyOf: %s %v %v", sqlAny, argsAny, err)
	}
	sqlAll, argsAll, err := objecttags.PredicateSQL(dbport.MySQLDialect, objecttags.MatchAllOf, "book", "`b`.`id`", owner, []string{"tg1", "tg2"}, 0)
	if err != nil || !strings.Contains(sqlAll, "COUNT(DISTINCT _pg_ot_l.tag_id)") || len(argsAll) != 7 || argsAll[6] != 2 {
		t.Fatalf("AllOf: %s %v %v", sqlAll, argsAll, err)
	}
	sqlNone, argsNone, err := objecttags.PredicateSQL(dbport.SQLiteDialect, objecttags.MatchNoneOf, "book", "`b`.`id`", owner, []string{"tg1"}, 1)
	if err != nil || !strings.Contains(sqlNone, "NOT EXISTS") || len(argsNone) != 5 {
		t.Fatalf("NoneOf: %s %v %v", sqlNone, argsNone, err)
	}
	if _, _, err := objecttags.PredicateSQL(dbport.PostgresDialect, "bad", "book", "id", owner, []string{"tg1"}, 1); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := objecttags.PredicateSQL(dbport.PostgresDialect, objecttags.MatchAnyOf, "", "id", owner, []string{"tg1"}, 1); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := objecttags.PredicateSQL(dbport.PostgresDialect, objecttags.MatchAnyOf, "book", "id", owner, []string{""}, 1); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestObjectTagsEndToEndAndSQLiteStore(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(otdb.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 1 {
			t.Fatalf("migrations %s: %v %v", eng, entries, err)
		}
	}
	if _, err := otdb.NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := objecttags.NewService(nil); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}

	st, res, cleanup := openStore(t)
	defer cleanup()

	fixedNow := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	svc, err := objecttags.NewService(st, objecttags.WithClock(clock.Func(func() time.Time { return fixedNow })))
	if err != nil {
		t.Fatal(err)
	}

	// Register two object types with distinct visibility and existence rules.
	// b2 starts visible when tagged and later becomes hidden / hard-deleted (orphan).
	visibleBooks := map[string]bool{"b1": true, "b2": true}
	existingBooks := map[string]bool{"b1": true} // b2 was hard-deleted -> orphan!
	if err := svc.RegisterTaggable(objecttags.TaggableSpec{
		Type: "book",
		VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
			var out []string
			for _, id := range req.CandidateIDs {
				if visibleBooks[id] {
					out = append(out, id)
				}
			}
			return out, nil
		},
		ResolveTitles: func(_ context.Context, ids []string) (map[string]string, error) {
			m := map[string]string{}
			for _, id := range ids {
				m[id] = "Book " + id
			}
			return m, nil
		},
		ExistsFilter: func(_ context.Context, ids []string) (map[string]bool, error) {
			return existingBooks, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterTaggable(objecttags.TaggableSpec{
		Type: "invoice",
		VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
			return req.CandidateIDs, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Invalid/duplicate registration checks.
	if err := svc.RegisterTaggable(objecttags.TaggableSpec{Type: "book", VisibleFilter: func(context.Context, objecttags.VisibilityRequest) ([]string, error) { return nil, nil }}); !errors.Is(err, objecttags.ErrConflict) {
		t.Fatal(err)
	}
	if err := svc.RegisterTaggable(objecttags.TaggableSpec{Type: ""}); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}

	ctxT1 := scopedCtx(t, "t1")
	ctxT2 := scopedCtx(t, "t2")

	// CRUD tags + uniqueness conflict.
	tUrgent, err := svc.CreateTag(ctxT1, "Urgent", json.RawMessage(`{"color":"red"}`))
	if err != nil || tUrgent.NormalizedName != "urgent" {
		t.Fatalf("CreateTag: %+v %v", tUrgent, err)
	}
	if _, err := svc.CreateTag(ctxT1, "  urgent ", nil); !errors.Is(err, objecttags.ErrConflict) {
		t.Fatalf("expected conflict on normalized duplicate, got %v", err)
	}
	tVIP, err := svc.CreateTag(ctxT1, "VIP", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTag(ctxT1, tVIP.ID, "VIP Gold", json.RawMessage(`{"tier":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTag(ctxT1, "missing", "X", nil); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatal(err)
	}
	if list, err := svc.ListTags(ctxT1, "vip"); err != nil || len(list) != 1 || list[0].Name != "VIP Gold" {
		t.Fatalf("ListTags: %+v %v", list, err)
	}

	// Assign, Unassign, Replace inside AND outside UOW.
	if err := svc.AssignTags(ctxT1, "book", "b1", []string{tUrgent.ID, tVIP.ID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.AssignTags(ctxT1, "book", "b2", []string{tUrgent.ID}); err != nil {
		t.Fatal(err)
	}
	// Revoke visibility for b2 after assignment; write mutations on hidden objects must fail closed.
	visibleBooks["b2"] = false
	if err := svc.AssignTags(ctxT1, "book", "b2", []string{tVIP.ID}); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatalf("expected AssignTags on hidden b2 to fail with ErrNotFound, got %v", err)
	}
	if err := svc.ReplaceTags(ctxT1, "book", "b2", []string{tVIP.ID}); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatalf("expected ReplaceTags on hidden b2 to fail with ErrNotFound, got %v", err)
	}
	if err := svc.UnassignTags(ctxT1, "book", "b2", []string{tUrgent.ID}); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatalf("expected UnassignTags on hidden b2 to fail with ErrNotFound, got %v", err)
	}
	if err := svc.AssignTags(ctxT1, "invoice", "i1", []string{tUrgent.ID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.AssignTags(ctxT1, "unknown", "x", []string{tUrgent.ID}); !errors.Is(err, objecttags.ErrUnregistered) {
		t.Fatal(err)
	}
	if err := svc.AssignTags(ctxT1, "book", "b1", []string{"missing-tag"}); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatal(err)
	}

	// BatchTagsForObjects (single SQL query, no N+1) + tenant isolation.
	batch, err := svc.BatchTagsForObjects(ctxT1, "book", []string{"b1", "b2", "b3"})
	if err != nil || len(batch["b1"]) != 2 || len(batch["b2"]) != 1 || len(batch["b3"]) != 0 {
		t.Fatalf("BatchTagsForObjects: %+v %v", batch, err)
	}
	if empty, err := svc.BatchTagsForObjects(ctxT1, "book", nil); err != nil || len(empty) != 0 {
		t.Fatal(err)
	}
	batchT2, err := svc.BatchTagsForObjects(ctxT2, "book", []string{"b1"})
	if err != nil || len(batchT2["b1"]) != 0 {
		t.Fatalf("tenant 2 saw tenant 1 tags: %+v %v", batchT2, err)
	}

	// Impact report before deletion.
	imp, err := svc.Impact(ctxT1, tUrgent.ID)
	if err != nil || imp.Total != 3 || len(imp.ByType) != 2 {
		t.Fatalf("Impact: %+v %v", imp, err)
	}

	// Cross-type reverse search (b2 hidden by VisibleFilter!).
	pageAny, err := svc.Search(ctxT1, objecttags.SearchRequest{TagIDs: []string{tUrgent.ID}, Mode: objecttags.MatchAnyOf})
	if err != nil || pageAny.Total != 2 || len(pageAny.Items) != 2 || pageAny.Items[0].Title != "Book b1" {
		t.Fatalf("Search AnyOf: %+v %v", pageAny, err)
	}
	pageAll, err := svc.Search(ctxT1, objecttags.SearchRequest{TagIDs: []string{tUrgent.ID, tVIP.ID}, Mode: objecttags.MatchAllOf, ObjectTypes: []string{"book"}, Limit: 1, Offset: 0})
	if err != nil || pageAll.Total != 1 || pageAll.Items[0].ObjectID != "b1" {
		t.Fatalf("Search AllOf: %+v %v", pageAll, err)
	}

	// PurgeOrphans removes links for hard-deleted b2, preserves b1.
	purge, err := svc.PurgeOrphans(ctxT1)
	if err != nil || purge.Scanned != 2 || purge.Purged != 1 {
		t.Fatalf("PurgeOrphans: %+v %v", purge, err)
	}

	// Unassign, Replace, and DeleteTagCascade inside a real UOW transaction!
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(ctxT1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		if err := svc.UnassignTags(uctx, "book", "b1", []string{tVIP.ID}); err != nil {
			return err
		}
		if err := svc.ReplaceTags(uctx, "book", "b1", []string{tVIP.ID}); err != nil {
			return err
		}
		if err := svc.DeleteTag(uctx, tUrgent.ID); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// ReplaceTags outside UOW + DeleteTag outside UOW.
	if err := svc.ReplaceTags(ctxT1, "book", "b1", []string{}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteTag(ctxT1, tVIP.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteTag(ctxT1, "missing"); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatal(err)
	}

	// Validation error paths.
	if _, err := svc.CreateTag(context.Background(), "a", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.CreateTag(ctxT1, "", nil); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.CreateTag(ctxT1, "badjson", json.RawMessage(`{`)); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Impact(ctxT1, "missing"); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.Search(ctxT1, objecttags.SearchRequest{TagIDs: []string{tVIP.ID}, Mode: objecttags.MatchNoneOf}); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Search(ctxT1, objecttags.SearchRequest{TagIDs: []string{tVIP.ID}, ObjectTypes: []string{"nope"}}); !errors.Is(err, objecttags.ErrUnregistered) {
		t.Fatal(err)
	}
	if _, err := svc.Search(ctxT1, objecttags.SearchRequest{TagIDs: nil}); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Search(context.Background(), objecttags.SearchRequest{TagIDs: []string{"x"}}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Search(nil, objecttags.SearchRequest{TagIDs: []string{"x"}}); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTag(context.Background(), "x", "y", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTag(ctxT1, "", "y", nil); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTag(ctxT1, "x", "y", json.RawMessage(`{`)); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatal(err)
	}
	tTmp, _ := svc.CreateTag(ctxT1, "Tmp", nil)
	if _, err := svc.UpdateTag(ctxT1, tTmp.ID, "Tmp2", json.RawMessage(`{`)); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.ListTags(context.Background(), ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Impact(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Impact(ctxT1, ""); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.DeleteTag(context.Background(), "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.DeleteTag(ctxT1, ""); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.AssignTags(context.Background(), "book", "b1", []string{tTmp.ID}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.AssignTags(ctxT1, "book", "", []string{tTmp.ID}); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.UnassignTags(context.Background(), "book", "b1", []string{tTmp.ID}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.UnassignTags(ctxT1, "nope", "b1", []string{tTmp.ID}); !errors.Is(err, objecttags.ErrUnregistered) {
		t.Fatal(err)
	}
	if err := svc.UnassignTags(ctxT1, "book", "", []string{tTmp.ID}); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.ReplaceTags(context.Background(), "book", "b1", []string{tTmp.ID}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.ReplaceTags(ctxT1, "nope", "b1", []string{tTmp.ID}); !errors.Is(err, objecttags.ErrUnregistered) {
		t.Fatal(err)
	}
	if err := svc.ReplaceTags(ctxT1, "book", "", []string{tTmp.ID}); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if err := svc.ReplaceTags(ctxT1, "book", "b1", []string{"missing"}); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.BatchTagsForObjects(context.Background(), "book", []string{"b1"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.BatchTagsForObjects(ctxT1, "nope", []string{"b1"}); !errors.Is(err, objecttags.ErrUnregistered) {
		t.Fatal(err)
	}
	if _, err := svc.BatchTagsForObjects(ctxT1, "book", []string{""}); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.PurgeOrphans(context.Background()); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	_ = svc.AssignTags(ctxT1, "book", "b1", []string{tTmp.ID})
	if p, err := svc.Search(ctxT1, objecttags.SearchRequest{TagIDs: []string{tTmp.ID}, Limit: 999, Offset: -5}); err != nil || p.Total != 1 {
		t.Fatalf("search clamp: %+v %v", p, err)
	}
	if p, err := svc.Search(ctxT1, objecttags.SearchRequest{TagIDs: []string{tTmp.ID}, Limit: 10, Offset: 99}); err != nil || len(p.Items) != 0 {
		t.Fatalf("search past end: %+v %v", p, err)
	}

	// Deduplicated ObjectTypes in Search must not produce duplicate hits.
	if p, err := svc.Search(ctxT1, objecttags.SearchRequest{TagIDs: []string{tTmp.ID}, ObjectTypes: []string{"book", "book", " book "}}); err != nil || p.Total != 1 || len(p.Items) != 1 {
		t.Fatalf("duplicate object_types produced duplicate hits: %+v %v", p, err)
	}

	// CheckVisible enforces TaggableSpec.VisibleFilter.
	if err := svc.CheckVisible(ctxT1, "book", "b1", true); err != nil {
		t.Fatalf("expected b1 visible, got %v", err)
	}
	if err := svc.CheckVisible(ctxT1, "book", "b2", true); !errors.Is(err, objecttags.ErrNotFound) {
		t.Fatalf("expected b2 ErrNotFound, got %v", err)
	}
	if err := svc.CheckVisible(ctxT1, "book", " ", false); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatalf("expected empty id ErrInvalid, got %v", err)
	}
	if err := svc.CheckVisible(ctxT1, "unknown", "b1", false); !errors.Is(err, objecttags.ErrUnregistered) {
		t.Fatalf("expected ErrUnregistered, got %v", err)
	}
	if err := svc.CheckVisible(context.Background(), "book", "b1", false); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied, got %v", err)
	}
}
