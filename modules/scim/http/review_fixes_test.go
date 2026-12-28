package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/scim"
	scimhttp "github.com/pangolin-framework/pangolin/modules/scim/http"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

type spyRateLimiter struct {
	lastIP string
}

func (s *spyRateLimiter) Allow(_ context.Context, sub ratelimit.Subject) (ratelimit.Decision, error) {
	s.lastIP = sub.ClientIP
	return ratelimit.Decision{Allowed: true}, nil
}

func TestSCIMHTTPETagIfMatchCountZeroAndClientIP(t *testing.T) {
	c := bound(t)
	svc, err := scim.NewService(scim.Config{ProviderID: "test", Store: scim.NewMemoryStore()})
	must(t, err)
	rl := &spyRateLimiter{}
	resolver, err := transport.NewClientResolver([]string{"10.0.0.0/8"})
	must(t, err)
	h, err := scimhttp.NewHandler(scimhttp.Options{
		Service:     svc,
		Authorizer:  &grantStub{},
		RateLimiter: rl,
		ResolveContext: func(r *http.Request) (context.Context, error) {
			var resolved context.Context
			transport.ClientMiddleware(resolver)(http.HandlerFunc(func(_ http.ResponseWriter, rr *http.Request) {
				b, _ := scope.Current(c)
				idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
					return b.Principal, b.Ref.TenantID, true
				}
				reg, rerr := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
				if rerr == nil {
					resolved, _ = reg.Bind(rr.Context(), b.Ref)
				}
			})).ServeHTTP(httptest.NewRecorder(), r)
			return resolved, nil
		},
	})
	must(t, err)

	req := func(method, url, body, ifMatch string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.RemoteAddr = "10.0.0.1:12345"
		r.Header.Set("X-Forwarded-For", "203.0.113.9")
		if ifMatch != "" {
			r.Header.Set("If-Match", ifMatch)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	wPost := req("POST", "/scim/v2/Users", `{"userName":"alice"}`, "")
	if wPost.Code != http.StatusCreated || wPost.Header().Get("ETag") != `W/"1"` {
		t.Fatalf("POST = %d ETag=%q body=%s", wPost.Code, wPost.Header().Get("ETag"), wPost.Body.String())
	}
	if rl.lastIP != "203.0.113.9" {
		t.Fatalf("rate limiter ClientIP = %q, want resolved context IP", rl.lastIP)
	}
	var created scim.UserResource
	must(t, json.Unmarshal(wPost.Body.Bytes(), &created))

	// GET emits ETag.
	wGet := req("GET", "/scim/v2/Users/"+created.ID, "", "")
	if wGet.Code != http.StatusOK || wGet.Header().Get("ETag") != `W/"1"` {
		t.Fatalf("GET ETag = %q", wGet.Header().Get("ETag"))
	}
	// Mismatched If-Match returns 412 Precondition Failed.
	if w := req("PATCH", "/scim/v2/Users/"+created.ID, `{"Operations":[{"op":"replace","path":"displayName","value":"X"}]}`, `W/"99"`); w.Code != http.StatusPreconditionFailed {
		t.Fatalf("PATCH stale If-Match = %d, want 412", w.Code)
	}
	// Matching If-Match succeeds and bumps ETag.
	wPatch := req("PATCH", "/scim/v2/Users/"+created.ID, `{"Operations":[{"op":"replace","path":"displayName","value":"Alice"}]}`, `W/"1"`)
	if wPatch.Code != http.StatusOK || wPatch.Header().Get("ETag") != `W/"2"` {
		t.Fatalf("PATCH matching If-Match = %d ETag=%q", wPatch.Code, wPatch.Header().Get("ETag"))
	}
	// Explicit ?count=0 returns total-only response with itemsPerPage=0 and empty Resources.
	wZero := req("GET", "/scim/v2/Users?count=0", "", "")
	var lr scim.ListResponse
	must(t, json.Unmarshal(wZero.Body.Bytes(), &lr))
	if wZero.Code != http.StatusOK || lr.TotalResults != 1 || lr.ItemsPerPage != 0 || len(lr.Resources.([]any)) != 0 {
		t.Fatalf("?count=0 response = %+v", lr)
	}
	// DELETE with If-Match: * succeeds.
	if w := req("DELETE", "/scim/v2/Users/"+created.ID, "", "*"); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE If-Match * = %d", w.Code)
	}
}
