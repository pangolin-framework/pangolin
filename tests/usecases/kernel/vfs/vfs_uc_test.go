package vfs_test

import (
	"errors"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func TestUC_VFS_02_PathTraversalAndInvalidPrefixRejected(t *testing.T) {
	memFS := fstest.MapFS{
		"hello.txt": {Data: []byte("world")},
	}

	t.Run("happy-clean-mount-and-read", func(t *testing.T) {
		b := vfs.NewBuilder()
		if err := b.Mount("locales", memFS); err != nil {
			t.Fatalf("Mount(locales): %v", err)
		}
		ov := b.Build()
		got, err := ov.ReadFile("locales/hello.txt")
		if err != nil || string(got) != "world" {
			t.Fatalf("ReadFile = (%q, %v), want (world, nil)", string(got), err)
		}
	})

	t.Run("negative-traversal-and-invalid-prefixes-rejected", func(t *testing.T) {
		badPrefixes := []string{
			"../etc",
			"locales/../../secret",
			"double//slash",
			"a/./b",
			"a\\b",
			"bad\x00prefix",
		}
		for _, prefix := range badPrefixes {
			b := vfs.NewBuilder()
			err := b.Mount(prefix, memFS)
			if !errors.Is(err, vfs.ErrInvalidPrefix) {
				t.Fatalf("Mount(%q) err = %v, want ErrInvalidPrefix", prefix, err)
			}
		}

		// Open / ReadFile with traversal path must also be rejected.
		b := vfs.NewBuilder()
		_ = b.Mount("locales", memFS)
		ov := b.Build()
		for _, badPath := range []string{"../etc/passwd", "locales/../hello.txt", "/locales/hello.txt"} {
			if _, err := ov.ReadFile(badPath); err == nil {
				t.Fatalf("ReadFile(%q) unexpectedly succeeded", badPath)
			}
		}
	})

	t.Run("boundary-nil-fs-rejected", func(t *testing.T) {
		b := vfs.NewBuilder()
		if err := b.Mount("locales", nil); !errors.Is(err, vfs.ErrNilFS) {
			t.Fatalf("Mount(nil) err = %v, want ErrNilFS", err)
		}
	})
}
