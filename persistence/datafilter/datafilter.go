// Package datafilter manages type-safe, entity-capability business query
// filters over context.Context using kernel/ambient's immutable Copy-on-Write
// frame chain.
//
// Filters are addressed strictly by named Go interface or struct type (with
// single-pointer normalization, e.g. *MyFilter -> MyFilter; multi-level
// pointers and non-struct/interface types are rejected), eliminating fragile
// string keys and tying query filtering directly to entity contracts.
//
// Tenant and resource Scope isolation are security boundaries enforced by
// database.CurrentOwner and PostgreSQL FORCE RLS; they are intentionally NOT
// toggleable here. Protected security types are enforced by explicit type
// registration (RegisterProtected), embedded-type inspection, and security
// capability interfaces—never by fragile business type name heuristics.
package datafilter

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	// ErrInvalidFilterType reports an invalid filter type parameter such as
	// empty interface `any`, an anonymous type, a multi-level pointer, or any
	// type that is not a named interface or named struct.
	ErrInvalidFilterType = errors.New("DATAFILTER_INVALID_TYPE")
	// ErrProtectedFilter reports an attempt to toggle tenant/scope/owner/RLS
	// security isolation through business data filters.
	ErrProtectedFilter = errors.New("DATAFILTER_PROTECTED_SECURITY_BOUNDARY")
)

type filterState map[reflect.Type]bool

var filterVar = ambient.New[filterState]()

var (
	protectedMu    sync.RWMutex
	protectedTypes = map[reflect.Type]struct{}{}

	tenantIDContract = reflect.TypeFor[interface{ TenantID() string }]()
	scopeRefContract = reflect.TypeFor[interface{ ScopeRef() scope.ScopeRef }]()
	ownerRefContract = reflect.TypeFor[interface{ Ref() scope.ScopeRef }]()
)

func init() {
	// Pre-register core scope security boundary types by exact reflect.Type.
	for _, t := range []reflect.Type{
		reflect.TypeFor[scope.ScopeRef](),
		reflect.TypeFor[scope.ScopeBinding](),
		reflect.TypeFor[scope.PrincipalRef](),
		reflect.TypeFor[scope.ScopeProvider](),
		reflect.TypeFor[scope.ScopeResolver](),
		reflect.TypeFor[scope.Registry](),
	} {
		protectedTypes[t] = struct{}{}
	}
}

// RegisterProtected registers a named interface or struct type F as a
// non-toggleable security boundary. Any subsequent attempt to disable or enable
// F (or any struct embedding F) fails closed with ErrProtectedFilter.
func RegisterProtected[F any]() error {
	t, err := normalizeFilterType[F]()
	if err != nil {
		return err
	}
	protectedMu.Lock()
	protectedTypes[t] = struct{}{}
	protectedMu.Unlock()
	return nil
}

// IsProtected reports whether F is registered or classified as a protected
// security boundary type.
func IsProtected[F any]() bool {
	t, err := normalizeFilterType[F]()
	if err != nil {
		return false
	}
	return isProtectedType(t, map[reflect.Type]bool{})
}

func normalizeFilterType[F any]() (reflect.Type, error) {
	t := reflect.TypeFor[F]()
	if t == nil {
		return nil, fmt.Errorf("%w: filter type must be a named interface or struct type, not any", ErrInvalidFilterType)
	}
	// Single-pointer normalization (*T -> T); multi-level pointers (**T) fail closed.
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
		if t.Kind() == reflect.Ptr {
			return nil, fmt.Errorf("%w: multi-level pointer filter type %s is not allowed", ErrInvalidFilterType, reflect.TypeFor[F]().String())
		}
	}
	if t.Name() == "" {
		return nil, fmt.Errorf("%w: filter type must be a named interface or struct type, got %s", ErrInvalidFilterType, t.String())
	}
	if t.Kind() != reflect.Interface && t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("%w: filter type must be a named interface or struct type, got %s (%s)", ErrInvalidFilterType, t.String(), t.Kind())
	}
	return t, nil
}

func resolveFilterType[F any]() (reflect.Type, error) {
	t, err := normalizeFilterType[F]()
	if err != nil {
		return nil, err
	}
	if isProtectedType(t, map[reflect.Type]bool{}) {
		return nil, fmt.Errorf("%w: %s.%s is a tenant/scope security boundary and cannot be toggled via datafilter", ErrProtectedFilter, t.PkgPath(), t.Name())
	}
	return t, nil
}

func isProtectedType(t reflect.Type, visited map[reflect.Type]bool) bool {
	if t == nil {
		return false
	}
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if visited[t] {
		return false
	}
	visited[t] = true

	// 1. Exact registered protected type identity or implementation of any
	// registered non-empty protected interface.
	protectedMu.RLock()
	_, registered := protectedTypes[t]
	if !registered {
		for p := range protectedTypes {
			if p.Kind() == reflect.Interface && p.NumMethod() > 0 && implementsContract(t, p) {
				registered = true
				break
			}
		}
	}
	protectedMu.RUnlock()
	if registered {
		return true
	}

	// 2. Framework core security/tenancy package boundary types.
	pkg := t.PkgPath()
	if pkg == "github.com/pangolin-framework/pangolin/security/scope" ||
		pkg == "github.com/pangolin-framework/pangolin/tenancy" {
		return true
	}

	// 3. Explicit tenant/scope/owner capability interface contracts.
	if implementsContract(t, tenantIDContract) ||
		implementsContract(t, scopeRefContract) ||
		implementsContract(t, ownerRefContract) {
		return true
	}

	// 4. Structs embedding any protected type (recursively).
	if t.Kind() == reflect.Struct {
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.Anonymous {
				continue
			}
			ft := f.Type
			if ft.Kind() == reflect.Ptr {
				ft = ft.Elem()
			}
			if isProtectedType(ft, visited) {
				return true
			}
		}
	}
	return false
}

func implementsContract(t, contract reflect.Type) bool {
	if t.Implements(contract) {
		return true
	}
	if t.Kind() != reflect.Ptr && t.Kind() != reflect.Interface && reflect.PointerTo(t).Implements(contract) {
		return true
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
