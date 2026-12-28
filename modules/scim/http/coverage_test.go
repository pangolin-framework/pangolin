package http_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/scim"
	scimhttp "github.com/pangolin-framework/pangolin/modules/scim/http"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type errRL struct{ err error }

func (e errRL) Allow(context.Context, ratelimit.Subject) (ratelimit.Decision, error) {
	return ratelimit.Decision{}, e.err
}

func TestSCIMHTTPErrorMappingAndUOWCoverage(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable,
	})
	svc, _ := scim.NewService(scim.Config{ProviderID: "entra", Store: scim.NewMemoryStore(), Clock: clk})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "idp"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	bound, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})

	// Rate limit exceeded (429).
	rl, _ := ratelimit.NewEngine(ratelimit.NewMemoryStore(), []ratelimit.Rule{
		{Name: "tight", Dimension: ratelimit.DimensionTenant, Algorithm: ratelimit.FixedWindow, Limit: 1, Window: time.Minute},
	}, ratelimit.WithClock(clk))
	h, err := scimhttp.NewHandler(scimhttp.Options{
		Service: svc, Authorizer: allowPerm(scim.PermissionProvision), UOW: mgr, RateLimiter: rl,
		ResolveContext: func(r *http.Request) (context.Context, error) {
			if r.Header.Get("X-Fail") == "1" {
				return nil, errors.New("bad token")
			}
			if r.Header.Get("X-NoScope") == "1" {
				return context.Background(), nil
			}
			return bound, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	do := func(m, p, b string, hdr map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(m, p, bytes.NewBufferString(b))
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := do(http.MethodGet, "/scim/v2/Users", "", map[string]string{"X-Fail": "1"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("auth fail -> %d", w.Code)
	}
	if w := do(http.MethodGet, "/scim/v2/Users", "", map[string]string{"X-NoScope": "1"}); w.Code != http.StatusForbidden {
		t.Fatalf("no scope -> %d", w.Code)
	}
	// First request consumes the single RL token; second gets 429.
	if w := do(http.MethodGet, "/scim/v2/Users?startIndex=1&count=10", "", nil); w.Code != http.StatusOK {
		t.Fatalf("ok -> %d %s", w.Code, w.Body.String())
	}
	if w := do(http.MethodGet, "/scim/v2/Users", "", nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limited -> %d", w.Code)
	}

	// Handler without RL exercising 400/404/409 error mappings.
	h2, _ := scimhttp.NewHandler(scimhttp.Options{
		Service: svc, Authorizer: allowPerm(scim.PermissionProvision), UOW: mgr,
		ResolveContext: func(*http.Request) (context.Context, error) { return bound, nil },
	})
	do2 := func(m, p, b string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(m, p, bytes.NewBufferString(b))
		w := httptest.NewRecorder()
		h2.ServeHTTP(w, r)
		return w
	}
	if w := do2(http.MethodPost, "/scim/v2/Users", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("empty body -> %d", w.Code)
	}
	if w := do2(http.MethodPost, "/scim/v2/Users", "{bad"); w.Code != http.StatusBadRequest {
		t.Fatalf("bad json -> %d", w.Code)
	}
	if w := do2(http.MethodGet, "/scim/v2/Users/missing", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing user -> %d", w.Code)
	}
	if w := do2(http.MethodDelete, "/scim/v2/Users/missing", ""); w.Code != http.StatusNotFound {
		t.Fatalf("delete missing user -> %d", w.Code)
	}
	if w := do2(http.MethodGet, "/scim/v2/Groups/missing", ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing group -> %d", w.Code)
	}
	if w := do2(http.MethodDelete, "/scim/v2/Groups/missing", ""); w.Code != http.StatusNotFound {
		t.Fatalf("delete missing group -> %d", w.Code)
	}
	if w := do2(http.MethodPost, "/scim/v2/Users", `{"userName":"dup@corp.test"}`); w.Code != http.StatusCreated {
		t.Fatalf("create -> %d", w.Code)
	}
	if w := do2(http.MethodPost, "/scim/v2/Users", `{"userName":"dup@corp.test"}`); w.Code != http.StatusConflict {
		t.Fatalf("dup -> %d", w.Code)
	}
	// Trigger ErrInvalidSyntax, ErrMutability, decode failures on PUT/PATCH Users & Groups, and 503 RL error.
	if w := do2(http.MethodPost, "/scim/v2/Users", `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("missing userName -> %d", w.Code)
	}
	if w := do2(http.MethodPut, "/scim/v2/Users/x", `{bad`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad PUT User -> %d", w.Code)
	}
	if w := do2(http.MethodPatch, "/scim/v2/Users/x", `{bad`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad PATCH User -> %d", w.Code)
	}
	if w := do2(http.MethodPost, "/scim/v2/Groups", `{bad`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad POST Group -> %d", w.Code)
	}
	if w := do2(http.MethodPut, "/scim/v2/Groups/x", `{bad`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad PUT Group -> %d", w.Code)
	}
	if w := do2(http.MethodPatch, "/scim/v2/Groups/x", `{bad`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad PATCH Group -> %d", w.Code)
	}
	if w := do2(http.MethodPut, "/scim/v2/Users/missing", `{"userName":"m@corp.test"}`); w.Code != http.StatusNotFound {
		t.Fatalf("PUT missing user -> %d", w.Code)
	}
	if w := do2(http.MethodPut, "/scim/v2/Groups/missing", `{"displayName":"m"}`); w.Code != http.StatusNotFound {
		t.Fatalf("PUT missing group -> %d", w.Code)
	}
	if w := do2(http.MethodPatch, "/scim/v2/Groups/missing", `{"Operations":[]}`); w.Code != http.StatusNotFound {
		t.Fatalf("PATCH missing group -> %d", w.Code)
	}
	if w := do2(http.MethodGet, `/scim/v2/Groups?filter=badfield+eq+%22x%22`, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad Group filter -> %d", w.Code)
	}
	cu, _ := svc.CreateUser(bound, scim.UserResource{UserName: "mut@corp.test"})
	if w := do2(http.MethodPatch, "/scim/v2/Users/"+cu.ID, `{"Operations":[{"op":"replace","path":"id","value":"x"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("mutability -> %d", w.Code)
	}
	hRL503, _ := scimhttp.NewHandler(scimhttp.Options{
		Service: svc, Authorizer: allowPerm(scim.PermissionProvision), RateLimiter: errRL{err: errors.New("rl down")},
		ResolveContext: func(*http.Request) (context.Context, error) { return bound, nil },
	})
	w503 := httptest.NewRecorder()
	hRL503.ServeHTTP(w503, httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil))
	if w503.Code != http.StatusServiceUnavailable {
		t.Fatalf("RL error -> %d, want 503", w503.Code)
	}
}
