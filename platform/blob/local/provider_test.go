package local_test

import (
	"bytes"
	"context"
	"errors"
	"io"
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

	// Bad keys & nil args.
	for _, bad := range []string{"", "../x", "a/../b", "a\\b", "a//b", "a/./b", "a\x00b"} {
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
}
