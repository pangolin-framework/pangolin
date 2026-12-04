package vfs_test

import (
	"errors"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func TestPGL011TypedNilAndBuilderIsolation(t *testing.T) {
	var typedNil *fstest.MapFS
	b := vfs.NewBuilder()
	if err := b.Mount("locales", typedNil); !errors.Is(err, vfs.ErrNilFS) {
		t.Fatalf("PGL-011 REPRODUCED: typed-nil fs.FS accepted by Mount (err=%v)", err)
	}

	// Mutating builder after Build must not affect sealed Overlay.
	if err := b.MountLayer("base", "cfg", fstest.MapFS{"app.txt": {Data: []byte("v1")}}); err != nil {
		t.Fatalf("MountLayer: %v", err)
	}
	ov := b.Build()
	if err := b.MountLayer("late", "cfg", fstest.MapFS{"app.txt": {Data: []byte("v2")}}); err != nil {
		t.Fatalf("late MountLayer: %v", err)
	}
	raw, err := ov.ReadFile("cfg/app.txt")
	if err != nil || string(raw) != "v1" {
		t.Fatalf("sealed overlay mutated after Build: raw=%q err=%v", raw, err)
	}

	// Layers() returns a defensive copy.
	layers := ov.Layers()
	layers[0].Layer = "mutated"
	if ov.Layers()[0].Layer != "base" {
		t.Fatalf("Overlay.Layers() leaked internal slice")
	}

	// Concurrent reads are race-free.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if data, err := ov.ReadFile("cfg/app.txt"); err != nil || string(data) != "v1" {
					t.Errorf("concurrent ReadFile: data=%q err=%v", data, err)
				}
				if entries, err := ov.ReadDir("cfg"); err != nil || len(entries) != 1 {
					t.Errorf("concurrent ReadDir: len=%d err=%v", len(entries), err)
				}
			}
		}()
	}
	wg.Wait()
}
