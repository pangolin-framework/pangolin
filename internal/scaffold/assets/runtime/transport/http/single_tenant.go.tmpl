package http

import (
	"context"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

// SingleTenantResolvers returns ready-to-wire ResolveTenant and ResolveScope
// callbacks for EndpointConfig or PipelineOptions backed by a SingleTenant
// preset. Routes need no tenant or scope hints; if a caller supplies a foreign
// X-Tenant-ID, X-Scope-Kind, or X-Scope-ID header, resolution fails closed.
func SingleTenantResolvers(st *tenancy.SingleTenant) (
	resolveTenant func(context.Context, *http.Request) (context.Context, error),
	resolveScope func(context.Context, *http.Request) (context.Context, error),
) {
	resolveTenant = func(ctx context.Context, r *http.Request) (context.Context, error) {
		if st == nil || r == nil {
			return nil, scope.ErrDenied
		}
		return st.ResolveTenantWithHints(ctx, "", r.Header.Get("X-Tenant-ID"))
	}
	resolveScope = func(ctx context.Context, r *http.Request) (context.Context, error) {
		if st == nil || r == nil {
			return nil, scope.ErrDenied
		}
		if kind := strings.TrimSpace(r.Header.Get("X-Scope-Kind")); kind != "" && kind != "tenant" {
			return nil, scope.ErrDenied
		}
		if id := strings.TrimSpace(r.Header.Get("X-Scope-ID")); id != "" && id != st.TenantID() {
			return nil, scope.ErrDenied
		}
		return st.Bind(ctx)
	}
	return resolveTenant, resolveScope
}

// WithSingleTenant returns a copy of base configured with st's ResolveTenant,
// ResolveScope, and Authorize callbacks (preserving an explicit Authorize if
// base already provided one).
func WithSingleTenant(base EndpointConfig, st *tenancy.SingleTenant) EndpointConfig {
	rt, rs := SingleTenantResolvers(st)
	base.ResolveTenant = rt
	base.ResolveScope = rs
	if base.Authorize == nil && st != nil {
		base.Authorize = st.Authorize
	}
	return base
}
