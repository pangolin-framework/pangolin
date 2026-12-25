// Package identity defines the protocol-independent identity/authentication
// contract, the trusted orchestration that completes and installs verified
// identity, and the private context storage read by resolvers.
//
// Verifiers are trusted, explicitly registered adapters: they verify one
// credential kind and return a Result. Only the pipeline in this package
// validates the result and installs identity; HTTP bodies, DTOs and custom
// verifiers cannot install a principal. Unfinished challenge or pending
// outcomes never install a usable authenticated principal.
package identity

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type identity struct {
	delegation      KeyDelegation
	scopeConstraint KeyScopeConstraint
	hasScopeLimit   bool
	principal       scope.PrincipalRef
	actor           *scope.PrincipalRef
	tenant          string
	method          string
	assurances      []string
}

var identityVar = ambient.New[identity]()

// Identity reads only verified identity installed by this package's trusted
// pipeline. The tenant is a credential hint; authorization still happens in
// the tenant/scope resolvers.
func Identity(ctx context.Context) (scope.PrincipalRef, string, bool) {
	v, ok := value(ctx)
	if !ok {
		return scope.PrincipalRef{}, "", false
	}
	return v.principal, v.tenant, true
}

// Method reads the immutable, non-secret authentication metadata: how the
// principal authenticated (for example "jwt" or "session") and the assurance
// factors the verifier reported. Raw tokens and secrets are never stored.
func Method(ctx context.Context) (string, []string, bool) {
	v, ok := value(ctx)
	if !ok {
		return "", nil, false
	}
	return v.method, append([]string(nil), v.assurances...), true
}

// Actor returns the real acting administrator principal when the current
// request is running under impersonation. For non-impersonated requests it
// returns (zero, false).
func Actor(ctx context.Context) (scope.PrincipalRef, bool) {
	v, ok := value(ctx)
	if !ok || v.actor == nil {
		return scope.PrincipalRef{}, false
	}
	return *v.actor, true
}

// IsImpersonating reports whether ctx holds an impersonated subject identity.
func IsImpersonating(ctx context.Context) bool {
	_, ok := Actor(ctx)
	return ok
}

func value(ctx context.Context) (identity, bool) {
	return identityVar.Current(ctx)
}

// install stores a completed, validated result under the private context key.
// Installed metadata is copied so later mutation cannot change it.
func install(ctx context.Context, result Result) (context.Context, error) {
	if ctx == nil {
		return nil, ErrUnauthenticated
	}
	var actorCopy *scope.PrincipalRef
	if result.Actor != nil {
		a := *result.Actor
		actorCopy = &a
	}
	// A verifier that drops the key metadata must never turn an API key
	// into an unrestricted user session.
	if result.Method == MethodAPIKey && result.Principal.Kind == PrincipalUser && result.Delegation == nil {
		return nil, ErrUnauthenticated
	}
	var key KeyDelegation
	if result.Delegation != nil {
		key = *result.Delegation
		if result.Method != MethodAPIKey || result.Actor != nil || key.ID == "" || key.Check == nil || key.Scope.TenantID != result.Tenant || scope.Validate(key.Scope) != nil {
			return nil, ErrUnauthenticated
		}
	}
	var sc KeyScopeConstraint
	var hasSC bool
	if result.ScopeConstraint != nil {
		if result.Method != MethodAPIKey || !result.ScopeConstraint.valid(result.Tenant) {
			return nil, ErrUnauthenticated
		}
		sc = *result.ScopeConstraint
		sc.Policy = sc.effectivePolicy()
		sc.Allowlist = append([]scope.ScopeRef(nil), sc.Allowlist...)
		hasSC = true
	}
	return identityVar.With(ctx, identity{
		delegation:      key,
		scopeConstraint: sc,
		hasScopeLimit:   hasSC,
		principal:       result.Principal,
		actor:           actorCopy,
		tenant:          result.Tenant,
		method:          result.Method,
		assurances:      append([]string(nil), result.Assurances...),
	}), nil
}

// WithAnonymous installs a strictly scoped anonymous read-only principal for
// endpoints that explicitly opt in with WithAnonymousAllowed. It never installs
// a user or service principal and requires a non-empty tenantID.
func WithAnonymous(ctx context.Context, tenantID string) (context.Context, error) {
	if ctx == nil || tenantID == "" || tenantID == "*" {
		return nil, ErrUnauthenticated
	}
	return identityVar.With(ctx, identity{
		principal: scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous},
		tenant:    tenantID,
		method:    "anonymous",
	}), nil
}

// KeyScope returns a detached copy of the verified API key scope constraint, if any.
func KeyScope(ctx context.Context) (KeyScopeConstraint, bool) {
	v, ok := value(ctx)
	if !ok || !v.hasScopeLimit {
		return KeyScopeConstraint{}, false
	}
	cp := v.scopeConstraint
	cp.Allowlist = append([]scope.ScopeRef(nil), cp.Allowlist...)
	return cp, true
}

// complete validates a verifier result. Authenticated results must carry a
// valid user or service principal; challenge and pending results report the
// unfinished outcome and never install identity. Challenge metadata is
// detached from the verifier-owned value before being reported.
func complete(result Result) (Result, error) {
	switch result.Status {
	case StatusAuthenticated:
		if result.Challenge != nil || result.Principal.ID == "" || result.Tenant == "" || result.Method == "" ||
			(result.Principal.Kind != PrincipalUser && result.Principal.Kind != PrincipalService) {
			return Result{}, ErrUnauthenticated
		}
		if result.Actor != nil {
			if result.Actor.ID == "" ||
				(result.Actor.Kind != PrincipalUser && result.Actor.Kind != PrincipalService) ||
				*result.Actor == result.Principal {
				return Result{}, ErrUnauthenticated
			}
		}
		return result, nil
	case StatusChallenge:
		if result.Challenge == nil {
			return Result{}, ErrUnauthenticated
		}
		return Result{Status: result.Status, Challenge: detach(result.Challenge)}, &ChallengeError{Challenge: *detach(result.Challenge)}
	case StatusPending:
		if result.Challenge == nil {
			return Result{}, ErrUnauthenticated
		}
		return Result{Status: result.Status, Challenge: detach(result.Challenge)}, &PendingError{Challenge: *detach(result.Challenge)}
	}
	return Result{}, ErrUnauthenticated
}

// detach copies challenge metadata so later mutation of the verifier-owned
// value cannot change what callers already received.
func detach(c *Challenge) *Challenge {
	return &Challenge{ID: c.ID, Reason: c.Reason, Methods: append([]string(nil), c.Methods...)}
}

// DelegatedKey reads the immutable, non-secret source of a creator identity.
func DelegatedKey(ctx context.Context) (string, scope.ScopeRef, bool) {
	v, ok := value(ctx)
	return v.delegation.ID, v.delegation.Scope, ok && v.delegation.ID != ""
}

// CheckDelegation enforces credential limits in addition to user permissions.
func CheckDelegation(ctx context.Context, permission string) error {
	v, ok := value(ctx)
	if !ok || v.delegation.ID == "" {
		return nil
	}
	b, bound := scope.Current(ctx)
	if !bound || b.Principal != v.principal || permission == "" {
		return scope.ErrDenied
	}
	pol := v.scopeConstraint.effectivePolicy()
	if b.Ref != v.delegation.Scope && (!v.hasScopeLimit || pol == ScopePolicyExact) {
		return scope.ErrDenied
	}
	return v.delegation.Check(ctx, permission)
}
