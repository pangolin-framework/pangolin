package http_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/features"
	feathttp "github.com/pangolin-framework/pangolin/platform/features/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type errEditionStore struct{ err error }

func (e errEditionStore) UpsertEdition(context.Context, features.Edition) error { return e.err }
func (e errEditionStore) GetEdition(context.Context, string) (features.Edition, bool, error) {
	return features.Edition{}, false, e.err
}
func (e errEditionStore) ListEditions(context.Context) ([]features.Edition, error) { return nil, e.err }
func (e errEditionStore) DeleteEdition(context.Context, string) error              { return e.err }
func (e errEditionStore) AssignTenantEdition(context.Context, string, string) error {
	return e.err
}
func (e errEditionStore) GetTenantEdition(context.Context, string) (string, bool, error) {
	return "", false, e.err
}
func (e errEditionStore) SetTenantOverride(context.Context, string, string, string) error {
	return e.err
}
func (e errEditionStore) DeleteTenantOverride(context.Context, string, string) error { return e.err }
func (e errEditionStore) ListTenantOverrides(context.Context, string) (map[string]string, error) {
	return nil, e.err
}

func TestFeaturesHTTPHandlerErrors(t *testing.T) {
	reg, _ := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "storage"}).
		Add(features.FeatureDefinition{Name: "storage.export", Group: "storage", Kind: features.Toggle, DefaultValue: "false"}).
		Build()
	if _, err := feathttp.NewHandler(nil, nil, nil, nil); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	store := features.NewMemoryEditionStore()
	eval, _ := features.NewPlanEvaluator(reg, store, allowAuth{})
	h, _ := feathttp.NewHandler(reg, store, eval, allowAuth{})
	deniedH, _ := feathttp.NewHandler(reg, store, eval, allowAuth{deny: true})

	boomStore := errEditionStore{err: errors.New("db err")}
	boomEval, _ := features.NewPlanEvaluator(reg, boomStore, allowAuth{})
	boomH, _ := feathttp.NewHandler(reg, boomStore, boomEval, allowAuth{})

	cases := []struct {
		handler http.Handler
		method  string
		path    string
		body    string
		want    int
	}{
		// Denied on every route
		{deniedH, http.MethodGet, "/editions/definitions", "", http.StatusForbidden},
		{deniedH, http.MethodPut, "/editions/p", `{}`, http.StatusForbidden},
		{deniedH, http.MethodDelete, "/editions/p", "", http.StatusForbidden},
		{deniedH, http.MethodPut, "/tenants/t1/edition", `{}`, http.StatusForbidden},
		{deniedH, http.MethodGet, "/tenants/t1/features", "", http.StatusForbidden},
		{deniedH, http.MethodPut, "/tenants/t1/features/storage.export", `{}`, http.StatusForbidden},
		{deniedH, http.MethodDelete, "/tenants/t1/features/storage.export", "", http.StatusForbidden},
		// Bad requests & validation
		{h, http.MethodPut, "/editions/p", `{bad`, http.StatusBadRequest},
		{h, http.MethodPut, "/editions/p", `{"code":"p","features":{"unknown":"true"}}`, http.StatusBadRequest},
		{h, http.MethodPut, "/editions/p", `{"code":"p","features":{"storage.export":"notbool"}}`, http.StatusBadRequest},
		{h, http.MethodPut, "/editions/p", `{"code":""}`, http.StatusBadRequest},
		{h, http.MethodPut, "/tenants/t1/edition", `{}`, http.StatusBadRequest},
		{h, http.MethodPut, "/tenants/t1/edition", `{"edition_id":"missing"}`, http.StatusNotFound},
		{h, http.MethodPut, "/tenants/t1/features/unknown", `{"value":"true"}`, http.StatusBadRequest},
		{h, http.MethodPut, "/tenants/t1/features/storage.export", `{bad`, http.StatusBadRequest},
		{h, http.MethodPut, "/tenants/t1/features/storage.export", `{"value":"notbool"}`, http.StatusBadRequest},
		// Store failures (must return sanitized 500, never 400 leaking raw DB error!)
		{boomH, http.MethodGet, "/editions", "", http.StatusInternalServerError},
		{boomH, http.MethodPut, "/editions/p", `{"code":"p"}`, http.StatusInternalServerError},
		{boomH, http.MethodDelete, "/editions/p", "", http.StatusInternalServerError},
		{boomH, http.MethodPut, "/tenants/t1/edition", `{"edition_id":"p"}`, http.StatusInternalServerError},
		{boomH, http.MethodGet, "/tenants/t1/features", "", http.StatusInternalServerError},
		{boomH, http.MethodPut, "/tenants/t1/features/storage.export", `{"value":"true"}`, http.StatusInternalServerError},
		{boomH, http.MethodDelete, "/tenants/t1/features/storage.export", "", http.StatusInternalServerError},
		// Pagination validation & trailing JSON garbage
		{h, http.MethodGet, "/editions?limit=0", "", http.StatusBadRequest},
		{h, http.MethodGet, "/editions?limit=abc", "", http.StatusBadRequest},
		{h, http.MethodGet, "/editions?offset=-1", "", http.StatusBadRequest},
		{h, http.MethodGet, "/editions?limit=9999&offset=10", "", http.StatusOK},
		{h, http.MethodPut, "/editions/p", `{"code":"p"}{"extra":1}`, http.StatusBadRequest},
		// Store returning ErrInvalid maps cleanly to 400
		{func() http.Handler {
			invStore := errEditionStore{err: features.ErrInvalid}
			invEval, _ := features.NewPlanEvaluator(reg, invStore, allowAuth{})
			ih, _ := feathttp.NewHandler(reg, invStore, invEval, allowAuth{})
			return ih
		}(), http.MethodPut, "/editions/p", `{"code":"p"}`, http.StatusBadRequest},
		{func() http.Handler {
			invStore := errEditionStore{err: features.ErrInvalid}
			invEval, _ := features.NewPlanEvaluator(reg, invStore, allowAuth{})
			ih, _ := feathttp.NewHandler(reg, invStore, invEval, allowAuth{})
			return ih
		}(), http.MethodDelete, "/editions/p", "", http.StatusBadRequest},
		{func() http.Handler {
			invStore := errEditionStore{err: features.ErrInvalid}
			invEval, _ := features.NewPlanEvaluator(reg, invStore, allowAuth{})
			ih, _ := feathttp.NewHandler(reg, invStore, invEval, allowAuth{})
			return ih
		}(), http.MethodPut, "/tenants/t1/edition", `{"edition_id":"p"}`, http.StatusBadRequest},
		{func() http.Handler {
			invStore := errEditionStore{err: features.ErrInvalid}
			invEval, _ := features.NewPlanEvaluator(reg, invStore, allowAuth{})
			ih, _ := feathttp.NewHandler(reg, invStore, invEval, allowAuth{})
			return ih
		}(), http.MethodPut, "/tenants/t1/features/storage.export", `{"value":"true"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		tc.handler.ServeHTTP(rec, adminReq(t, tc.method, tc.path, bytes.NewBufferString(tc.body)))
		if rec.Code != tc.want {
			t.Fatalf("%s %s: got %d want %d body=%s", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "db err") {
			t.Fatalf("%s %s leaked raw internal error: %s", tc.method, tc.path, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
			t.Fatalf("%s %s missing admin Cache-Control no-store header, got %q", tc.method, tc.path, got)
		}
	}

	// Adversarial cross-tenant IDOR, unbound scope, non-host global edit, and oversized body tests.
	tenantReq := func(tid, method, target, body string) *http.Request {
		sreg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
		}, stubProv{})
		ctx, err := sreg.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
		if err != nil {
			t.Fatal(err)
		}
		return httptest.NewRequest(method, target, bytes.NewBufferString(body)).WithContext(ctx)
	}

	// Self-tenant read succeeds.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, tenantReq("t1", http.MethodGet, "/tenants/t1/features", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("self-tenant GET failed: %d %s", rec.Code, rec.Body.String())
	}
	// Cross-tenant IDOR on all 4 tenant routes MUST be denied (403).
	for _, idor := range []struct{ method, path, body string }{
		{http.MethodGet, "/tenants/t2/features", ""},
		{http.MethodPut, "/tenants/t2/edition", `{"edition_id":"pro"}`},
		{http.MethodPut, "/tenants/t2/features/storage.export", `{"value":"true"}`},
		{http.MethodDelete, "/tenants/t2/features/storage.export", ""},
		// Non-host tenant cannot mutate global editions.
		{http.MethodPut, "/editions/pro", `{"code":"pro"}`},
		{http.MethodDelete, "/editions/pro", ""},
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, tenantReq("t1", idor.method, idor.path, idor.body))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("IDOR %s %s expected 403, got %d body=%s", idor.method, idor.path, rec.Code, rec.Body.String())
		}
	}
	// Unbound context fails closed.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/editions", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unbound request expected 403, got %d", rec.Code)
	}
	// Untrimmed tenantID path segment rejected.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodGet, "/tenants/%20t1/features", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("untrimmed tenantID expected 400, got %d", rec.Code)
	}
	// Oversized JSON payload rejected with 413.
	huge := `{"code":"` + strings.Repeat("a", 70*1024) + `"}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodPut, "/editions/big", bytes.NewBufferString(huge)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body expected 413, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Pagination returns bounded slice.
	_ = store.UpsertEdition(context.Background(), features.Edition{ID: "e1", Code: "a"})
	_ = store.UpsertEdition(context.Background(), features.Edition{ID: "e2", Code: "b"})
	_ = store.UpsertEdition(context.Background(), features.Edition{ID: "e3", Code: "c"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodGet, "/editions?limit=2&offset=1", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":3`) || !strings.Contains(rec.Body.String(), `"limit":2`) {
		t.Fatalf("pagination response unexpected: %d %s", rec.Code, rec.Body.String())
	}
}
