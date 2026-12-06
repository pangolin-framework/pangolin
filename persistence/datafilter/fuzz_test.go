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

type customSecurityBoundary interface {
	SecurityBoundaryToken() string
}

type subSecurityBoundary interface {
	customSecurityBoundary
	Extra() int
}

type valueImplBoundary struct{}

func (valueImplBoundary) SecurityBoundaryToken() string { return "val" }

type ptrImplBoundary struct{}

func (*ptrImplBoundary) SecurityBoundaryToken() string { return "ptr" }

type customScopeProviderImpl struct{}

func (customScopeProviderImpl) Kinds() []string { return []string{"custom"} }
func (customScopeProviderImpl) Resolve(context.Context, scope.PrincipalRef, scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{}, nil
}
func (customScopeProviderImpl) Authorize(context.Context, scope.ScopeBinding, string) error {
	return nil
}

var _ scope.ScopeProvider = customScopeProviderImpl{}

type namedEmptyBoundary interface{}

type embedsEmptyBoundary struct {
	namedEmptyBoundary
}

type ptrEmbeddedScope struct {
	*scope.ScopeRef
}

type cyclicFilter struct {
	*cyclicFilter
}

type otherBusinessFilter struct {
	Label string
}

func TestRegisteredProtectedInterfaceProtectsImplementations(t *testing.T) {
	ctx := context.Background()

	// RegisterProtected rejects invalid types.
	if err := datafilter.RegisterProtected[any](); !errors.Is(err, datafilter.ErrInvalidFilterType) {
		t.Fatalf("RegisterProtected[any] = %v, want ErrInvalidFilterType", err)
	}
	if err := datafilter.RegisterProtected[int](); !errors.Is(err, datafilter.ErrInvalidFilterType) {
		t.Fatalf("RegisterProtected[int] = %v, want ErrInvalidFilterType", err)
	}
	if datafilter.IsProtected[any]() {
		t.Fatalf("IsProtected[any] must be false")
	}

	// Register custom non-empty security interface.
	if err := datafilter.RegisterProtected[customSecurityBoundary](); err != nil {
		t.Fatalf("RegisterProtected[customSecurityBoundary]: %v", err)
	}

	// Direct interface, sub-interface, value implementor, pointer-receiver implementor,
	// and built-in scope.ScopeProvider implementor MUST all be protected.
	if !datafilter.IsProtected[customSecurityBoundary]() {
		t.Fatalf("customSecurityBoundary must be protected")
	}
	if !datafilter.IsProtected[subSecurityBoundary]() {
		t.Fatalf("sub-interface implementing customSecurityBoundary must be protected")
	}
	if !datafilter.IsProtected[valueImplBoundary]() {
		t.Fatalf("value implementor of registered protected interface must be protected")
	}
	if !datafilter.IsProtected[ptrImplBoundary]() || !datafilter.IsProtected[*ptrImplBoundary]() {
		t.Fatalf("pointer-receiver implementor of registered protected interface must be protected")
	}
	if !datafilter.IsProtected[customScopeProviderImpl]() {
		t.Fatalf("implementor of built-in protected interface scope.ScopeProvider must be protected")
	}
	if !datafilter.IsProtected[ptrEmbeddedScope]() {
		t.Fatalf("pointer-embedded scope.ScopeRef must be protected")
	}

	for name, fn := range map[string]func() (context.Context, error){
		"value-impl":       func() (context.Context, error) { return datafilter.WithDisabled[valueImplBoundary](ctx) },
		"ptr-impl":         func() (context.Context, error) { return datafilter.WithDisabled[ptrImplBoundary](ctx) },
		"sub-iface":        func() (context.Context, error) { return datafilter.WithDisabled[subSecurityBoundary](ctx) },
		"scope-provider":   func() (context.Context, error) { return datafilter.WithDisabled[customScopeProviderImpl](ctx) },
		"ptr-embed-scope":  func() (context.Context, error) { return datafilter.WithDisabled[ptrEmbeddedScope](ctx) },
		"enable-protected": func() (context.Context, error) { return datafilter.WithEnabled[valueImplBoundary](ctx) },
	} {
		if _, err := fn(); !errors.Is(err, datafilter.ErrProtectedFilter) {
			t.Fatalf("%s: expected ErrProtectedFilter, got %v", name, err)
		}
	}
	if !datafilter.IsEnabled[valueImplBoundary](ctx) || !datafilter.IsEnabled[ptrImplBoundary](ctx) {
		t.Fatalf("protected implementors must always fail closed as enabled")
	}

	// Registering a named empty interface protects itself and structs embedding it
	// without falsely protecting unrelated business filters.
	if err := datafilter.RegisterProtected[namedEmptyBoundary](); err != nil {
		t.Fatalf("RegisterProtected[namedEmptyBoundary]: %v", err)
	}
	if !datafilter.IsProtected[namedEmptyBoundary]() || !datafilter.IsProtected[embedsEmptyBoundary]() {
		t.Fatalf("namedEmptyBoundary and its embedder must be protected")
	}
	if datafilter.IsProtected[domain.SoftDeleteEntity]() || datafilter.IsProtected[otherBusinessFilter]() || datafilter.IsProtected[cyclicFilter]() {
		t.Fatalf("unrelated business filters must not be falsely protected by empty interface")
	}

	// Self-referential struct must not infinite-loop and can toggle normally.
	cycCtx, err := datafilter.WithDisabled[cyclicFilter](ctx)
	if err != nil || datafilter.IsEnabled[cyclicFilter](cycCtx) {
		t.Fatalf("cyclicFilter toggle failed: err=%v enabled=%v", err, datafilter.IsEnabled[cyclicFilter](cycCtx))
	}

	// Concurrent RegisterProtected / IsProtected / Disable / Enable stress test.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%3 == 0 {
				_ = datafilter.RegisterProtected[customSecurityBoundary]()
			}
			if !datafilter.IsProtected[ptrImplBoundary]() {
				t.Errorf("concurrent IsProtected false negative")
			}
			if _, err := datafilter.WithDisabled[valueImplBoundary](ctx); !errors.Is(err, datafilter.ErrProtectedFilter) {
				t.Errorf("concurrent protected bypass: %v", err)
			}
			c, err := datafilter.WithDisabled[otherBusinessFilter](ctx)
			if err != nil || datafilter.IsEnabled[otherBusinessFilter](c) {
				t.Errorf("concurrent business filter disable failed: %v", err)
			}
			c2, err := datafilter.WithEnabled[otherBusinessFilter](c)
			if err != nil || !datafilter.IsEnabled[otherBusinessFilter](c2) {
				t.Errorf("concurrent business filter re-enable failed: %v", err)
			}
		}(i)
	}
	wg.Wait()
}

func FuzzFilterProtectedTypes(f *testing.F) {
	for _, seed := range []struct {
		selector uint8
		op       uint8
		depth    uint8
	}{
		{0, 0, 1}, {1, 1, 2}, {2, 2, 3}, {3, 3, 1},
		{4, 0, 2}, {5, 1, 1}, {6, 2, 2}, {7, 3, 1},
		{8, 0, 1}, {9, 1, 1}, {10, 0, 2}, {11, 1, 3},
	} {
		f.Add(seed.selector, seed.op, seed.depth)
	}
	_ = datafilter.RegisterProtected[customSecurityBoundary]()

	f.Fuzz(func(t *testing.T, selector, op, depth uint8) {
		ctx := context.Background()
		steps := int(depth%4) + 1

		switch selector % 12 {
		// Protected types: MUST ALWAYS reject toggles with ErrProtectedFilter and report IsEnabled == true.
		case 0:
			assertProtectedFuzz[scope.ScopeRef](t, ctx)
		case 1:
			assertProtectedFuzz[wrappedScopeFilter](t, ctx)
		case 2:
			assertProtectedFuzz[customTenantBypass](t, ctx)
		case 3:
			assertProtectedFuzz[customSecurityBoundary](t, ctx)
		case 4:
			assertProtectedFuzz[valueImplBoundary](t, ctx)
		case 5:
			assertProtectedFuzz[ptrImplBoundary](t, ctx)
		case 6:
			assertProtectedFuzz[customScopeProviderImpl](t, ctx)
		case 7:
			assertProtectedFuzz[ptrEmbeddedScope](t, ctx)

		// Invalid types: MUST ALWAYS reject with ErrInvalidFilterType and report IsEnabled == true.
		case 8:
			if _, err := datafilter.WithDisabled[any](ctx); !errors.Is(err, datafilter.ErrInvalidFilterType) {
				t.Fatalf("any not rejected: %v", err)
			}
			if !datafilter.IsEnabled[any](ctx) {
				t.Fatalf("any did not fail closed")
			}
		case 9:
			if _, err := datafilter.WithDisabled[**validStruct](ctx); !errors.Is(err, datafilter.ErrInvalidFilterType) {
				t.Fatalf("**validStruct not rejected: %v", err)
			}
			if !datafilter.IsEnabled[**validStruct](ctx) {
				t.Fatalf("**validStruct did not fail closed")
			}

		// Valid business filters: MUST toggle immutably across nested scopes.
		case 10:
			cur := ctx
			for i := 0; i < steps; i++ {
				wantEnabled := ((op >> (i % 4)) & 1) == 1
				var next context.Context
				var err error
				if wantEnabled {
					next, err = datafilter.WithEnabled[domain.SoftDeleteEntity](cur)
				} else {
					next, err = datafilter.WithDisabled[domain.SoftDeleteEntity](cur)
				}
				if err != nil {
					t.Fatalf("SoftDeleteEntity toggle failed: %v", err)
				}
				if datafilter.IsEnabled[domain.SoftDeleteEntity](next) != wantEnabled {
					t.Fatalf("SoftDeleteEntity got %v want %v", !wantEnabled, wantEnabled)
				}
				if !datafilter.IsEnabled[domain.SoftDeleteEntity](ctx) {
					t.Fatalf("root ctx mutated")
				}
				cur = next
			}
		case 11:
			cur := ctx
			for i := 0; i < steps; i++ {
				wantEnabled := ((op >> (i % 4)) & 1) == 1
				var next context.Context
				var err error
				if wantEnabled {
					next, err = datafilter.WithEnabled[otherBusinessFilter](cur)
				} else {
					next, err = datafilter.WithDisabled[otherBusinessFilter](cur)
				}
				if err != nil {
					t.Fatalf("otherBusinessFilter toggle failed: %v", err)
				}
				if datafilter.IsEnabled[otherBusinessFilter](next) != wantEnabled {
					t.Fatalf("otherBusinessFilter got %v want %v", !wantEnabled, wantEnabled)
				}
				if !datafilter.IsEnabled[otherBusinessFilter](ctx) {
					t.Fatalf("root ctx mutated")
				}
				cur = next
			}
		}
	})
}

func assertProtectedFuzz[F any](t *testing.T, ctx context.Context) {
	t.Helper()
	if !datafilter.IsProtected[F]() {
		t.Fatalf("expected protected type to report IsProtected=true")
	}
	if _, err := datafilter.WithDisabled[F](ctx); !errors.Is(err, datafilter.ErrProtectedFilter) {
		t.Fatalf("WithDisabled did not reject protected type: %v", err)
	}
	if _, err := datafilter.WithEnabled[F](ctx); !errors.Is(err, datafilter.ErrProtectedFilter) {
		t.Fatalf("WithEnabled did not reject protected type: %v", err)
	}
	if !datafilter.IsEnabled[F](ctx) {
		t.Fatalf("protected type did not fail closed as enabled")
	}
}
