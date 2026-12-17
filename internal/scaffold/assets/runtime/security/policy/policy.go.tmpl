// Package policy implements deny-by-default, scope-specific authorization.
package policy

import (
	"context"
	"slices"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type Decision uint8

const (
	Abstain Decision = iota
	Allow
	Deny
)

// Rules are one authoritative permission snapshot for exactly one scope.
// Feature/settings are deliberately absent: availability never grants access.
type Rules struct {
	User   Decision
	Roles  []Decision
	Tenant Decision
	System Decision
}

func Allowed(r Rules) bool {
	if r.User == Deny {
		return false
	}
	if r.User == Allow {
		return true
	}
	roleAllow := false
	for _, d := range r.Roles {
		if d == Deny {
			return false
		}
		if d == Allow {
			roleAllow = true
		}
	}
	if roleAllow {
		return true
	}
	if r.Tenant != Abstain {
		return r.Tenant == Allow
	}
	return r.System == Allow
}

// RulesExplicitlyDenied reports whether any authority layer (user, role,
// tenant, or system) explicitly denies the permission.
func RulesExplicitlyDenied(r Rules) bool {
	return r.User == Deny || slices.Contains(r.Roles, Deny) || r.Tenant == Deny || r.System == Deny
}

type Authorizer interface {
	Authorize(context.Context, string) error
}

// PrincipalAuthorizer evaluates positive permission authorization for an
// explicit (target, principal) pair without mutating context identity.
type PrincipalAuthorizer interface {
	AuthorizePrincipal(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) error
}

// RestrictionChecker enforces strictly narrowing restrictions (scope-kind
// validity, explicit denies across all authority layers, and ancestor explicit
// denies) for an explicit (target, principal) pair. It never grants positive
// access on its own.
type RestrictionChecker interface {
	CheckRestrictions(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) error
}

type ResourcePolicy func(context.Context) error

// Require is also called inside sensitive application use cases. Membership,
// permissions, resource policy and upper restrictions must all permit the action.
func Require(ctx context.Context, a Authorizer, permission string, resource ResourcePolicy) error {
	if ctx == nil || a == nil || permission == "" {
		return scope.ErrDenied
	}
	if _, ok := scope.Current(ctx); !ok {
		return scope.ErrDenied
	}
	if err := identity.CheckDelegation(ctx, permission); err != nil {
		return err
	}
	if err := a.Authorize(ctx, permission); err != nil {
		return err
	}
	if resource != nil {
		return resource(ctx)
	}
	return nil
}
