package http_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	transporthttp "github.com/pangolin-framework/pangolin/transport/http"
)

func TestVersionedRouterCoexistenceHeadersAndOpenAPI(t *testing.T) {
	router := transporthttp.NewVersionedRouter()

	depAt := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	sunsetAt := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)

	v1, err := router.Group(transporthttp.APIVersion{
		Name:            "v1",
		Deprecated:      true,
		DeprecatedAt:    &depAt,
		SunsetAt:        &sunsetAt,
		DeprecationLink: "https://docs.example.com/migration/v2",
		SunsetLink:      "https://docs.example.com/sunset/v1",
	})
	if err != nil {
		t.Fatalf("Group v1: %v", err)
	}
	v2, err := router.Group(transporthttp.APIVersion{
		Name: "v2",
	})
	if err != nil {
		t.Fatalf("Group v2: %v", err)
	}

	// Duplicate version and colliding prefix fail closed.
	if _, err := router.Group(transporthttp.APIVersion{Name: "v1"}); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion on duplicate version, got %v", err)
	}
	if _, err := router.Group(transporthttp.APIVersion{Name: "v3", Prefix: "/api/v2"}); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion on colliding prefix, got %v", err)
	}

	// Register coexisting v1 & v2 endpoints.
	if err := v1.Handle(http.MethodGet, "/books", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"version":"v1"}`))
	}), transporthttp.RouteMeta{Summary: "List books (v1)", OperationID: "listBooksV1", Tags: []string{"books"}}); err != nil {
		t.Fatalf("v1.Handle: %v", err)
	}
	if err := v2.Handle(http.MethodGet, "/books", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"version":"v2"}`))
	}), transporthttp.RouteMeta{Summary: "List books (v2)", OperationID: "listBooksV2", Tags: []string{"books"}}); err != nil {
		t.Fatalf("v2.Handle: %v", err)
	}
	// Per-route deprecation inside non-deprecated v2.
	if err := v2.Handle(http.MethodGet, "/books/legacy", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), transporthttp.RouteMeta{Deprecated: true, Summary: "Legacy v2 endpoint"}); err != nil {
		t.Fatalf("v2.Handle legacy: %v", err)
	}

	// Built-in framework endpoint stays unversioned and unaffected.
	router.HandleUnversioned("GET /livez", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	// 1. v1 response carries API-Version, RFC 9745 Deprecation, RFC 8594 Sunset, and Link headers.
	rr1 := httptest.NewRecorder()
	router.ServeHTTP(rr1, httptest.NewRequest(http.MethodGet, "/api/v1/books", nil))
	if rr1.Code != http.StatusOK || rr1.Body.String() != `{"version":"v1"}` {
		t.Fatalf("v1 response: code=%d body=%s", rr1.Code, rr1.Body.String())
	}
	if rr1.Header().Get("API-Version") != "v1" {
		t.Fatalf("missing API-Version v1: %q", rr1.Header().Get("API-Version"))
	}
	if rr1.Header().Get("Deprecation") != "@1780272000" {
		t.Fatalf("unexpected Deprecation header: %q", rr1.Header().Get("Deprecation"))
	}
	if rr1.Header().Get("Sunset") != "Thu, 31 Dec 2026 23:59:59 GMT" {
		t.Fatalf("unexpected Sunset header: %q", rr1.Header().Get("Sunset"))
	}
	links := strings.Join(rr1.Header().Values("Link"), ", ")
	if !strings.Contains(links, `rel="deprecation"`) || !strings.Contains(links, `rel="sunset"`) {
		t.Fatalf("missing Link headers: %q", links)
	}

	// 2. v2 normal endpoint has API-Version=v2 and NO deprecation/sunset headers.
	rr2 := httptest.NewRecorder()
	router.ServeHTTP(rr2, httptest.NewRequest(http.MethodGet, "/api/v2/books", nil))
	if rr2.Code != http.StatusOK || rr2.Header().Get("API-Version") != "v2" || rr2.Header().Get("Deprecation") != "" || rr2.Header().Get("Sunset") != "" {
		t.Fatalf("v2 headers unexpected: %v", rr2.Header())
	}

	// 3. v2 per-route deprecated endpoint emits Deprecation: true.
	rrLegacy := httptest.NewRecorder()
	router.ServeHTTP(rrLegacy, httptest.NewRequest(http.MethodGet, "/api/v2/books/legacy", nil))
	if rrLegacy.Code != http.StatusOK || rrLegacy.Header().Get("Deprecation") != "true" {
		t.Fatalf("v2 legacy Deprecation=%q", rrLegacy.Header().Get("Deprecation"))
	}

	// 4. Built-in /livez has NO API-Version / Deprecation / Sunset headers.
	rrLive := httptest.NewRecorder()
	router.ServeHTTP(rrLive, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if rrLive.Code != http.StatusNoContent || rrLive.Header().Get("API-Version") != "" || rrLive.Header().Get("Deprecation") != "" {
		t.Fatalf("unversioned /livez polluted with headers: %v", rrLive.Header())
	}

	// 5. OpenAPI documents are grouped per version and exclude /livez.
	docs := router.OpenAPIDocuments(transporthttp.OpenAPIInfo{Title: "Bookstore API"})
	if len(docs) != 2 || docs["v1"] == nil || docs["v2"] == nil {
		t.Fatalf("expected 2 versioned OpenAPI docs, got %d", len(docs))
	}
	if _, leaked := docs["v1"].Paths["/livez"]; leaked {
		t.Fatalf("unversioned /livez must not appear in v1 OpenAPI doc")
	}
	if docs["v1"].XSunset != "Thu, 31 Dec 2026 23:59:59 GMT" {
		t.Fatalf("missing x-sunset on v1 doc: %q", docs["v1"].XSunset)
	}
	v1Get := docs["v1"].Paths["/api/v1/books"]["get"].(map[string]any)
	if v1Get["deprecated"] != true {
		t.Fatalf("expected deprecated=true on v1 operation: %+v", v1Get)
	}
	v2Get := docs["v2"].Paths["/api/v2/books"]["get"].(map[string]any)
	if _, hasDep := v2Get["deprecated"]; hasDep {
		t.Fatalf("v2 /books should not be marked deprecated")
	}

	// 6. OpenAPIHandler serves versioned JSON and 404s unknown versions.
	openAPI := router.OpenAPIHandler(transporthttp.OpenAPIInfo{Title: "Bookstore API"})
	rrSpec := httptest.NewRecorder()
	openAPI.ServeHTTP(rrSpec, httptest.NewRequest(http.MethodGet, "/openapi/v2.json", nil))
	if rrSpec.Code != http.StatusOK {
		t.Fatalf("OpenAPIHandler v2: code=%d", rrSpec.Code)
	}
	var parsed transporthttp.OpenAPIDocument
	if err := json.Unmarshal(rrSpec.Body.Bytes(), &parsed); err != nil || parsed.Info.Version != "v2" {
		t.Fatalf("parsed OpenAPI v2: %+v err=%v", parsed, err)
	}
	rr404 := httptest.NewRecorder()
	openAPI.ServeHTTP(rr404, httptest.NewRequest(http.MethodGet, "/openapi/v99.json", nil))
	if rr404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown version, got %d", rr404.Code)
	}

	outDir := t.TempDir()
	files, err := router.WriteOpenAPIFiles(outDir, transporthttp.OpenAPIInfo{Title: "Bookstore API"})
	if err != nil {
		t.Fatalf("WriteOpenAPIFiles: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 OpenAPI files (v1, v2), got %v", files)
	}
	rawV1, err := os.ReadFile(filepath.Join(outDir, "v1.json"))
	if err != nil {
		t.Fatalf("read v1.json: %v", err)
	}
	if !strings.Contains(string(rawV1), "/api/v1/books") || !strings.Contains(string(rawV1), `"deprecated": true`) {
		t.Fatalf("unexpected v1.json content: %s", rawV1)
	}
}
