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
	// Expired staged object: Commit rejects with ErrStateConflict, ClaimExpiredStaged claims once, DeleteRecord only deletes deleting rows.
	pastExp := now.Add(-time.Minute)
	expObj := blob.Object{
		ID: "b-exp", Container: "docs", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
		LogicalName: "exp.txt", StorageKey: "t1/tenant/t1/docs/b-exp", ContentType: "text/plain",
		SizeBytes: 5, SHA256: "h2", State: blob.StateStaged, ExpiresAt: &pastExp, CreatedAt: now.Add(-2 * time.Minute),
	}
	if err := st.InsertStaged(ctx, expObj); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Commit(ctx, "b-exp", "docs", "t1", "tenant", "t1", now); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("expired Commit expected ErrStateConflict, got %v", err)
	}
	// DeleteRecord must NOT delete a staged row.
	if err := st.DeleteRecord(ctx, "b-exp"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.Get(ctx, "b-exp", "docs", "t1", "tenant", "t1"); err != nil || !ok {
		t.Fatalf("DeleteRecord must not delete non-deleting row: ok=%v err=%v", ok, err)
	}
	claimed, err := st.ClaimExpiredStaged(ctx, "b-exp", now)
	if err != nil || !claimed {
		t.Fatalf("ClaimExpiredStaged first expected true: %v %v", claimed, err)
	}
	claimed2, err := st.ClaimExpiredStaged(ctx, "b-exp", now)
	if err != nil || claimed2 {
		t.Fatalf("ClaimExpiredStaged second expected false: %v %v", claimed2, err)
	}
	if err := st.DeleteRecord(ctx, "b-exp"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.Get(ctx, "b-exp", "docs", "t1", "tenant", "t1"); err != nil || ok {
		t.Fatalf("expected deleted after ClaimExpiredStaged + DeleteRecord: ok=%v err=%v", ok, err)
	}
	// Exercise Postgres Usage SQL branch cleanly.
	pgSt, _ := blobdb.NewStore(res.Pool(), dbport.Dialect{Engine: dbport.EnginePostgres})
	_, _ = pgSt.Usage(ctx, "docs", "t1")

	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if entries, err := fs.ReadDir(blobdb.MigrationsFor(eng), "."); err != nil || len(entries) != 2 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}
}
