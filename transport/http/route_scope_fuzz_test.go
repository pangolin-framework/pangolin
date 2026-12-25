package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func FuzzRouteScopeResolver(f *testing.F) {
	f.Add("t-1", "/orgs/acme/repos/core", "harbor.project", "p-1")
	f.Add("t-1", "/orgs/../admin", "", "")
	f.Add("", "/repos/x", "tenant", "t-1")
	f.Add("t-1", "/orgs/acme", "org.organization", "other\r\ninj")

	f.Fuzz(func(t *testing.T, tenantID, path, hdrKind, hdrID string) {
		if tenantID == "" {
			tenantID = "t-fuzz"
		}
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "u1"}, tenantID, true
		}
		reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		if err != nil {
			return
		}
		rs, err := transport.NewRouteScopeResolver(transport.RouteScopeConfig{
			Registry: reg,
			Lookup: func(_ context.Context, tid string, r *http.Request) (scope.ScopeRef, string, error) {
				if r.URL.Path == "/orgs/acme/repos/core" {
					return scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid}, "v1", nil
				}
				return scope.ScopeRef{}, "", nil
			},
		})
		if err != nil {
			return
		}
		if path == "" || path[0] != '/' {
			path = "/" + path
		}
		req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
		req.URL.Path = path
		if hdrKind != "" {
			req.Header.Set("X-Scope-Kind", hdrKind)
		}
		if hdrID != "" {
			req.Header.Set("X-Scope-ID", hdrID)
		}
		baseCtx := req.Context()
		_, _ = rs.Resolve(baseCtx, req)
	})
}
