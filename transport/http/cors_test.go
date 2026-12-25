package http_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

func TestCORSMiddlewareValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  phttp.CORSConfig
	}{
		{name: "empty", cfg: phttp.CORSConfig{}},
		{name: "credentials with allow all", cfg: phttp.CORSConfig{AllowAllOrigins: true, AllowCredentials: true}},
		{name: "credentials with wildcard", cfg: phttp.CORSConfig{AllowedOrigins: []string{"*"}, AllowCredentials: true}},
		{name: "negative max age", cfg: phttp.CORSConfig{AllowedOrigins: []string{"https://app.example.com"}, MaxAge: -time.Second}},
		{name: "excessive max age", cfg: phttp.CORSConfig{AllowedOrigins: []string{"https://app.example.com"}, MaxAge: 25 * time.Hour}},
		{name: "path in origin", cfg: phttp.CORSConfig{AllowedOrigins: []string{"https://app.example.com/sub"}}},
		{name: "bad scheme", cfg: phttp.CORSConfig{AllowedOrigins: []string{"ftp://app.example.com"}}},
		{name: "trailing slash", cfg: phttp.CORSConfig{AllowedOrigins: []string{"https://app.example.com/"}}},
		{name: "userinfo", cfg: phttp.CORSConfig{AllowedOrigins: []string{"https://u:p@app.example.com"}}},
		{name: "whitespace", cfg: phttp.CORSConfig{AllowedOrigins: []string{" https://app.example.com "}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := phttp.NewCORSMiddleware(tc.cfg); !errors.Is(err, phttp.ErrInvalidCORSConfig) {
				t.Fatalf("expected ErrInvalidCORSConfig, got %v", err)
			}
		})
	}
}

func TestCORSMiddlewareAllowAndReject(t *testing.T) {
	mw, err := phttp.NewCORSMiddleware(phttp.CORSConfig{
		AllowedOrigins:   []string{"https://App.Example.com:8443"},
		AllowedHeaders:   []string{"Authorization", "Content-Type"},
		ExposedHeaders:   []string{"X-Request-ID"},
		AllowCredentials: true,
		MaxAge:           10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewCORSMiddleware: %v", err)
	}
	called := 0
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	}))

	// Preflight allowed origin.
	preReq := httptest.NewRequest(http.MethodOptions, "/api/items", nil)
	preReq.Header.Set("Origin", "https://app.example.com:8443")
	preReq.Header.Set("Access-Control-Request-Method", "POST")
	preRec := httptest.NewRecorder()
	handler.ServeHTTP(preRec, preReq)
	if preRec.Code != http.StatusNoContent || called != 0 {
		t.Fatalf("preflight status=%d called=%d", preRec.Code, called)
	}
	if preRec.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com:8443" ||
		preRec.Header().Get("Access-Control-Allow-Credentials") != "true" ||
		preRec.Header().Get("Access-Control-Max-Age") != "600" ||
		!strings.Contains(preRec.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("unexpected preflight headers: %v", preRec.Header())
	}
	vary := strings.Join(preRec.Header().Values("Vary"), ", ")
	if !strings.Contains(vary, "Origin") || !strings.Contains(vary, "Access-Control-Request-Method") || !strings.Contains(vary, "Access-Control-Request-Headers") {
		t.Fatalf("missing Vary headers: %q", vary)
	}

	// Preflight disallowed origin emits ZERO Access-Control-Allow-* headers.
	badPre := httptest.NewRequest(http.MethodOptions, "/api/items", nil)
	badPre.Header.Set("Origin", "https://evil.example.com")
	badPre.Header.Set("Access-Control-Request-Method", "POST")
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badPre)
	if badRec.Code != http.StatusNoContent || called != 0 {
		t.Fatalf("bad preflight status=%d called=%d", badRec.Code, called)
	}
	for k := range badRec.Header() {
		if strings.HasPrefix(strings.ToLower(k), "access-control-allow-") {
			t.Fatalf("unexpected allow header %s on disallowed origin", k)
		}
	}

	// Normal request with allowed origin.
	req := httptest.NewRequest(http.MethodGet, "/api/items", nil)
	req.Header.Set("Origin", "https://app.example.com:8443")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || called != 1 || rec.Header().Get("Access-Control-Expose-Headers") != "X-Request-ID" {
		t.Fatalf("normal allowed status=%d called=%d hdr=%v", rec.Code, called, rec.Header())
	}

	// Normal request with malformed origin -> no allow headers, still Vary: Origin.
	malReq := httptest.NewRequest(http.MethodGet, "/api/items", nil)
	malReq.Header.Set("Origin", "null")
	malRec := httptest.NewRecorder()
	handler.ServeHTTP(malRec, malReq)
	if malRec.Header().Get("Access-Control-Allow-Origin") != "" || !strings.Contains(malRec.Header().Get("Vary"), "Origin") {
		t.Fatalf("malformed origin hdr=%v", malRec.Header())
	}

	// Wildcard without credentials.
	wildMW, err := phttp.NewCORSMiddleware(phttp.CORSConfig{AllowedOrigins: []string{"*"}})
	if err != nil {
		t.Fatalf("wildcard mw: %v", err)
	}
	wildRec := httptest.NewRecorder()
	wildReq := httptest.NewRequest(http.MethodGet, "/x", nil)
	wildReq.Header.Set("Origin", "http://any.example")
	wildMW(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(wildRec, wildReq)
	if wildRec.Header().Get("Access-Control-Allow-Origin") != "*" || wildRec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("wildcard hdr=%v", wildRec.Header())
	}
}

func FuzzCORSMiddlewareOrigin(f *testing.F) {
	f.Add("https://app.example.com")
	f.Add("null")
	f.Add("https://evil.example.com/path")
	f.Add("http://localhost:3000")
	mw, err := phttp.NewCORSMiddleware(phttp.CORSConfig{
		AllowedOrigins:   []string{"https://app.example.com"},
		AllowCredentials: true,
	})
	if err != nil {
		f.Fatal(err)
	}
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	f.Fuzz(func(t *testing.T, origin string) {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if !strings.Contains(rec.Header().Get("Vary"), "Origin") {
			t.Fatalf("missing Vary: Origin for origin %q", origin)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" && got != "https://app.example.com" {
			t.Fatalf("unexpected allowed origin %q for input %q", got, origin)
		}
	})
}
