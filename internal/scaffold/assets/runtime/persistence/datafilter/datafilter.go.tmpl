// Package datafilter manages business-level query filters (such as soft delete
// and custom domain filters) over context.Context using kernel/ambient's
// immutable Copy-on-Write frame chain.
//
// Tenant and resource Scope isolation are security boundaries enforced by
// database.CurrentOwner and PostgreSQL FORCE RLS; they are intentionally NOT
// toggleable here. Attempts to disable protected security filter names fail
// closed with ErrProtectedFilter.
package datafilter

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

// FilterName identifies a business data filter.
type FilterName string

const (
	// SoftDelete filters out logically deleted rows (e.g. deleted_at IS NULL).
	// Enabled by default in every context unless explicitly disabled in a scope.
	SoftDelete FilterName = "soft_delete"
)

var (
	// ErrInvalidFilterName reports an empty or whitespace-only filter name.
	ErrInvalidFilterName = errors.New("DATAFILTER_INVALID_NAME")
	// ErrProtectedFilter reports an attempt to toggle tenant/scope security
	// isolation through business data filters.
	ErrProtectedFilter = errors.New("DATAFILTER_PROTECTED_SECURITY_BOUNDARY")
)

var protectedNames = map[string]struct{}{
	"tenant":        {},
	"tenancy":       {},
	"scope":         {},
	"owner":         {},
	"rls":           {},
	"tenant_scope":  {},
	"resource_scope": {},
}

type filterState map[FilterName]bool

var filterVar = ambient.New[filterState]()

func normalizeName(name FilterName) (FilterName, error) {
	trimmed := strings.ToLower(strings.TrimSpace(string(name)))
	if trimmed == "" {
		return "", fmt.Errorf("%w: filter name must not be empty", ErrInvalidFilterName)
	}
	if _, forbidden := protectedNames[trimmed]; forbidden {
		return "", fmt.Errorf("%w: %q is enforced by CurrentOwner/RLS and cannot be toggled via datafilter", ErrProtectedFilter, trimmed)
	}
	return FilterName(trimmed), nil
}

// IsEnabled reports whether the named business filter is active in ctx.
// All valid business filters (including SoftDelete) default to enabled (true)
// unless explicitly disabled in an enclosing scope.
func IsEnabled(ctx context.Context, name FilterName) bool {
	norm, err := normalizeName(name)
	if err != nil {
		// Protected security filters are always enforced; invalid names fail closed.
		return true
	}
	state, ok := filterVar.Current(ctx)
	if !ok || state == nil {
		return true
	}
	enabled, set := state[norm]
	if !set {
		return true
	}
	return enabled
}

// WithDisabled returns a derived context with the named business filters
// disabled, without mutating ctx or any enclosing scope.
func WithDisabled(ctx context.Context, names ...FilterName) (context.Context, error) {
	return withFilterState(ctx, false, names...)
}

// WithEnabled returns a derived context with the named business filters
// explicitly enabled, overriding any outer Disable in this scope only.
func WithEnabled(ctx context.Context, names ...FilterName) (context.Context, error) {
	return withFilterState(ctx, true, names...)
}

func withFilterState(ctx context.Context, enabled bool, names ...FilterName) (context.Context, error) {
	if len(names) == 0 {
		return ctx, nil
	}
	next := cloneState(ctx)
	for _, name := range names {
		norm, err := normalizeName(name)
		if err != nil {
			return nil, err
		}
		next[norm] = enabled
	}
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

// Disable runs fn with the named business filters disabled in the derived
// context. The enclosing context is untouched when fn returns or panics.
func Disable(ctx context.Context, fn func(context.Context) error, names ...FilterName) error {
	derived, err := WithDisabled(ctx, names...)
	if err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(derived)
}

// Enable runs fn with the named business filters enabled in the derived context.
func Enable(ctx context.Context, fn func(context.Context) error, names ...FilterName) error {
	derived, err := WithEnabled(ctx, names...)
	if err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(derived)
}
