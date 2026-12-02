package datafilter_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type activeOnlyFilter interface {
	IsActive() bool
}

type fakeTenantFilter interface {
	TenantID() string
}

func TestSoftDeleteDefaultAndNestedScopes(t *testing.T) {
	ctx := context.Background()
	if !datafilter.IsEnabled[domain.SoftDeleteEntity](ctx) {
		t.Fatalf("SoftDeleteEntity filter should be enabled by default")
	}

	err := datafilter.Disable[domain.SoftDeleteEntity](ctx, func(inner context.Context) error {
		if datafilter.IsEnabled[domain.SoftDeleteEntity](inner) {
			t.Fatalf("SoftDeleteEntity should be disabled inside Disable scope")
		}
		if !datafilter.IsEnabled[domain.SoftDeleteEntity](ctx) {
			t.Fatalf("outer context must remain unmodified")
		}
		return datafilter.Enable[domain.SoftDeleteEntity](inner, func(reEnabled context.Context) error {
			if !datafilter.IsEnabled[domain.SoftDeleteEntity](reEnabled) {
				t.Fatalf("SoftDeleteEntity should be re-enabled in inner Enable scope")
			}
			return nil
		})
	})
	if err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if !datafilter.IsEnabled[domain.SoftDeleteEntity](ctx) {
		t.Fatalf("SoftDeleteEntity should remain enabled after scope exit")
	}
}

func TestProtectedSecurityAndInvalidTypesRejected(t *testing.T) {
	ctx := context.Background()

	if _, err := datafilter.WithDisabled[any](ctx); !errors.Is(err, datafilter.ErrInvalidFilterType) {
		t.Fatalf("expected ErrInvalidFilterType for any, got %v", err)
	}
	if _, err := datafilter.WithDisabled[scope.ScopeRef](ctx); !errors.Is(err, datafilter.ErrProtectedFilter) {
		t.Fatalf("expected ErrProtectedFilter for scope.ScopeRef, got %v", err)
	}
	if _, err := datafilter.WithDisabled[fakeTenantFilter](ctx); !errors.Is(err, datafilter.ErrProtectedFilter) {
		t.Fatalf("expected ErrProtectedFilter for tenant-named filter, got %v", err)
	}
	if !datafilter.IsEnabled[scope.ScopeRef](ctx) {
		t.Fatalf("protected security filter must always report enabled")
	}
	if err := datafilter.Disable[scope.ScopeRef](ctx, func(context.Context) error { return nil }); !errors.Is(err, datafilter.ErrProtectedFilter) {
		t.Fatalf("Disable protected filter: %v", err)
	}
	if err := datafilter.Enable[scope.ScopeRef](ctx, func(context.Context) error { return nil }); !errors.Is(err, datafilter.ErrProtectedFilter) {
		t.Fatalf("Enable protected filter: %v", err)
	}
	if err := datafilter.Disable[*activeOnlyFilter](ctx, nil); err != nil {
		t.Fatalf("Disable nil callback: %v", err)
	}
	if err := datafilter.Enable[*activeOnlyFilter](ctx, nil); err != nil {
		t.Fatalf("Enable nil callback: %v", err)
	}
	if !datafilter.IsEnabled[activeOnlyFilter](nil) {
		t.Fatalf("IsEnabled on nil ctx must default to true")
	}
}

func TestConcurrentCustomTypedFiltersDoNotInterfere(t *testing.T) {
	base := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(disable bool) {
			defer wg.Done()
			if disable {
				c, err := datafilter.WithDisabled[activeOnlyFilter](base)
				if err != nil || datafilter.IsEnabled[activeOnlyFilter](c) {
					t.Errorf("expected disabled in goroutine")
				}
			} else {
				if !datafilter.IsEnabled[activeOnlyFilter](base) {
					t.Errorf("expected enabled in goroutine")
				}
			}
		}(i%2 == 0)
	}
	wg.Wait()
}
