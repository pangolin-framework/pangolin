package policy

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/scope"
)

// RoleResolver contributes dynamic role IDs for (target, principal) at
// evaluation time (for example, roles extracted from a verified external
// ScopeBinding snapshot). Implementations MUST NOT perform blocking remote I/O
// inside an active writable UOW transaction and MUST fail closed on outage.
type RoleResolver interface {
	ResolveRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error)
}

// RoleResolverFunc adapts a function to RoleResolver.
type RoleResolverFunc func(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error)

func (f RoleResolverFunc) ResolveRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	return f(ctx, target, principal)
}

// RuleEvaluator dynamically returns Allow, Deny, or Abstain for one permission.
// Returning Deny acts as an explicit denial across both positive authorization
// and RestrictionChecker; Abstain defers to remaining layers.
type RuleEvaluator interface {
	Evaluate(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) (Decision, error)
}

// RuleEvaluatorFunc adapts a function to RuleEvaluator.
type RuleEvaluatorFunc func(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) (Decision, error)

func (f RuleEvaluatorFunc) Evaluate(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) (Decision, error) {
	return f(ctx, target, principal, permission)
}

// BatchRuleEvaluator is optionally implemented by RuleEvaluator adapters so
// EffectivePermissions can evaluate an entire permission catalog in one pass
// without N+1 lookups.
type BatchRuleEvaluator interface {
	RuleEvaluator
	EvaluateBatch(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permissions []string) (map[string]Decision, error)
}
