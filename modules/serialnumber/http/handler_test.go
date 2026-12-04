package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type fakeCounter struct{}

func (fakeCounter) Next(context.Context, string, string) (int64, error) { return 1, nil }
func (fakeCounter) NextBatch(context.Context, string, string, int64) (sequence.BatchRange, error) {
	return sequence.BatchRange{Start: 1, End: 1}, nil
}

type fakeAuth struct{ allow map[string]bool }

func (a fakeAuth) Authorize(_ context.Context, p string) error {
	if a.allow[p] {
		return nil
	}
	return scope.ErrDenied
}

func scopedReq(t *testing.T, method, target string, body []byte) *http.Request {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	return req.WithContext(ctx)
}

func TestSerialNumberHTTPHandler(t *testing.T) {
	if _, err := snhttp.NewHandler(nil, nil); err == nil {
		t.Fatal("expected error on nil deps")
	}

	sources := serialnumber.NewValueSourceRegistry()
	_ = sources.RegisterCodeSet("branch", "Branch", []serialnumber.CodeSetMember{
		{Code: "TPE", DisplayName: "Taipei"},
	})
	svc, err := serialnumber.NewService(settings.NewMemoryProvider(nil), fakeCounter{}, sources)
	if err != nil {
		t.Fatal(err)
	}
	auth := fakeAuth{allow: map[string]bool{
		serialnumber.PermissionRead:   true,
		serialnumber.PermissionManage: true,
	}}
	h, err := snhttp.NewHandler(svc, auth)
	if err != nil {
		t.Fatal(err)
	}

	// Forbidden check.
	hDenied, _ := snhttp.NewHandler(svc, fakeAuth{})
	rr := httptest.NewRecorder()
	hDenied.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/catalog", nil))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rr.Code)
	}

	// GET /serial-numbers/catalog
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/catalog", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("catalog: %d %s", rr.Code, rr.Body.String())
	}

	// GET /serial-numbers/sources/{source}/values
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/sources/branch/values?q=TPE&page=1&page_size=10", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("source values: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/sources/missing/values", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing source expected 404, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/sources/branch/values?page_size=999", nil))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad page_size expected 400, got %d", rr.Code)
	}

	// POST /serial-numbers/validate
	defBody, _ := json.Marshal(serialnumber.Definition{
		Name: "ord",
		Segments: []serialnumber.Segment{
			serialnumber.LiteralSegment("ORD-"),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
			serialnumber.DiskSegment(serialnumber.DiskDigit),
		},
	})
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodPost, "/serial-numbers/validate", defBody))
	if rr.Code != http.StatusOK {
		t.Fatalf("validate: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodPost, "/serial-numbers/validate", []byte("{bad")))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad json validate expected 400, got %d", rr.Code)
	}

	// PUT /serial-numbers/dispensers/{name} (global + tenant)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodPut, "/serial-numbers/dispensers/ord?layer=global", defBody))
	if rr.Code != http.StatusOK {
		t.Fatalf("put global: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodPut, "/serial-numbers/dispensers/ord", []byte("{bad")))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("put bad json expected 400, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodPut, "/serial-numbers/dispensers/ord", []byte(`{"segments":[]}`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("put invalid def expected 400, got %d", rr.Code)
	}

	// GET /serial-numbers/dispensers & GET /serial-numbers/dispensers/{name}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/dispensers", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/dispensers/ord", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/dispensers/missing", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("get missing expected 404, got %d", rr.Code)
	}

	// DELETE /serial-numbers/dispensers/{name}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodDelete, "/serial-numbers/dispensers/missing", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("delete missing expected 404, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodDelete, "/serial-numbers/dispensers/ord?layer=global", nil))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete global expected 204, got %d", rr.Code)
	}

	// Forbidden checks on all remaining routes.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/serial-numbers/sources/branch/values"},
		{http.MethodPost, "/serial-numbers/validate"},
		{http.MethodGet, "/serial-numbers/dispensers"},
		{http.MethodGet, "/serial-numbers/dispensers/ord"},
		{http.MethodPut, "/serial-numbers/dispensers/ord"},
		{http.MethodDelete, "/serial-numbers/dispensers/ord"},
	} {
		rr = httptest.NewRecorder()
		hDenied.ServeHTTP(rr, scopedReq(t, tc.method, tc.path, nil))
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s %s expected 403, got %d", tc.method, tc.path, rr.Code)
		}
	}
}
