package http

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func FuzzClientResolverAndDecodeStrictJSON(f *testing.F) {
	f.Add("10.0.0.1:443", "203.0.113.5", "203.0.113.6", "https", "api.example.com:8443", `{"name":"book"}`)
	f.Add("198.51.100.1:443", "203.0.113.5", "", "https", "evil.example", `null`)
	f.Add("[fe80::1%eth0]:8443", "[2001:db8::1]:443", "", "http, https", "[2001:db8::1]:8443", `{"name":"a","NAME":"b"}`)
	f.Add("[::ffff:10.0.0.2]:80", " , ", "203.0.113.9", "https", "user@evil.com", "{\"k\":1,\"\u212A\":2}")
	f.Add("10.0.0.1:80", "fe80::1%eth0", "[[::1]]", "ftp", "evil.com/path", `{"items":[{"a":1},{"a":2}]}`)
	f.Add("10.0.0.1:80", "203.0.113.5:0", "203.0.113.5:65536", "", "[::1%eth0]:80", `{"name":"ok"}{"extra":1}`)

	resolver, err := NewClientResolver(
		[]string{"::ffff:10.0.0.0/104", "fe80::1", "127.0.0.1"},
		WithTrustForwardedHost(true),
		WithTrustForwardedProto(true),
		WithTrustXRealIP(true),
	)
	if err != nil {
		f.Fatalf("NewClientResolver: %v", err)
	}

	f.Fuzz(func(t *testing.T, remoteAddr, xff, xRealIP, xProto, xHost, jsonBody string) {
		req := httptest.NewRequest(http.MethodGet, "http://internal.local/", nil)
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Add("X-Forwarded-For", xff)
		}
		if xRealIP != "" {
			req.Header.Add("X-Real-IP", xRealIP)
		}
		if xProto != "" {
			req.Header.Add("X-Forwarded-Proto", xProto)
		}
		if xHost != "" {
			req.Header.Add("X-Forwarded-Host", xHost)
		}

		info := resolver.Resolve(req)
		if info.Scheme != "http" && info.Scheme != "https" {
			t.Fatalf("unexpected scheme %q", info.Scheme)
		}
		if info.IP.IsValid() {
			if info.IP.Zone() != "" {
				t.Fatalf("resolved IP leaked zone: %v", info.IP)
			}
			if info.IP.Is4In6() {
				t.Fatalf("resolved IP was not unmapped: %v", info.IP)
			}
		}
		if !resolver.IsTrusted(info.DirectIP) {
			if info.Trusted || info.Scheme != "http" || info.Host != "internal.local" {
				t.Fatalf("untrusted peer bypassed fail-closed invariants: direct=%v info=%+v", info.DirectIP, info)
			}
		}

		raw := []byte(jsonBody)
		dto, err := decodeStrictJSON[*validatingDTO](raw)
		if err == nil {
			if dto == nil {
				t.Fatalf("decodeStrictJSON returned nil pointer DTO without error for %q", jsonBody)
			}
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				t.Fatalf("decodeStrictJSON accepted null for %q", jsonBody)
			}
		}
		_, _ = decodeStrictJSON[map[string]any](raw)
	})
}

func FuzzSPAHandlerPath(f *testing.F) {
	f.Add("/")
	f.Add("/index.html")
	f.Add("/assets/app.deadbeef.js")
	f.Add("/assets/missing.js")
	f.Add("/api/v1/books")
	f.Add("/api")
	f.Add("/../etc/passwd")
	f.Add(`/assets\app.js`)
	f.Add("/index.html\x00")
	f.Add("//api/v1/books")
	f.Add("/dashboard/users/42")

	spa, err := NewSPAHandler(SPAConfig{
		FS: fstest.MapFS{
			"index.html":             {Data: []byte("<html>spa</html>")},
			"assets/app.deadbeef.js": {Data: []byte("console.log(1)")},
			"favicon.ico":            {Data: []byte("ico")},
		},
		APIPrefixes:       []string{"/api/", "/healthz"},
		ImmutablePrefixes: []string{"/assets/"},
	})
	if err != nil {
		f.Fatalf("NewSPAHandler: %v", err)
	}

	f.Fuzz(func(t *testing.T, urlPath string) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = urlPath
		rr := httptest.NewRecorder()
		spa.ServeHTTP(rr, req)

		if strings.ContainsAny(urlPath, "\\\x00") || hasTraversalSegment(urlPath) {
			if rr.Code != http.StatusNotFound {
				t.Fatalf("forbidden path %q returned %d, want 404", urlPath, rr.Code)
			}
			return
		}
		if rr.Code == http.StatusOK && strings.Contains(rr.Header().Get("Content-Type"), "text/html") {
			if strings.HasPrefix(urlPath, "/api/") || urlPath == "/api" || urlPath == "/healthz" {
				t.Fatalf("API prefix path %q fell back to HTML", urlPath)
			}
		}
	})
}
