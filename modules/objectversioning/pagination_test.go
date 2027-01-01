package objectversioning_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestObjectVersioningListPageSQLiteAndCursorGuards(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ovpage.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800010, 5000000)
	if err := mig.Apply(ctx, []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	st, err := ovdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := objectversioning.NewService(st)
	if err != nil {
		t.Fatal(err)
	}
	t1 := bindTenant("t1")
	t2 := bindTenant("t2")
	for i := range 5 {
		if _, _, err := svc.Commit(t1, objectversioning.CommitRequest{
			ObjectType: "doc", ObjectID: "d1", State: map[string]any{"n": i},
		}); err != nil {
			t.Fatal(err)
		}
	}
	p1, err := svc.ListPage(t1, "doc", "d1", paging.PageRequest{Limit: 2})
	if err != nil || p1.Total != 5 || !p1.HasMore || p1.Items[0].Number != 5 || p1.Items[1].Number != 4 {
		t.Fatalf("p1 unexpected: %+v err=%v", p1, err)
	}
	p2, err := svc.ListPage(t1, "doc", "d1", paging.PageRequest{Limit: 2, Cursor: p1.NextCursor})
	if err != nil || !p2.HasMore || p2.Items[0].Number != 3 || p2.Items[1].Number != 2 {
		t.Fatalf("p2 unexpected: %+v err=%v", p2, err)
	}
	p3, err := svc.ListPage(t1, "doc", "d1", paging.PageRequest{Limit: 2, Cursor: p2.NextCursor})
	if err != nil || p3.HasMore || len(p3.Items) != 1 || p3.Items[0].Number != 1 {
		t.Fatalf("p3 unexpected: %+v err=%v", p3, err)
	}
	pOff, err := svc.ListPage(t1, "doc", "d1", paging.PageRequest{Limit: 2, Offset: 2})
	if err != nil || pOff.Items[0].Number != 3 {
		t.Fatalf("pOff unexpected: %+v err=%v", pOff, err)
	}
	// Cross-tenant & cross-object cursor replay rejected.
	if _, err := svc.ListPage(t2, "doc", "d1", paging.PageRequest{Cursor: p1.NextCursor}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatalf("cross-tenant cursor should fail: %v", err)
	}
	if _, err := svc.ListPage(t1, "doc", "d2", paging.PageRequest{Cursor: p1.NextCursor}); !errors.Is(err, objectversioning.ErrInvalid) {
		t.Fatalf("cross-object cursor should fail: %v", err)
	}
	if _, err := svc.ListPage(context.Background(), "doc", "d1", paging.PageRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound should fail: %v", err)
	}
}

func bindTenant(tid string) context.Context {
	r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
	})
	ctx, _ := r.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	return ctx
}
