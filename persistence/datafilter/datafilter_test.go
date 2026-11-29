package datafilter_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/datafilter"
)

func TestSoftDeleteDefaultAndNestedScopes(t *testing.T) {
	ctx := context.Background()
	if !datafilter.IsEnabled(ctx, datafilter.SoftDelete) {
		t.Fatalf("SoftDelete should be enabled by default")
	}

	err := datafilter.Disable(ctx, func(inner context.Context) error {
		if datafilter.IsEnabled(inner, datafilter.SoftDelete) {
			t.Fatalf("SoftDelete should be disabled inside Disable scope")
		}
		if !datafilter.IsEnabled(ctx, datafilter.SoftDelete) {
			t.Fatalf("outer context must remain unmodified")
		}
		return datafilter.Enable(inner, func(reEnabled context.Context) error {
			if !datafilter.IsEnabled(reEnabled, datafilter.SoftDelete) {
				t.Fatalf("SoftDelete should be re-enabled in inner Enable scope")
			}
			return nil
		}, datafilter.SoftDelete)
	}, datafilter.SoftDelete)
	if err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if !datafilter.IsEnabled(ctx, datafilter.SoftDelete) {
		t.Fatalf("SoftDelete should remain enabled after scope exit")
	}
}

func TestProtectedSecurityFiltersCannotBeDisabled(t *testing.T) {
	ctx := context.Background()
	for _, forbidden := range []datafilter.FilterName{"tenant", "TENANT", "scope", "owner", "rls"} {
		_, err := datafilter.WithDisabled(ctx, forbidden)
		if !errors.Is(err, datafilter.ErrProtectedFilter) {
			t.Fatalf("expected ErrProtectedFilter for %q, got %v", forbidden, err)
		}
		if !datafilter.IsEnabled(ctx, forbidden) {
			t.Fatalf("protected filter %q must always report enabled", forbidden)
		}
	}
}

func TestConcurrentCustomFiltersDoNotInterfere(t *testing.T) {
	base := context.Background()
	const activeOnly datafilter.FilterName = "active_only"

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(disable bool) {
			defer wg.Done()
			if disable {
				c, err := datafilter.WithDisabled(base, activeOnly)
				if err != nil || datafilter.IsEnabled(c, activeOnly) {
					t.Errorf("expected disabled in goroutine")
				}
			} else {
				if !datafilter.IsEnabled(base, activeOnly) {
					t.Errorf("expected enabled in goroutine")
				}
			}
		}(i%2 == 0)
	}
	wg.Wait()
}
