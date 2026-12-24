package http

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidCORSConfig reports an unsafe or malformed CORSConfig.
var ErrInvalidCORSConfig = errors.New("HTTP_INVALID_CORS_CONFIG")

const maxCORSMaxAge = 24 * time.Hour

// CORSConfig configures explicit cross-origin resource sharing policy.
type CORSConfig struct {
	AllowedOrigins   []string
	AllowAllOrigins  bool
	AllowedMethods   []string
	AllowedHeaders   []string
	ExposedHeaders   []string
	AllowCredentials bool
	MaxAge           time.Duration
}

func validateOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", fmt.Errorf("%w: invalid origin %q", ErrInvalidCORSConfig, raw)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid origin %q", ErrInvalidCORSConfig, raw)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(trimmed, "/") {
		return "", fmt.Errorf("%w: origin %q must be scheme://host[:port]", ErrInvalidCORSConfig, raw)
	}
	return scheme + "://" + strings.ToLower(u.Host), nil
}

func addVary(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}

// NewCORSMiddleware returns middleware enforcing cfg fail-closed:
//   - empty config (no AllowedOrigins and AllowAllOrigins=false) fails
//   - AllowCredentials with AllowAllOrigins or "*" fails
//   - origins must be strict http(s)://host[:port]
//   - Vary: Origin is always set; preflight responses return 204
//   - non-allowlisted origins receive zero Access-Control-Allow-* headers
func NewCORSMiddleware(cfg CORSConfig) (func(http.Handler) http.Handler, error) {
	if !cfg.AllowAllOrigins && len(cfg.AllowedOrigins) == 0 {
		return nil, fmt.Errorf("%w: AllowedOrigins or AllowAllOrigins required", ErrInvalidCORSConfig)
	}
	if cfg.AllowCredentials && cfg.AllowAllOrigins {
		return nil, fmt.Errorf("%w: AllowCredentials cannot be combined with AllowAllOrigins", ErrInvalidCORSConfig)
	}
	if cfg.MaxAge < 0 || cfg.MaxAge > maxCORSMaxAge {
		return nil, fmt.Errorf("%w: MaxAge must be between 0 and 24h", ErrInvalidCORSConfig)
	}

	allowAll := cfg.AllowAllOrigins
	allowedOrigins := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, raw := range cfg.AllowedOrigins {
		if raw == "*" {
			if cfg.AllowCredentials {
				return nil, fmt.Errorf("%w: wildcard origin cannot be combined with AllowCredentials", ErrInvalidCORSConfig)
			}
			allowAll = true
			continue
		}
		canon, err := validateOrigin(raw)
		if err != nil {
			return nil, err
		}
		allowedOrigins[canon] = struct{}{}
	}

	methods := cfg.AllowedMethods
	if len(methods) == 0 {
		methods = []string{
			http.MethodGet,
			http.MethodHead,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
			http.MethodOptions,
		}
	}
	allowMethodsHeader := strings.Join(methods, ", ")
	allowHeadersHeader := strings.Join(cfg.AllowedHeaders, ", ")
	exposeHeadersHeader := strings.Join(cfg.ExposedHeaders, ", ")
	maxAgeHeader := ""
	if cfg.MaxAge > 0 {
		maxAgeHeader = strconv.Itoa(int(cfg.MaxAge / time.Second))
	}

	originAllowed := func(origin string) (string, bool) {
		if origin == "" {
			return "", false
		}
		canon, err := validateOrigin(origin)
		if err != nil {
			return "", false
		}
		if allowAll {
			return "*", true
		}
		if _, ok := allowedOrigins[canon]; ok {
			return canon, true
		}
		return "", false
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hdr := w.Header()
			addVary(hdr, "Origin")

			origin := r.Header.Get("Origin")
			matchedOrigin, ok := originAllowed(origin)

			isPreflight := r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
			if isPreflight {
				addVary(hdr, "Access-Control-Request-Method")
				addVary(hdr, "Access-Control-Request-Headers")
				if ok {
					hdr.Set("Access-Control-Allow-Origin", matchedOrigin)
					if cfg.AllowCredentials {
						hdr.Set("Access-Control-Allow-Credentials", "true")
					}
					hdr.Set("Access-Control-Allow-Methods", allowMethodsHeader)
					if allowHeadersHeader != "" {
						hdr.Set("Access-Control-Allow-Headers", allowHeadersHeader)
					}
					if maxAgeHeader != "" {
						hdr.Set("Access-Control-Max-Age", maxAgeHeader)
					}
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}

			if ok {
				hdr.Set("Access-Control-Allow-Origin", matchedOrigin)
				if cfg.AllowCredentials {
					hdr.Set("Access-Control-Allow-Credentials", "true")
				}
				if exposeHeadersHeader != "" {
					hdr.Set("Access-Control-Expose-Headers", exposeHeadersHeader)
				}
			}
			if next != nil {
				next.ServeHTTP(w, r)
			}
		})
	}, nil
}
