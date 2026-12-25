// Package organization owns the optional Enterprise/Organization capability.
// Store implements the PostgreSQL authority and transactional Management Port.
package organization

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Authority reads a consistent, trusted membership/governance snapshot.
// It is infrastructure composition, never populated from request DTOs.
type Authority interface {
	Resolve(context.Context, scope.PrincipalRef, scope.ScopeRef) (scope.ScopeBinding, error)
	Authorize(context.Context, scope.ScopeBinding, string) error
}
type Provider struct{ authority Authority }

func NewProvider(authority Authority) (*Provider, error) {
	if authority == nil {
		return nil, scope.ErrInvalid
	}
	return &Provider{authority}, nil
}
func (p *Provider) Kinds() []string {
	return []string{contracts.EnterpriseKind, contracts.OrganizationKind}
}
func (p *Provider) Resolve(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if scope.Validate(ref) != nil || (ref.Kind != contracts.EnterpriseKind && ref.Kind != contracts.OrganizationKind) {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	if !validOrganizationID(ref.ID) {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	return p.authority.Resolve(ctx, principal, ref)
}
func validOrganizationID(id string) bool {
	compact := strings.ReplaceAll(id, "-", "")
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' || len(compact) != 32 {
		return false
	}
	_, err := hex.DecodeString(compact)
	return err == nil
}
func (p *Provider) Authorize(ctx context.Context, b scope.ScopeBinding, permission string) error {
	if permission == "" {
		return scope.ErrDenied
	}
	return p.authority.Authorize(ctx, b, permission)
}

// CheckMembership implements scope.MembershipChecker by delegating to an
// Authority that supports evaluating an arbitrary principal's active
// enterprise/organization membership without mutating context identity.
func (p *Provider) CheckMembership(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (string, error) {
	if p == nil || p.authority == nil || ctx == nil || !validPrincipal(principal) {
		return "", scope.ErrDenied
	}
	if scope.Validate(ref) != nil || (ref.Kind != contracts.EnterpriseKind && ref.Kind != contracts.OrganizationKind) {
		return "", scope.ErrDenied
	}
	if !validOrganizationID(ref.ID) {
		return "", scope.ErrDenied
	}
	mc, ok := p.authority.(scope.MembershipChecker)
	if !ok {
		return "", scope.ErrAuthorityUnavailable
	}
	return mc.CheckMembership(ctx, principal, ref)
}

var _ scope.MembershipChecker = (*Provider)(nil)

// Parents implements scope.HierarchyProvider by delegating to an Authority
// that exposes verified enterprise parent links for org.organization scopes.
// org.enterprise always sits directly beneath its tenant scope (GovernanceOnly).
func (p *Provider) Parents(ctx context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	if p == nil || p.authority == nil || ctx == nil || scope.Validate(b.Ref) != nil {
		return nil, scope.ErrDenied
	}
	if b.Ref.Kind == contracts.EnterpriseKind {
		return []scope.ParentLink{{
			Ref:      scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID},
			EdgeMode: scope.GovernanceOnly,
		}}, nil
	}
	if b.Ref.Kind != contracts.OrganizationKind || !validOrganizationID(b.Ref.ID) {
		return nil, scope.ErrDenied
	}
	if hp, ok := p.authority.(interface {
		Parents(context.Context, scope.ScopeBinding) ([]scope.ParentLink, error)
	}); ok {
		return hp.Parents(ctx, b)
	}
	return []scope.ParentLink{{
		Ref:      scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID},
		EdgeMode: scope.GovernanceOnly,
	}}, nil
}

var _ scope.HierarchyProvider = (*Provider)(nil)

// RegisterWithBuilder registers org.enterprise and org.organization into a
// multi-module scope.RegistryBuilder so downstream custom and parallel scope
// hierarchies coexist seamlessly with modules/organization.
func RegisterWithBuilder(b *scope.RegistryBuilder, authority Authority) (*Provider, error) {
	if b == nil {
		return nil, scope.ErrInvalid
	}
	provider, err := NewProvider(authority)
	if err != nil {
		return nil, err
	}
	if err := b.RegisterKind(scope.KindRegistration{
		Kind:     contracts.EnterpriseKind,
		Provider: provider,
		Parents: []scope.ParentEdge{
			{ParentKind: "tenant", Mode: scope.GovernanceOnly},
		},
	}); err != nil {
		return nil, err
	}
	if err := b.RegisterKind(scope.KindRegistration{
		Kind:     contracts.OrganizationKind,
		Provider: provider,
		Parents: []scope.ParentEdge{
			{ParentKind: contracts.EnterpriseKind, Mode: scope.GovernanceOnly, Optional: true},
			{ParentKind: "tenant", Mode: scope.GovernanceOnly},
		},
	}); err != nil {
		return nil, err
	}
	return provider, nil
}

// NewModule registers both kinds together; no standalone Enterprise module exists.
// A deployment chooses this module or its replacement, never two authorities.
func NewModule(identity scope.IdentityReader, authority Authority) (module.Module, error) {
	return NewModuleWithTenantProvider(identity, scope.TenantScopeProvider{Identity: identity}, authority)
}

// NewModuleWithTenantProvider registers the organization scope provider
// alongside a caller-supplied tenant ScopeProvider (such as tenancy.Provider)
// in one sealed scope.Registry.
func NewModuleWithTenantProvider(identity scope.IdentityReader, tenantProvider scope.ScopeProvider, authority Authority) (module.Module, error) {
	if tenantProvider == nil || !slices.Contains(tenantProvider.Kinds(), "tenant") {
		return module.Module{}, scope.ErrInvalid
	}
	provider, err := NewProvider(authority)
	if err != nil {
		return module.Module{}, err
	}
	registry, err := scope.NewRegistry(identity, tenantProvider, provider)
	if err != nil {
		return module.Module{}, err
	}
	return module.Module{Name: "organization", Version: "0.10.0", RequiredScopeKinds: provider.Kinds(), Configure: func(b module.Builder) error {
		return b.Provide(di.Provider{Key: scope.RegistryKey, Lifetime: di.Singleton, Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) { return registry, nil, nil }})
	}}, nil
}
