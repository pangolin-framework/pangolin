package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
)

func TestSQLiteBlobStore(t *testing.T) {
	if _, err := blobdb.NewStore(nil, dbport.Dialect{Engine: dbport.EngineSQLite}); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "b.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"blob": blobdb.MigrationsFor(d.Engine),
	}), 4700003, 5000000)
	ctx := context.Background()
	if err := r.Apply(ctx, []migration.ModuleMigrations{{Module: "blob", Directory: "blob"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := blobdb.NewStore(res.Pool(), d)
	now := time.Now().UTC().Truncate(time.Microsecond)
	exp := now.Add(time.Minute)

	obj := blob.Object{
		ID: "b1", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "a.txt", StorageKey: "t1/tenant/t1/docs/b1", ContentType: "text/plain",
		SizeBytes: 42, SHA256: "abc", State: blob.StateStaged, ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.InsertStaged(ctx, obj); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Get(ctx, "b1", "docs", "t1", "tenant", "t1")
	if err != nil || !ok || got.SizeBytes != 42 {
		t.Fatalf("Get: %+v %v %v", got, ok, err)
	}
	if _, err := st.Commit(ctx, "b1", "docs", "t1", "tenant", "t1", now); err != nil {
		t.Fatal(err)
	}
	// Second commit conflicts.
	if _, err := st.Commit(ctx, "b1", "docs", "t1", "tenant", "t1", now); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("expected ErrStateConflict, got %v", err)
	}
	u, err := st.Usage(ctx, "docs", "t1")
	if err != nil || u.CommittedBytes != 42 || u.ObjectCount != 1 {
		t.Fatalf("Usage: %+v %v", u, err)
	}
	if _, err := st.MarkDeleting(ctx, "b1", "docs", "t1", "tenant", "t1"); err != nil {
		t.Fatal(err)
	}
	orphans, err := st.ListOrphans(ctx, now.Add(time.Hour), 10)
	if err != nil || len(orphans) != 1 {
		t.Fatalf("ListOrphans: %+v %v", orphans, err)
	}
	if err := st.DeleteRecord(ctx, "b1"); err != nil {
		t.Fatal(err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(blobdb.MigrationsFor(eng), "."); err != nil || len(entries) != 1 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}
}
