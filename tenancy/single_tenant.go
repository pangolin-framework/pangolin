package tenancy

import (
	"context"
	"strings"

	"github.com/pangolin-framework/pangolin/security/scope"
)

// DefaultHostTenantID is the canonical fixed tenant identifier used by
// single-tenant / self-hosted deployments. Using a normal tenant scope
// (TenantID="host", Kind="tenant", ID="host") keeps database schemas 100%
// identical to multi-tenant deployments for smooth future upgrades.
const DefaultHostTenantID = "host"

// StaticHostAuthority grants active membership for valid user and service
// principals on a single fixed tenant ID while failing closed for any other
// tenant. Deployments needing live revocation can supply a database-backed
// Authority instead.
type StaticHostAuthority struct {
	TenantID string
	Revision string
}

// NewStaticHostAuthority constructs a StaticHostAuthority for tenantID.
func NewStaticHostAuthority(tenantID, revision string) (*StaticHostAuthority, error) {
	if strings.TrimSpace(tenantID) == "" {
		tenantID = DefaultHostTenantID
	}
	if err := scope.Validate(scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID}); err != nil {
		return nil, err
	}
	if strings.TrimSpace(revision) == "" {
		revision = "1"
	}
	return &StaticHostAuthority{TenantID: tenantID, Revision: revision}, nil
}

// Check verifies principal kind and fixed tenant match, failing closed otherwise.
func (a *StaticHostAuthority) Check(ctx context.Context, p scope.PrincipalRef, tenant string) (string, error) {
	if a == nil || ctx == nil {
		return "", scope.ErrDenied
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if p.ID == "" || (p.Kind != "user" && p.Kind != "service") || tenant != a.TenantID {
		return "", scope.ErrDenied
	}
	return a.Revision, nil
}

// SingleTenantOptions configures the Single-Tenant / Host-Only composition preset.
type SingleTenantOptions struct {
	// TenantID defaults to DefaultHostTenantID ("host") when empty.
	TenantID string
	// Identity reads the verified authenticated identity (typically security/identity.Identity).
	Identity scope.IdentityReader
	// Authority validates active membership for TenantID. When nil, a
	// StaticHostAuthority for TenantID is created automatically.
	Authority Authority
	// Permission evaluates scope-local permission checks for Authorize.
	Permission func(context.Context, scope.ScopeBinding, string) error
}

// SingleTenant packages a complete, fail-closed single-tenant composition
// preset: fixed host ScopeRef, tenant Resolver, and pre-registered scope.Registry.
type SingleTenant struct {
	tenantID string
	scopeRef scope.ScopeRef
	resolver *Resolver
	registry *scope.Registry
}

// NewSingleTenant builds an immutable SingleTenant preset ready for HTTP,
// background jobs, seeders, and unit-of-work admission.
func NewSingleTenant(opts SingleTenantOptions) (*SingleTenant, error) {
	tenantID := strings.TrimSpace(opts.TenantID)
	if tenantID == "" {
		tenantID = DefaultHostTenantID
	}
	ref := scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID}
	if err := scope.Validate(ref); err != nil {
		return nil, err
	}
	if opts.Identity == nil {
		return nil, scope.ErrInvalid
	}
	authority := opts.Authority
	if authority == nil {
		var err error
		authority, err = NewStaticHostAuthority(tenantID, "1")
		if err != nil {
			return nil, err
		}
	}
	// Wrap IdentityReader so credentials explicitly targeting a foreign tenant
	// fail closed immediately, while host credentials bind cleanly.
	guardedIdentity := func(ctx context.Context) (scope.PrincipalRef, string, bool) {
		p, t, ok := opts.Identity(ctx)
		if !ok {
			return scope.PrincipalRef{}, "", false
		}
		if t != "" && t != tenantID {
			return scope.PrincipalRef{}, "", false
		}
		return p, tenantID, true
	}
	resolver, err := NewResolver(guardedIdentity, authority)
	if err != nil {
		return nil, err
	}
	registry, err := scope.NewRegistry(Identity, Provider{
		Authority:  authority,
		Permission: opts.Permission,
	})
	if err != nil {
		return nil, err
	}
	return &SingleTenant{
		tenantID: tenantID,
		scopeRef: ref,
		resolver: resolver,
		registry: registry,
	}, nil
}

// TenantID returns the fixed tenant identifier (default "host").
func (s *SingleTenant) TenantID() string { return s.tenantID }

// ScopeRef returns the fixed host tenant ScopeRef.
func (s *SingleTenant) ScopeRef() scope.ScopeRef { return s.scopeRef }

// Resolver returns the underlying tenant Resolver.
func (s *SingleTenant) Resolver() *Resolver { return s.resolver }

// Registry returns the pre-configured scope.Registry with the tenant provider registered.
func (s *SingleTenant) Registry() *scope.Registry { return s.registry }

// ResolveTenant binds the fixed host tenant without requiring route or header hints.
func (s *SingleTenant) ResolveTenant(ctx context.Context) (context.Context, error) {
	if s == nil {
		return nil, scope.ErrDenied
	}
	return s.resolver.Resolve(ctx, "", "")
}

// ResolveTenantWithHints validates any supplied hints against the fixed host
// tenant (rejecting foreign or conflicting hints fail-closed) and binds the tenant.
func (s *SingleTenant) ResolveTenantWithHints(ctx context.Context, routeHint, headerHint string) (context.Context, error) {
	if s == nil {
		return nil, scope.ErrDenied
	}
	return s.resolver.Resolve(ctx, strings.TrimSpace(routeHint), strings.TrimSpace(headerHint))
}

// Bind binds the fixed host ScopeRef after tenant resolution.
func (s *SingleTenant) Bind(ctx context.Context) (context.Context, error) {
	if s == nil {
		return nil, scope.ErrDenied
	}
	return s.registry.Bind(ctx, s.scopeRef)
}

// ResolveAndBind performs both tenant resolution and fixed host scope binding
// in one step (convenient for jobs, CLI commands, and seeders).
func (s *SingleTenant) ResolveAndBind(ctx context.Context) (context.Context, error) {
	ctx, err := s.ResolveTenant(ctx)
	if err != nil {
		return nil, err
	}
	return s.Bind(ctx)
}

// Authorize checks permission in the currently bound host scope.
func (s *SingleTenant) Authorize(ctx context.Context, permission string) error {
	if s == nil {
		return scope.ErrDenied
	}
	return s.registry.Authorize(ctx, permission)
}
