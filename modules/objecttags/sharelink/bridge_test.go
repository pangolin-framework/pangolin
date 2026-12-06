package sharelink_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	otsl "github.com/pangolin-framework/pangolin/modules/objecttags/sharelink"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	sldb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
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

func TestObjectTagsShareLinkBridge(t *testing.T) {
	if _, err := otsl.NewBridge(nil, "doc"); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}
	var nilBridge *otsl.Bridge
	if _, _, err := nilBridge.RedeemAndAttach(context.Background(), "tok", "read"); !errors.Is(err, objecttags.ErrInvalid) {
		t.Fatal(err)
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "bridge.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	migFS := migration.JoinFS(map[string]fs.FS{
		"sl": sldb.MigrationsFor(d.Engine),
		"ot": otdb.MigrationsFor(d.Engine),
	})
	mig, err := migration.New(res.Pool(), d, migFS, 4800003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "sl", Directory: "sl"},
		{Module: "ot", Directory: "ot"},
	}); err != nil {
		t.Fatal(err)
	}

	slStore, _ := sldb.NewStore(res.Pool(), d)
	slSvc, _ := sharelink.NewService(slStore)
	otStore, _ := otdb.NewStore(res.Pool(), d)

	bridge, err := otsl.NewBridge(slSvc, "doc")
	if err != nil {
		t.Fatal(err)
	}
	otSvc, err := objecttags.NewService(otStore, objecttags.WithReadSourceResolver(bridge))
	if err != nil {
		t.Fatal(err)
	}

	// Internal DataAccessScope sees "doc-internal" (plus "doc-shared" during owner setup);
	// once visibility is restricted for external viewers, "doc-shared" requires a sharelink grant!
	docSharedInternalVisible := true
	baseFilter := func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
		var out []string
		for _, id := range req.CandidateIDs {
			if id == "doc-internal" || (id == "doc-shared" && docSharedInternalVisible) {
				out = append(out, id)
			}
		}
		return out, nil
	}
	if err := otSvc.RegisterTaggable(objecttags.TaggableSpec{
		Type:          "doc",
		VisibleFilter: bridge.WrapVisibleFilter(baseFilter),
	}); err != nil {
		t.Fatal(err)
	}

	ctx := scopedCtx(t, "t1")
	tag, err := otSvc.CreateTag(ctx, "Shared", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := otSvc.AssignTags(ctx, "doc", "doc-internal", []string{tag.ID}); err != nil {
		t.Fatal(err)
	}
	if err := otSvc.AssignTags(ctx, "doc", "doc-shared", []string{tag.ID}); err != nil {
		t.Fatal(err)
	}
	docSharedInternalVisible = false

	// Without share grant, only doc-internal is visible.
	page1, err := otSvc.Search(ctx, objecttags.SearchRequest{TagIDs: []string{tag.ID}})
	if err != nil || page1.Total != 1 || page1.Items[0].ObjectID != "doc-internal" {
		t.Fatalf("without grant: %+v %v", page1, err)
	}
	// Non-shareable type stays DataAccessScope.
	if rs, err := bridge.ResolveReadSource(ctx, "secret"); err != nil || rs != objecttags.DataAccessScope {
		t.Fatalf("non-shareable rs=%v err=%v", rs, err)
	}

	// Issue sharelink for doc-shared and redeem onto ctx.
	_, rawToken, err := slSvc.Create(ctx, sharelink.CreateRequest{
		ResourceType:   "doc",
		ResourceID:     "doc-shared",
		AllowedActions: []string{"read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := bridge.RedeemAndAttach(ctx, "bad-token", "read"); err == nil {
		t.Fatal("expected error for bad token")
	}
	sharedCtx, grant, err := bridge.RedeemAndAttach(ctx, rawToken, "read")
	if err != nil || grant.ResourceID != "doc-shared" {
		t.Fatalf("RedeemAndAttach: %+v %v", grant, err)
	}
	if g, ok := otsl.CurrentGrant(sharedCtx); !ok || g.ResourceID != "doc-shared" {
		t.Fatal("missing ambient grant")
	}

	// Now Search sees BOTH doc-internal (DataAccessScope) and doc-shared (CrossBoundaryAccessScope)!
	page2, err := otSvc.Search(sharedCtx, objecttags.SearchRequest{TagIDs: []string{tag.ID}})
	if err != nil || page2.Total != 2 {
		t.Fatalf("with grant expected 2 hits, got %+v %v", page2, err)
	}

	// Cross-owner grant MUST NOT enable CrossBoundaryAccessScope or widen VisibleFilter!
	ctxT2 := scopedCtx(t, "t2")
	forgedCtx := otsl.WithGrant(ctxT2, grant) // t1 grant attached to t2 context
	if rs, err := bridge.ResolveReadSource(forgedCtx, "doc"); err != nil || rs != objecttags.DataAccessScope {
		t.Fatalf("cross-owner grant must stay DataAccessScope, got %v %v", rs, err)
	}
	if rs, err := bridge.ResolveReadSource(otsl.WithGrant(context.Background(), grant), "doc"); err != nil || rs != objecttags.DataAccessScope {
		t.Fatalf("unscoped ctx with grant must stay DataAccessScope, got %v %v", rs, err)
	}

	// Non-read action grant (e.g. "delete") MUST NOT enable CrossBoundaryAccessScope or widen VisibleFilter!
	writeGrant := grant
	writeGrant.Action = "delete"
	writeCtx := otsl.WithGrant(ctx, writeGrant)
	if rs, err := bridge.ResolveReadSource(writeCtx, "doc"); err != nil || rs != objecttags.DataAccessScope {
		t.Fatalf("delete-action grant must stay DataAccessScope, got %v %v", rs, err)
	}
	wrapped := bridge.WrapVisibleFilter(baseFilter)
	vis, err := wrapped(writeCtx, objecttags.VisibilityRequest{
		Owner:        grant.Owner,
		ObjectType:   "doc",
		CandidateIDs: []string{"doc-internal", "doc-shared"},
		ReadSource:   objecttags.DataAccessScope | objecttags.CrossBoundaryAccessScope,
	})
	if err != nil || len(vis) != 1 || vis[0] != "doc-internal" {
		t.Fatalf("delete-action grant must not widen WrapVisibleFilter: %v %v", vis, err)
	}
	// View / List actions are permitted read actions.
	viewGrant := grant
	viewGrant.Action = "view"
	if rs, err := bridge.ResolveReadSource(otsl.WithGrant(ctx, viewGrant), "doc"); err != nil || rs&objecttags.CrossBoundaryAccessScope == 0 {
		t.Fatalf("view-action grant should enable CrossBoundaryAccessScope, got %v %v", rs, err)
	}
}
