package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	htransport "github.com/pangolin-framework/pangolin/transport/http"
)

func TestUC_HTTP_06_StreamOperationShortIsolatedScope(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "http_06")
	_, mgr, actors, _, _, _ := newHTTPTestStack(t, env, 1024, nil, nil)
	actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
	connCtx := actors.AsUser(t, "t-alpha", "alice")
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("happy-each-stream-operation-gets-fresh-readonly-scope-no-long-tx", func(t *testing.T) {
		if _, ok := mgr.Current(connCtx); ok {
			t.Fatal("stream connection context must not hold an active UOW before operations")
		}

		opIDs := make([]string, 0, 3)
		for i := 0; i < 3; i++ {
			err := htransport.StreamOperation(connCtx, mgr, func(opCtx context.Context) error {
				u, ok := mgr.Current(opCtx)
				if !ok {
					t.Fatal("expected active UOW inside StreamOperation")
				}
				if u.Options().Mode != uow.ReadOnly {
					t.Fatalf("StreamOperation mode = %v, want ReadOnly", u.Options().Mode)
				}
				opIDs = append(opIDs, u.ID())
				exec, execErr := database.Current(opCtx)
				if execErr != nil {
					return execErr
				}
				var one int
				if err := exec.QueryRow(opCtx, "SELECT 1").Scan(&one); err != nil || one != 1 {
					return err
				}
				return nil
			})
			if err != nil {
				t.Fatalf("StreamOperation #%d err = %v", i, err)
			}
			if _, ok := mgr.Current(connCtx); ok {
				t.Fatalf("after StreamOperation #%d, connection context still holds UOW", i)
			}
		}
		if len(opIDs) != 3 || opIDs[0] == "" || opIDs[0] == opIDs[1] || opIDs[1] == opIDs[2] || opIDs[0] == opIDs[2] {
			t.Fatalf("expected 3 distinct short operation IDs, got %v", opIDs)
		}
		if _, err := database.Current(connCtx); err == nil {
			t.Fatal("stream connection context must not hold an active DB executor")
		}
	})

	t.Run("negative-nested-stream-operation-and-write-inside-stream-rejected", func(t *testing.T) {
		// Write inside StreamOperation ReadOnly scope is rejected with rollback-only and leaves zero DB rows.
		writeErr := htransport.StreamOperation(connCtx, mgr, func(opCtx context.Context) error {
			_, _ = seqStore.Next(opCtx, "stream-write", "2026")
			return nil
		})
		if writeErr == nil || env.Observer.Count(t, seqTbl, "name='stream-write'") != 0 {
			t.Fatalf("write inside StreamOperation err=%v, rows=%d", writeErr, env.Observer.Count(t, seqTbl, "name='stream-write'"))
		}

		// Nested StreamOperation inside an already-active UOW fails with ErrBusy.
		err := mgr.Within(connCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
			return htransport.StreamOperation(txCtx, mgr, func(context.Context) error {
				t.Fatal("inner StreamOperation callback must not execute while outer UOW is active")
				return nil
			})
		})
		if !errors.Is(err, uow.ErrBusy) {
			t.Fatalf("nested StreamOperation err = %v, want ErrBusy", err)
		}
	})

	t.Run("boundary-nil-args-and-cancelled-context-rejected", func(t *testing.T) {
		var nilCtx context.Context
		if err := htransport.StreamOperation(nilCtx, mgr, func(context.Context) error { return nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
			t.Fatalf("nil ctx err = %v, want ErrOptionsInvalid", err)
		}
		if err := htransport.StreamOperation(connCtx, nil, func(context.Context) error { return nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
			t.Fatalf("nil manager err = %v, want ErrOptionsInvalid", err)
		}
		cancelled, cancel := context.WithCancel(connCtx)
		cancel()
		if err := htransport.StreamOperation(cancelled, mgr, func(context.Context) error { return nil }); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled ctx err = %v, want context.Canceled", err)
		}
	})
}

func TestUC_HTTP_07_VersionedRouterHeadersDeprecationSunsetAndUnknownVersion(t *testing.T) {
	depAt := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	sunsetAt := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)

	r := htransport.NewVersionedRouter()
	r.HandleUnversioned("GET /livez", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	v1, err := r.Group(htransport.APIVersion{
		Name:            "v1",
		DeprecatedAt:    &depAt,
		SunsetAt:        &sunsetAt,
		DeprecationLink: "https://docs.example.com/deprecations/v1",
		SunsetLink:      "https://docs.example.com/migrations/v2",
	})
	if err != nil {
		t.Fatalf("Group v1: %v", err)
	}
	if err := v1.Handle(http.MethodGet, "/orders", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ver":"v1"}`))
	})); err != nil {
		t.Fatalf("v1.Handle: %v", err)
	}

	v2, err := r.Group(htransport.APIVersion{Name: "v2"})
	if err != nil {
		t.Fatalf("Group v2: %v", err)
	}
	if err := v2.Handle(http.MethodGet, "/orders", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ver":"v2"}`))
	})); err != nil {
		t.Fatalf("v2.Handle: %v", err)
	}

	t.Run("happy-versioned-headers-deprecation-sunset-link-and-unversioned-clean", func(t *testing.T) {
		recV1 := httptest.NewRecorder()
		r.ServeHTTP(recV1, httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil))
		if recV1.Code != http.StatusOK {
			t.Fatalf("v1 status = %d", recV1.Code)
		}
		if got := recV1.Header().Get("API-Version"); got != "v1" {
			t.Fatalf("API-Version = %q, want v1", got)
		}
		wantDep := "@" + strconv.FormatInt(depAt.Unix(), 10)
		if got := recV1.Header().Get("Deprecation"); got != wantDep {
			t.Fatalf("Deprecation = %q, want %q", got, wantDep)
		}
		if got := recV1.Header().Get("Sunset"); got != sunsetAt.UTC().Format(http.TimeFormat) {
			t.Fatalf("Sunset = %q, want %q", got, sunsetAt.UTC().Format(http.TimeFormat))
		}
		links := strings.Join(recV1.Header().Values("Link"), ", ")
		if !strings.Contains(links, `rel="deprecation"`) || !strings.Contains(links, `rel="sunset"`) {
			t.Fatalf("expected deprecation and sunset Link headers, got %q", links)
		}

		recV2 := httptest.NewRecorder()
		r.ServeHTTP(recV2, httptest.NewRequest(http.MethodGet, "/api/v2/orders", nil))
		if recV2.Code != http.StatusOK || recV2.Header().Get("API-Version") != "v2" {
			t.Fatalf("v2 status=%d api-version=%q", recV2.Code, recV2.Header().Get("API-Version"))
		}
		if recV2.Header().Get("Deprecation") != "" || recV2.Header().Get("Sunset") != "" || len(recV2.Header().Values("Link")) != 0 {
			t.Fatalf("non-deprecated v2 should not emit deprecation/sunset headers: %+v", recV2.Header())
		}

		recLive := httptest.NewRecorder()
		r.ServeHTTP(recLive, httptest.NewRequest(http.MethodGet, "/livez", nil))
		if recLive.Code != http.StatusNoContent || recLive.Header().Get("API-Version") != "" {
			t.Fatalf("livez status=%d api-version=%q", recLive.Code, recLive.Header().Get("API-Version"))
		}
	})

	t.Run("negative-unknown-version-returns-404-and-duplicate-group-or-prefix-rejected", func(t *testing.T) {
		recUnknown := httptest.NewRecorder()
		r.ServeHTTP(recUnknown, httptest.NewRequest(http.MethodGet, "/api/v99/orders", nil))
		if recUnknown.Code != http.StatusNotFound {
			t.Fatalf("unknown version status = %d, want 404", recUnknown.Code)
		}
		if _, err := r.Group(htransport.APIVersion{Name: "v1"}); !errors.Is(err, htransport.ErrInvalidVersion) {
			t.Fatalf("duplicate version err = %v, want ErrInvalidVersion", err)
		}
		if _, err := r.Group(htransport.APIVersion{Name: "v3", Prefix: "/api/v2"}); !errors.Is(err, htransport.ErrInvalidVersion) {
			t.Fatalf("colliding prefix err = %v, want ErrInvalidVersion", err)
		}
	})

	t.Run("boundary-route-level-deprecation-override-and-invalid-method-rejected", func(t *testing.T) {
		if err := v2.Handle(http.MethodGet, "/legacy-items", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}), htransport.RouteMeta{
			Deprecated: true,
			SunsetLink: "https://docs.example.com/v2/items",
		}); err != nil {
			t.Fatalf("v2.Handle legacy-items: %v", err)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v2/legacy-items", nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Deprecation") != "true" || !strings.Contains(rec.Header().Get("Link"), `rel="sunset"`) {
			t.Fatalf("route-level deprecation override failed: code=%d headers=%+v", rec.Code, rec.Header())
		}
		if err := v2.Handle("TRACE", "/bad", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})); !errors.Is(err, htransport.ErrInvalidVersion) {
			t.Fatalf("unsupported method err = %v, want ErrInvalidVersion", err)
		}
	})
}

func TestUC_HTTP_08_OpenAPI31GenerationFromLiveRoutes(t *testing.T) {
	sunsetAt := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	r := htransport.NewVersionedRouter()
	r.HandleUnversioned("GET /livez", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))

	v1, _ := r.Group(htransport.APIVersion{Name: "v1", Deprecated: true, SunsetAt: &sunsetAt})
	_ = v1.Handle(http.MethodGet, "/books", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), htransport.RouteMeta{
		OperationID: "listBooks",
		Summary:     "List books",
		Tags:        []string{"books"},
	})
	v2, _ := r.Group(htransport.APIVersion{Name: "v2"})
	_ = v2.Handle(http.MethodPost, "/books", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), htransport.RouteMeta{
		OperationID: "createBook",
		Summary:     "Create book",
	})

	info := htransport.OpenAPIInfo{Title: "Bookstore API", Description: "Live OpenAPI"}

	t.Run("happy-openapi-310-documents-handler-and-file-export-valid", func(t *testing.T) {
		docs := r.OpenAPIDocuments(info)
		if len(docs) != 2 {
			t.Fatalf("expected 2 version docs, got %d", len(docs))
		}
		doc1 := docs["v1"]
		if doc1.OpenAPI != "3.1.0" || doc1.Info.Title != "Bookstore API" || doc1.Info.Version != "v1" || doc1.XSunset == "" {
			t.Fatalf("unexpected v1 OpenAPI doc header: %+v", doc1)
		}
		if _, hasLivez := doc1.Paths["/livez"]; hasLivez {
			t.Fatal("unversioned /livez must be excluded from OpenAPI paths")
		}
		opRaw, ok := doc1.Paths["/api/v1/books"]["get"].(map[string]any)
		if !ok || opRaw["operationId"] != "listBooks" || opRaw["deprecated"] != true {
			t.Fatalf("unexpected v1 /api/v1/books operation: %+v", doc1.Paths["/api/v1/books"])
		}

		// Handler serves valid JSON at /openapi/v1.json and /v2.json.
		h := r.OpenAPIHandler(info)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi/v1.json", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("OpenAPIHandler status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
		}
		var parsed htransport.OpenAPIDocument
		if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil || parsed.OpenAPI != "3.1.0" || len(parsed.Paths) != 1 {
			t.Fatalf("invalid OpenAPI JSON: %v (%s)", err, rec.Body.String())
		}

		// Export files match live routes.
		files, err := r.WriteOpenAPIFiles(t.TempDir(), info)
		if err != nil || len(files) != 2 {
			t.Fatalf("WriteOpenAPIFiles = (%v, %v)", files, err)
		}
	})

	t.Run("negative-unknown-version-404-and-non-get-405", func(t *testing.T) {
		h := r.OpenAPIHandler(info)
		rec404 := httptest.NewRecorder()
		h.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/openapi/v99.json", nil))
		if rec404.Code != http.StatusNotFound {
			t.Fatalf("unknown version status = %d, want 404", rec404.Code)
		}
		recBadExt := httptest.NewRecorder()
		h.ServeHTTP(recBadExt, httptest.NewRequest(http.MethodGet, "/openapi/v1", nil))
		if recBadExt.Code != http.StatusNotFound {
			t.Fatalf("missing .json suffix status = %d, want 404", recBadExt.Code)
		}
		rec405 := httptest.NewRecorder()
		h.ServeHTTP(rec405, httptest.NewRequest(http.MethodPost, "/openapi/v1.json", nil))
		if rec405.Code != http.StatusMethodNotAllowed || rec405.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("POST status=%d allow=%q", rec405.Code, rec405.Header().Get("Allow"))
		}
	})

	t.Run("boundary-empty-router-and-default-title-fallback", func(t *testing.T) {
		empty := htransport.NewVersionedRouter()
		if docs := empty.OpenAPIDocuments(htransport.OpenAPIInfo{}); len(docs) != 0 {
			t.Fatalf("expected 0 docs for empty router, got %d", len(docs))
		}
		if _, err := empty.WriteOpenAPIFiles(t.TempDir(), htransport.OpenAPIInfo{}); !errors.Is(err, htransport.ErrInvalidVersion) {
			t.Fatalf("WriteOpenAPIFiles on empty router err = %v, want ErrInvalidVersion", err)
		}
		defaultDocs := r.OpenAPIDocuments(htransport.OpenAPIInfo{})
		if defaultDocs["v2"].Info.Title != "panGOlin API" {
			t.Fatalf("default title = %q, want panGOlin API", defaultDocs["v2"].Info.Title)
		}
	})
}

func TestUC_HTTP_09_SecurityHeadersDefaultsAndOverrides(t *testing.T) {
	t.Run("happy-default-and-admin-configs-emit-baseline-and-hsts-on-https", func(t *testing.T) {
		mw := htransport.SecurityHeaders(htransport.DefaultSecurityHeadersConfig())
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		// Plain HTTP: baseline headers present, HSTS omitted.
		plainReq := httptest.NewRequest(http.MethodGet, "http://app.example.com/books", nil)
		plainRec := httptest.NewRecorder()
		h.ServeHTTP(plainRec, plainReq)
		if plainRec.Header().Get("Content-Security-Policy") != htransport.DefaultStrictCSP ||
			plainRec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			plainRec.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" ||
			plainRec.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatalf("unexpected default security headers: %+v", plainRec.Header())
		}
		if plainRec.Header().Get("Strict-Transport-Security") != "" {
			t.Fatal("HSTS must not be emitted on non-HTTPS request")
		}

		// HTTPS via trusted proxy ClientMiddleware: HSTS emitted.
		resolver, err := htransport.NewClientResolver([]string{"10.0.0.0/8"}, htransport.WithTrustForwardedProto(true))
		if err != nil {
			t.Fatalf("NewClientResolver: %v", err)
		}
		httpsHandler := htransport.ClientMiddleware(resolver)(h)
		httpsReq := httptest.NewRequest(http.MethodGet, "http://app.example.com/books", nil)
		httpsReq.RemoteAddr = "10.1.2.3:44321"
		httpsReq.Header.Set("X-Forwarded-For", "203.0.113.9")
		httpsReq.Header.Set("X-Forwarded-Proto", "https")
		httpsRec := httptest.NewRecorder()
		httpsHandler.ServeHTTP(httpsRec, httpsReq)
		if !strings.Contains(httpsRec.Header().Get("Strict-Transport-Security"), "max-age=63072000") {
			t.Fatalf("expected HSTS header on trusted HTTPS request, got %q", httpsRec.Header().Get("Strict-Transport-Security"))
		}

		// Admin preset adds Cache-Control: no-store, Pragma: no-cache, Referrer-Policy: no-referrer.
		adminH := htransport.SecurityHeaders(htransport.AdminSecurityHeadersConfig())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		adminRec := httptest.NewRecorder()
		adminH.ServeHTTP(adminRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
		if adminRec.Header().Get("Referrer-Policy") != "no-referrer" ||
			adminRec.Header().Get("Cache-Control") != "no-store" ||
			adminRec.Header().Get("Pragma") != "no-cache" {
			t.Fatalf("unexpected admin headers: %+v", adminRec.Header())
		}
	})

	t.Run("negative-zero-config-defaults-still-enforced-on-error-responses", func(t *testing.T) {
		h := htransport.SecurityHeaders(htransport.SecurityHeadersConfig{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "forbidden", http.StatusForbidden)
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/secret", nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if rec.Header().Get("Content-Security-Policy") != htransport.DefaultStrictCSP ||
			rec.Header().Get("X-Frame-Options") != "DENY" ||
			rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("security headers missing on error response: %+v", rec.Header())
		}
	})

	t.Run("boundary-nil-next-returns-404-and-permissions-policy-emitted", func(t *testing.T) {
		nilHandler := htransport.SecurityHeaders(htransport.DefaultSecurityHeadersConfig())(nil)
		recNil := httptest.NewRecorder()
		nilHandler.ServeHTTP(recNil, httptest.NewRequest(http.MethodGet, "/", nil))
		if recNil.Code != http.StatusNotFound {
			t.Fatalf("nil next status = %d, want 404", recNil.Code)
		}

		cfg := htransport.DefaultSecurityHeadersConfig()
		cfg.PermissionsPolicy = "geolocation=(), microphone=()"
		customH := htransport.SecurityHeaders(cfg)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		recCustom := httptest.NewRecorder()
		customH.ServeHTTP(recCustom, httptest.NewRequest(http.MethodGet, "/", nil))
		if recCustom.Header().Get("Permissions-Policy") != "geolocation=(), microphone=()" {
			t.Fatalf("Permissions-Policy = %q", recCustom.Header().Get("Permissions-Policy"))
		}
	})
}

func TestUC_HTTP_11_SPAHandlerDeepLinkStaticAndTraversal(t *testing.T) {
	memFS := fstest.MapFS{
		"index.html":             {Data: []byte("<html><body>SPA</body></html>")},
		"robots.txt":             {Data: []byte("User-agent: *\nDisallow:\n")},
		"assets/app.a1b2c3d4.js": {Data: []byte("console.log('app');")},
		"styles-deadbeef.css":    {Data: []byte("body{color:#000}")},
	}
	spa, err := htransport.NewSPAHandler(htransport.SPAConfig{
		FS:          memFS,
		APIPrefixes: []string{"/api/", "/livez"},
	})
	if err != nil {
		t.Fatalf("NewSPAHandler: %v", err)
	}

	t.Run("happy-deep-link-falls-back-to-index-and-assets-have-proper-cache-headers", func(t *testing.T) {
		recDeep := httptest.NewRecorder()
		spa.ServeHTTP(recDeep, httptest.NewRequest(http.MethodGet, "/orders/42/details", nil))
		if recDeep.Code != http.StatusOK || !strings.Contains(recDeep.Body.String(), "SPA") || recDeep.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("deep link response: code=%d cc=%q body=%q", recDeep.Code, recDeep.Header().Get("Cache-Control"), recDeep.Body.String())
		}

		recAsset := httptest.NewRecorder()
		spa.ServeHTTP(recAsset, httptest.NewRequest(http.MethodGet, "/assets/app.a1b2c3d4.js", nil))
		if recAsset.Code != http.StatusOK || recAsset.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || recAsset.Header().Get("ETag") == "" {
			t.Fatalf("hashed asset response: code=%d cc=%q etag=%q", recAsset.Code, recAsset.Header().Get("Cache-Control"), recAsset.Header().Get("ETag"))
		}

		// Conditional request returns 304 Not Modified.
		req304 := httptest.NewRequest(http.MethodGet, "/assets/app.a1b2c3d4.js", nil)
		req304.Header.Set("If-None-Match", recAsset.Header().Get("ETag"))
		rec304 := httptest.NewRecorder()
		spa.ServeHTTP(rec304, req304)
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("conditional ETag status = %d, want 304", rec304.Code)
		}

		recStatic := httptest.NewRecorder()
		spa.ServeHTTP(recStatic, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
		if recStatic.Code != http.StatusOK || recStatic.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Fatalf("static file response: code=%d cc=%q", recStatic.Code, recStatic.Header().Get("Cache-Control"))
		}
	})

	t.Run("negative-path-traversal-backslash-missing-asset-and-api-prefix-return-404", func(t *testing.T) {
		for _, badPath := range []string{
			"/../etc/passwd",
			"/assets/../../secret",
			"/assets\\app.a1b2c3d4.js",
			"/assets/missing.js",
			"/api/v1/unknown",
			"/livez",
		} {
			rec := httptest.NewRecorder()
			spa.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, badPath, nil))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("path %q status = %d, want 404 (body=%q)", badPath, rec.Code, rec.Body.String())
			}
		}

		recPost := httptest.NewRecorder()
		spa.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/", nil))
		if recPost.Code != http.StatusMethodNotAllowed || recPost.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("POST status=%d allow=%q", recPost.Code, recPost.Header().Get("Allow"))
		}
	})

	t.Run("boundary-invalid-spa-config-rejected", func(t *testing.T) {
		if _, err := htransport.NewSPAHandler(htransport.SPAConfig{}); !errors.Is(err, htransport.ErrInvalidSPAConfig) {
			t.Fatalf("nil FS err = %v, want ErrInvalidSPAConfig", err)
		}
		if _, err := htransport.NewSPAHandler(htransport.SPAConfig{FS: fstest.MapFS{}}); !errors.Is(err, htransport.ErrInvalidSPAConfig) {
			t.Fatalf("missing index.html err = %v, want ErrInvalidSPAConfig", err)
		}
		if _, err := htransport.NewSPAHandler(htransport.SPAConfig{FS: memFS, APIPrefixes: []string{"/api/../secret"}}); !errors.Is(err, htransport.ErrInvalidSPAConfig) {
			t.Fatalf("traversal APIPrefix err = %v, want ErrInvalidSPAConfig", err)
		}
	})
}

func TestUC_HTTP_13_WithTimeoutCancelsHandlerContext(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "http_13")
	ep, _, actors, _, _, _ := newHTTPTestStack(t, env, 1024, nil, nil)
	actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
	seqStore := sequence.NewStore(env.Dialect)
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

	t.Run("happy-handler-finishing-within-timeout-succeeds", func(t *testing.T) {
		h, err := htransport.QueryEndpoint(ep, func(ctx context.Context, _ htransport.QueryInput) (map[string]string, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("expected deadline on handler ctx")
			}
			return map[string]string{"ok": "yes"}, nil
		}, htransport.WithPermission("orders.read"), htransport.WithTimeout(500*time.Millisecond))
		if err != nil {
			t.Fatalf("QueryEndpoint: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set("Authorization", "Bearer alice-token")
		req.Header.Set("X-Tenant-ID", "t-alpha")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("negative-handler-ctx-canceled-on-timeout-returns-504-and-zero-db-residue", func(t *testing.T) {
		var observedCtxErr error
		h, err := htransport.CommandEndpoint(ep, func(ctx context.Context, in htransport.Input[createOrderReq]) (createOrderRes, error) {
			if _, err := seqStore.Next(ctx, "timeout-seq", "2026"); err != nil {
				return createOrderRes{}, err
			}
			<-ctx.Done()
			observedCtxErr = ctx.Err()
			return createOrderRes{}, observedCtxErr
		}, htransport.WithPermission("orders.create"), htransport.WithTimeout(25*time.Millisecond))
		if err != nil {
			t.Fatalf("CommandEndpoint: %v", err)
		}

		req := httptest.NewRequest(http.MethodPost, "/slow", strings.NewReader(`{"item":"book","amount":1}`))
		req.Header.Set("Authorization", "Bearer alice-token")
		req.Header.Set("X-Tenant-ID", "t-alpha")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if !errors.Is(observedCtxErr, context.DeadlineExceeded) {
			t.Fatalf("handler ctx.Err() = %v, want context.DeadlineExceeded", observedCtxErr)
		}
		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("status = %d, want 504 (body=%s)", rec.Code, rec.Body.String())
		}
		p, _ := decodeProblem(t, rec)
		if p.Code != "TIMEOUT" {
			t.Fatalf("problem code = %q, want TIMEOUT", p.Code)
		}
		if env.Observer.Count(t, seqTbl, "name='timeout-seq'") != 0 {
			t.Fatal("timed-out command must roll back and leave zero DB residue")
		}
	})

	t.Run("boundary-non-positive-timeout-rejected-at-build", func(t *testing.T) {
		for _, bad := range []time.Duration{0, -10 * time.Millisecond} {
			if _, err := htransport.QueryEndpoint(ep, func(context.Context, htransport.QueryInput) (string, error) {
				return "", nil
			}, htransport.WithPermission("orders.read"), htransport.WithTimeout(bad)); !errors.Is(err, uow.ErrOptionsInvalid) {
				t.Fatalf("WithTimeout(%v) err = %v, want ErrOptionsInvalid", bad, err)
			}
		}
	})
}
