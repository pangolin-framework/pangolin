package local_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/platform/blob/local"
)

func TestLocalProviderLifecycleAndErrors(t *testing.T) {
	if _, err := local.New(""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty root, got %v", err)
	}
	prov, err := local.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Bad keys & nil args (including "/" -> empty rel after path.Clean).
	for _, bad := range []string{"", "/", ".", "../x", "a/../b", "a\\b", "a//b", "a/./b", "a\x00b"} {
		if err := prov.Put(ctx, bad, bytes.NewBufferString("x"), 1, "text/plain"); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for key %q, got %v", bad, err)
		}
		if _, err := prov.Get(ctx, bad); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("expected ErrInvalid Get for key %q, got %v", bad, err)
		}
		if err := prov.Delete(ctx, bad); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("expected ErrInvalid Delete for key %q, got %v", bad, err)
		}
		if _, err := prov.Exists(ctx, bad); !errors.Is(err, blob.ErrInvalid) {
			t.Fatalf("expected ErrInvalid Exists for key %q, got %v", bad, err)
		}
	}

	// Put, Exists, Get, Delete.
	if err := prov.Put(ctx, "t1/docs/file.txt", bytes.NewBufferString("hello"), 5, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if ok, err := prov.Exists(ctx, "t1/docs/file.txt"); err != nil || !ok {
		t.Fatalf("Exists expected true: %v %v", ok, err)
	}
	rc, err := prov.Get(ctx, "t1/docs/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "hello" {
		t.Fatalf("expected hello, got %q", got)
	}
	if err := prov.Delete(ctx, "t1/docs/file.txt"); err != nil {
		t.Fatal(err)
	}
	if err := prov.Delete(ctx, "t1/docs/file.txt"); err != nil {
		t.Fatalf("delete missing should be idempotent: %v", err)
	}
	if _, err := prov.Get(ctx, "t1/docs/file.txt"); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if ok, err := prov.Exists(ctx, "t1/docs/file.txt"); err != nil || ok {
		t.Fatalf("expected Exists false, got %v %v", ok, err)
	}

	// Cancelled context.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := prov.Put(cancelled, "a/b", bytes.NewBufferString("x"), 1, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := prov.Get(cancelled, "a/b"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := prov.Delete(cancelled, "a/b"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := prov.Exists(cancelled, "a/b"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	// Nil context / nil reader & parent-is-file error paths.
	if err := prov.Put(nil, "a/b", bytes.NewBufferString("x"), 1, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if err := prov.Put(ctx, "a/b", nil, 1, ""); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := prov.Get(nil, "a/b"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if err := prov.Delete(nil, "a/b"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := prov.Exists(nil, "a/b"); !errors.Is(err, blob.ErrInvalid) {
		t.Fatal(err)
	}
	// Write a regular file at "blocked", then attempt Put under "blocked/child" -> MkdirAll fails.
	if err := prov.Put(ctx, "blocked", bytes.NewBufferString("x"), 1, ""); err != nil {
		t.Fatal(err)
	}
	if err := prov.Put(ctx, "blocked/child", bytes.NewBufferString("x"), 1, ""); err == nil {
		t.Fatal("expected error when parent path is a file")
	}
	// Reader error during Put cleans up temp file.
	if err := prov.Put(ctx, "errread/f", errReader{}, 1, ""); err == nil {
		t.Fatal("expected reader error")
	}
	// New under an existing file fails MkdirAll cleanly.
	blockingFile := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(blockingFile, []byte("x"), 0o600)
	if _, err := local.New(filepath.Join(blockingFile, "sub")); err == nil {
		t.Fatal("expected New error when parent is a file")
	}
	// Put onto an existing non-empty directory triggers Rename error and cleans up temp file.
	if err := prov.Put(ctx, "existingdir/nested.txt", bytes.NewBufferString("x"), 1, ""); err != nil {
		t.Fatal(err)
	}
	if err := prov.Put(ctx, "existingdir", bytes.NewBufferString("y"), 1, ""); err == nil {
		t.Fatal("expected Rename error when target is a non-empty directory")
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
