package ambient_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

var (
	benchVarA = ambient.New[string]()
	benchVarB = ambient.New[int]()
)

func BenchmarkAmbientWriteAndRead(b *testing.B) {
	base := benchVarA.With(context.Background(), "tenant-1")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := benchVarB.With(base, i)
		v, ok := benchVarB.Current(ctx)
		if !ok || v != i {
			b.Fatalf("unexpected value: %d %v", v, ok)
		}
		if s, ok := benchVarA.Current(ctx); !ok || s != "tenant-1" {
			b.Fatalf("unexpected outer value: %q %v", s, ok)
		}
	}
}

func BenchmarkAmbientReadOnly(b *testing.B) {
	ctx := benchVarB.With(benchVarA.With(context.Background(), "tenant-1"), 42)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := benchVarA.Current(ctx); !ok {
			b.Fatal("missing var A")
		}
		if _, ok := benchVarB.Current(ctx); !ok {
			b.Fatal("missing var B")
		}
	}
}
