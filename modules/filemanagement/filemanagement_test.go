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
}
