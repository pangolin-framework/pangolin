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

func TestUC_VFS_03_NotExistAndStableWalkDirOrder(t *testing.T) {
	baseFS := fstest.MapFS{
		"z.txt":     {Data: []byte("base-z")},
		"sub/b.txt": {Data: []byte("base-b")},
		"a.txt":     {Data: []byte("base-a")},
	}
	overrideFS := fstest.MapFS{
		"sub/a.txt": {Data: []byte("over-sub-a")},
		"m.txt":     {Data: []byte("over-m")},
		"a.txt":     {Data: []byte("over-a")},
	}

	b := vfs.NewBuilder()
	if err := b.Mount("assets", baseFS); err != nil {
		t.Fatalf("Mount base: %v", err)
	}
	if err := b.Mount("assets", overrideFS); err != nil {
		t.Fatalf("Mount override: %v", err)
	}
	ov := b.Build()

	collect := func(t *testing.T) []string {
		t.Helper()
		var paths []string
		err := fs.WalkDir(ov, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			paths = append(paths, p)
			return nil
		})
		if err != nil {
			t.Fatalf("WalkDir: %v", err)
		}
		return paths
	}

	t.Run("happy-walkdir-merged-view-order-is-stable-and-deterministic", func(t *testing.T) {
		first := collect(t)
		for i := 0; i < 5; i++ {
			next := collect(t)
			if len(next) != len(first) {
				t.Fatalf("WalkDir len changed: %v vs %v", next, first)
			}
			for j := range first {
				if next[j] != first[j] {
					t.Fatalf("WalkDir order drifted at %d: %v vs %v", j, next, first)
				}
			}
		}
		// Must be strictly sorted lexicographically and deduplicate overridden a.txt.
		want := []string{".", "assets", "assets/a.txt", "assets/m.txt", "assets/sub", "assets/sub/a.txt", "assets/sub/b.txt", "assets/z.txt"}
		if len(first) != len(want) {
			t.Fatalf("WalkDir entries = %v, want %v", first, want)
		}
		for i := range want {
			if first[i] != want[i] {
				t.Fatalf("WalkDir[%d] = %q, want %q (full=%v)", i, first[i], want[i], first)
			}
		}
	})

	t.Run("negative-missing-open-stat-and-walkdir-return-ErrNotExist", func(t *testing.T) {
		if _, err := ov.Open("assets/does-not-exist.txt"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Open missing err = %v, want fs.ErrNotExist", err)
		}
		if _, err := fs.Stat(ov, "unknown/file.txt"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Stat missing err = %v, want fs.ErrNotExist", err)
		}
		err := fs.WalkDir(ov, "missing-root", func(_ string, _ fs.DirEntry, err error) error { return err })
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("WalkDir missing err = %v, want fs.ErrNotExist", err)
		}
	})

	t.Run("boundary-readall-preserves-base-to-override-layer-order", func(t *testing.T) {
		layers, err := ov.ReadAll("assets/a.txt")
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if len(layers) != 2 || string(layers[0].Data) != "base-a" || string(layers[1].Data) != "over-a" {
			t.Fatalf("ReadAll layers = %+v", layers)
		}
	})
}
