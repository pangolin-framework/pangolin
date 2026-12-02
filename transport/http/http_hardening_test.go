package http_test

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
	transporthttp "github.com/pangolin-framework/pangolin/transport/http"
)

func TestClientResolverTrustedProxyAndSpoofDefense(t *testing.T) {
	if _, err := transporthttp.NewClientResolver([]string{"not-a-cidr"}); !errors.Is(err, transporthttp.ErrInvalidProxyConfig) {
		t.Fatalf("expected ErrInvalidProxyConfig, got %v", err)
	}

	resolver, err := transporthttp.NewClientResolver(
		[]string{"127.0.0.1", "10.0.0.0/8", "::1"},
		transporthttp.WithTrustForwardedHost(true),
	)
	if err != nil {
		t.Fatalf("NewClientResolver: %v", err)
	}

	// 1. Direct untrusted peer attempting to spoof X-Forwarded-For & X-Forwarded-Proto.
	req := httptest.NewRequest(http.MethodGet, "http://app.local/", nil)
	req.RemoteAddr = "198.51.100.77:54321"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "evil.example")
	info := resolver.Resolve(req)
	if info.Trusted || info.IP.String() != "198.51.100.77" || info.Scheme != "http" || info.Host != "app.local" {
		t.Fatalf("untrusted peer spoofed info: %+v", info)
	}

	// 2. Trusted proxy chain with forged leftmost XFF hop: right-to-left peeling stops at first untrusted hop.
	req2 := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	req2.RemoteAddr = "10.1.2.3:443"
	req2.Header.Add("X-Forwarded-For", "1.1.1.1, 203.0.113.42")
	req2.Header.Add("X-Forwarded-For", "10.2.3.4")
	req2.Header.Set("X-Forwarded-Proto", "https")
	req2.Header.Set("X-Forwarded-Host", "api.example.com")
	info2 := resolver.Resolve(req2)
	if !info2.Trusted || info2.IP.String() != "203.0.113.42" || info2.DirectIP.String() != "10.1.2.3" || info2.Scheme != "https" || info2.Host != "api.example.com" {
		t.Fatalf("unexpected trusted proxy resolution: %+v", info2)
	}

	// 3. Trusted proxy with malformed XFF hop fails closed to DirectIP and Trusted=false.
	req3 := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	req3.RemoteAddr = "127.0.0.1:8080"
	req3.Header.Set("X-Forwarded-For", "203.0.113.1, bogus-ip")
	info3 := resolver.Resolve(req3)
	if info3.Trusted || info3.IP.String() != "127.0.0.1" {
		t.Fatalf("malformed XFF must fail closed: %+v", info3)
	}

	// 4. Trusted proxy with X-Real-IP fallback.
	req4 := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	req4.RemoteAddr = "[::1]:9999"
	req4.Header.Set("X-Real-IP", "203.0.113.99")
	info4 := resolver.Resolve(req4)
	if !info4.Trusted || info4.IP.String() != "203.0.113.99" {
		t.Fatalf("X-Real-IP fallback failed: %+v", info4)
	}

	// 5. ClientMiddleware installs ClientInfo into ambient context.
	var captured transporthttp.ClientInfo
	var ok bool
	h := transporthttp.ClientMiddleware(resolver)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured, ok = transporthttp.ClientFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req2)
	if !ok || !captured.Trusted || captured.IP.String() != "203.0.113.42" {
		t.Fatalf("ClientMiddleware context missing/wrong: ok=%v info=%+v", ok, captured)
	}
}

func TestSecurityHeadersDefaultAndAdmin(t *testing.T) {
	// Default middleware over plain HTTP: no HSTS, no no-store.
	base := transporthttp.SecurityHeaders(transporthttp.DefaultSecurityHeadersConfig())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "http://app.local/", nil)
	rr := httptest.NewRecorder()
	base.ServeHTTP(rr, req)
	if rr.Header().Get("Content-Security-Policy") != transporthttp.DefaultStrictCSP {
		t.Fatalf("unexpected CSP: %q", rr.Header().Get("Content-Security-Policy"))
	}
	if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff")
	}
	if rr.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
		t.Fatalf("unexpected Referrer-Policy: %q", rr.Header().Get("Referrer-Policy"))
	}
	if rr.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("unexpected X-Frame-Options: %q", rr.Header().Get("X-Frame-Options"))
	}
	if rr.Header().Get("Strict-Transport-Security") != "" {
		t.Fatalf("HSTS must not be emitted on plain HTTP")
	}
	if rr.Header().Get("Cache-Control") != "" {
		t.Fatalf("default headers should not force Cache-Control: no-store")
	}

	// Admin preset over HTTPS (via TLS or trusted ClientInfo): emits no-store and HSTS.
	admin := transporthttp.SecurityHeaders(transporthttp.AdminSecurityHeadersConfig())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	tlsReq := httptest.NewRequest(http.MethodGet, "https://app.local/admin", nil)
	tlsReq.TLS = &tls.ConnectionState{}
	rr2 := httptest.NewRecorder()
	admin.ServeHTTP(rr2, tlsReq)
	if rr2.Header().Get("Cache-Control") != "no-store" || rr2.Header().Get("Pragma") != "no-cache" {
		t.Fatalf("admin Cache-Control missing: %v", rr2.Header())
	}
	if rr2.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("admin Referrer-Policy mismatch: %q", rr2.Header().Get("Referrer-Policy"))
	}
	if rr2.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("expected HSTS on HTTPS request")
	}

	// Behind trusted HTTPS proxy, SecurityHeaders picks up ClientInfo.Scheme == "https".
	resolver, _ := transporthttp.NewClientResolver([]string{"10.0.0.0/8"})
	proxied := transporthttp.ClientMiddleware(resolver)(base)
	pReq := httptest.NewRequest(http.MethodGet, "http://internal/", nil)
	pReq.RemoteAddr = "10.0.0.5:1234"
	pReq.Header.Set("X-Forwarded-For", "203.0.113.10")
	pReq.Header.Set("X-Forwarded-Proto", "https")
	rr3 := httptest.NewRecorder()
	proxied.ServeHTTP(rr3, pReq)
	if rr3.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("expected HSTS when behind trusted HTTPS proxy")
	}
}

func TestSPAHandlerOverVFSOverlay(t *testing.T) {
	baseFS := fstest.MapFS{
		"index.html":                 {Data: []byte("<html>base</html>")},
		"favicon.ico":                {Data: []byte("icon")},
		"assets/app.a1b2c3d4.js":     {Data: []byte("console.log('v1')")},
		"bundles/style-deadbeef.css": {Data: []byte("body{}")},
	}
	overrideFS := fstest.MapFS{
		"index.html": {Data: []byte("<html>override</html>")},
	}
	b := vfs.NewBuilder()
	if err := b.MountLayer("ui-base", "", baseFS); err != nil {
		t.Fatalf("MountLayer base: %v", err)
	}
	if err := b.MountLayer("ui-override", "", overrideFS); err != nil {
		t.Fatalf("MountLayer override: %v", err)
	}
	overlay := b.Build()

	// Invalid configs fail fast.
	if _, err := transporthttp.NewSPAHandler(transporthttp.SPAConfig{}); !errors.Is(err, transporthttp.ErrInvalidSPAConfig) {
		t.Fatalf("expected ErrInvalidSPAConfig for nil FS, got %v", err)
	}
	if _, err := transporthttp.NewSPAHandler(transporthttp.SPAConfig{FS: fstest.MapFS{}}); !errors.Is(err, transporthttp.ErrInvalidSPAConfig) {
		t.Fatalf("expected ErrInvalidSPAConfig for missing index.html, got %v", err)
	}

	spa, err := transporthttp.NewSPAHandler(transporthttp.SPAConfig{
		FS:          overlay,
		APIPrefixes: []string{"/api/", "/livez"},
	})
	if err != nil {
		t.Fatalf("NewSPAHandler: %v", err)
	}

	// 1. Root serves overridden index.html with no-cache and ETag.
	rr := httptest.NewRecorder()
	spa.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	if rr.Code != http.StatusOK || rr.Body.String() != "<html>override</html>" {
		t.Fatalf("root response: code=%d body=%q", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("index Cache-Control=%q", rr.Header().Get("Cache-Control"))
	}
	etag := rr.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag on index.html")
	}

	// 2. Conditional GET with matching ETag returns 304 Not Modified.
	condReq := httptest.NewRequest(http.MethodGet, "/", nil)
	condReq.Header.Set("If-None-Match", etag)
	rr304 := httptest.NewRecorder()
	spa.ServeHTTP(rr304, condReq)
	if rr304.Code != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", rr304.Code)
	}

	// 3. History API fallback route returns index.html with no-cache.
	rrHist := httptest.NewRecorder()
	spa.ServeHTTP(rrHist, httptest.NewRequest(http.MethodGet, "/dashboard/users/42", nil))
	if rrHist.Code != http.StatusOK || rrHist.Body.String() != "<html>override</html>" || rrHist.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("history fallback: code=%d cc=%q", rrHist.Code, rrHist.Header().Get("Cache-Control"))
	}

	// 4. Content-hashed assets (both /assets/ prefix and filename hash) get immutable cache.
	for _, p := range []string{"/assets/app.a1b2c3d4.js", "/bundles/style-deadbeef.css"} {
		rrAsset := httptest.NewRecorder()
		spa.ServeHTTP(rrAsset, httptest.NewRequest(http.MethodGet, p, nil))
		if rrAsset.Code != http.StatusOK || rrAsset.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Fatalf("hashed asset %s: code=%d cc=%q", p, rrAsset.Code, rrAsset.Header().Get("Cache-Control"))
		}
	}

	// 5. Non-hashed static file gets standard static cache.
	rrIcon := httptest.NewRecorder()
	spa.ServeHTTP(rrIcon, httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if rrIcon.Code != http.StatusOK || rrIcon.Header().Get("Cache-Control") != "public, max-age=3600" {
		t.Fatalf("static file: code=%d cc=%q", rrIcon.Code, rrIcon.Header().Get("Cache-Control"))
	}

	// 6. Missing API routes and missing /assets/ chunks return 404 (never HTML).
	for _, p := range []string{"/api/v1/missing", "/livez", "/assets/does-not-exist.12345678.js"} {
		rr404 := httptest.NewRecorder()
		spa.ServeHTTP(rr404, httptest.NewRequest(http.MethodGet, p, nil))
		if rr404.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for %s, got %d", p, rr404.Code)
		}
	}

	// 7. Path traversal rejected; non-GET/HEAD returns 405.
	rrTrav := httptest.NewRecorder()
	spa.ServeHTTP(rrTrav, httptest.NewRequest(http.MethodGet, "/../etc/passwd", nil))
	if rrTrav.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for traversal, got %d", rrTrav.Code)
	}
	rrPost := httptest.NewRecorder()
	spa.ServeHTTP(rrPost, httptest.NewRequest(http.MethodPost, "/", nil))
	if rrPost.Code != http.StatusMethodNotAllowed || rrPost.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("expected 405 for POST, got %d allow=%q", rrPost.Code, rrPost.Header().Get("Allow"))
	}
}
