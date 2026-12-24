package ratelimit

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/pangolin-framework/pangolin/security/scope"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

// MiddlewareConfig customizes how HTTP requests map to ratelimit.Subject.
type MiddlewareConfig struct {
	EndpointResolver func(*http.Request) string
	EditionResolver  func(context.Context) string
	LocationResolver func(context.Context) *time.Location
	Ancestry         scope.Ancestry
}

// MiddlewareOption configures the HTTP rate limit middleware.
type MiddlewareOption func(*MiddlewareConfig)

// WithScopeAncestry attaches a scope.Ancestry resolver so child scopes nested
// under an org.organization also roll up into their parent organization bucket.
func WithScopeAncestry(a scope.Ancestry) MiddlewareOption {
	return func(c *MiddlewareConfig) { c.Ancestry = a }
}

// WithEndpointResolver customizes the canonical endpoint key (default: "METHOD /path").
func WithEndpointResolver(fn func(*http.Request) string) MiddlewareOption {
	return func(c *MiddlewareConfig) { c.EndpointResolver = fn }
}

// WithEditionResolver resolves the current tenant's edition/plan code.
func WithEditionResolver(fn func(context.Context) string) MiddlewareOption {
	return func(c *MiddlewareConfig) { c.EditionResolver = fn }
}

// WithLocationResolver resolves the current tenant's IANA timezone location.
func WithLocationResolver(fn func(context.Context) *time.Location) MiddlewareOption {
	return func(c *MiddlewareConfig) { c.LocationResolver = fn }
}

// Middleware enforces engine rate limits on an http.Handler.
// Client IP is derived exclusively from transport/http.ClientFromContext
// (trusted reverse-proxy resolver), never raw X-Forwarded-For headers.
func Middleware(engine *Engine, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	cfg := MiddlewareConfig{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if engine == nil {
				next.ServeHTTP(w, r)
				return
			}
			ctx := r.Context()
			sub := Subject{
				Endpoint: r.Method + " " + r.URL.Path,
			}
			if cfg.EndpointResolver != nil {
				sub.Endpoint = cfg.EndpointResolver(r)
			}
			if ci, ok := pghttp.ClientFromContext(ctx); ok && ci.IP.IsValid() {
				sub.ClientIP = ci.IP.String()
			}
			if b, ok := scope.Current(ctx); ok {
				sub.TenantID = b.Ref.TenantID
				sub.ScopeKind = b.Ref.Kind
				sub.ScopeID = b.Ref.ID
				if b.Ref.Kind == "org.organization" {
					sub.OrganizationID = b.Ref.ID
				} else if cfg.Ancestry != nil {
					if ancs, err := cfg.Ancestry.Ancestors(ctx, b); err == nil {
						for _, anc := range ancs {
							if anc.Ref.Kind == "org.organization" {
								sub.OrganizationID = anc.Ref.ID
								break
							}
						}
					}
				}
				sub.UserID = b.Principal.ID
			}
			if cfg.EditionResolver != nil {
				sub.Edition = cfg.EditionResolver(ctx)
			}
			if cfg.LocationResolver != nil {
				sub.Location = cfg.LocationResolver(ctx)
			}

			dec, err := engine.Allow(ctx, sub)
			if err != nil {
				writeProblem(w, http.StatusServiceUnavailable, "RATE_LIMIT_UNAVAILABLE", "Rate limiting backend unavailable.")
				return
			}
			if dec.Limit > 0 {
				w.Header().Set("RateLimit-Limit", strconv.FormatInt(dec.Limit, 10))
				w.Header().Set("RateLimit-Remaining", strconv.FormatInt(max(0, dec.Remaining), 10))
				resetSec := int64(math.Ceil(dec.ResetAt.Sub(engine.now()).Seconds()))
				if resetSec < 0 {
					resetSec = 0
				}
				w.Header().Set("RateLimit-Reset", strconv.FormatInt(resetSec, 10))
			}
			if !dec.Allowed {
				retrySec := int64(math.Ceil(dec.RetryAfter.Seconds()))
				if retrySec < 1 {
					retrySec = 1
				}
				w.Header().Set("Retry-After", strconv.FormatInt(retrySec, 10))
				writeProblem(w, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Too many requests; retry later.")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeProblem(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   "about:blank",
		"title":  http.StatusText(status),
		"status": status,
		"code":   code,
		"detail": detail,
	})
}
