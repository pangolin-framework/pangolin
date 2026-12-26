package filemanagement_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	fmdb "github.com/pangolin-framework/pangolin/modules/filemanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestFileManagementQuotaUploadMoveTrashAndRestore(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "fm.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"fm": fmdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960008, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "fm", Directory: "fm"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := fmdb.NewStore(db, dbport.SQLiteDialect)
	memBlob := blob.NewMemoryProvider()
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	svc, err := fm.NewService(store, memBlob, mgr,
		fm.WithClock(clk),
		fm.WithQuotaLimitFunc(func(context.Context) (int64, error) { return 20, nil }),
	)
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

	dir, err := svc.CreateDirectory(aCtx, "", "Docs")
	if err != nil {
		t.Fatal(err)
	}
	// Quota exceeded returns 403 QUOTA_EXCEEDED (not 429).
	if _, err := svc.Upload(aCtx, fm.UploadRequest{ParentID: dir.ID, Name: "huge.txt", ExpectedMaxSize: 50, Reader: bytes.NewReader([]byte("x"))}); !errors.Is(err, fm.ErrQuotaExceeded) {
		t.Fatalf("over quota = %v, want ErrQuotaExceeded", err)
	}
	// Spoofed MIME rejected cleanly and reservation released.
	if _, err := svc.Upload(aCtx, fm.UploadRequest{ParentID: dir.ID, Name: "fake.png", ContentType: "image/png", ExpectedMaxSize: 10, Reader: bytes.NewReader([]byte("plain text"))}); !errors.Is(err, fm.ErrScanRejected) {
		t.Fatalf("spoofed png = %v, want ErrScanRejected", err)
	}
	// Valid upload succeeds.
	f, err := svc.Upload(aCtx, fm.UploadRequest{ParentID: dir.ID, Name: "note.txt", ContentType: "text/plain", ExpectedMaxSize: 10, Reader: bytes.NewReader([]byte("hello"))})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	// Open returns content.
	_, rc, err := svc.Open(aCtx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != "hello" {
		t.Fatalf("body = %q", body)
	}
	// Case-insensitive conflict enforced.
	if _, err := svc.Upload(aCtx, fm.UploadRequest{ParentID: dir.ID, Name: "NOTE.TXT", ContentType: "text/plain", ExpectedMaxSize: 5, Reader: bytes.NewReader([]byte("hi"))}); !errors.Is(err, fm.ErrConflict) {
		t.Fatalf("case-insensitive conflict = %v, want ErrConflict", err)
	}
	// Upload inside active UOW is forbidden.
	err = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, uErr := svc.Upload(txCtx, fm.UploadRequest{Name: "bad.txt", ExpectedMaxSize: 5, Reader: bytes.NewReader([]byte("hi"))})
		return uErr
	})
	if !errors.Is(err, fm.ErrTxForbidden) {
		t.Fatalf("upload inside UOW = %v, want ErrTxForbidden", err)
	}
	// Trash rootsOnly collapses subtree; RestoreBatch brings both back.
	n, err := svc.DeleteSoft(aCtx, dir.ID)
	if err != nil || n != 2 {
		t.Fatalf("DeleteSoft = (%d, %v), want 2", n, err)
	}
	roots, err := svc.ListTrash(aCtx, true)
	if err != nil || len(roots) != 1 || roots[0].ID != dir.ID {
		t.Fatalf("ListTrash(rootsOnly) = (%+v, %v)", roots, err)
	}
	restored, err := svc.RestoreBatch(aCtx, clk.Now())
	if err != nil || restored != 2 {
		t.Fatalf("RestoreBatch = (%d, %v), want 2", restored, err)
	}

	// VisibilityFilter hides parent and descendants.
	hiddenSvc, err := fm.NewService(store, memBlob, mgr,
		fm.WithClock(clk),
		fm.WithVisibilityFilter(func(_ context.Context, e fm.Entry) bool { return e.ID != dir.ID }),
	)
	if err != nil {
		t.Fatal(err)
	}
	if rootVis, err := hiddenSvc.ListVisibleChildren(aCtx, ""); err != nil || len(rootVis) != 0 {
		t.Fatalf("hidden root ListVisibleChildren = (%+v, %v)", rootVis, err)
	}
	if childVis, err := hiddenSvc.ListVisibleChildren(aCtx, dir.ID); err != nil || len(childVis) != 0 {
		t.Fatalf("child under hidden parent = (%+v, %v)", childVis, err)
	}
	if allVis, err := svc.ListVisibleChildren(aCtx, dir.ID); err != nil || len(allVis) != 1 {
		t.Fatalf("visible child = (%+v, %v)", allVis, err)
	}

	// RunCleanup rejects active UOW and negative retention.
	if _, err := svc.RunCleanup(aCtx, -time.Second); !errors.Is(err, fm.ErrInvalid) {
		t.Fatalf("negative retention = %v", err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, cErr := svc.RunCleanup(txCtx, time.Hour)
		return cErr
	}); !errors.Is(err, fm.ErrTxForbidden) {
		t.Fatalf("cleanup in UOW = %v, want ErrTxForbidden", err)
	}

	// Seed expired active reservation and delete subtree into trash, then run cleanup.
	if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_filemanagement_entries (id, tenant_id, scope_kind, scope_id, kind, parent_id, name, normalized_name, active_name_key, storage_key, content_type, size_bytes, sha256, state, created_by, version, created_at, updated_at) VALUES ('f-exp','t-alpha','tenant','t-alpha','file',NULL,'exp.bin','exp.bin',NULL,'fm/exp','application/octet-stream',0,'','pending','alice',1,'2026-12-24T00:00:00Z','2026-12-24T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO pangolin_filemanagement_reservations (id, tenant_id, scope_kind, scope_id, entry_id, reserved_bytes, principal_id, state, expires_at, created_at) VALUES ('r-exp','t-alpha','tenant','t-alpha','f-exp',5,'alice','active','2026-12-24T01:00:00Z','2026-12-24T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE pangolin_filemanagement_quotas SET reserved_bytes = 5 WHERE tenant_id='t-alpha'`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteSoft(aCtx, dir.ID); err != nil {
		t.Fatal(err)
	}
	clk.Advance(48 * time.Hour)
	rep, err := svc.RunCleanup(aCtx, 24*time.Hour)
	if err != nil || rep.ReservationsReleased != 1 || rep.TrashPurged != 2 || rep.BlobsDeleted != 1 {
		t.Fatalf("RunCleanup = (%+v, %v), want released=1 purged=2 blobs=1", rep, err)
	}
	var used, reserved int64
	if err := db.QueryRowContext(ctx, `SELECT used_bytes, reserved_bytes FROM pangolin_filemanagement_quotas WHERE tenant_id='t-alpha'`).Scan(&used, &reserved); err != nil || used != 0 || reserved != 0 {
		t.Fatalf("post-cleanup quota = (%d, %d, %v), want (0, 0)", used, reserved, err)
	}
	if _, err := memBlob.Get(ctx, f.StorageKey); err == nil {
		t.Fatal("expected physical blob deleted after cleanup")
	}

	// Additional edge-case coverage for ListVisibleChildren, RunCleanup, Move, Open, Upload.
	if _, err := fm.NewService(nil, memBlob, mgr); !errors.Is(err, fm.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.ListVisibleChildren(aCtx, "missing-dir"); err != nil {
		t.Fatalf("missing ancestor = %v", err)
	}
	if rootChildren, err := svc.ListVisibleChildren(aCtx, ""); err != nil || len(rootChildren) != 0 {
		t.Fatalf("empty root = (%+v, %v)", rootChildren, err)
	}
	d2, err := svc.CreateDirectory(aCtx, "", "MoveSrc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Move(aCtx, "", "", "x"); !errors.Is(err, fm.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Move(aCtx, d2.ID, "", "MoveDst"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Open(aCtx, d2.ID); !errors.Is(err, fm.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.Upload(aCtx, fm.UploadRequest{Name: "too-big.txt", ExpectedMaxSize: 3, Reader: bytes.NewReader([]byte("12345"))}); !errors.Is(err, fm.ErrTooLarge) {
		t.Fatal(err)
	}
	if _, err := svc.Upload(aCtx, fm.UploadRequest{Name: "dup.txt", ExpectedMaxSize: 5, Reader: bytes.NewReader([]byte("ab"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(aCtx, fm.UploadRequest{Name: "dup.txt", ConflictPolicy: fm.ConflictOverwrite, ExpectedMaxSize: 5, Reader: bytes.NewReader([]byte("cd"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(aCtx, fm.UploadRequest{Name: "dup.txt", ConflictPolicy: fm.ConflictAutoRename, ExpectedMaxSize: 5, Reader: bytes.NewReader([]byte("ef"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(aCtx, fm.UploadRequest{Name: "../bad", ExpectedMaxSize: 5, Reader: bytes.NewReader([]byte("x"))}); !errors.Is(err, fm.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Upload(aCtx, fm.UploadRequest{Name: "ok.txt", ExpectedMaxSize: 5, Reader: bytes.NewReader([]byte("x"))}); err != nil {
		t.Fatal(err)
	}
	errQuotaSvc, _ := fm.NewService(store, memBlob, mgr, fm.WithQuotaLimitFunc(func(context.Context) (int64, error) { return 0, errors.New("quota boom") }))
	if _, err := errQuotaSvc.Upload(aCtx, fm.UploadRequest{Name: "q.txt", ExpectedMaxSize: 2, Reader: bytes.NewReader([]byte("x"))}); err == nil {
		t.Fatal("expected quotaFn error")
	}
	// RunCleanup with nil ctx and non-CleanupStore fake store.
	if _, err := svc.RunCleanup(nil, time.Hour); !errors.Is(err, fm.ErrInvalid) { //nolint:staticcheck // testing nil context rejection
		t.Fatal(err)
	}
	plainSvc, _ := fm.NewService(plainFMStore{store}, memBlob, mgr, fm.WithClock(clk))
	if _, err := plainSvc.RunCleanup(aCtx, time.Hour); !errors.Is(err, fm.ErrInvalid) {
		t.Fatal(err)
	}
}

type plainFMStore struct{ fm.Store }
