package http

import (
	"net/http"
	"testing"
)

func TestControlPlaneAdminSecurityHeaders(t *testing.T) {
	o, _, _ := fixture(t)
	// Verify admin security headers on 200 OK response.
	w := serve(t, o, http.MethodGet, "/organizations?limit=1", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	wantHeaders := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "no-referrer",
		"X-Frame-Options":        "DENY",
		"Cache-Control":          "no-store",
		"Pragma":                 "no-cache",
	}
	for k, want := range wantHeaders {
		if got := w.Header().Get(k); got != want {
			t.Fatalf("200 header %s = %q, want %q", k, got, want)
		}
	}
	if csp := w.Header().Get("Content-Security-Policy"); csp == "" {
		t.Fatal("expected non-empty Content-Security-Policy header")
	}

	// Verify admin security headers are ALSO emitted on error responses (401/403).
	wErr := serve(t, o, http.MethodPost, "/organizations", `{"slug":"org"}`, "")
	if wErr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", wErr.Code)
	}
	if wErr.Header().Get("Cache-Control") != "no-store" || wErr.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("error response missing admin security headers: %+v", wErr.Header())
	}
}
