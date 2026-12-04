package identity

import (
	"context"
	"errors"
	"strings"

	"github.com/pangolin-framework/pangolin/security/scope"
)

var (
	// ErrImpersonationDenied indicates impersonation is forbidden by policy,
	// self-impersonation was attempted, or chained impersonation was attempted.
	ErrImpersonationDenied = errors.New("IMPERSONATION_DENIED")
	// ErrImpersonationAuditFailed indicates mandatory audit recording failed,
	// so impersonation failed closed.
	ErrImpersonationAuditFailed = errors.New("IMPERSONATION_AUDIT_FAILED")
)

// ImpersonationRequest describes an administrator acting as another principal.
type ImpersonationRequest struct {
	Target scope.PrincipalRef
	Tenant string
	Reason string
}

// Impersonator enforces authorization, prevents chained/self impersonation,
// requires mandatory audit recording, and installs the immutable Actor+Subject
// identity into context.Context.
type Impersonator struct {
	Authorize func(ctx context.Context, actor, target scope.PrincipalRef, tenant string) error
	Audit     func(ctx context.Context, actor, target scope.PrincipalRef, tenant, reason string) error
}

// Impersonate validates the acting identity, checks authorization, records the
// mandatory audit trail, and returns a new context whose Subject is req.Target
// and whose Actor is the original authenticated principal.
func (i *Impersonator) Impersonate(ctx context.Context, req ImpersonationRequest) (context.Context, error) {
	if i == nil || ctx == nil || i.Authorize == nil || i.Audit == nil {
		return nil, ErrImpersonationDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Never allow nested/chained impersonation.
	if IsImpersonating(ctx) {
		return nil, ErrImpersonationDenied
	}
	actor, _, ok := Identity(ctx)
	if !ok || actor.ID == "" {
		return nil, ErrUnauthenticated
	}
	req.Tenant = strings.TrimSpace(req.Tenant)
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Target.ID == "" || (req.Target.Kind != PrincipalUser && req.Target.Kind != PrincipalService) || req.Tenant == "" || req.Reason == "" {
		return nil, ErrImpersonationDenied
	}
	if actor == req.Target {
		return nil, ErrImpersonationDenied
	}
	if err := i.Authorize(ctx, actor, req.Target, req.Tenant); err != nil {
		return nil, errors.Join(ErrImpersonationDenied, err)
	}
	if err := i.Audit(ctx, actor, req.Target, req.Tenant, req.Reason); err != nil {
		return nil, errors.Join(ErrImpersonationAuditFailed, err)
	}
	_, assurances, _ := Method(ctx)
	actorCopy := actor
	res, err := complete(Result{
		Status:     StatusAuthenticated,
		Principal:  req.Target,
		Actor:      &actorCopy,
		Tenant:     req.Tenant,
		Method:     MethodImpersonation,
		Assurances: append(assurances, "impersonated"),
	})
	if err != nil {
		return nil, err
	}
	return install(ctx, res)
}
