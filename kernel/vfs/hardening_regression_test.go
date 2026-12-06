package vfs_test

import (
	"errors"
	"io"
	"io/fs"
	"math"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func TestOverlayReadDirPrecedenceShadowing(t *testing.T) {
	t.Run("higher-precedence regular file shadows lower directory", func(t *testing.T) {
		b := vfs.NewBuilder()
		if err := b.MountLayer("base", "", fstest.MapFS{
			"cfg/a.txt": {Data: []byte("a")},
			"cfg/b.txt": {Data: []byte("b")},
		}); err != nil {
			t.Fatal(err)
		}
		if err := b.MountLayer("override", "", fstest.MapFS{
			"cfg": {Data: []byte("regular-file")},
		}); err != nil {
			t.Fatal(err)
		}
		ov := b.Build()

		info, err := ov.Stat("cfg")
		if err != nil || info.IsDir() {
			t.Fatalf("Stat(cfg) = info=%v err=%v, want regular file", info, err)
		}
		raw, err := ov.ReadFile("cfg")
		if err != nil || string(raw) != "regular-file" {
			t.Fatalf("ReadFile(cfg) = %q, %v", raw, err)
		}
		if entries, err := ov.ReadDir("cfg"); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("ReadDir(cfg) shadowed by file = entries=%+v err=%v, want fs.ErrInvalid", entries, err)
		}
	})

	t.Run("three-layer dir then file then dir drops shadowed lower entries", func(t *testing.T) {
		b := vfs.NewBuilder()
		if err := b.MountLayer("l1", "", fstest.MapFS{
			"cfg/old.txt": {Data: []byte("old")},
		}); err != nil {
			t.Fatal(err)
		}
		if err := b.MountLayer("l2", "", fstest.MapFS{
			"cfg": {Data: []byte("shadow-file")},
		}); err != nil {
			t.Fatal(err)
		}
		if err := b.MountLayer("l3", "", fstest.MapFS{
			"cfg/new.txt": {Data: []byte("new")},
		}); err != nil {
			t.Fatal(err)
		}
		ov := b.Build()

		entries, err := ov.ReadDir("cfg")
		if err != nil {
			t.Fatalf("ReadDir(cfg): %v", err)
		}
		if len(entries) != 1 || entries[0].Name() != "new.txt" {
			t.Fatalf("ReadDir(cfg) leaked shadowed entries: %+v", entries)
		}
	})

	t.Run("higher-precedence prefix mount overwrites lower regular file entry", func(t *testing.T) {
		b := vfs.NewBuilder()
		if err := b.MountLayer("base", "", fstest.MapFS{
			"sub":     {Data: []byte("regular-sub")},
			"locales": {Data: []byte("regular-locales")},
		}); err != nil {
			t.Fatal(err)
		}
		if err := b.MountLayer("nested-mount", "sub/nested", fstest.MapFS{
			"leaf.txt": {Data: []byte("leaf")},
		}); err != nil {
			t.Fatal(err)
		}
		if err := b.MountLayer("exact-mount", "locales", fstest.MapFS{
			"en.json": {Data: []byte("{}")},
		}); err != nil {
			t.Fatal(err)
		}
		ov := b.Build()

		rootEntries, err := ov.ReadDir(".")
		if err != nil {
			t.Fatalf("ReadDir(.): %v", err)
		}
		byName := map[string]fs.DirEntry{}
		for _, e := range rootEntries {
			byName[e.Name()] = e
		}
		if e := byName["sub"]; e == nil || !e.IsDir() {
			t.Fatalf("root entry sub should be directory, got %+v", e)
		}
		if e := byName["locales"]; e == nil || !e.IsDir() {
			t.Fatalf("root entry locales should be directory, got %+v", e)
		}
		subEntries, err := ov.ReadDir("sub")
		if err != nil || len(subEntries) != 1 || subEntries[0].Name() != "nested" || !subEntries[0].IsDir() {
			t.Fatalf("ReadDir(sub) = %+v, %v", subEntries, err)
		}
		locEntries, err := ov.ReadDir("locales")
		if err != nil || len(locEntries) != 1 || locEntries[0].Name() != "en.json" {
			t.Fatalf("ReadDir(locales) = %+v, %v", locEntries, err)
		}
	})
}

func TestMergedDirFileReadDirIntegerOverflow(t *testing.T) {
	b := vfs.NewBuilder()
	if err := b.MountLayer("base", "", fstest.MapFS{
		"dir/a.txt": {Data: []byte("a")},
		"dir/b.txt": {Data: []byte("b")},
		"dir/c.txt": {Data: []byte("c")},
	}); err != nil {
		t.Fatal(err)
	}
	ov := b.Build()

	f, err := ov.Open("dir")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rdf := f.(fs.ReadDirFile)

	first, err := rdf.ReadDir(1)
	if err != nil || len(first) != 1 || first[0].Name() != "a.txt" {
		t.Fatalf("first ReadDir(1) = %+v, %v", first, err)
	}
	// With offset == 1, offset + math.MaxInt would overflow signed int without remaining-count clamping.
	rest, err := rdf.ReadDir(math.MaxInt)
	if err != nil || len(rest) != 2 || rest[0].Name() != "b.txt" || rest[1].Name() != "c.txt" {
		t.Fatalf("ReadDir(math.MaxInt) = %+v, %v", rest, err)
	}
	if more, err := rdf.ReadDir(1); !errors.Is(err, io.EOF) || len(more) != 0 {
		t.Fatalf("ReadDir after EOF = %+v, %v", more, err)
	}
}

func TestOverlayRejectsBackslashAndNUL(t *testing.T) {
	b := vfs.NewBuilder()
	for _, badPrefix := range []string{"a\x00b", "\x00", " \x00 ", `a\b`, "a/b\x00", `a/b\c`} {
		if err := b.Mount(badPrefix, fstest.MapFS{}); !errors.Is(err, vfs.ErrInvalidPrefix) {
			t.Fatalf("Mount(%q) = %v, want ErrInvalidPrefix", badPrefix, err)
		}
	}
	if err := b.MountLayer("base", "", fstest.MapFS{
		"ok.txt":   {Data: []byte("ok")},
		`a\b`:      {Data: []byte("backslash")},
		"a\x00b":   {Data: []byte("nul")},
		"sub/x.go": {Data: []byte("x")},
	}); err != nil {
		t.Fatal(err)
	}
	ov := b.Build()

	for _, bad := range []string{`a\b`, "a\x00b", `\`, "\x00", `sub\x.go`, "sub/\x00x.go"} {
		if _, err := ov.Open(bad); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("Open(%q) = %v, want fs.ErrInvalid", bad, err)
		}
		if _, err := ov.Stat(bad); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("Stat(%q) = %v, want fs.ErrInvalid", bad, err)
		}
		if _, err := ov.ReadFile(bad); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("ReadFile(%q) = %v, want fs.ErrInvalid", bad, err)
		}
		if _, err := ov.ReadDir(bad); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("ReadDir(%q) = %v, want fs.ErrInvalid", bad, err)
		}
		if _, err := ov.OpenAll(bad); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("OpenAll(%q) = %v, want fs.ErrInvalid", bad, err)
		}
		if _, err := ov.ReadAll(bad); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("ReadAll(%q) = %v, want fs.ErrInvalid", bad, err)
		}
	}
}

func TestOverlayConcurrencyOnShadowedLayers(t *testing.T) {
	b := vfs.NewBuilder()
	_ = b.MountLayer("l1", "", fstest.MapFS{
		"cfg/old.txt": {Data: []byte("old")},
		"sub":         {Data: []byte("file-sub")},
	})
	_ = b.MountLayer("l2", "", fstest.MapFS{
		"cfg": {Data: []byte("file-cfg")},
	})
	_ = b.MountLayer("l3", "sub/nested", fstest.MapFS{
		"leaf.txt": {Data: []byte("leaf")},
	})
	ov := b.Build()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if _, err := ov.ReadDir("cfg"); !errors.Is(err, fs.ErrInvalid) {
					t.Errorf("concurrent ReadDir(cfg) = %v", err)
				}
				if raw, err := ov.ReadFile("cfg"); err != nil || string(raw) != "file-cfg" {
					t.Errorf("concurrent ReadFile(cfg) = %q, %v", raw, err)
				}
				if entries, err := ov.ReadDir("sub"); err != nil || len(entries) != 1 || entries[0].Name() != "nested" {
					t.Errorf("concurrent ReadDir(sub) = %+v, %v", entries, err)
				}
			}
		}()
	}
	wg.Wait()
}
