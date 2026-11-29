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
