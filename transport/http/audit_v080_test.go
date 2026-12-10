package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// D-13: ServeMux routes whose normalized OpenAPI paths collide (such as
// /files/{path} vs /files/{path...}, /items/ vs /items/{$}, or template-shape
// duplicates) MUST fail closed at registration unless explicitly disambiguated
// via RouteMeta.ExcludeFromOpenAPI or RouteMeta.OpenAPIPath.
func TestAuditD13VersionedRouterOpenAPINormalizedPathCollision(t *testing.T) {
	r := NewVersionedRouter()
	v1, err := r.Group(APIVersion{Name: "v1", Prefix: "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	singleH := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("single")) })
	catchallH := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("catchall")) })

	if err := v1.Handle(http.MethodGet, "/files/{path}", singleH, RouteMeta{OperationID: "getSingleFile"}); err != nil {
		t.Fatalf("register single route: %v", err)
	}
	// Registering overlapping catch-all without ExcludeFromOpenAPI/OpenAPIPath MUST fail closed!
	if err := v1.Handle(http.MethodGet, "/files/{path...}", catchallH, RouteMeta{OperationID: "getCatchallFile"}); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("colliding OpenAPI catchall registration = %v, want ErrInvalidVersion", err)
	}

	// Disambiguating with ExcludeFromOpenAPI succeeds and keeps both live routes working!
	if err := v1.Handle(http.MethodGet, "/files/{path...}", catchallH, RouteMeta{
		OperationID:        "getCatchallFile",
		ExcludeFromOpenAPI: true,
	}); err != nil {
		t.Fatalf("register catchall with ExcludeFromOpenAPI: %v", err)
	}

	// Same collision guard for {$} exact-match anchor vs trailing slash.
	if err := v1.Handle(http.MethodGet, "/items/", singleH, RouteMeta{OperationID: "listItems"}); err != nil {
		t.Fatal(err)
	}
	if err := v1.Handle(http.MethodGet, "/items/{$}", catchallH, RouteMeta{OperationID: "exactItems"}); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("colliding OpenAPI {$} registration = %v, want ErrInvalidVersion", err)
	}
	// Disambiguating with explicit OpenAPIPath succeeds and emits x-serve-mux-pattern!
	if err := v1.Handle(http.MethodGet, "/items/{$}", catchallH, RouteMeta{
		OperationID: "exactItems",
		OpenAPIPath: "/v1/items-exact",
	}); err != nil {
		t.Fatalf("register {$} with OpenAPIPath override: %v", err)
	}

	// Verify live ServeMux routing for both single & catch-all!
	rec1 := httptest.NewRecorder()
	r.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/v1/files/a", nil))
	if rec1.Body.String() != "single" {
		t.Fatalf("/v1/files/a got %q, want single", rec1.Body.String())
	}
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/v1/files/a/b", nil))
	if rec2.Body.String() != "catchall" {
		t.Fatalf("/v1/files/a/b got %q, want catchall", rec2.Body.String())
	}

	// Verify OpenAPI document preserved getSingleFile without silent overwrite and recorded x-serve-mux-pattern.
	docs := r.OpenAPIDocuments(OpenAPIInfo{Title: "Test"})
	v1Doc := docs["v1"]
	if v1Doc == nil {
		t.Fatal("missing v1 OpenAPI doc")
	}
	opFile := v1Doc.Paths["/v1/files/{path}"]["get"].(map[string]any)
	if opFile["operationId"] != "getSingleFile" {
		t.Fatalf("/v1/files/{path} operationId = %v, want getSingleFile", opFile["operationId"])
	}
	opExact := v1Doc.Paths["/v1/items-exact"]["get"].(map[string]any)
	if opExact["x-serve-mux-pattern"] != "/v1/items/{$}" {
		t.Fatalf("x-serve-mux-pattern = %v, want /v1/items/{$}", opExact["x-serve-mux-pattern"])
	}

	// P2-2: Cross-method equivalent templates with differing parameter names MUST
	// be rejected per OpenAPI 3.1.0 §4.7.9, while matching parameter names succeed.
	if err := v1.Handle(http.MethodGet, "/orders/{id}", singleH, RouteMeta{OperationID: "getOrder"}); err != nil {
		t.Fatalf("register GET /orders/{id}: %v", err)
	}
	if err := v1.Handle(http.MethodPost, "/orders/{orderId}", singleH, RouteMeta{OperationID: "updateOrderMismatch"}); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("cross-method mismatched param template = %v, want ErrInvalidVersion", err)
	}
	if err := v1.Handle(http.MethodPost, "/orders/{id}", singleH, RouteMeta{OperationID: "updateOrder"}); err != nil {
		t.Fatalf("register POST /orders/{id} with matching param name: %v", err)
	}

	// P2-2: Invalid OpenAPIPath overrides MUST fail closed.
	for _, badOverride := range []string{
		"/v1/bad/{path...}",
		"/v1/bad/{$}",
		"/v1/bad/{}",
		"/v1/bad/{unclosed",
		"/v1/bad/unopened}",
		"/v1/bad/{{nested}}",
		"/v1/bad/{with space}",
		"relative/path",
	} {
		if err := v1.Handle(http.MethodGet, "/bad-override-check", singleH, RouteMeta{OpenAPIPath: badOverride}); !errors.Is(err, ErrInvalidVersion) {
			t.Fatalf("OpenAPIPath override %q = %v, want ErrInvalidVersion", badOverride, err)
		}
	}
}
