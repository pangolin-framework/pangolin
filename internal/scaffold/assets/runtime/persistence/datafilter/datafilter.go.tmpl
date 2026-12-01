// Package datafilter manages type-safe, entity-capability business query
// filters over context.Context using kernel/ambient's immutable Copy-on-Write
// frame chain.
//
// Filters are addressed strictly by Go type (for example
// domain.SoftDeleteEntity or a custom business interface), eliminating fragile
// string keys and tying query filtering directly to entity contracts.
//
// Tenant and resource Scope isolation are security boundaries enforced by
// database.CurrentOwner and PostgreSQL FORCE RLS; they are intentionally NOT
// toggleable here. Attempts to toggle protected security boundary types fail
// closed with ErrProtectedFilter.
package datafilter

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

var (
	// ErrInvalidFilterType reports an invalid filter type parameter such as
	// empty interface `any` or an unnamed primitive type.
	ErrInvalidFilterType = errors.New("DATAFILTER_INVALID_TYPE")
	// ErrProtectedFilter reports an attempt to toggle tenant/scope/owner/RLS
	// security isolation through business data filters.
	ErrProtectedFilter = errors.New("DATAFILTER_PROTECTED_SECURITY_BOUNDARY")
)

type filterState map[reflect.Type]bool

var filterVar = ambient.New[filterState]()

func resolveFilterType[F any]() (reflect.Type, error) {
	t := reflect.TypeFor[F]()
	if t == nil {
		return nil, fmt.Errorf("%w: filter type must be a named interface or struct type, not any", ErrInvalidFilterType)
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Name() == "" {
		return nil, fmt.Errorf("%w: filter type must be a named interface or struct type, got %s", ErrInvalidFilterType, t.String())
	}
	pkg := strings.ToLower(t.PkgPath())
	name := strings.ToLower(t.Name())
	if isProtectedSecurityType(pkg, name) {
		return nil, fmt.Errorf("%w: %s.%s is a tenant/scope security boundary and cannot be toggled via datafilter", ErrProtectedFilter, t.PkgPath(), t.Name())
	}
	return t, nil
}

func isProtectedSecurityType(pkgPath, typeName string) bool {
	if strings.HasSuffix(pkgPath, "/security/scope") || strings.HasSuffix(pkgPath, "/tenancy") {
		return true
	}
	if strings.HasSuffix(pkgPath, "/persistence/database") && typeName == "owner" {
		return true
	}
	for _, forbidden := range []string{"tenant", "multitenant", "scoperef", "owner", "rls"} {
		if typeName == forbidden || strings.Contains(typeName, "tenant") && !strings.Contains(typeName, "custom") {
			return true
		}
	}
	return false
}

// IsEnabled reports whether business filter F is active in ctx.
// All valid business filters (including domain.SoftDeleteEntity) default to
// enabled (true) unless explicitly disabled in an enclosing scope.
func IsEnabled[F any](ctx context.Context) bool {
	t, err := resolveFilterType[F]()
	if err != nil {
		// Protected security types and invalid types always fail closed (enabled).
		return true
	}
	state, ok := filterVar.Current(ctx)
	if !ok || state == nil {
		return true
	}
	enabled, set := state[t]
	if !set {
		return true
	}
	return enabled
}

// WithDisabled returns a derived context with business filter F disabled,
// without mutating ctx or any enclosing scope.
func WithDisabled[F any](ctx context.Context) (context.Context, error) {
	return withFilterState[F](ctx, false)
}

// WithEnabled returns a derived context with business filter F explicitly
// enabled, overriding any outer Disable in this scope only.
func WithEnabled[F any](ctx context.Context) (context.Context, error) {
	return withFilterState[F](ctx, true)
}

func withFilterState[F any](ctx context.Context, enabled bool) (context.Context, error) {
	t, err := resolveFilterType[F]()
	if err != nil {
		return nil, err
	}
	next := cloneState(ctx)
	next[t] = enabled
	return filterVar.With(ctx, next), nil
}

func cloneState(ctx context.Context) filterState {
	next := filterState{}
	if current, ok := filterVar.Current(ctx); ok {
		for k, v := range current {
			next[k] = v
		}
	}
	return next
}

// Disable runs fn with business filter F disabled in the derived context.
// The enclosing context is untouched when fn returns or panics.
func Disable[F any](ctx context.Context, fn func(context.Context) error) error {
	derived, err := WithDisabled[F](ctx)
	if err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(derived)
}

// Enable runs fn with business filter F enabled in the derived context.
func Enable[F any](ctx context.Context, fn func(context.Context) error) error {
	derived, err := WithEnabled[F](ctx)
	if err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(derived)
}
