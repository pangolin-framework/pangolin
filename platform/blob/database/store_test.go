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
		if entries, err := fs.ReadDir(blobdb.MigrationsFor(eng), "."); err != nil || len(entries) != 3 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}

	// Hard Quota atomic reservation, limit enforcement, and idempotent release on MarkDeleting / MarkDeletingIfCommitted / ClaimExpiredStaged.
	qObj1 := blob.Object{
		ID: "q1", Container: "qdocs", TenantID: "tq", ScopeKind: "tenant", ScopeID: "tq",
		LogicalName: "a.bin", StorageKey: "tq/tenant/tq/qdocs/q1", ContentType: "application/octet-stream",
		SizeBytes: 60, SHA256: "h1", State: blob.StateStaged, ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.ReserveAndInsertStaged(ctx, qObj1, 100); err != nil {
		t.Fatalf("ReserveAndInsertStaged q1: %v", err)
	}
	qObj2 := qObj1
	qObj2.ID = "q2"
	qObj2.StorageKey = "tq/tenant/tq/qdocs/q2"
	if err := st.ReserveAndInsertStaged(ctx, qObj2, 100); !errors.Is(err, blob.ErrQuotaExceeded) {
		t.Fatalf("ReserveAndInsertStaged q2 over limit = %v, want ErrQuotaExceeded", err)
	}
	// Single object exceeding limit rejected before touching DB.
	qBig := qObj2
	qBig.SizeBytes = 150
	if err := st.ReserveAndInsertStaged(ctx, qBig, 100); !errors.Is(err, blob.ErrQuotaExceeded) {
		t.Fatalf("ReserveAndInsertStaged qBig = %v, want ErrQuotaExceeded", err)
	}
	// MarkDeleting twice is idempotent and releases quota only once.
	if _, err := st.MarkDeleting(ctx, "q1", "qdocs", "tq", "tenant", "tq"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkDeleting(ctx, "q1", "qdocs", "tq", "tenant", "tq"); err != nil {
		t.Fatal(err)
	}
	// Now 60 bytes fit again!
	if err := st.ReserveAndInsertStaged(ctx, qObj2, 100); err != nil {
		t.Fatalf("ReserveAndInsertStaged q2 after release = %v", err)
	}
	if _, err := st.Commit(ctx, "q2", "qdocs", "tq", "tenant", "tq", now); err != nil {
		t.Fatal(err)
	}
	// MarkDeletingIfCommitted releases quota cleanly.
	if _, err := st.MarkDeletingIfCommitted(ctx, "q2", "qdocs", "tq", "tenant", "tq"); err != nil {
		t.Fatal(err)
	}
	qObj3 := qObj1
	qObj3.ID = "q3"
	qObj3.StorageKey = "tq/tenant/tq/qdocs/q3"
	qObj3.SizeBytes = 100
	if err := st.ReserveAndInsertStaged(ctx, qObj3, 100); err != nil {
		t.Fatalf("ReserveAndInsertStaged q3 after MarkDeletingIfCommitted = %v", err)
	}
	// Negative SizeBytes rejected.
	qNeg := qObj3
	qNeg.ID = "qneg"
	qNeg.SizeBytes = -1
	if err := st.ReserveAndInsertStaged(ctx, qNeg, 100); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("negative size = %v, want ErrInvalid", err)
	}

	// Zero-byte staging: safe under MySQL clientFoundRows=false (no no-op UPDATE),
	// handles unlimited, no-row-yet, within-limit, and already-over-limit quotas.
	qZeroUnlim := blob.Object{
		ID: "qz-unlim", Container: "qzero", TenantID: "tz", ScopeKind: "tenant", ScopeID: "tz",
		LogicalName: "empty.txt", StorageKey: "tz/tenant/tz/qzero/qz-unlim", ContentType: "text/plain",
		SizeBytes: 0, SHA256: "e3b0", State: blob.StateStaged, ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.ReserveAndInsertStaged(ctx, qZeroUnlim, -1); err != nil {
		t.Fatalf("zero-byte unlimited = %v", err)
	}
	qZeroLim := qZeroUnlim
	qZeroLim.ID = "qz-lim"
	qZeroLim.StorageKey = "tz/tenant/tz/qzero/qz-lim"
	if err := st.ReserveAndInsertStaged(ctx, qZeroLim, 0); err != nil {
		t.Fatalf("zero-byte with 0 limit on empty quota row = %v", err)
	}
	// Already have 100 bytes reserved in qdocs/tq (q3); zero-byte upload with limit 100 succeeds, with limit 50 fails!
	qZeroExact := qObj3
	qZeroExact.ID = "qz-exact"
	qZeroExact.StorageKey = "tq/tenant/tq/qdocs/qz-exact"
	qZeroExact.SizeBytes = 0
	if err := st.ReserveAndInsertStaged(ctx, qZeroExact, 100); err != nil {
		t.Fatalf("zero-byte at exact limit = %v", err)
	}
	qZeroOver := qZeroExact
	qZeroOver.ID = "qz-over"
	qZeroOver.StorageKey = "tq/tenant/tq/qdocs/qz-over"
	if err := st.ReserveAndInsertStaged(ctx, qZeroOver, 50); !errors.Is(err, blob.ErrQuotaExceeded) {
		t.Fatalf("zero-byte over lowered limit = %v, want ErrQuotaExceeded", err)
	}

	// ClaimExpiredStaged edge cases: missing ID, already-committed, not-yet-expired.
	if ok, err := st.ClaimExpiredStaged(ctx, "no-such-id", now); err != nil || ok {
		t.Fatalf("ClaimExpiredStaged missing = (%v, %v)", ok, err)
	}
	if ok, err := st.ClaimExpiredStaged(ctx, "b1", now); err != nil || ok {
		t.Fatalf("ClaimExpiredStaged non-staged = (%v, %v)", ok, err)
	}
	if ok, err := st.ClaimExpiredStaged(ctx, "q3", now.Add(-time.Minute)); err != nil || ok {
		t.Fatalf("ClaimExpiredStaged unexpired = (%v, %v)", ok, err)
	}

	// Exercise non-SQLite dialect SQL branches (SELECT ... FOR UPDATE in lockQuotaRowWith & zero-byte check).
	_, _ = pgSt.MarkDeleting(ctx, "q3", "qdocs", "tq", "tenant", "tq")
	_, _ = pgSt.MarkDeletingIfCommitted(ctx, "q3", "qdocs", "tq", "tenant", "tq")
	_, _ = pgSt.ClaimExpiredStaged(ctx, "q3", now)
	qZeroPG := qZeroExact
	qZeroPG.ID = "qz-pg"
	_ = pgSt.ReserveAndInsertStaged(ctx, qZeroPG, 100)

	// Closed DB exercises withWriteTx Conn/BeginTx error paths cleanly.
	_ = res.Pool().Close()
	if err := st.ReserveAndInsertStaged(ctx, qObj1, 100); err == nil {
		t.Fatal("expected error on closed SQLite DB")
	}
	if err := pgSt.ReserveAndInsertStaged(ctx, qObj1, 100); err == nil {
		t.Fatal("expected error on closed non-SQLite DB")
	}
}
