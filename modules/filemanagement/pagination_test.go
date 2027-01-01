package filemanagement_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	fmdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	bloblocal "github.com/pangolin-framework/pangolin/platform/blob/local"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type fmStaticProv struct{}

func (fmStaticProv) Kinds() []string { return []string{"tenant"} }
func (fmStaticProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (fmStaticProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindFM(t *testing.T, tid string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
	}, fmStaticProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestFileManagementPaginationAndTrashRootsSQLite(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "fmpage.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"fm": fmdb.MigrationsFor(d.Engine),
	}), 4960000, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(ctx, []migration.ModuleMigrations{{Module: "fm", Directory: "fm"}}); err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := fmdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := bloblocal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = blob.Provider(blobs)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	svc, err := fm.NewService(store, blobs, mgr, fm.WithClock(clock.Func(func() time.Time { return now })))
	if err != nil {
		t.Fatal(err)
	}

	t1 := bindFM(t, "t1")
	t2 := bindFM(t, "t2")
	for _, name := range []string{"docs", "alpha", "beta", "gamma"} {
		if _, err := svc.CreateDirectory(t1, "", name); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"f1.txt", "f2.txt"} {
		if _, err := svc.Upload(t1, fm.UploadRequest{Name: name, ContentType: "text/plain", ExpectedMaxSize: 1024, Reader: strings.NewReader("hi")}); err != nil {
			t.Fatal(err)
		}
	}
	// Child inside docs so deleting docs creates a 2-row trash batch with 1 root.
	docsDir, err := store.ListChildren(t1, "")
	if err != nil || len(docsDir) == 0 {
		t.Fatalf("ListChildren: %v", err)
	}
	var docsID string
	for _, e := range docsDir {
		if e.Name == "docs" {
			docsID = e.ID
		}
	}
	if _, err := svc.Upload(t1, fm.UploadRequest{ParentID: docsID, Name: "nested.txt", ContentType: "text/plain", ExpectedMaxSize: 1024, Reader: strings.NewReader("nested")}); err != nil {
		t.Fatal(err)
	}

	p1, err := svc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Limit: 3})
	if err != nil || p1.Total != 6 || !p1.HasMore || len(p1.Items) != 3 {
		t.Fatalf("children p1: %+v err=%v", p1, err)
	}
	p2, err := svc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Limit: 3, Cursor: p1.NextCursor})
	if err != nil || p2.HasMore || len(p2.Items) != 3 {
		t.Fatalf("children p2: %+v err=%v", p2, err)
	}
	if _, err := svc.ListVisibleChildrenPage(t2, "", paging.PageRequest{Cursor: p1.NextCursor}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("cross-tenant children cursor should fail: %v", err)
	}

	// Visibility filter hides "alpha" and "beta" without leaking into Items or Total.
	visSvc, err := fm.NewService(store, blobs, mgr, fm.WithVisibilityFilter(func(_ context.Context, e fm.Entry) bool {
		return e.Name != "alpha" && e.Name != "beta"
	}))
	if err != nil {
		t.Fatal(err)
	}
	vp1, err := visSvc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Limit: 2})
	if err != nil || vp1.Total != 4 || !vp1.HasMore || len(vp1.Items) != 2 {
		t.Fatalf("visible p1: %+v err=%v", vp1, err)
	}
	vp2, err := visSvc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Limit: 2, Cursor: vp1.NextCursor})
	if err != nil || vp2.HasMore || len(vp2.Items) != 2 {
		t.Fatalf("visible p2: %+v err=%v", vp2, err)
	}

	// Soft-delete docs subtree and verify SQL rootsOnly trash pagination.
	if _, err := svc.DeleteSoft(t1, docsID); err != nil {
		t.Fatal(err)
	}
	trAll, err := svc.ListTrashPage(t1, false, paging.PageRequest{Limit: 1})
	if err != nil || trAll.Total != 2 || !trAll.HasMore || len(trAll.Items) != 1 {
		t.Fatalf("trash all p1: %+v err=%v", trAll, err)
	}
	trAll2, err := svc.ListTrashPage(t1, false, paging.PageRequest{Limit: 1, Cursor: trAll.NextCursor})
	if err != nil || trAll2.HasMore || len(trAll2.Items) != 1 {
		t.Fatalf("trash all p2: %+v err=%v", trAll2, err)
	}
	trRoots, err := svc.ListTrashPage(t1, true, paging.PageRequest{Limit: 5})
	if err != nil || trRoots.Total != 1 || trRoots.HasMore || len(trRoots.Items) != 1 || trRoots.Items[0].ID != docsID {
		t.Fatalf("trash roots: %+v err=%v", trRoots, err)
	}
	if _, err := svc.ListTrashPage(t1, true, paging.PageRequest{Cursor: trAll.NextCursor}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("cross-rootsOnly trash cursor should fail: %v", err)
	}
	if _, err := svc.ListTrashPage(context.Background(), false, paging.PageRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound trash page should fail: %v", err)
	}
	if _, err := svc.ListTrashPage(t1, false, paging.PageRequest{Limit: 9999}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("over-limit trash page should fail: %v", err)
	}
	if _, err := svc.ListTrashPage(t1, false, paging.PageRequest{Cursor: "bad"}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("bad cursor trash page should fail: %v", err)
	}
	if _, err := svc.ListVisibleChildrenPage(context.Background(), "", paging.PageRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound children page should fail: %v", err)
	}
	if _, err := svc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Limit: 9999}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("over-limit children page should fail: %v", err)
	}
	if _, err := svc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Offset: 2, Limit: 2}); err != nil {
		t.Fatalf("offset children page failed: %v", err)
	}
	// Legacy non-paged store fallback works for both ListTrashPage and ListVisibleChildrenPage.
	type legacyStore struct{ fm.Store }
	legSvc, err := fm.NewService(legacyStore{store}, blobs, mgr, fm.WithClock(clock.Func(func() time.Time { return now })))
	if err != nil {
		t.Fatal(err)
	}
	lp1, err := legSvc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Limit: 2})
	if err != nil || len(lp1.Items) != 2 {
		t.Fatalf("legacy children page: %+v err=%v", lp1, err)
	}
	if lp2, err := legSvc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Limit: 2, Cursor: lp1.NextCursor}); err != nil || len(lp2.Items) != 2 {
		t.Fatalf("legacy children p2: %+v err=%v", lp2, err)
	}
	if _, err := legSvc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Cursor: "bad"}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("bad children cursor should fail: %v", err)
	}
	tp1, err := legSvc.ListTrashPage(t1, false, paging.PageRequest{Limit: 1})
	if err != nil || len(tp1.Items) != 1 {
		t.Fatalf("legacy trash page: %+v err=%v", tp1, err)
	}
	if tp2, err := legSvc.ListTrashPage(t1, false, paging.PageRequest{Limit: 1, Cursor: tp1.NextCursor}); err != nil || len(tp2.Items) != 1 {
		t.Fatalf("legacy trash p2: %+v err=%v", tp2, err)
	}
	// Malformed cursor payloads (blank ID / zero timestamp / empty kind) fail closed.
	bTrash := paging.NewBinding().Add("module", "filemanagement.trash").Add("tenant", "t1").Add("scope_kind", "tenant").Add("scope_id", "t1").Add("roots_only", "false").Digest()
	badTrashCur, _ := paging.EncodeCursor(fm.TrashCursor{ID: " "}, bTrash, nil)
	if _, err := svc.ListTrashPage(t1, false, paging.PageRequest{Cursor: badTrashCur}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("empty trash cursor should fail: %v", err)
	}
	bKids := paging.NewBinding().Add("module", "filemanagement.children").Add("tenant", "t1").Add("scope_kind", "tenant").Add("scope_id", "t1").Add("parent_id", "").Digest()
	badKidsCur, _ := paging.EncodeCursor(fm.EntryCursor{ID: " "}, bKids, nil)
	if _, err := svc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Cursor: badKidsCur}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("empty children cursor should fail: %v", err)
	}
	// Offset + visibility filter.
	if vOff, err := visSvc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Offset: 1, Limit: 2}); err != nil || len(vOff.Items) != 2 {
		t.Fatalf("visible offset page: %+v err=%v", vOff, err)
	}
	// Legacy store with visibility filter.
	legVisSvc, err := fm.NewService(legacyStore{store}, blobs, mgr, fm.WithVisibilityFilter(func(_ context.Context, e fm.Entry) bool {
		return e.Name != "alpha"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if lv, err := legVisSvc.ListVisibleChildrenPage(t1, "", paging.PageRequest{Limit: 2}); err != nil || len(lv.Items) != 2 {
		t.Fatalf("legacy visible children page: %+v err=%v", lv, err)
	}
	// Invisible parent returns empty page.
	invParentSvc, err := fm.NewService(store, blobs, mgr, fm.WithVisibilityFilter(func(_ context.Context, e fm.Entry) bool {
		return e.Name != "docs"
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invParentSvc.CreateDirectory(t1, "", "docs2"); err != nil {
		t.Fatal(err)
	}
	kids, _ := store.ListChildren(t1, "")
	var d2ID string
	for _, e := range kids {
		if e.Name == "docs2" {
			d2ID = e.ID
		}
	}
	if _, err := invParentSvc.CreateDirectory(t1, d2ID, "inner"); err != nil {
		t.Fatal(err)
	}
	hideD2Svc, err := fm.NewService(store, blobs, mgr, fm.WithVisibilityFilter(func(_ context.Context, e fm.Entry) bool {
		return e.ID != d2ID
	}))
	if err != nil {
		t.Fatal(err)
	}
	if ep, err := hideD2Svc.ListVisibleChildrenPage(t1, d2ID, paging.PageRequest{Limit: 5}); err != nil || len(ep.Items) != 0 || ep.Total != 0 {
		t.Fatalf("invisible parent should return empty page: %+v err=%v", ep, err)
	}
}
