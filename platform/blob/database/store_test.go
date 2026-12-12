package database_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	"github.com/pangolin-framework/pangolin/security/scope"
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
	if err := st.ReserveAndInsertUploading(ctx, obj, -1); err != nil {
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
	if err := st.ReserveAndInsertUploading(ctx, expObj, -1); err != nil {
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
	claimed, err := st.ClaimExpiredOrphan(ctx, "b-exp", now, now)
	if err != nil || !claimed {
		t.Fatalf("ClaimExpiredOrphan first expected true: %v %v", claimed, err)
	}
	claimed2, err := st.ClaimExpiredOrphan(ctx, "b-exp", now, now)
	if err != nil || claimed2 {
		t.Fatalf("ClaimExpiredOrphan second expected false: %v %v", claimed2, err)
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
		if entries, err := fs.ReadDir(blobdb.MigrationsFor(eng), "."); err != nil || len(entries) != 4 {
			t.Fatalf("migrations for %s: %v %v", eng, entries, err)
		}
	}

	// Hard Quota atomic reservation, limit enforcement, and idempotent release on MarkDeleting / MarkDeletingIfCommitted / ClaimExpiredOrphan.
	qObj1 := blob.Object{
		ID: "q1", Container: "qdocs", TenantID: "tq", ScopeKind: "tenant", ScopeID: "tq",
		LogicalName: "a.bin", StorageKey: "tq/tenant/tq/qdocs/q1", ContentType: "application/octet-stream",
		SizeBytes: 60, SHA256: "h1", State: blob.StateStaged, ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.ReserveAndInsertUploading(ctx, qObj1, 100); err != nil {
		t.Fatalf("ReserveAndInsertUploading q1: %v", err)
	}
	qObj2 := qObj1
	qObj2.ID = "q2"
	qObj2.StorageKey = "tq/tenant/tq/qdocs/q2"
	if err := st.ReserveAndInsertUploading(ctx, qObj2, 100); !errors.Is(err, blob.ErrQuotaExceeded) {
		t.Fatalf("ReserveAndInsertUploading q2 over limit = %v, want ErrQuotaExceeded", err)
	}
	// Single object exceeding limit rejected before touching DB.
	qBig := qObj2
	qBig.SizeBytes = 150
	if err := st.ReserveAndInsertUploading(ctx, qBig, 100); !errors.Is(err, blob.ErrQuotaExceeded) {
		t.Fatalf("ReserveAndInsertUploading qBig = %v, want ErrQuotaExceeded", err)
	}
	// MarkDeleting twice is idempotent and releases quota only once.
	if _, err := st.MarkDeleting(ctx, "q1", "qdocs", "tq", "tenant", "tq"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkDeleting(ctx, "q1", "qdocs", "tq", "tenant", "tq"); err != nil {
		t.Fatal(err)
	}
	// Now 60 bytes fit again!
	if err := st.ReserveAndInsertUploading(ctx, qObj2, 100); err != nil {
		t.Fatalf("ReserveAndInsertUploading q2 after release = %v", err)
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
	if err := st.ReserveAndInsertUploading(ctx, qObj3, 100); err != nil {
		t.Fatalf("ReserveAndInsertUploading q3 after MarkDeletingIfCommitted = %v", err)
	}
	// Negative SizeBytes rejected.
	qNeg := qObj3
	qNeg.ID = "qneg"
	qNeg.SizeBytes = -1
	if err := st.ReserveAndInsertUploading(ctx, qNeg, 100); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("negative size = %v, want ErrInvalid", err)
	}

	// Zero-byte staging: safe under MySQL clientFoundRows=false (no no-op UPDATE),
	// handles unlimited, no-row-yet, within-limit, and already-over-limit quotas.
	qZeroUnlim := blob.Object{
		ID: "qz-unlim", Container: "qzero", TenantID: "tz", ScopeKind: "tenant", ScopeID: "tz",
		LogicalName: "empty.txt", StorageKey: "tz/tenant/tz/qzero/qz-unlim", ContentType: "text/plain",
		SizeBytes: 0, SHA256: "e3b0", State: blob.StateStaged, ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.ReserveAndInsertUploading(ctx, qZeroUnlim, -1); err != nil {
		t.Fatalf("zero-byte unlimited = %v", err)
	}
	qZeroLim := qZeroUnlim
	qZeroLim.ID = "qz-lim"
	qZeroLim.StorageKey = "tz/tenant/tz/qzero/qz-lim"
	if err := st.ReserveAndInsertUploading(ctx, qZeroLim, 0); err != nil {
		t.Fatalf("zero-byte with 0 limit on empty quota row = %v", err)
	}
	// Already have 100 bytes reserved in qdocs/tq (q3); zero-byte upload with limit 100 succeeds, with limit 50 fails!
	qZeroExact := qObj3
	qZeroExact.ID = "qz-exact"
	qZeroExact.StorageKey = "tq/tenant/tq/qdocs/qz-exact"
	qZeroExact.SizeBytes = 0
	if err := st.ReserveAndInsertUploading(ctx, qZeroExact, 100); err != nil {
		t.Fatalf("zero-byte at exact limit = %v", err)
	}
	qZeroOver := qZeroExact
	qZeroOver.ID = "qz-over"
	qZeroOver.StorageKey = "tq/tenant/tq/qdocs/qz-over"
	if err := st.ReserveAndInsertUploading(ctx, qZeroOver, 50); !errors.Is(err, blob.ErrQuotaExceeded) {
		t.Fatalf("zero-byte over lowered limit = %v, want ErrQuotaExceeded", err)
	}

	// Upload lease lifecycle: ReserveAndInsertUploading -> RenewUploadLease -> CompleteUpload -> Commit.
	leaseUntil := now.Add(2 * time.Minute)
	upObj := blob.Object{
		ID: "up1", Container: "uploads", TenantID: "tu", ScopeKind: "tenant", ScopeID: "tu",
		LogicalName: "big.bin", StorageKey: "tu/tenant/tu/uploads/up1", ContentType: "application/octet-stream",
		SizeBytes: 30, SHA256: "hup", State: blob.StateUploading, UploadToken: "tok1", UploadLeaseUntil: &leaseUntil,
		ExpiresAt: &exp, CreatedAt: now,
	}
	if err := st.ReserveAndInsertUploading(ctx, upObj, 100); err != nil {
		t.Fatalf("ReserveAndInsertUploading up1 = %v", err)
	}
	if err := st.RenewUploadLease(ctx, "up1", "tok1", now.Add(time.Minute), now.Add(5*time.Minute)); err != nil {
		t.Fatalf("RenewUploadLease = %v", err)
	}
	if err := st.RenewUploadLease(ctx, "", "tok1", now, now.Add(time.Minute)); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("RenewUploadLease empty = %v", err)
	}
	if err := st.RenewUploadLease(ctx, "missing", "tok1", now, now.Add(time.Minute)); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("RenewUploadLease missing = %v", err)
	}
	if err := st.RenewUploadLease(ctx, "up1", "tok1", now.Add(10*time.Minute), now.Add(20*time.Minute)); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("RenewUploadLease expired = %v", err)
	}
	if err := st.RenewUploadLease(ctx, "up1", "wrong-tok", now.Add(time.Minute), now.Add(6*time.Minute)); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("RenewUploadLease wrong token = %v, want ErrStateConflict", err)
	}
	if err := st.CompleteUpload(ctx, "", "tok1", now, now.Add(time.Hour)); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("CompleteUpload empty = %v", err)
	}
	if err := st.CompleteUpload(ctx, "up1", "wrong-tok", now, now.Add(time.Hour)); !errors.Is(err, blob.ErrStateConflict) {
		t.Fatalf("CompleteUpload wrong token = %v, want ErrStateConflict", err)
	}
	if err := st.CompleteUpload(ctx, "up1", "tok1", now, now.Add(time.Hour)); err != nil {
		t.Fatalf("CompleteUpload = %v", err)
	}
	// Corrupt upload_lease_until parse error branch in scanObject.
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_blob_objects SET upload_lease_until = 'bad-lease' WHERE id = 'up1'")
	if _, _, err := st.Get(ctx, "up1", "uploads", "tu", "tenant", "tu"); err == nil {
		t.Fatal("expected parse error for bad upload_lease_until")
	}
	_, _ = res.Pool().ExecContext(ctx, "UPDATE pangolin_blob_objects SET upload_lease_until = NULL WHERE id = 'up1'")
	if _, err := st.Commit(ctx, "up1", "uploads", "tu", "tenant", "tu", now.Add(2*time.Minute)); err != nil {
		t.Fatalf("Commit up1 = %v", err)
	}

	// ClaimExpiredOrphan edge cases: missing ID, already-committed, not-yet-expired.
	if ok, err := st.ClaimExpiredOrphan(ctx, "no-such-id", now, now); err != nil || ok {
		t.Fatalf("ClaimExpiredOrphan missing = (%v, %v)", ok, err)
	}
	if ok, err := st.ClaimExpiredOrphan(ctx, "b1", now, now); err != nil || ok {
		t.Fatalf("ClaimExpiredOrphan non-staged = (%v, %v)", ok, err)
	}
	if ok, err := st.ClaimExpiredOrphan(ctx, "q3", now.Add(-time.Minute), now.Add(-time.Minute)); err != nil || ok {
		t.Fatalf("ClaimExpiredOrphan unexpired = (%v, %v)", ok, err)
	}

	// Exercise non-SQLite dialect SQL branches (SELECT ... FOR UPDATE in lockQuotaRowWith & zero-byte check).
	_, _ = pgSt.MarkDeleting(ctx, "q3", "qdocs", "tq", "tenant", "tq")
	_, _ = pgSt.MarkDeletingIfCommitted(ctx, "q3", "qdocs", "tq", "tenant", "tq")
	_, _ = pgSt.ClaimExpiredOrphan(ctx, "q3", now, now)
	qZeroPG := qZeroExact
	qZeroPG.ID = "qz-pg"
	_ = pgSt.ReserveAndInsertUploading(ctx, qZeroPG, 100)

	// Closed DB exercises withWriteTx Conn/BeginTx error paths cleanly.
	_ = res.Pool().Close()
	if err := st.ReserveAndInsertUploading(ctx, qObj1, 100); err == nil {
		t.Fatal("expected error on closed SQLite DB")
	}
	if err := pgSt.ReserveAndInsertUploading(ctx, qObj1, 100); err == nil {
		t.Fatal("expected error on closed non-SQLite DB")
	}
}

type blobCaptureRec struct {
	mu      sync.Mutex
	queries []string
	args    [][]driver.NamedValue
	txOpts  []driver.TxOptions
}

func (r *blobCaptureRec) record(q string, args []driver.NamedValue) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = append(r.queries, q)
	cp := make([]driver.NamedValue, len(args))
	copy(cp, args)
	r.args = append(r.args, cp)
}

func (r *blobCaptureRec) snapshot() ([]string, [][]driver.NamedValue, []driver.TxOptions) {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := append([]string(nil), r.queries...)
	a := append([][]driver.NamedValue(nil), r.args...)
	o := append([]driver.TxOptions(nil), r.txOpts...)
	return q, a, o
}

func (r *blobCaptureRec) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries = nil
	r.args = nil
	r.txOpts = nil
}

type blobCaptureConnector struct {
	rec     *blobCaptureRec
	execAff int64
	execErr error
}

func (c *blobCaptureConnector) Connect(context.Context) (driver.Conn, error) {
	return &blobCaptureConn{rec: c.rec, execAff: c.execAff, execErr: c.execErr}, nil
}
func (c *blobCaptureConnector) Driver() driver.Driver { return nil }

type blobCaptureConn struct {
	rec     *blobCaptureRec
	execAff int64
	execErr error
}

func (c *blobCaptureConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *blobCaptureConn) Close() error                        { return nil }
func (c *blobCaptureConn) Begin() (driver.Tx, error)           { return blobCaptureTx{}, nil }
func (c *blobCaptureConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.rec.mu.Lock()
	c.rec.txOpts = append(c.rec.txOpts, opts)
	c.rec.mu.Unlock()
	return blobCaptureTx{}, nil
}
func (c *blobCaptureConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.rec.record(query, args)
	if c.execErr != nil && strings.Contains(query, "set_config") {
		return nil, c.execErr
	}
	return driver.RowsAffected(c.execAff), nil
}
func (c *blobCaptureConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.rec.record(query, args)
	return &blobEmptyRows{}, nil
}

type blobCaptureTx struct{}

func (blobCaptureTx) Commit() error   { return nil }
func (blobCaptureTx) Rollback() error { return nil }

type blobEmptyRows struct{}

func (r *blobEmptyRows) Columns() []string         { return []string{"c1", "c2", "c3"} }
func (r *blobEmptyRows) Close() error              { return nil }
func (r *blobEmptyRows) Next([]driver.Value) error { return io.EOF }

type blobScopeProv struct{}

func (blobScopeProv) Kinds() []string { return []string{"tenant", "org.organization"} }
func (blobScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (blobScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

// P0-1 & P0-2: Verify PostgreSQL standalone withWriteTx/withReadTx issue
// transaction-local set_config when scope.Current(ctx) is present (and skip
// set_config for background worker calls without scope), and verify PG/MySQL
// RenewUploadLease fallback SELECT uses FOR UPDATE.
func TestAuditRound1PostgresRLSSetConfigAndLockingReads(t *testing.T) {
	rec := &blobCaptureRec{}
	db := sql.OpenDB(&blobCaptureConnector{rec: rec, execAff: 0})
	defer db.Close()

	pgSt, err := blobdb.NewStore(db, dbport.PostgresDialect)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t-rls", true
	}, blobScopeProv{})
	if err != nil {
		t.Fatal(err)
	}
	scopedCtx, err := sr.Bind(context.Background(), scope.ScopeRef{TenantID: "t-rls", Kind: "org.organization", ID: "org-9"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// 1. Standalone write (RenewUploadLease with aff=0) on PG sets transaction-local RLS scope AND runs SELECT ... FOR UPDATE!
	_ = pgSt.RenewUploadLease(scopedCtx, "up-rls", "tok-1", now, now.Add(time.Minute))
	qs, args, opts := rec.snapshot()
	if len(opts) != 1 || opts[0].ReadOnly {
		t.Fatalf("expected 1 read-write tx, got %+v", opts)
	}
	if len(qs) < 3 || !strings.Contains(qs[0], "set_config('pangolin.tenant_id'") || !strings.Contains(qs[0], "app.scope_id") {
		t.Fatalf("first query in PG withWriteTx MUST set RLS config, got %q", qs)
	}
	if len(args[0]) != 3 || args[0][0].Value != "t-rls" || args[0][1].Value != "org.organization" || args[0][2].Value != "org-9" {
		t.Fatalf("unexpected set_config args: %+v", args[0])
	}
	if !strings.Contains(qs[2], "FOR UPDATE") {
		t.Fatalf("PG RenewUploadLease fallback SELECT MUST include FOR UPDATE, got %q", qs[2])
	}

	// 2. Standalone reads (Get & Usage) on PG WITH scope open ReadOnly tx and set RLS config!
	rec.reset()
	_, _, _ = pgSt.Get(scopedCtx, "id1", "docs", "t-rls", "org.organization", "org-9")
	qs, _, opts = rec.snapshot()
	if len(opts) != 1 || !opts[0].ReadOnly {
		t.Fatalf("PG Get with scope expected 1 ReadOnly tx, got %+v", opts)
	}
	if len(qs) < 2 || !strings.Contains(qs[0], "set_config('app.tenant_id'") {
		t.Fatalf("PG Get missing set_config: %q", qs)
	}

	rec.reset()
	_, _ = pgSt.Usage(scopedCtx, "docs", "t-rls")
	qs, _, opts = rec.snapshot()
	if len(opts) != 1 || !opts[0].ReadOnly {
		t.Fatalf("PG Usage with scope expected 1 ReadOnly tx, got %+v", opts)
	}
	if len(qs) < 2 || !strings.Contains(qs[0], "set_config('app.tenant_id'") || !strings.Contains(qs[1], "pangolin_blob.tenant_usage") {
		t.Fatalf("PG Usage queries = %q", qs)
	}

	// 3. Worker call WITHOUT scope skips set_config cleanly!
	rec.reset()
	_ = pgSt.DeleteRecord(context.Background(), "id-worker")
	qs, _, _ = rec.snapshot()
	for _, q := range qs {
		if strings.Contains(q, "set_config") {
			t.Fatalf("unscoped worker call must NOT issue set_config, got %q", qs)
		}
	}

	// 4. Error from set_config aborts transaction cleanly in both withReadTx and withWriteTx.
	errDB := sql.OpenDB(&blobCaptureConnector{rec: &blobCaptureRec{}, execErr: errors.New("rls set_config failed")})
	defer errDB.Close()
	errPG, _ := blobdb.NewStore(errDB, dbport.PostgresDialect)
	if _, _, err := errPG.Get(scopedCtx, "id1", "docs", "t-rls", "org.organization", "org-9"); err == nil {
		t.Fatal("expected error when set_config fails in withReadTx")
	}
	if err := errPG.DeleteRecord(scopedCtx, "id1"); err == nil {
		t.Fatal("expected error when set_config fails in withWriteTx")
	}

	// 5. MySQL RenewUploadLease fallback SELECT also includes FOR UPDATE!
	rec.reset()
	mySt, _ := blobdb.NewStore(db, dbport.MySQLDialect)
	_ = mySt.RenewUploadLease(context.Background(), "up-my", "tok-1", now, now.Add(time.Minute))
	qs, _, _ = rec.snapshot()
	if len(qs) < 2 || !strings.Contains(qs[1], "FOR UPDATE") {
		t.Fatalf("MySQL RenewUploadLease fallback SELECT MUST include FOR UPDATE, got %q", qs)
	}
}
