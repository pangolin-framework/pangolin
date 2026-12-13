package objecttags_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	objecttagsdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	taghttp "github.com/pangolin-framework/pangolin/modules/objecttags/http"
	tagsl "github.com/pangolin-framework/pangolin/modules/objecttags/sharelink"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	sharelinkdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupObjectTags(t *testing.T, env *ucharness.Env, opts ...objecttags.Option) (*objecttags.Service, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.ObjectTagsMigration(env.Engine),
	)
	st, err := objecttagsdb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("objecttagsdb.NewStore: %v", err)
	}
	svc, err := objecttags.NewService(st, opts...)
	if err != nil {
		t.Fatalf("objecttags.NewService: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return svc, env.NewUOW(), actors
}

func TestUC_TAG_01_TagNameNormalizedUniquePerTenant(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		svc, mgr, actors := setupObjectTags(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		tbl := env.Observer.Table("pangolin_objecttags", "tags")

		t.Run("happy-case-insensitive-normalization-unique-within-tenant-allowed-across-tenants", func(t *testing.T) {
			var tAlpha, tBeta objecttags.Tag
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				tAlpha, err = svc.CreateTag(work, "  Urgent  ", nil)
				return err
			}); err != nil {
				t.Fatalf("CreateTag alpha: %v", err)
			}
			if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				tBeta, err = svc.CreateTag(work, "URGENT", nil)
				return err
			}); err != nil {
				t.Fatalf("CreateTag beta: %v", err)
			}
			if tAlpha.ID == tBeta.ID || env.Observer.Count(t, tbl, "normalized_name='urgent'") != 2 {
				t.Fatalf("expected 2 tenant-isolated tags, got %+v vs %+v", tAlpha, tBeta)
			}
		})

		t.Run("negative-same-normalized-name-in-same-tenant-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.CreateTag(work, "uRgEnT", nil)
				return err
			})
			if !errors.Is(err, objecttags.ErrConflict) {
				t.Fatalf("duplicate normalized tag err = %v, want ErrConflict", err)
			}
		})

		t.Run("boundary-empty-or-whitespace-tag-name-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.CreateTag(work, "   ", nil)
				return err
			})
			if !errors.Is(err, objecttags.ErrInvalid) {
				t.Fatalf("blank tag err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_TAG_02_AssignTagsRespectsVisibleFilter(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		svc, mgr, actors := setupObjectTags(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		_ = svc.RegisterTaggable(objecttags.TaggableSpec{
			Type:        "doc",
			DisplayName: "Document",
			VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
				var out []string
				for _, id := range req.CandidateIDs {
					if strings.HasPrefix(id, "vis-") {
						out = append(out, id)
					}
				}
				return out, nil
			},
			ExistsFilter: func(_ context.Context, ids []string) (map[string]bool, error) {
				m := map[string]bool{}
				for _, id := range ids {
					m[id] = true
				}
				return m, nil
			},
		})

		var tag objecttags.Tag
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			tag, err = svc.CreateTag(work, "important", nil)
			return err
		})
		linksTbl := env.Observer.Table("pangolin_objecttags", "links")

		t.Run("happy-visible-object-assigned-and-returned", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.AssignTags(work, "doc", "vis-1", []string{tag.ID})
			}); err != nil {
				t.Fatalf("AssignTags visible: %v", err)
			}
			m, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (map[string][]objecttags.Tag, error) {
				return svc.BatchTagsForObjects(c, "doc", []string{"vis-1"})
			})
			if err != nil || len(m["vis-1"]) != 1 {
				t.Fatalf("BatchTagsForObjects: (%+v, %v)", m, err)
			}
		})

		t.Run("negative-http-put-and-search-hide-invisible-object", func(t *testing.T) {
			reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(objecttags.RegisterPermissions))
			gStore := policy.NewMemoryGrantStore()
			authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
			_ = gStore.SetGrant(context.Background(), policy.Grant{
				Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser,
				ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: objecttags.PermissionManage, Decision: policy.Allow,
			})
			_ = gStore.SetGrant(context.Background(), policy.Grant{
				Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser,
				ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: objecttags.PermissionView, Decision: policy.Allow,
			})
			h, _ := taghttp.NewHandler(svc, authz)
			req := httptest.NewRequest(http.MethodPut, "/object-tags/objects/doc/secret-1", strings.NewReader(`{"tag_ids":["`+tag.ID+`"]}`)).WithContext(alphaCtx)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("HTTP PUT hidden object status=%d, want 404 (%s)", rec.Code, rec.Body.String())
			}
			if env.Observer.Count(t, linksTbl, "object_id='secret-1'") != 0 {
				t.Fatal("HTTP PUT on hidden object left link row")
			}
			page, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.SearchPage, error) {
				return svc.Search(c, objecttags.SearchRequest{TagIDs: []string{tag.ID}})
			})
			if err != nil || len(page.Items) != 1 || page.Items[0].ObjectID != "vis-1" {
				t.Fatalf("Search = (%+v, %v), want vis-1 only", page, err)
			}
		})

		t.Run("negative-checkvisible-write-rejects-hidden-object-manual-guard", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error { return svc.CheckVisible(c, "doc", "secret-1", false) }); !errors.Is(err, objecttags.ErrNotFound) {
				t.Fatalf("CheckVisible hidden err = %v, want ErrNotFound", err)
			}
		})

		// Regression(UC-TAG-02): Service.AssignTags must enforce TaggableSpec.VisibleFilter so direct Go callers cannot tag hidden objects.
		t.Run("negative-service-AssignTags-rejects-hidden-object", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.AssignTags(work, "doc", "secret-1", []string{tag.ID})
			})
			if err == nil {
				t.Fatal("expected Service.AssignTags on VisibleFilter-rejected object to fail")
			}
			if env.Observer.Count(t, linksTbl, "object_id='secret-1'") != 0 {
				t.Fatal("hidden object left link row")
			}
		})

		// Regression(UC-TAG-02): Service.ReplaceTags must enforce VisibleFilter on hidden objects.
		t.Run("negative-service-ReplaceTags-rejects-hidden-object", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.ReplaceTags(work, "doc", "secret-1", []string{tag.ID})
			})
			if err == nil {
				t.Fatal("expected Service.ReplaceTags on VisibleFilter-rejected object to fail")
			}
		})

		// Regression(UC-TAG-02): Service.UnassignTags must enforce VisibleFilter on hidden objects.
		t.Run("negative-service-UnassignTags-rejects-hidden-object", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.UnassignTags(work, "doc", "secret-1", []string{tag.ID})
			})
			if err == nil {
				t.Fatal("expected Service.UnassignTags on VisibleFilter-rejected object to fail")
			}
		})

		t.Run("boundary-unregistered-object-type-rejected", func(t *testing.T) {
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.AssignTags(work, "unknown-type", "vis-1", []string{tag.ID})
			})
			if !errors.Is(err, objecttags.ErrUnregistered) {
				t.Fatalf("unregistered type err = %v, want ErrUnregistered", err)
			}
		})
	})
}

func TestUC_TAG_03_BatchTagsForObjectsPageLoad(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		svc, mgr, actors := setupObjectTags(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		_ = svc.RegisterTaggable(objecttags.TaggableSpec{
			Type: "item", DisplayName: "Item",
			VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
				return req.CandidateIDs, nil
			},
		})

		var t1, t2 objecttags.Tag
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			t1, _ = svc.CreateTag(work, "red", nil)
			t2, _ = svc.CreateTag(work, "blue", nil)
			_ = svc.AssignTags(work, "item", "i1", []string{t1.ID, t2.ID})
			return svc.AssignTags(work, "item", "i2", []string{t2.ID})
		})

		t.Run("happy-batch-loads-page-objects-accurately", func(t *testing.T) {
			got, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (map[string][]objecttags.Tag, error) {
				return svc.BatchTagsForObjects(c, "item", []string{"i1", "i2", "i3"})
			})
			if err != nil {
				t.Fatalf("BatchTagsForObjects: %v", err)
			}
			if len(got["i1"]) != 2 || len(got["i2"]) != 1 || len(got["i3"]) != 0 {
				t.Fatalf("unexpected batch map: %+v", got)
			}
		})

		t.Run("negative-other-tenant-cannot-see-alpha-object-tags", func(t *testing.T) {
			betaCtx := actors.AsUser(t, "t-beta", "bob")
			got, err := ucharness.InQuery(mgr, betaCtx, func(c context.Context) (map[string][]objecttags.Tag, error) {
				return svc.BatchTagsForObjects(c, "item", []string{"i1", "i2"})
			})
			if err != nil || len(got["i1"]) != 0 || len(got["i2"]) != 0 {
				t.Fatalf("cross-tenant batch leaked tags: %+v (%v)", got, err)
			}
		})

		t.Run("boundary-empty-object-ids-returns-empty-map", func(t *testing.T) {
			got, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (map[string][]objecttags.Tag, error) {
				return svc.BatchTagsForObjects(c, "item", nil)
			})
			if err != nil || len(got) != 0 {
				t.Fatalf("empty ids batch = (%+v, %v)", got, err)
			}
		})
	})
}

func TestUC_TAG_04_SearchMatchAnyAllPredicateSQLAndWildcardEscape(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		svc, mgr, actors := setupObjectTags(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		_ = svc.RegisterTaggable(objecttags.TaggableSpec{
			Type: "book", DisplayName: "Book",
			VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
				return req.CandidateIDs, nil
			},
		})

		var tPct, tUnd, tLit objecttags.Tag
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			tPct, _ = svc.CreateTag(work, "100%off", nil)
			tUnd, _ = svc.CreateTag(work, "a_b", nil)
			tLit, _ = svc.CreateTag(work, "1000off", nil)
			_ = svc.AssignTags(work, "book", "b-both", []string{tPct.ID, tUnd.ID})
			return svc.AssignTags(work, "book", "b-one", []string{tPct.ID})
		})

		t.Run("happy-search-any-vs-all-and-predicate-sql-works-on-engine", func(t *testing.T) {
			anyRes, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.SearchPage, error) {
				return svc.Search(c, objecttags.SearchRequest{TagIDs: []string{tPct.ID, tUnd.ID}, Mode: objecttags.MatchAnyOf})
			})
			if err != nil || len(anyRes.Items) != 2 {
				t.Fatalf("MatchAnyOf: (%+v, %v)", anyRes, err)
			}
			allRes, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.SearchPage, error) {
				return svc.Search(c, objecttags.SearchRequest{TagIDs: []string{tPct.ID, tUnd.ID}, Mode: objecttags.MatchAllOf})
			})
			if err != nil || len(allRes.Items) != 1 || allRes.Items[0].ObjectID != "b-both" {
				t.Fatalf("MatchAllOf: (%+v, %v)", allRes, err)
			}

			// PredicateSQL embedded inside real SQL query on env.DB!
			env.Observer.Exec(t, `CREATE TABLE IF NOT EXISTS uc_books_04 (id VARCHAR(128) PRIMARY KEY)`)
			env.Observer.Exec(t, `INSERT INTO uc_books_04(id) VALUES ('b-both'),('b-one'),('b-none')`)
			owner := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
			pred, args, err := objecttags.PredicateSQL(env.Dialect, objecttags.MatchAllOf, "book", "uc_books_04.id", owner, []string{tPct.ID, tUnd.ID}, 1)
			if err != nil {
				t.Fatalf("PredicateSQL: %v", err)
			}
			rows := env.Observer.Rows(t, "SELECT id FROM uc_books_04 WHERE "+pred, args...)
			defer func() { _ = rows.Close() }()
			var matched []string
			for rows.Next() {
				var id string
				_ = rows.Scan(&id)
				matched = append(matched, id)
			}
			if len(matched) != 1 || matched[0] != "b-both" {
				t.Fatalf("PredicateSQL matched %v, want [b-both]", matched)
			}
		})

		t.Run("negative-like-wildcards-percent-and-underscore-are-escaped-in-list", func(t *testing.T) {
			_ = tLit
			// Query "100%off" must NOT match "1000off" (i.e. % is literal, not wildcard)!
			tagsPct, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) ([]objecttags.Tag, error) { return svc.ListTags(c, "100%off") })
			if err != nil || len(tagsPct) != 1 || tagsPct[0].NormalizedName != "100%off" {
				t.Fatalf("ListTags('100%%off') = (%+v, %v)", tagsPct, err)
			}
			// Query "a_b" must match "a_b" literally, not arbitrary 3-char tags!
			tagsUnd, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) ([]objecttags.Tag, error) { return svc.ListTags(c, "a_b") })
			if err != nil || len(tagsUnd) != 1 || tagsUnd[0].NormalizedName != "a_b" {
				t.Fatalf("ListTags('a_b') = (%+v, %v)", tagsUnd, err)
			}
		})

		t.Run("boundary-empty-tag-ids-in-search-rejected", func(t *testing.T) {
			if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.SearchPage, error) {
				return svc.Search(c, objecttags.SearchRequest{TagIDs: nil})
			}); !errors.Is(err, objecttags.ErrInvalid) {
				t.Fatalf("empty search err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_TAG_07_HTTPPermissionsAndTenantIsolation(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "tag_07")
	svc, mgr, actors := setupObjectTags(t, env)
	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(objecttags.RegisterPermissions))
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}

	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	betaCtx := actors.AsUser(t, "t-beta", "bob")
	viewerCtx := actors.AsUser(t, "t-alpha", "viewer")

	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: objecttags.PermissionManage, Decision: policy.Allow,
	})
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: objecttags.PermissionView, Decision: policy.Allow,
	})
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "viewer", Kind: "user"}), Permission: objecttags.PermissionView, Decision: policy.Allow,
	})
	_ = gStore.SetGrant(context.Background(), policy.Grant{
		Scope: scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}, Provider: policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "bob", Kind: "user"}), Permission: objecttags.PermissionView, Decision: policy.Allow,
	})

	h, err := taghttp.NewHandler(svc, authz)
	if err != nil {
		t.Fatalf("taghttp.NewHandler: %v", err)
	}

	call := func(ctx context.Context, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		_ = mgr
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("happy-manage-creates-and-view-reads-within-tenant", func(t *testing.T) {
		recCreate := call(alphaCtx, http.MethodPost, "/object-tags", `{"name":"vip"}`)
		if recCreate.Code != http.StatusCreated {
			t.Fatalf("create tag=%d (%s)", recCreate.Code, recCreate.Body.String())
		}
		recView := call(viewerCtx, http.MethodGet, "/object-tags", "")
		if recView.Code != http.StatusOK || !strings.Contains(recView.Body.String(), "vip") {
			t.Fatalf("viewer list=%d (%s)", recView.Code, recView.Body.String())
		}
		// Tenant beta cannot see alpha's tag!
		recBeta := call(betaCtx, http.MethodGet, "/object-tags", "")
		if recBeta.Code != http.StatusOK || strings.Contains(recBeta.Body.String(), "vip") {
			t.Fatalf("beta leaked alpha tag: %d (%s)", recBeta.Code, recBeta.Body.String())
		}
	})

	t.Run("negative-view-only-cannot-create-and-no-perm-gets-403", func(t *testing.T) {
		if rec := call(viewerCtx, http.MethodPost, "/object-tags", `{"name":"denied"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("viewer POST=%d, want 403", rec.Code)
		}
		noPerm := actors.AsUser(t, "t-alpha", "nobody")
		if rec := call(noPerm, http.MethodGet, "/object-tags", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("noPerm GET=%d, want 403", rec.Code)
		}
	})

	t.Run("boundary-invalid-json-returns-400", func(t *testing.T) {
		if rec := call(alphaCtx, http.MethodPost, "/object-tags", `{bad-json`); rec.Code != http.StatusBadRequest {
			t.Fatalf("malformed json=%d, want 400", rec.Code)
		}
	})
}

func TestUC_TAG_08_SharelinkBridgeGuestSeesOnlySharedResourceTags(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "tag_08")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.SharelinkMigration(env.Engine),
		ucharness.ObjectTagsMigration(env.Engine),
	)
	slStore, err := sharelinkdb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("sharelinkdb.NewStore: %v", err)
	}
	slSvc, err := sharelink.NewService(slStore, sharelink.WithClock(ucharness.NewDefaultClock()))
	if err != nil {
		t.Fatalf("sharelink.NewService: %v", err)
	}
	bridge, err := tagsl.NewBridge(slSvc, "doc")
	if err != nil {
		t.Fatalf("tagsl.NewBridge: %v", err)
	}

	tagStore, _ := objecttagsdb.NewStore(env.AppDB, env.Dialect)
	svc, _ := objecttags.NewService(tagStore, objecttags.WithReadSourceResolver(bridge))
	mgr := env.NewUOW()
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	_ = svc.RegisterTaggable(objecttags.TaggableSpec{
		Type:        "doc",
		DisplayName: "Doc",
		VisibleFilter: bridge.WrapVisibleFilter(func(ctx context.Context, req objecttags.VisibilityRequest) ([]string, error) {
			if b, ok := scope.Current(ctx); ok && b.Principal.ID == "alice" {
				return req.CandidateIDs, nil
			}
			return nil, nil
		}),
	})

	guestBaseCtx := actors.AsUser(t, "t-alpha", "guest")

	var rawTok string
	var sharedTagID string
	_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		t1, _ := svc.CreateTag(work, "shared-tag", nil)
		sharedTagID = t1.ID
		_ = svc.AssignTags(work, "doc", "doc-1", []string{t1.ID})
		_ = svc.AssignTags(work, "doc", "doc-private", []string{t1.ID})
		_, tok, err := slSvc.Create(work, sharelink.CreateRequest{
			ResourceType: "doc", ResourceID: "doc-1", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
		})
		rawTok = tok
		return err
	})

	t.Run("happy-guest-with-valid-sharelink-sees-shared-doc-tags", func(t *testing.T) {
		guestCtx, _, err := bridge.RedeemAndAttach(guestBaseCtx, rawTok, "read")
		if err != nil {
			t.Fatalf("RedeemAndAttach: %v", err)
		}
		if err := mgr.Within(guestCtx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error { return svc.CheckVisible(c, "doc", "doc-1", true) }); err != nil {
			t.Fatalf("CheckVisible shared doc-1: %v", err)
		}
		searchRes, err := ucharness.InQuery(mgr, guestCtx, func(c context.Context) (objecttags.SearchPage, error) {
			return svc.Search(c, objecttags.SearchRequest{TagIDs: []string{sharedTagID}})
		})
		if err != nil || len(searchRes.Items) != 1 || searchRes.Items[0].ObjectID != "doc-1" {
			t.Fatalf("guest Search = (%+v, %v), want doc-1 only", searchRes, err)
		}
	})

	t.Run("negative-guest-denied-for-unshared-resource-and-disallowed-action", func(t *testing.T) {
		guestCtx, _, _ := bridge.RedeemAndAttach(guestBaseCtx, rawTok, "read")
		if err := mgr.Within(guestCtx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error { return svc.CheckVisible(c, "doc", "doc-private", true) }); err == nil {
			t.Fatal("expected unshared doc-private CheckVisible to fail")
		}
		if _, _, err := bridge.RedeemAndAttach(guestBaseCtx, rawTok, "write"); err == nil {
			t.Fatal("expected disallowed action write to fail")
		}
	})

	t.Run("boundary-invalid-sharelink-token-rejected", func(t *testing.T) {
		if _, _, err := bridge.RedeemAndAttach(guestBaseCtx, "bad-token", "read"); err == nil {
			t.Fatal("expected invalid token to fail")
		}
	})
}

var _ = json.RawMessage{}
