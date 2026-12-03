package datafilter_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
)

func BenchmarkDataFilterCloneAndIsEnabled(b *testing.B) {
	base := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		derived, err := datafilter.WithDisabled[domain.SoftDeleteEntity](base)
		if err != nil {
			b.Fatal(err)
		}
		if datafilter.IsEnabled[domain.SoftDeleteEntity](derived) {
			b.Fatal("expected disabled")
		}
	}
}

func BenchmarkDataFilterIsEnabledDefault(b *testing.B) {
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !datafilter.IsEnabled[domain.SoftDeleteEntity](ctx) {
			b.Fatal("expected enabled")
		}
	}
}
