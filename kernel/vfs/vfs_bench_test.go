package vfs_test

import (
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func buildBenchOverlay(b *testing.B) *vfs.Overlay {
	b.Helper()
	builder := vfs.NewBuilder()
	_ = builder.MountLayer("base", "locales", fstest.MapFS{
		"en.json":      {Data: []byte(`{"hello":"Hello"}`)},
		"zh-Hant.json": {Data: []byte(`{"hello":"你好"}`)},
		"ja-JP.json":   {Data: []byte(`{"hello":"こんにちは"}`)},
	})
	_ = builder.MountLayer("app", "locales", fstest.MapFS{
		"zh-Hant.json": {Data: []byte(`{"hello":"哈囉","extra":"1"}`)},
	})
	return builder.Build()
}

func BenchmarkVFSOpen(b *testing.B) {
	ov := buildBenchOverlay(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f, err := ov.Open("locales/zh-Hant.json")
		if err != nil {
			b.Fatal(err)
		}
		_ = f.Close()
	}
}

func BenchmarkVFSReadDir(b *testing.B) {
	ov := buildBenchOverlay(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entries, err := ov.ReadDir("locales")
		if err != nil || len(entries) != 3 {
			b.Fatalf("ReadDir: len=%d err=%v", len(entries), err)
		}
	}
}

func FuzzVFSPathLookup(f *testing.F) {
	f.Add("locales/zh-Hant.json")
	f.Add("../etc/passwd")
	f.Add("")
	f.Add(".")
	f.Add("locales\\zh-Hant.json")
	f.Add("locales/missing")

	builder := vfs.NewBuilder()
	_ = builder.MountLayer("base", "locales", fstest.MapFS{
		"zh-Hant.json": {Data: []byte(`{"hello":"你好"}`)},
	})
	ov := builder.Build()

	f.Fuzz(func(t *testing.T, p string) {
		if file, err := ov.Open(p); err == nil {
			_ = file.Close()
		}
		_, _ = ov.Stat(p)
		_, _ = ov.ReadDir(p)
	})
}
