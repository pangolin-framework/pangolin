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

func TestVersionedRouterEdgesAndErrors(t *testing.T) {
	// Nil router checks.
	var nilRouter *transporthttp.VersionedRouter
	rrNil := httptest.NewRecorder()
	nilRouter.ServeHTTP(rrNil, httptest.NewRequest(http.MethodGet, "/", nil))
	if rrNil.Code != http.StatusNotFound {
		t.Fatalf("nil router ServeHTTP = %d, want 404", rrNil.Code)
	}
	nilRouter.HandleUnversioned("GET /livez", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	if _, err := nilRouter.Group(transporthttp.APIVersion{Name: "v1"}); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("nil router Group = %v", err)
	}
	if nilRouter.Versions() != nil || nilRouter.Routes("v1") != nil || nilRouter.OpenAPIDocuments(transporthttp.OpenAPIInfo{}) != nil {
		t.Fatal("nil router accessors must return nil")
	}
	if _, err := nilRouter.WriteOpenAPIFiles(t.TempDir(), transporthttp.OpenAPIInfo{}); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("nil router WriteOpenAPIFiles = %v", err)
	}

	router := transporthttp.NewVersionedRouter()
	// Empty router WriteOpenAPIFiles errors.
	if _, err := router.WriteOpenAPIFiles("", transporthttp.OpenAPIInfo{}); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("empty dir WriteOpenAPIFiles = %v", err)
	}
	if _, err := router.WriteOpenAPIFiles(t.TempDir(), transporthttp.OpenAPIInfo{}); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("empty router WriteOpenAPIFiles = %v", err)
	}

	// HandleUnversioned ignores nil handler / blank pattern.
	router.HandleUnversioned("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	router.HandleUnversioned("GET /noop", nil)

	// Group validation errors: invalid name, root prefix.
	if _, err := router.Group(transporthttp.APIVersion{Name: "BAD!"}); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("bad version name = %v", err)
	}
	if _, err := router.Group(transporthttp.APIVersion{Name: "v1", Prefix: "/"}); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("root prefix = %v", err)
	}

	// Custom prefix without leading slash and with trailing slash.
	g, err := router.Group(transporthttp.APIVersion{Name: "v1", Prefix: "custom/v1/"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Version().Prefix != "/custom/v1" || g.Version().Name != "v1" {
		t.Fatalf("Version() = %+v", g.Version())
	}

	// Handle errors: nil group, nil handler, unsupported method, duplicate route.
	var nilGroup *transporthttp.VersionGroup
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	if err := nilGroup.Handle(http.MethodGet, "/x", okHandler); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("nilGroup.Handle = %v", err)
	}
	if err := g.Handle(http.MethodGet, "/x", nil); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("nil handler = %v", err)
	}
	if err := g.Handle("TRACE", "/x", okHandler); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("unsupported method = %v", err)
	}

	// Empty path ("/" -> group prefix), relative path without leading "/", same path with two methods, per-route deprecation/sunset overrides.
	routeDep := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	routeSunset := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := g.Handle(http.MethodGet, "", okHandler, transporthttp.RouteMeta{
		Description:     "Root endpoint",
		DeprecatedAt:    &routeDep,
		SunsetAt:        &routeSunset,
		DeprecationLink: "https://example.com/dep",
		SunsetLink:      "https://example.com/sun",
	}); err != nil {
		t.Fatalf("Handle root: %v", err)
	}
	if err := g.Handle(http.MethodPost, "", okHandler); err != nil {
		t.Fatalf("Handle POST root: %v", err)
	}
	if err := g.Handle(http.MethodGet, "items", okHandler); err != nil {
		t.Fatalf("Handle relative path: %v", err)
	}
	if err := g.Handle(http.MethodGet, "/items", okHandler); !errors.Is(err, transporthttp.ErrInvalidVersion) {
		t.Fatalf("duplicate route = %v, want ErrInvalidVersion", err)
	}

	// Verify per-route deprecation/sunset headers on custom prefix root.
	rrRoot := httptest.NewRecorder()
	router.ServeHTTP(rrRoot, httptest.NewRequest(http.MethodGet, "/custom/v1", nil))
	if rrRoot.Code != http.StatusOK || rrRoot.Header().Get("Deprecation") == "" || rrRoot.Header().Get("Sunset") == "" {
		t.Fatalf("root route headers: code=%d hdr=%v", rrRoot.Code, rrRoot.Header())
	}

	// Routes for unknown version returns nil; known version sorts by path then method.
	if router.Routes("unknown") != nil {
		t.Fatal("expected nil routes for unknown version")
	}
	routes := router.Routes("v1")
	if len(routes) != 3 || routes[0].Method != http.MethodGet || routes[1].Method != http.MethodPost {
		t.Fatalf("unexpected sorted routes: %+v", routes)
	}

	// OpenAPIDocuments with empty title defaults to "panGOlin API".
	docs := router.OpenAPIDocuments(transporthttp.OpenAPIInfo{})
	if docs["v1"].Info.Title != "panGOlin API" {
		t.Fatalf("default title = %q", docs["v1"].Info.Title)
	}

	// OpenAPIHandler: 405 on POST, 404 on non-.json path, 200 with empty body on HEAD.
	oa := router.OpenAPIHandler(transporthttp.OpenAPIInfo{})
	rr405 := httptest.NewRecorder()
	oa.ServeHTTP(rr405, httptest.NewRequest(http.MethodPost, "/openapi/v1.json", nil))
	if rr405.Code != http.StatusMethodNotAllowed || rr405.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST OpenAPI = %d allow=%q", rr405.Code, rr405.Header().Get("Allow"))
	}
	rrNoExt := httptest.NewRecorder()
	oa.ServeHTTP(rrNoExt, httptest.NewRequest(http.MethodGet, "/openapi/v1", nil))
	if rrNoExt.Code != http.StatusNotFound {
		t.Fatalf("non-json OpenAPI = %d, want 404", rrNoExt.Code)
	}
	rrHead := httptest.NewRecorder()
	oa.ServeHTTP(rrHead, httptest.NewRequest(http.MethodHead, "/openapi/v1.json", nil))
	if rrHead.Code != http.StatusOK || rrHead.Body.Len() != 0 {
		t.Fatalf("HEAD OpenAPI = code=%d len=%d", rrHead.Code, rrHead.Body.Len())
	}

	// WriteOpenAPIFiles filesystem error paths: MkdirAll fails (file blocks dir) & WriteFile fails (dir blocks file).
	tmp := t.TempDir()
	blockerFile := filepath.Join(tmp, "not-a-dir")
	if err := os.WriteFile(blockerFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := router.WriteOpenAPIFiles(filepath.Join(blockerFile, "sub"), transporthttp.OpenAPIInfo{}); err == nil {
		t.Fatal("expected MkdirAll error when parent is a regular file")
	}
	dirWithCollidingSubdir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(filepath.Join(dirWithCollidingSubdir, "v1.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := router.WriteOpenAPIFiles(dirWithCollidingSubdir, transporthttp.OpenAPIInfo{}); err == nil {
		t.Fatal("expected WriteFile error when target v1.json is a directory")
	}
}

func TestVersionedRouterOpenAPIPathParametersAndCustomStatuses(t *testing.T) {
	vr := transporthttp.NewVersionedRouter()
	v1, err := vr.Group(transporthttp.APIVersion{Name: "v1", Prefix: "/api/v1"})
	if err != nil {
		t.Fatal(err)
	}
	noop := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	if err := v1.Handle(http.MethodPost, "/orders", noop, transporthttp.RouteMeta{
		Summary:       "Create order",
		SuccessStatus: http.StatusCreated,
		Responses:     map[string]string{"409": "Conflict", "422": "", "": "ignored"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := v1.Handle(http.MethodDelete, "/orders/{order_id}/items/{item_id}", noop, transporthttp.RouteMeta{
		Summary:       "Delete item",
		SuccessStatus: http.StatusNoContent,
	}); err != nil {
		t.Fatal(err)
	}
	if err := v1.Handle(http.MethodGet, "/files/{path...}", noop, transporthttp.RouteMeta{
		SuccessStatus: 299, // unknown status text fallback
	}); err != nil {
		t.Fatal(err)
	}
	if err := v1.Handle(http.MethodGet, "/{$}", noop); err != nil {
		t.Fatal(err)
	}

	doc := vr.OpenAPIDocuments(transporthttp.OpenAPIInfo{Title: "Orders"})["v1"]
	postOp := doc.Paths["/api/v1/orders"]["post"].(map[string]any)
	postRes := postOp["responses"].(map[string]any)
	if _, ok := postRes["201"]; !ok {
		t.Fatalf("expected 201 response, got %+v", postRes)
	}
	if _, ok := postRes["200"]; ok {
		t.Fatalf("unexpected hardcoded 200 when SuccessStatus=201: %+v", postRes)
	}
	if _, ok := postRes["409"]; !ok {
		t.Fatalf("expected custom 409 response: %+v", postRes)
	}
	if _, hasParams := postOp["parameters"]; hasParams {
		t.Fatalf("static route should not emit parameters: %+v", postOp)
	}

	delOp := doc.Paths["/api/v1/orders/{order_id}/items/{item_id}"]["delete"].(map[string]any)
	delRes := delOp["responses"].(map[string]any)
	if _, ok := delRes["204"]; !ok {
		t.Fatalf("expected 204 response, got %+v", delRes)
	}
	delParams := delOp["parameters"].([]map[string]any)
	if len(delParams) != 2 || delParams[0]["name"] != "order_id" || delParams[1]["name"] != "item_id" || delParams[0]["in"] != "path" || delParams[0]["required"] != true {
		t.Fatalf("unexpected delete path parameters: %+v", delParams)
	}

	if _, legacy := doc.Paths["/api/v1/files/{path...}"]; legacy {
		t.Fatalf("wildcard Go ServeMux syntax {path...} must be normalized in OpenAPI Paths key")
	}
	fileOp := doc.Paths["/api/v1/files/{path}"]["get"].(map[string]any)
	fileParams := fileOp["parameters"].([]map[string]any)
	if len(fileParams) != 1 || fileParams[0]["name"] != "path" {
		t.Fatalf("wildcard path parameter not stripped: %+v", fileParams)
	}

	if _, legacy := doc.Paths["/api/v1/{$}"]; legacy {
		t.Fatalf("exact-match anchor {$} must be stripped from OpenAPI Paths key")
	}
	exactOp := doc.Paths["/api/v1/"]["get"].(map[string]any)
	if _, hasParams := exactOp["parameters"]; hasParams {
		t.Fatalf("exact-match anchor {$} must not emit path parameter: %+v", exactOp)
	}
}
