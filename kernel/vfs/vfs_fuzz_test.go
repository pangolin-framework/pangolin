package vfs_test

import (
	"errors"
	"io/fs"
	"math"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func FuzzOverlayPathAndReadDir(f *testing.F) {
	f.Add(".", 1)
	f.Add("cfg", math.MaxInt)
	f.Add("sub", 0)
	f.Add("sub/nested", -1)
	f.Add("sub/nested/leaf.txt", 2)
	f.Add(`a\b`, 1)
	f.Add("a\x00b", 1)
	f.Add("../escape", 1)
	f.Add("dir", math.MaxInt)
	f.Add("dir", math.MinInt)

	b := vfs.NewBuilder()
	_ = b.MountLayer("l1", "", fstest.MapFS{
		"cfg/old.txt": {Data: []byte("old")},
		"sub":         {Data: []byte("file-sub")},
		"dir/a.txt":   {Data: []byte("a")},
		"dir/b.txt":   {Data: []byte("b")},
	})
	_ = b.MountLayer("l2", "", fstest.MapFS{
		"cfg": {Data: []byte("shadow-file")},
	})
	_ = b.MountLayer("l3", "sub/nested", fstest.MapFS{
		"leaf.txt": {Data: []byte("leaf")},
	})
	ov := b.Build()

	f.Fuzz(func(t *testing.T, pathStr string, readDirN int) {
		hasForbidden := strings.ContainsAny(pathStr, "\\\x00") || !fs.ValidPath(pathStr)

		file, openErr := ov.Open(pathStr)
		if file != nil {
			if rdf, ok := file.(fs.ReadDirFile); ok {
				_, _ = rdf.ReadDir(1)
				_, _ = rdf.ReadDir(readDirN)
			}
			_ = file.Close()
		}
		info, statErr := ov.Stat(pathStr)
		_, readFileErr := ov.ReadFile(pathStr)
		_, readDirErr := ov.ReadDir(pathStr)
		_, readAllErr := ov.ReadAll(pathStr)

		if hasForbidden {
			if !errors.Is(openErr, fs.ErrInvalid) || !errors.Is(statErr, fs.ErrInvalid) ||
				!errors.Is(readFileErr, fs.ErrInvalid) || !errors.Is(readDirErr, fs.ErrInvalid) ||
				!errors.Is(readAllErr, fs.ErrInvalid) {
				t.Fatalf("forbidden path %q did not fail with fs.ErrInvalid: open=%v stat=%v readfile=%v readdir=%v readall=%v",
					pathStr, openErr, statErr, readFileErr, readDirErr, readAllErr)
			}
			return
		}
		if statErr == nil && !info.IsDir() && readDirErr == nil {
			t.Fatalf("path %q stat says regular file but ReadDir succeeded", pathStr)
		}
	})
}
