package vfs_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func TestOverlayPrecedenceAndOpenAll(t *testing.T) {
	baseFS := fstest.MapFS{
		"zh-Hant.json": {Data: []byte(`{"hello":"你好","save":"儲存"}`)},
		"base.txt":     {Data: []byte("base")},
	}
	appFS := fstest.MapFS{
		"zh-Hant.json": {Data: []byte(`{"save":"立即儲存","extra":"額外"}`)},
		"app.txt":      {Data: []byte("app")},
	}

	b := vfs.NewBuilder()
	if err := b.MountLayer("core", "locales", baseFS); err != nil {
		t.Fatalf("mount core: %v", err)
	}
	if err := b.MountLayer("bookstore", "locales", appFS); err != nil {
		t.Fatalf("mount bookstore: %v", err)
	}
	ov := b.Build()

	// Open / ReadFile returns highest-precedence layer.
	got, err := ov.ReadFile("locales/zh-Hant.json")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != `{"save":"立即儲存","extra":"額外"}` {
		t.Fatalf("unexpected override content: %s", string(got))
	}

	// OpenAll / ReadAll returns layers from base -> override for key-level merge.
	layers, err := ov.ReadAll("locales/zh-Hant.json")
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if len(layers) != 2 {
		t.Fatalf("expected 2 layers, got %d", len(layers))
	}
	if layers[0].Layer != "core" || layers[1].Layer != "bookstore" {
		t.Fatalf("unexpected layer order: %+v", layers)
	}

	merged := map[string]string{}
	for _, l := range layers {
		if err := json.Unmarshal(l.Data, &merged); err != nil {
			t.Fatalf("unmarshal %s: %v", l.Layer, err)
		}
	}
	if merged["hello"] != "你好" || merged["save"] != "立即儲存" || merged["extra"] != "額外" {
		t.Fatalf("unexpected merged keys: %+v", merged)
	}

	// Standard io/fs compliance suite.
	if err := fstest.TestFS(ov, "locales/zh-Hant.json", "locales/base.txt", "locales/app.txt"); err != nil {
		t.Fatalf("fstest.TestFS failed: %v", err)
	}
}

func TestBuildOrderedAndDevDirFSOverride(t *testing.T) {
	tmp := t.TempDir()
	overrideFile := filepath.Join(tmp, "templates", "welcome.txt")
	if err := os.MkdirAll(filepath.Dir(overrideFile), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(overrideFile, []byte("dev-override"), 0o644); err != nil {
		t.Fatalf("write override: %v", err)
	}

	ov, err := vfs.BuildOrdered(
		[]string{"mod.a", "mod.b"},
		map[string][]vfs.MountSpec{
			"mod.a": {{Prefix: "templates", FS: fstest.MapFS{"welcome.txt": {Data: []byte("a")}}}},
			"mod.b": {{Prefix: "templates", FS: fstest.MapFS{"welcome.txt": {Data: []byte("b")}}}},
		},
		vfs.MountSpec{Layer: "dev", Prefix: "", FS: os.DirFS(tmp)},
	)
	if err != nil {
		t.Fatalf("BuildOrdered: %v", err)
	}

	got, err := ov.ReadFile("templates/welcome.txt")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "dev-override" {
		t.Fatalf("expected dev-override, got %q", string(got))
	}

	all, err := ov.ReadAll("templates/welcome.txt")
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if len(all) != 3 || all[0].Layer != "mod.a" || all[1].Layer != "mod.b" || all[2].Layer != "dev" {
		t.Fatalf("unexpected ReadAll layers: %+v", all)
	}
}

func TestValidationAndErrors(t *testing.T) {
	b := vfs.NewBuilder()
	if err := b.Mount("locales", nil); !errors.Is(err, vfs.ErrNilFS) {
		t.Fatalf("expected ErrNilFS, got %v", err)
	}
	for _, bad := range []string{"../escape", "a/../b", `a\b`} {
		if err := b.Mount(bad, fstest.MapFS{}); !errors.Is(err, vfs.ErrInvalidPrefix) {
			t.Fatalf("expected ErrInvalidPrefix for %q, got %v", bad, err)
		}
	}
	ov := b.Build()
	if _, err := ov.Open("../secret"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("expected fs.ErrInvalid, got %v", err)
	}
	if _, err := ov.OpenAll("missing.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected fs.ErrNotExist, got %v", err)
	}
}

type failingFS struct{ err error }

func (f failingFS) Open(name string) (fs.File, error) { return nil, f.err }

func TestOverlayStatReadDirLayersAndEdgeCases(t *testing.T) {
	// Nil overlay guards.
	var nilOv *vfs.Overlay
	if nilOv.Layers() != nil {
		t.Fatalf("expected nil Layers on nil Overlay")
	}
	if _, err := nilOv.Open("a"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("nil Open: %v", err)
	}
	if _, err := nilOv.Stat("a"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("nil Stat: %v", err)
	}
	if _, err := nilOv.ReadDir("."); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("nil ReadDir: %v", err)
	}
	if _, err := nilOv.OpenAll("a"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("nil OpenAll: %v", err)
	}

	// BuildOrdered error propagation (module error & override error).
	if _, err := vfs.BuildOrdered([]string{"m1"}, map[string][]vfs.MountSpec{"m1": {{Prefix: "p", FS: nil}}}); !errors.Is(err, vfs.ErrNilFS) {
		t.Fatalf("BuildOrdered module nil FS: %v", err)
	}
	if _, err := vfs.BuildOrdered(nil, nil, vfs.MountSpec{Prefix: "p", FS: nil}); !errors.Is(err, vfs.ErrNilFS) {
		t.Fatalf("BuildOrdered override nil FS: %v", err)
	}

	// Multi-segment nested prefix + root mount + directory merging.
	b := vfs.NewBuilder()
	if err := b.MountLayer("root", "/", fstest.MapFS{
		"a/file.txt": {Data: []byte("root")},
		"top.txt":    {Data: []byte("top")},
	}); err != nil {
		t.Fatalf("mount root: %v", err)
	}
	if err := b.MountLayer("nested", "a/b/c", fstest.MapFS{
		"leaf.txt":  {Data: []byte("leaf")},
		"sub/d.txt": {Data: []byte("d")},
	}); err != nil {
		t.Fatalf("mount nested: %v", err)
	}
	ov := b.Build()

	layers := ov.Layers()
	if len(layers) != 2 || layers[0].Layer != "root" || layers[1].Prefix != "a/b/c" {
		t.Fatalf("unexpected Layers(): %+v", layers)
	}

	// Stat root, synthetic parent dir, exact mount point, real subdir, regular file, missing, invalid.
	for _, p := range []string{".", "a", "a/b", "a/b/c", "a/b/c/sub", "a/b/c/leaf.txt"} {
		info, err := ov.Stat(p)
		if err != nil {
			t.Fatalf("Stat(%q): %v", p, err)
		}
		_ = info.Sys()
		_ = info.ModTime()
		_ = info.Size()
		_ = info.Mode()
	}
	if _, err := ov.Stat("../bad"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("Stat invalid: %v", err)
	}
	if _, err := ov.Stat("does/not/exist"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat missing: %v", err)
	}

	// ReadFile invalid & directory error.
	if _, err := ov.ReadFile("../bad"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ReadFile invalid: %v", err)
	}
	if _, err := ov.ReadFile("a/b"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ReadFile dir: %v", err)
	}

	// ReadDir invalid, missing, synthetic nested parent, and mergedDirFile Read/ReadDir/Close.
	if _, err := ov.ReadDir("../bad"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("ReadDir invalid: %v", err)
	}
	if _, err := ov.ReadDir("nope"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadDir missing: %v", err)
	}
	entries, err := ov.ReadDir("a/b")
	if err != nil || len(entries) != 1 || entries[0].Name() != "c" {
		t.Fatalf("ReadDir(a/b): entries=%+v err=%v", entries, err)
	}
	f, err := ov.Open("a")
	if err != nil {
		t.Fatalf("Open(a): %v", err)
	}
	if _, err := f.Read(make([]byte, 8)); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("dir Read expected ErrInvalid, got %v", err)
	}
	rdf := f.(fs.ReadDirFile)
	if _, err := rdf.ReadDir(1); err != nil {
		t.Fatalf("ReadDir(1): %v", err)
	}
	_ = f.Close()
	if _, err := rdf.ReadDir(-1); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("closed ReadDir expected ErrClosed, got %v", err)
	}

	// OpenAll invalid & directory skipped -> ErrNotExist.
	if _, err := ov.OpenAll("../bad"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("OpenAll invalid: %v", err)
	}
	if _, err := ov.OpenAll("a/b/c/sub"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("OpenAll dir expected ErrNotExist, got %v", err)
	}

	// Underlying non-ErrNotExist error propagates cleanly in Open, Stat, OpenAll, ReadDir.
	boom := errors.New("boom")
	eb := vfs.NewBuilder()
	_ = eb.MountLayer("ok", "", fstest.MapFS{"x.txt": {Data: []byte("ok")}})
	_ = eb.MountLayer("bad", "", failingFS{err: boom})
	eov := eb.Build()
	if _, err := eov.Open("x.txt"); !errors.Is(err, boom) {
		t.Fatalf("Open boom: %v", err)
	}
	if _, err := eov.Stat("x.txt"); !errors.Is(err, boom) {
		t.Fatalf("Stat boom: %v", err)
	}
	if _, err := eov.OpenAll("x.txt"); !errors.Is(err, boom) {
		t.Fatalf("OpenAll boom: %v", err)
	}
	if _, err := eov.ReadDir("sub"); !errors.Is(err, boom) {
		t.Fatalf("ReadDir boom: %v", err)
	}
}
