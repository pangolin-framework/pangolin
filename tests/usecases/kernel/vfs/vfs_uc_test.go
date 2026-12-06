package vfs_test

import (
	"errors"
	"io/fs"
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

func TestUC_VFS_01_LaterModuleOverridesSamePathEarlierInherited(t *testing.T) {
	baseFS := fstest.MapFS{
		"en.json":    {Data: []byte(`{"base":true}`)},
		"shared.txt": {Data: []byte("from-base")},
	}
	overrideFS := fstest.MapFS{
		"en.json":     {Data: []byte(`{"override":true}`)},
		"feature.txt": {Data: []byte("from-override")},
	}

	b := vfs.NewBuilder()
	_ = b.Mount("locales", baseFS)
	_ = b.Mount("locales", overrideFS)
	ov := b.Build()

	t.Run("happy-later-mount-overrides-same-path-and-inherits-unoverridden", func(t *testing.T) {
		enData, err := fs.ReadFile(ov, "locales/en.json")
		if err != nil || string(enData) != `{"override":true}` {
			t.Fatalf("en.json = (%q, %v), want override", string(enData), err)
		}
		sharedData, err := fs.ReadFile(ov, "locales/shared.txt")
		if err != nil || string(sharedData) != "from-base" {
			t.Fatalf("shared.txt = (%q, %v), want from-base", string(sharedData), err)
		}
		featData, err := fs.ReadFile(ov, "locales/feature.txt")
		if err != nil || string(featData) != "from-override" {
			t.Fatalf("feature.txt = (%q, %v), want from-override", string(featData), err)
		}
	})

	t.Run("negative-missing-file-returns-ErrNotExist", func(t *testing.T) {
		if _, err := fs.ReadFile(ov, "locales/missing.txt"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("missing file err = %v, want ErrNotExist", err)
		}
	})

	t.Run("boundary-empty-overlay-has-no-files", func(t *testing.T) {
		empty := vfs.NewBuilder().Build()
		if _, err := fs.ReadFile(empty, "locales/en.json"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("empty overlay err = %v, want ErrNotExist", err)
		}
	})
}
