package http_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

func TestVersionedRouterConfigValidation(t *testing.T) {
	if _, err := phttp.NewVersionedRouterWithConfig(phttp.VersionRouterConfig{
		Locations: []phttp.VersionLocation{99},
	}); !errors.Is(err, phttp.ErrInvalidVersion) {
		t.Fatalf("expected invalid location error, got %v", err)
	}
	if _, err := phttp.NewVersionedRouterWithConfig(phttp.VersionRouterConfig{
		Locations:       []phttp.VersionLocation{phttp.VersionLocationQuery},
		PrimaryLocation: phttp.VersionLocationHeader,
	}); !errors.Is(err, phttp.ErrInvalidVersion) {
		t.Fatalf("expected primary location mismatch error, got %v", err)
	}
	if _, err := phttp.NewVersionedRouterWithConfig(phttp.VersionRouterConfig{
		Locations:   []phttp.VersionLocation{phttp.VersionLocationQuery},
		Unspecified: phttp.UnspecifiedAssumeVersion,
	}); !errors.Is(err, phttp.ErrInvalidVersion) {
		t.Fatalf("expected missing DefaultVersion error, got %v", err)
	}
}

func TestVersionedRouterFullModes(t *testing.T) {
	router, err := phttp.NewVersionedRouterWithConfig(phttp.VersionRouterConfig{
		Locations: []phttp.VersionLocation{
			phttp.VersionLocationPath,
			phttp.VersionLocationQuery,
			phttp.VersionLocationHeader,
		},
		PrimaryLocation: phttp.VersionLocationHeader,
		BasePrefix:      "/api",
		QueryParam:      "api-version",
		HeaderName:      "X-API-Version",
		Unspecified:     phttp.UnspecifiedReject,
	})
	if err != nil {
		t.Fatalf("NewVersionedRouterWithConfig: %v", err)
	}
	v1, err := router.Group(phttp.APIVersion{Name: "v1", Deprecated: true})
	if err != nil {
		t.Fatalf("Group v1: %v", err)
	}
	v2, err := router.Group(phttp.APIVersion{Name: "v2"})
	if err != nil {
		t.Fatalf("Group v2: %v", err)
	}

	h1 := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("v1")) })
	h2 := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("v2")) })
	if err := v1.Handle(http.MethodGet, "/books", h1); err != nil {
		t.Fatalf("v1.Handle: %v", err)
	}
	if err := v2.Handle(http.MethodGet, "/books", h2); err != nil {
		t.Fatalf("v2.Handle: %v", err)
	}
	// First-segment collision with registered version prefix fails.
	if err := v2.Handle(http.MethodGet, "/v1/items", h2); !errors.Is(err, phttp.ErrInvalidVersion) {
		t.Fatalf("expected collision error for /v1/items, got %v", err)
	}

	// Path selection works and stamps headers + Vary.
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/books", nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "v1" || rr.Header().Get("API-Version") != "v1" || rr.Header().Get("Deprecation") != "true" || !strings.Contains(rr.Header().Get("Vary"), "X-API-Version") {
		t.Fatalf("path v1: code=%d body=%s hdr=%v", rr.Code, rr.Body.String(), rr.Header())
	}

	// Query selection on unversioned base route.
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/books?api-version=v2", nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "v2" || rr.Header().Get("API-Version") != "v2" {
		t.Fatalf("query v2: code=%d body=%s hdr=%v", rr.Code, rr.Body.String(), rr.Header())
	}

	// Header selection on unversioned base route.
	req := httptest.NewRequest(http.MethodGet, "/api/books", nil)
	req.Header.Set("X-API-Version", "v1")
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != "v1" || rr.Header().Get("Deprecation") != "true" {
		t.Fatalf("header v1: code=%d body=%s hdr=%v", rr.Code, rr.Body.String(), rr.Header())
	}

	// Ambiguous conflict across Query + Header.
	req = httptest.NewRequest(http.MethodGet, "/api/books?api-version=v1", nil)
	req.Header.Set("X-API-Version", "v2")
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	var prob phttp.Problem
	_ = json.Unmarshal(rr.Body.Bytes(), &prob)
	if rr.Code != http.StatusBadRequest || prob.Code != "AMBIGUOUS_API_VERSION" {
		t.Fatalf("expected 400 AMBIGUOUS_API_VERSION, got %d %+v", rr.Code, prob)
	}

	// Ambiguous conflict across Path + Header.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/books", nil)
	req.Header.Set("X-API-Version", "v2")
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 path/header conflict, got %d", rr.Code)
	}

	// Unspecified rejects with 400 API_VERSION_UNSPECIFIED + API-Supported-Versions.
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/books", nil))
	prob = phttp.Problem{}
	_ = json.Unmarshal(rr.Body.Bytes(), &prob)
	if rr.Code != http.StatusBadRequest || prob.Code != "API_VERSION_UNSPECIFIED" || rr.Header().Get("API-Supported-Versions") != "v1, v2" {
		t.Fatalf("expected 400 API_VERSION_UNSPECIFIED, got %d %+v hdr=%v", rr.Code, prob, rr.Header())
	}

	// Unsupported version returns 400 UNSUPPORTED_API_VERSION.
	rr = httptest.NewRecorder()
	router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/books?api-version=v99", nil))
	prob = phttp.Problem{}
	_ = json.Unmarshal(rr.Body.Bytes(), &prob)
	if rr.Code != http.StatusBadRequest || prob.Code != "UNSUPPORTED_API_VERSION" {
		t.Fatalf("expected 400 UNSUPPORTED_API_VERSION, got %d %+v", rr.Code, prob)
	}

	// OpenAPI deduplicates strictly per PrimaryLocation (Header) with in: header param.
	docs := router.OpenAPIDocuments(phttp.OpenAPIInfo{Title: "Multi"})
	if len(docs["v2"].Paths) != 1 || docs["v2"].Paths["/api/books"] == nil {
		t.Fatalf("expected single deduplicated /api/books path, got %+v", docs["v2"].Paths)
	}
	op := docs["v2"].Paths["/api/books"]["get"].(map[string]any)
	params := op["parameters"].([]map[string]any)
	if len(params) != 1 || params[0]["in"] != "header" || params[0]["name"] != "X-API-Version" {
		t.Fatalf("unexpected OpenAPI header param: %+v", params)
	}

	// AssumeLatestActive picks non-deprecated v2; AssumeVersion picks configured DefaultVersion.
	latestRouter, err := phttp.NewVersionedRouterWithConfig(phttp.VersionRouterConfig{
		Locations:   []phttp.VersionLocation{phttp.VersionLocationQuery},
		Unspecified: phttp.UnspecifiedAssumeLatestActive,
	})
	if err != nil {
		t.Fatalf("latestRouter: %v", err)
	}
	lv1, _ := latestRouter.Group(phttp.APIVersion{Name: "v1"})
	lv2, _ := latestRouter.Group(phttp.APIVersion{Name: "v2", Deprecated: true})
	_ = lv1.Handle(http.MethodGet, "/ping", h1)
	_ = lv2.Handle(http.MethodGet, "/ping", h2)
	rr = httptest.NewRecorder()
	latestRouter.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/ping", nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "v1" {
		t.Fatalf("expected latest active v1 (v2 deprecated), got %d %s", rr.Code, rr.Body.String())
	}

	defaultRouter, err := phttp.NewVersionedRouterWithConfig(phttp.VersionRouterConfig{
		Locations:      []phttp.VersionLocation{phttp.VersionLocationHeader},
		Unspecified:    phttp.UnspecifiedAssumeVersion,
		DefaultVersion: "v1",
	})
	if err != nil {
		t.Fatalf("defaultRouter: %v", err)
	}
	dv1, _ := defaultRouter.Group(phttp.APIVersion{Name: "v1"})
	dv2, _ := defaultRouter.Group(phttp.APIVersion{Name: "v2"})
	_ = dv1.Handle(http.MethodGet, "/ping", h1)
	_ = dv2.Handle(http.MethodGet, "/ping", h2)
	rr = httptest.NewRecorder()
	defaultRouter.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/ping", nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "v1" {
		t.Fatalf("expected default v1, got %d %s", rr.Code, rr.Body.String())
	}
	// Query-only OpenAPI param.
	qDocs := latestRouter.OpenAPIDocuments(phttp.OpenAPIInfo{Title: "Q"})
	qOp := qDocs["v1"].Paths["/api/ping"]["get"].(map[string]any)
	qParams := qOp["parameters"].([]map[string]any)
	if len(qParams) != 1 || qParams[0]["in"] != "query" || qParams[0]["required"] != false {
		t.Fatalf("unexpected query OpenAPI param: %+v", qParams)
	}
}

func FuzzVersionedRouterDispatch(f *testing.F) {
	f.Add("v1", "v1")
	f.Add("v1", "v2")
	f.Add("", "v99")
	f.Add("v2", "")
	r, err := phttp.NewVersionedRouterWithConfig(phttp.VersionRouterConfig{
		Locations:   []phttp.VersionLocation{phttp.VersionLocationPath, phttp.VersionLocationQuery, phttp.VersionLocationHeader},
		Unspecified: phttp.UnspecifiedReject,
	})
	if err != nil {
		f.Fatal(err)
	}
	v1, _ := r.Group(phttp.APIVersion{Name: "v1"})
	v2, _ := r.Group(phttp.APIVersion{Name: "v2"})
	_ = v1.Handle(http.MethodGet, "/ping", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	_ = v2.Handle(http.MethodGet, "/ping", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	f.Fuzz(func(t *testing.T, qVer, hVer string) {
		req := httptest.NewRequest(http.MethodGet, "/api/ping", nil)
		if qVer != "" {
			q := req.URL.Query()
			q.Set("api-version", qVer)
			req.URL.RawQuery = q.Encode()
		}
		if hVer != "" {
			req.Header.Set("X-API-Version", hVer)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest {
			t.Fatalf("unexpected status %d for q=%q h=%q", rec.Code, qVer, hVer)
		}
	})
}
