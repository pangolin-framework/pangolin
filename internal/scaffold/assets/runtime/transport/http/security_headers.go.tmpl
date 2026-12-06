package http

import "net/http"

const (
	// DefaultStrictCSP is the default fail-closed Content-Security-Policy header.
	DefaultStrictCSP = "default-src 'self'; base-uri 'self'; frame-ancestors 'none'; object-src 'none'"
)

// SecurityHeadersConfig configures baseline HTTP response security headers.
type SecurityHeadersConfig struct {
	// ContentSecurityPolicy sets Content-Security-Policy. Defaults to DefaultStrictCSP when empty.
	ContentSecurityPolicy string
	// ContentTypeOptions sets X-Content-Type-Options. Defaults to "nosniff" when empty.
	ContentTypeOptions string
	// ReferrerPolicy sets Referrer-Policy. Defaults to "strict-origin-when-cross-origin" when empty.
	ReferrerPolicy string
	// FrameOptions sets X-Frame-Options. Defaults to "DENY" when empty.
	FrameOptions string
	// PermissionsPolicy optionally sets Permissions-Policy when non-empty.
	PermissionsPolicy string
	// HSTS optionally sets Strict-Transport-Security when the request arrived
	// over HTTPS (r.TLS != nil or trusted ClientInfo.Scheme == "https").
	HSTS string
	// NoStore emits "Cache-Control: no-store" and "Pragma: no-cache" for
	// sensitive administrative or authenticated API endpoints.
	NoStore bool
}

// DefaultSecurityHeadersConfig returns strict baseline security headers
// suitable for public and application HTTP routes.
func DefaultSecurityHeadersConfig() SecurityHeadersConfig {
	return SecurityHeadersConfig{
		ContentSecurityPolicy: DefaultStrictCSP,
		ContentTypeOptions:    "nosniff",
		ReferrerPolicy:        "strict-origin-when-cross-origin",
		FrameOptions:          "DENY",
		HSTS:                  "max-age=63072000; includeSubDomains",
		NoStore:               false,
	}
}

// AdminSecurityHeadersConfig returns hardened security headers for admin and
// credential management endpoints, including Cache-Control: no-store and
// Referrer-Policy: no-referrer.
func AdminSecurityHeadersConfig() SecurityHeadersConfig {
	cfg := DefaultSecurityHeadersConfig()
	cfg.ReferrerPolicy = "no-referrer"
	cfg.NoStore = true
	return cfg
}

func (c SecurityHeadersConfig) normalized() SecurityHeadersConfig {
	if c.ContentSecurityPolicy == "" {
		c.ContentSecurityPolicy = DefaultStrictCSP
	}
	if c.ContentTypeOptions == "" {
		c.ContentTypeOptions = "nosniff"
	}
	if c.ReferrerPolicy == "" {
		c.ReferrerPolicy = "strict-origin-when-cross-origin"
	}
	if c.FrameOptions == "" {
		c.FrameOptions = "DENY"
	}
	return c
}

// SecurityHeaders wraps next to emit configured security response headers on
// every response, including error responses.
func SecurityHeaders(cfg SecurityHeadersConfig) func(http.Handler) http.Handler {
	eff := cfg.normalized()
	return func(next http.Handler) http.Handler {
		if isNilInterface(next) {
			return http.NotFoundHandler()
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Security-Policy", eff.ContentSecurityPolicy)
			h.Set("X-Content-Type-Options", eff.ContentTypeOptions)
			h.Set("Referrer-Policy", eff.ReferrerPolicy)
			h.Set("X-Frame-Options", eff.FrameOptions)
			if eff.PermissionsPolicy != "" {
				h.Set("Permissions-Policy", eff.PermissionsPolicy)
			}
			if eff.NoStore {
				h.Set("Cache-Control", "no-store")
				h.Set("Pragma", "no-cache")
			}
			if eff.HSTS != "" && isHTTPSRequest(r) {
				h.Set("Strict-Transport-Security", eff.HSTS)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if info, ok := ClientFromContext(r.Context()); ok && info.Trusted && info.Scheme == "https" {
		return true
	}
	return false
}
