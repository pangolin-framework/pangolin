package datafilter_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type (
	namedPrimitive int
	namedSlice     []string
	namedMap       map[string]int
	namedFunc      func()
	validStruct    struct{ Active bool }
	// Legitimate business filter whose name happens to contain "Tenant".
	TenantOnboardingFilter interface {
		IsOnboardingComplete() bool
	}
	// Embedded security type attempting to bypass name checks.
	wrappedScopeFilter struct {
		scope.ScopeRef
	}
	// Custom-named interface attempting to bypass via "custom" substring while carrying TenantID().
	customTenantBypass interface {
		TenantID() string
	}
)

func TestPGL007StrictTypeKindValidation(t *testing.T) {
	ctx := context.Background()

	invalidCases := []struct {
		name string
		fn   func() (context.Context, error)
	}{
		{"builtin-int", func() (context.Context, error) { return datafilter.WithDisabled[int](ctx) }},
		{"builtin-string", func() (context.Context, error) { return datafilter.WithDisabled[string](ctx) }},
		{"named-primitive", func() (context.Context, error) { return datafilter.WithDisabled[namedPrimitive](ctx) }},
		{"named-slice", func() (context.Context, error) { return datafilter.WithDisabled[namedSlice](ctx) }},
		{"named-map", func() (context.Context, error) { return datafilter.WithDisabled[namedMap](ctx) }},
		{"named-func", func() (context.Context, error) { return datafilter.WithDisabled[namedFunc](ctx) }},
		{"anon-struct", func() (context.Context, error) { return datafilter.WithDisabled[struct{ X int }](ctx) }},
		{"anon-iface", func() (context.Context, error) { return datafilter.WithDisabled[interface{ Foo() }](ctx) }},
		{"double-pointer", func() (context.Context, error) { return datafilter.WithDisabled[**validStruct](ctx) }},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.fn(); !errors.Is(err, datafilter.ErrInvalidFilterType) {
				t.Fatalf("PGL-007 REPRODUCED (%s): expected ErrInvalidFilterType, got %v", tc.name, err)
			}
		})
	}

	// Single pointer to named struct normalizes to the same filter identity as named struct.
	c1, err := datafilter.WithDisabled[*validStruct](ctx)
	if err != nil {
		t.Fatalf("WithDisabled[*validStruct]: %v", err)
	}
	if datafilter.IsEnabled[validStruct](c1) {
		t.Fatalf("expected *validStruct and validStruct to share filter identity")
	}
}

func TestPGL008ExplicitProtectedTypesNoNamingFalsePositives(t *testing.T) {
	ctx := context.Background()

	// Legitimate business filter containing "Tenant" in its name must NOT be falsely rejected.
	derived, err := datafilter.WithDisabled[TenantOnboardingFilter](ctx)
	if err != nil {
		t.Fatalf("PGL-008 REPRODUCED: legitimate business filter TenantOnboardingFilter falsely rejected: %v", err)
	}
	if datafilter.IsEnabled[TenantOnboardingFilter](derived) {
		t.Fatalf("expected TenantOnboardingFilter disabled")
	}

	// Struct embedding scope.ScopeRef must be rejected as protected.
	if _, err := datafilter.WithDisabled[wrappedScopeFilter](ctx); !errors.Is(err, datafilter.ErrProtectedFilter) {
		t.Fatalf("PGL-008 REPRODUCED: embedded scope.ScopeRef bypassed ErrProtectedFilter: %v", err)
	}

	// Interface implementing TenantID() string named with "custom" must still be rejected.
	if _, err := datafilter.WithDisabled[customTenantBypass](ctx); !errors.Is(err, datafilter.ErrProtectedFilter) {
		t.Fatalf("PGL-008 REPRODUCED: customTenantBypass bypassed ErrProtectedFilter: %v", err)
	}
}
