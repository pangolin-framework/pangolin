package database_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestObjectVersioningStoreListVersionsPageSQLite(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ovpg.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mig, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"ov": ovdb.MigrationsFor(d.Engine)}), 4800010, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "ov", Directory: "ov"}}); err != nil {
		t.Fatal(err)
	}
	st, err := ovdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	ctx := scopedCtx(t, "t1")
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	for i := 1; i <= 5; i++ {
		if err := st.InsertVersion(ctx, objectversioning.Version{
			ID: fmt.Sprintf("v%d", i), TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			ObjectType: "doc", ObjectID: "d1", Number: int64(i),
			Content: fmt.Sprintf(`{"n":%d}`, i), ContentHash: fmt.Sprintf("h%d", i),
			ActorID: "u1", CreatedAt: now.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Invalid queries and missing scope fail closed.
	for _, q := range []objectversioning.VersionPageQuery{
		{Owner: owner, ObjectType: "doc", ObjectID: "d1", Limit: 0},
		{Owner: owner, ObjectType: "doc", ObjectID: "d1", Limit: 1, Offset: -1},
		{Owner: scope.ScopeRef{}, ObjectType: "doc", ObjectID: "d1", Limit: 1},
		{Owner: owner, ObjectType: "", ObjectID: "d1", Limit: 1},
		{Owner: owner, ObjectType: "doc", ObjectID: "", Limit: 1},
	} {
		if _, _, err := st.ListVersionsPage(ctx, q); !errors.Is(err, objectversioning.ErrInvalid) {
			t.Fatalf("invalid query %+v: got %v", q, err)
		}
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := st.ListVersionsPage(cancelCtx, objectversioning.VersionPageQuery{
		Owner: owner, ObjectType: "doc", ObjectID: "d1", Limit: 2,
	}); err == nil {
		t.Fatal("expected error for cancelled context")
	}

	p1, total, err := st.ListVersionsPage(ctx, objectversioning.VersionPageQuery{
		Owner: owner, ObjectType: "doc", ObjectID: "d1", Limit: 2,
	})
	if err != nil || total != 5 || len(p1) != 2 || p1[0].Number != 5 || p1[1].Number != 4 {
		t.Fatalf("p1: %+v total=%d err=%v", p1, total, err)
	}
	after := p1[1].Number
	p2, total, err := st.ListVersionsPage(ctx, objectversioning.VersionPageQuery{
		Owner: owner, ObjectType: "doc", ObjectID: "d1", Limit: 2, AfterNumber: &after,
	})
	if err != nil || total != 5 || len(p2) != 2 || p2[0].Number != 3 || p2[1].Number != 2 {
		t.Fatalf("p2: %+v total=%d err=%v", p2, total, err)
	}
	pOff, total, err := st.ListVersionsPage(ctx, objectversioning.VersionPageQuery{
		Owner: owner, ObjectType: "doc", ObjectID: "d1", Limit: 2, Offset: 3,
	})
	if err != nil || total != 5 || len(pOff) != 2 || pOff[0].Number != 2 || pOff[1].Number != 1 {
		t.Fatalf("pOff: %+v total=%d err=%v", pOff, total, err)
	}
}
