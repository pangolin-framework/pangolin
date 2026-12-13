package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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
		serialnumber.PermissionRead:         true,
		serialnumber.PermissionManage:       true,
		serialnumber.PermissionManageGlobal: true,
	}}
	h, err := snhttp.NewHandler(svc, auth)
	if err != nil {
		t.Fatal(err)
	}
	// Tenant-only manager without PermissionManageGlobal.
	hTenantOnly, err := snhttp.NewHandler(svc, fakeAuth{allow: map[string]bool{
		serialnumber.PermissionRead:   true,
		serialnumber.PermissionManage: true,
	}})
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
		{http.MethodPut, "/serial-numbers/dispensers/ord?layer=bogus"},
		{http.MethodDelete, "/serial-numbers/dispensers/ord"},
	} {
		rr = httptest.NewRecorder()
		hDenied.ServeHTTP(rr, scopedReq(t, tc.method, tc.path, nil))
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s %s expected 403, got %d", tc.method, tc.path, rr.Code)
		}
	}

	// SN-1: Tenant user with only PermissionManage MUST be forbidden on ?layer=global.
	rr = httptest.NewRecorder()
	hTenantOnly.ServeHTTP(rr, scopedReq(t, http.MethodPut, "/serial-numbers/dispensers/ord?layer=global", defBody))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("tenant-only PUT ?layer=global expected 403, got %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	hTenantOnly.ServeHTTP(rr, scopedReq(t, http.MethodDelete, "/serial-numbers/dispensers/ord?layer=global", nil))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("tenant-only DELETE ?layer=global expected 403, got %d %s", rr.Code, rr.Body.String())
	}
	// Explicit ?layer=tenant succeeds for tenant-only manager, while unknown ?layer= returns 400.
	rr = httptest.NewRecorder()
	hTenantOnly.ServeHTTP(rr, scopedReq(t, http.MethodPut, "/serial-numbers/dispensers/ord?layer=tenant", defBody))
	if rr.Code != http.StatusOK {
		t.Fatalf("tenant-only PUT ?layer=tenant expected 200, got %d %s", rr.Code, rr.Body.String())
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPut, "/serial-numbers/dispensers/ord?layer=bogus"},
		{http.MethodDelete, "/serial-numbers/dispensers/ord?layer=GLOBAL"},
	} {
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, scopedReq(t, tc.method, tc.path, defBody))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s %s expected 400, got %d %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}

	// SN-2: Malformed / negative / zero pagination params return 400; MaxInt page returns 200 empty without panic.
	for _, qs := range []string{
		"page=abc",
		"page=-1",
		"page=0",
		"page_size=abc",
		"page_size=-5",
		"page_size=0",
	} {
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/sources/branch/values?"+qs, nil))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("source values ?%s expected 400, got %d %s", qs, rr.Code, rr.Body.String())
		}
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/sources/branch/values?page=9223372036854775807&page_size=20", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("MaxInt page expected 200, got %d %s", rr.Code, rr.Body.String())
	}
	var vp serialnumber.ValuePage
	if err := json.Unmarshal(rr.Body.Bytes(), &vp); err != nil || len(vp.Items) != 0 || vp.Total != 1 {
		t.Fatalf("unexpected MaxInt page response: %+v err=%v", vp, err)
	}

	// SN-6: Request bodies exceeding 64 KiB are rejected with 413 Request Entity Too Large.
	oversized := []byte(`{"name":"ord","displayName":"` + strings.Repeat("A", 65<<10) + `"}`)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/serial-numbers/validate"},
		{http.MethodPut, "/serial-numbers/dispensers/ord"},
	} {
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, scopedReq(t, tc.method, tc.path, oversized))
		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized %s %s expected 413, got %d %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}

	// Sanitized HTTP error mapping: unscoped -> 403, internal errors -> 500 without leaking err.Error(),
	// plus ErrOverflow/ErrInvalidValue/ErrUnknownSource mappings.
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/serial-numbers/dispensers", nil))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("unscoped list expected 403, got %d", rr.Code)
	}

	errSources := serialnumber.NewValueSourceRegistry()
	_ = errSources.RegisterContextValue("ov", "ov", errListSource{err: serialnumber.ErrOverflow})
	_ = errSources.RegisterContextValue("iv", "iv", errListSource{err: serialnumber.ErrInvalidValue})
	_ = errSources.RegisterContextValue("boom", "boom", errListSource{err: errors.New("secret-db-password-leak")})
	errSvc, err := serialnumber.NewService(failingSettings{err: errors.New("secret-db-password-leak")}, fakeCounter{}, errSources)
	if err != nil {
		t.Fatal(err)
	}
	errH, err := snhttp.NewHandler(errSvc, auth)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		body         []byte
		wantStatus   int
	}{
		{http.MethodGet, "/serial-numbers/sources/ov/values", nil, http.StatusConflict},
		{http.MethodGet, "/serial-numbers/sources/iv/values", nil, http.StatusBadRequest},
		{http.MethodGet, "/serial-numbers/sources/boom/values", nil, http.StatusInternalServerError},
		{http.MethodGet, "/serial-numbers/dispensers", nil, http.StatusInternalServerError},
		{http.MethodGet, "/serial-numbers/dispensers/ord", nil, http.StatusInternalServerError},
		{http.MethodPut, "/serial-numbers/dispensers/ord", defBody, http.StatusInternalServerError},
		{http.MethodDelete, "/serial-numbers/dispensers/ord", nil, http.StatusInternalServerError},
	} {
		rr = httptest.NewRecorder()
		errH.ServeHTTP(rr, scopedReq(t, tc.method, tc.path, tc.body))
		if rr.Code != tc.wantStatus {
			t.Fatalf("%s %s expected %d, got %d %s", tc.method, tc.path, tc.wantStatus, rr.Code, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), "secret-db-password-leak") {
			t.Fatalf("%s %s leaked raw internal error: %s", tc.method, tc.path, rr.Body.String())
		}
	}
}

type errListSource struct{ err error }

func (e errListSource) Resolve(context.Context, map[string]string) (serialnumber.Value, error) {
	return serialnumber.Value{}, e.err
}
func (e errListSource) List(context.Context, string, int, int) (serialnumber.ValuePage, error) {
	return serialnumber.ValuePage{}, e.err
}

type failingSettings struct{ err error }

func (f failingSettings) ReadDetailed(context.Context, []settings.Layer, string) (settings.DetailedSnapshot, error) {
	return settings.DetailedSnapshot{}, f.err
}
func (f failingSettings) Put(context.Context, settings.Layer, string, json.RawMessage) (uint64, error) {
	return 0, f.err
}
func (f failingSettings) Delete(context.Context, settings.Layer, string) (uint64, error) {
	return 0, f.err
}
func (f failingSettings) RunAtomic(context.Context, func(settings.WritableProvider) error) error {
	return f.err
}

func TestSerialNumberHTTPStrictJSONAndErrorMapping(t *testing.T) {
	sources := serialnumber.NewValueSourceRegistry()
	mem := settings.NewMemoryProvider(nil)
	svc, err := serialnumber.NewService(mem, fakeCounter{}, sources)
	if err != nil {
		t.Fatal(err)
	}
	auth := fakeAuth{allow: map[string]bool{
		serialnumber.PermissionRead:         true,
		serialnumber.PermissionManage:       true,
		serialnumber.PermissionManageGlobal: true,
	}}
	h, err := snhttp.NewHandler(svc, auth)
	if err != nil {
		t.Fatal(err)
	}

	// R-17: trailing JSON, unknown top-level/segment fields, null/empty, and >64KB oversized trailing body.
	oversizedTrailing := append([]byte(`{"name":"ord","segments":[{"type":"disk","kind":"digit"}]}`), bytes.Repeat([]byte(" "), 70<<10)...)
	for _, tc := range []struct {
		name string
		body []byte
		want int
	}{
		{"trailing_json", []byte(`{"name":"ord","segments":[{"type":"disk","kind":"digit"}]}{"extra":true}`), http.StatusBadRequest},
		{"unknown_top_field", []byte(`{"name":"ord","bogus":1,"segments":[{"type":"disk","kind":"digit"}]}`), http.StatusBadRequest},
		{"unknown_segment_field", []byte(`{"name":"ord","segments":[{"type":"disk","kind":"digit","bogus":1}]}`), http.StatusBadRequest},
		{"null_body", []byte(`null`), http.StatusBadRequest},
		{"empty_body", []byte(`   `), http.StatusBadRequest},
		{"oversized_trailing_body", oversizedTrailing, http.StatusRequestEntityTooLarge},
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, scopedReq(t, http.MethodPost, "/serial-numbers/validate", tc.body))
		if rr.Code != tc.want {
			t.Fatalf("%s: got HTTP %d (%s), want %d", tc.name, rr.Code, rr.Body.String(), tc.want)
		}
	}

	// P3: nil r.Body returns 400 cleanly without panic.
	nilBodyReq := scopedReq(t, http.MethodPost, "/serial-numbers/validate", nil)
	nilBodyReq.Body = nil
	rrNil := httptest.NewRecorder()
	h.ServeHTTP(rrNil, nilBodyReq)
	if rrNil.Code != http.StatusBadRequest {
		t.Fatalf("nil r.Body expected 400, got %d %s", rrNil.Code, rrNil.Body.String())
	}

	// Error mapping for ErrConcurrentModification (409) and ErrCorruptDefinition (500).
	_, _ = mem.Put(t.Context(), settings.Layer{}, "SerialNumber:Revision", json.RawMessage(`"writing:inflight"`))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/dispensers/ord", nil))
	if rr.Code != http.StatusConflict {
		t.Fatalf("ErrConcurrentModification expected 409, got %d %s", rr.Code, rr.Body.String())
	}
	_, _ = mem.Put(t.Context(), settings.Layer{}, "SerialNumber:Revision", json.RawMessage(`"rev-ok"`))
	_, _ = mem.Put(t.Context(), settings.Layer{}, "SerialNumber:Index", json.RawMessage(`["bad"]`))
	_, _ = mem.Put(t.Context(), settings.Layer{}, "SerialNumber:Dispensers:bad:Segments", json.RawMessage(`[]`))
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, scopedReq(t, http.MethodGet, "/serial-numbers/dispensers/bad", nil))
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("ErrCorruptDefinition expected 500, got %d %s", rr.Code, rr.Body.String())
	}
}
