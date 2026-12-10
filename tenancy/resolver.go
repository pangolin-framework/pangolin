// Package tenancy resolves untrusted selectors against current tenant authority.
package tenancy

import (
	"context"
	"errors"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secidentity "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func init() {
	secidentity.RegisterContextCleaner(func(ctx context.Context) context.Context {
		return identityVar.Clear(ctx)
	})
}

var ErrHintConflict = errors.New("TENANT_HINT_CONFLICT")

// Authority is a current, trusted local membership projection. JWT claims alone
// are never sufficient. A non-empty revision denotes a consistent active grant.
type Authority interface {
	Check(context.Context, scope.PrincipalRef, string) (string, error)
}
type identity struct {
	principal        scope.PrincipalRef
	tenant, revision string
}

var identityVar = ambient.New[identity]()

type Resolver struct {
	identity  scope.IdentityReader
	authority Authority
}

func NewResolver(identity scope.IdentityReader, authority Authority) (*Resolver, error) {
	if identity == nil || authority == nil {
		return nil, scope.ErrInvalid
	}
	return &Resolver{identity, authority}, nil
}
func Identity(ctx context.Context) (scope.PrincipalRef, string, bool) {
	v, ok := identityVar.Current(ctx)
	return v.principal, v.tenant, ok
}

// Resolve verifies route/header candidates and current membership before binding.
func (r *Resolver) Resolve(ctx context.Context, route, header string) (context.Context, error) {
	if ctx == nil {
		return nil, scope.ErrDenied
	}
	p, tenant, ok := r.identity(ctx)
	if !ok || p.ID == "" || (p.Kind != "user" && p.Kind != "service") || tenant == "" {
		return nil, scope.ErrDenied
	}
	if route != "" && header != "" && route != header {
		return nil, ErrHintConflict
	}
	for _, hint := range []string{route, header} {
		if hint != "" && hint != tenant {
			return nil, scope.ErrDenied
		}
	}
	rev, err := r.authority.Check(ctx, p, tenant)
	if err != nil {
		return nil, err
	}
	if rev == "" {
		return nil, scope.ErrAuthorityUnavailable
	}
	return identityVar.With(ctx, identity{p, tenant, rev}), nil
}

// Provider revalidates tenant membership at binding and at root admission.
// Permission is mandatory for actions; it cannot grant another tenant's access.
type Provider struct {
	Authority  Authority
	Permission func(context.Context, scope.ScopeBinding, string) error
}

func (Provider) Kinds() []string { return []string{"tenant"} }
func (p Provider) Resolve(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	actual, tenant, ok := Identity(ctx)
	if !ok || actual != principal || tenant != ref.TenantID || ref.Kind != "tenant" || scope.Validate(ref) != nil || p.Authority == nil {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	rev, err := p.Authority.Check(ctx, principal, tenant)
	if err != nil {
		return scope.ScopeBinding{}, err
	}
	if rev == "" {
		return scope.ScopeBinding{}, scope.ErrAuthorityUnavailable
	}
	return scope.ScopeBinding{Ref: ref, Principal: principal, AuthorityRevision: rev}, nil
}

// CheckMembership implements scope.MembershipChecker by verifying principal's
// live tenant membership against Authority without requiring ctx's ambient
// identity to equal principal.
func (p Provider) CheckMembership(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (string, error) {
	if ctx == nil || scope.Validate(ref) != nil || ref.Kind != "tenant" || p.Authority == nil {
		return "", scope.ErrDenied
	}
	if principal.ID == "" || strings.TrimSpace(principal.ID) != principal.ID || (principal.Kind != "user" && principal.Kind != "service") {
		return "", scope.ErrDenied
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != ref.TenantID {
		return "", scope.ErrDenied
	}
	if _, tenant, ok := Identity(ctx); ok && tenant != ref.TenantID {
		return "", scope.ErrDenied
	}
	if _, tenant, ok := secidentity.Identity(ctx); ok && tenant != ref.TenantID {
		return "", scope.ErrDenied
	}
	rev, err := p.Authority.Check(ctx, principal, ref.TenantID)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(rev) == "" {
		return "", scope.ErrAuthorityUnavailable
	}
	return rev, nil
}

var _ scope.MembershipChecker = Provider{}

func (p Provider) Authorize(ctx context.Context, b scope.ScopeBinding, permission string) error {
	if permission == "" || p.Permission == nil {
		return scope.ErrDenied
	}
	actual, tenant, ok := Identity(ctx)
	if !ok || actual != b.Principal || tenant != b.Ref.TenantID {
		return scope.ErrDenied
	}
	current, bound := scope.Current(ctx)
	if !bound || current != b || b.Ref.Kind != "tenant" || scope.Validate(b.Ref) != nil {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, false); err != nil {
		if !errors.Is(err, uow.ErrRequired) {
			return err
		}
		if latest, err := p.Resolve(ctx, b.Principal, b.Ref); err != nil {
			return err
		} else if latest != b {
			return scope.ErrDenied
		}
	}
	return p.Permission(ctx, b, permission)
}
