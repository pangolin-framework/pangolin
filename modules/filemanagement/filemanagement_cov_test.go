package filemanagement_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	fm "github.com/pangolin-framework/pangolin/modules/filemanagement"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubFMStore struct {
	entries map[string]fm.Entry
	failRes bool
}

func (s *stubFMStore) CreateDirectory(_ context.Context, e fm.Entry) error {
	s.entries[e.ID] = e
	return nil
}
func (s *stubFMStore) GetEntry(_ context.Context, id string) (fm.Entry, bool, error) {
	e, ok := s.entries[id]
	return e, ok, nil
}
func (s *stubFMStore) ListChildren(context.Context, string) ([]fm.Entry, error) { return nil, nil }
func (s *stubFMStore) FindActiveByName(context.Context, string, string) (fm.Entry, bool, error) {
	return fm.Entry{}, false, nil
}
func (s *stubFMStore) ReserveUpload(_ context.Context, e fm.Entry, _ fm.Reservation, _ int64) error {
	if s.failRes {
		return fm.ErrQuotaExceeded
	}
	s.entries[e.ID] = e
	return nil
}
func (s *stubFMStore) FinalizeUpload(_ context.Context, id, _ string, size int64, sha, ct string, _ fm.ConflictPolicy, now time.Time) (fm.Entry, string, error) {
	e := s.entries[id]
	e.SizeBytes, e.SHA256, e.ContentType, e.State, e.UpdatedAt = size, sha, ct, fm.StateReady, now
	s.entries[id] = e
	return e, "old-key", nil
}
func (s *stubFMStore) FailUpload(_ context.Context, id, _ string, _ time.Time) error {
	delete(s.entries, id)
	return nil
}
func (s *stubFMStore) MoveEntry(_ context.Context, id, parent, name string, _ time.Time) (fm.Entry, error) {
	e := s.entries[id]
	e.ParentID, e.Name = parent, name
	s.entries[id] = e
	return e, nil
}
func (s *stubFMStore) SoftDeleteSubtree(context.Context, string, time.Time) (int64, error) {
	return 1, nil
}
func (s *stubFMStore) ListTrash(context.Context, bool) ([]fm.Entry, error) { return nil, nil }
func (s *stubFMStore) RestoreBatch(context.Context, time.Time, time.Time) (int64, error) {
	return 1, nil
}

func TestFileManagementServiceCoverage(t *testing.T) {
	var coded interface {
		Code() string
		HTTPStatus() int
	}
	if !errors.As(fm.ErrQuotaExceeded, &coded) || coded.HTTPStatus() != http.StatusForbidden || coded.Code() == "" || fm.ErrQuotaExceeded.Error() == "" {
		t.Fatal("ErrQuotaExceeded contract mismatch")
	}
	if _, err := fm.NewService(nil, nil, nil); !errors.Is(err, fm.ErrInvalid) {
		t.Fatal(err)
	}
	if err := (fm.MagicHeaderValidator{}).Validate(context.Background(), "image/png", []byte("not-a-png"), "k"); !errors.Is(err, fm.ErrScanRejected) {
		t.Fatalf("MIME mismatch = %v", err)
	}
	if err := (fm.MagicHeaderValidator{}).Validate(context.Background(), "text/plain", nil, "k"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "fm_cov.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	st := &stubFMStore{entries: map[string]fm.Entry{}}
	blobs := blob.NewMemoryProvider()
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	svc, err := fm.NewService(st, blobs, mgr, fm.WithClock(clk), fm.WithQuotaLimitFunc(func(context.Context) (int64, error) { return 1000, nil }), fm.WithContentValidator(fm.MagicHeaderValidator{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateDirectory(aCtx, "", "../bad"); !errors.Is(err, fm.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.CreateDirectory(aCtx, "", "docs"); err != nil {
		t.Fatal(err)
	}
	// Upload inside active UOW rejected with ErrTxForbidden.
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, uErr := svc.Upload(uCtx, fm.UploadRequest{Name: "a.txt", ExpectedMaxSize: 10, Reader: strings.NewReader("hi")})
		return uErr
	}); !errors.Is(err, fm.ErrTxForbidden) {
		t.Fatalf("Upload inside TX = %v", err)
	}
	// Oversized upload fails & cleans up.
	if _, err := svc.Upload(aCtx, fm.UploadRequest{Name: "big.txt", ContentType: "text/plain", ExpectedMaxSize: 3, Reader: strings.NewReader("123456")}); !errors.Is(err, fm.ErrTooLarge) {
		t.Fatalf("oversized Upload = %v", err)
	}
	// Bad MIME magic header fails & cleans up.
	if _, err := svc.Upload(aCtx, fm.UploadRequest{Name: "bad.png", ContentType: "image/png", ExpectedMaxSize: 20, Reader: strings.NewReader("plain text")}); !errors.Is(err, fm.ErrScanRejected) {
		t.Fatalf("bad MIME Upload = %v", err)
	}
	// Happy upload + Open + Move + DeleteSoft + ListTrash + RestoreBatch.
	e, err := svc.Upload(aCtx, fm.UploadRequest{Name: "ok.txt", ContentType: "text/plain", ExpectedMaxSize: 10, Reader: bytes.NewBufferString("hello")})
	if err != nil {
		t.Fatal(err)
	}
	_, rc, err := svc.Open(aCtx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "hello" {
		t.Fatalf("Open content = %q", data)
	}
	if _, _, err := svc.Open(aCtx, "missing"); !errors.Is(err, fm.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.Move(aCtx, e.ID, "", "renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteSoft(aCtx, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListTrash(aCtx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RestoreBatch(aCtx, clk.Now()); err != nil {
		t.Fatal(err)
	}
}
