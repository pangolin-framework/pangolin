package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/scim"
	scimhttp "github.com/pangolin-framework/pangolin/modules/scim/http"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowPerm string

func (a allowPerm) Authorize(_ context.Context, code string) error {
	if string(a) == "*" || string(a) == code {
		return nil
	}
	return scope.ErrDenied
}

func TestSCIMHTTPFullLifecycleAndGuards(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	svc, err := scim.NewService(scim.Config{ProviderID: "entra", Store: scim.NewMemoryStore(), Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scimhttp.NewHandler(scimhttp.Options{Service: svc}); err == nil {
		t.Fatalf("expected nil Authorizer rejected")
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "idp"}, "t-1", true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	bound, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})

	rl, err := ratelimit.NewEngine(ratelimit.NewMemoryStore(), []ratelimit.Rule{
		{Name: "scim-tenant", Dimension: ratelimit.DimensionTenant, Algorithm: ratelimit.FixedWindow, Limit: 50, Window: time.Minute},
	}, ratelimit.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	h, err := scimhttp.NewHandler(scimhttp.Options{
		Service:      svc,
		Authorizer:   allowPerm(scim.PermissionProvision),
		RateLimiter:  rl,
		MaxBodyBytes: 4096,
		ResolveContext: func(*http.Request) (context.Context, error) {
			return bound, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := func(method, target, body string) *httptest.ResponseRecorder {
		var r *http.Request
		if body == "" {
			r = httptest.NewRequest(method, target, nil)
		} else {
			r = httptest.NewRequest(method, target, bytes.NewBufferString(body))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Discovery
	for _, p := range []string{"/scim/v2/ServiceProviderConfig", "/scim/v2/ResourceTypes", "/scim/v2/Schemas"} {
		w := req(http.MethodGet, p, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "application/scim+json") {
			t.Fatalf("GET %s -> %d ct=%s", p, w.Code, w.Header().Get("Content-Type"))
		}
	}
	// Create -> Get -> List -> Patch -> Put -> Delete User
	w := req(http.MethodPost, "/scim/v2/Users", `{"userName":"alice@corp.test","displayName":"Alice"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /Users -> %d %s", w.Code, w.Body.String())
	}
	var created scim.UserResource
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if w := req(http.MethodGet, "/scim/v2/Users/"+created.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("GET /Users/id -> %d", w.Code)
	}
	if w := req(http.MethodGet, `/scim/v2/Users?filter=password+eq+%22x%22`, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("disallowed filter -> %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodPatch, "/scim/v2/Users/"+created.ID, `{"Operations":[{"op":"Replace","path":"active","value":"False"}]}`); w.Code != http.StatusOK {
		t.Fatalf("PATCH /Users/id -> %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodPut, "/scim/v2/Users/"+created.ID, `{"userName":"alice@corp.test","displayName":"Alice2","active":true}`); w.Code != http.StatusOK {
		t.Fatalf("PUT /Users/id -> %d %s", w.Code, w.Body.String())
	}
	// Oversized payload rejected with 413.
	if w := req(http.MethodPost, "/scim/v2/Users", strings.Repeat("a", 5000)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize -> %d, want 413", w.Code)
	}
	// Group lifecycle
	gw := req(http.MethodPost, "/scim/v2/Groups", `{"displayName":"Ops"}`)
	if gw.Code != http.StatusCreated {
		t.Fatalf("POST /Groups -> %d %s", gw.Code, gw.Body.String())
	}
	var grp scim.GroupResource
	_ = json.Unmarshal(gw.Body.Bytes(), &grp)
	if w := req(http.MethodGet, "/scim/v2/Groups", ""); w.Code != http.StatusOK {
		t.Fatalf("GET /Groups -> %d", w.Code)
	}
	if w := req(http.MethodPatch, "/scim/v2/Groups/"+grp.ID, `{"Operations":[{"op":"Add","path":"members","value":[{"value":"`+created.ID+`"}]}]}`); w.Code != http.StatusOK {
		t.Fatalf("PATCH /Groups/id -> %d %s", w.Code, w.Body.String())
	}
	if w := req(http.MethodPut, "/scim/v2/Groups/"+grp.ID, `{"displayName":"Ops2"}`); w.Code != http.StatusOK {
		t.Fatalf("PUT /Groups/id -> %d", w.Code)
	}
	if w := req(http.MethodDelete, "/scim/v2/Groups/"+grp.ID, ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE /Groups/id -> %d", w.Code)
	}
	if w := req(http.MethodDelete, "/scim/v2/Users/"+created.ID, ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE /Users/id -> %d", w.Code)
	}
	// Unauthorized denied.
	denyH, _ := scimhttp.NewHandler(scimhttp.Options{
		Service: svc, Authorizer: allowPerm("other.perm"),
		ResolveContext: func(*http.Request) (context.Context, error) { return bound, nil },
	})
	dw := httptest.NewRecorder()
	denyH.ServeHTTP(dw, httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil))
	if dw.Code != http.StatusForbidden {
		t.Fatalf("denied -> %d, want 403", dw.Code)
	}
}
