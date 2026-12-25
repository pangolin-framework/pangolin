// Package httpclient provides a safe outbound HTTP client and RoundTripper with
// dial-time SSRF protection, redirect blocking/header stripping, idempotent
// retry with clock-aware Retry-After handling, per-host circuit breaking, W3C
// traceparent propagation, and log-safe URL/header redaction.
package httpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/observability"
)

const (
	defaultTimeout        = 15 * time.Second
	defaultMaxRetries     = 2
	defaultRetryBaseDelay = 100 * time.Millisecond
	defaultRetryMaxDelay  = 2 * time.Second
	defaultMaxRetryAfter  = 10 * time.Second
	redactedValue         = "[REDACTED]"
)

// Config configures an SSRF-protected outbound HTTP client or Transport.
type Config struct {
	Timeout        time.Duration
	AllowHTTP      bool
	AllowPrivate   bool
	MaxRedirects   int
	MaxRetries     int
	DisableRetries bool
	RetryBaseDelay time.Duration
	RetryMaxDelay  time.Duration
	MaxRetryAfter  time.Duration
	Clock          clock.Clock
	Breaker        *BreakerConfig
	BaseTransport  http.RoundTripper
}

func (c Config) normalized() Config {
	if c.Timeout <= 0 {
		c.Timeout = defaultTimeout
	}
	if !c.DisableRetries && c.MaxRetries == 0 {
		c.MaxRetries = defaultMaxRetries
	}
	if c.MaxRetries < 0 || c.DisableRetries {
		c.MaxRetries = 0
	}
	if c.RetryBaseDelay <= 0 {
		c.RetryBaseDelay = defaultRetryBaseDelay
	}
	if c.RetryMaxDelay <= 0 {
		c.RetryMaxDelay = defaultRetryMaxDelay
	}
	if c.MaxRetryAfter <= 0 {
		c.MaxRetryAfter = defaultMaxRetryAfter
	}
	return c
}

// Transport implements http.RoundTripper with SSRF validation, circuit
// breaking, traceparent propagation, and idempotent retry backoff.
type Transport struct {
	cfg     Config
	base    http.RoundTripper
	breaker *CircuitBreaker
}

// NewTransport builds a reusable hardened Transport from cfg.
func NewTransport(cfg Config) (*Transport, error) {
	norm := cfg.normalized()
	base := norm.BaseTransport
	if base == nil {
		base = &http.Transport{
			DialContext:           newSSRFDialContext(norm.Timeout, norm.AllowPrivate, nil),
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   norm.Timeout,
			ResponseHeaderTimeout: norm.Timeout,
		}
	}
	var breaker *CircuitBreaker
	if norm.Breaker != nil {
		bc := *norm.Breaker
		if bc.Clock == nil {
			bc.Clock = norm.Clock
		}
		breaker = NewCircuitBreaker(bc)
	}
	return &Transport{
		cfg:     norm,
		base:    base,
		breaker: breaker,
	}, nil
}

// New builds an *http.Client using NewTransport and hardened redirect policy.
func New(cfg Config) (*http.Client, error) {
	norm := cfg.normalized()
	tr, err := NewTransport(norm)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout:   norm.Timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if norm.MaxRedirects <= 0 {
				return ErrRedirectBlocked
			}
			if len(via) > norm.MaxRedirects {
				return fmt.Errorf("%w: exceeded max redirects (%d)", ErrRedirectBlocked, norm.MaxRedirects)
			}
			if err := ValidateTargetURL(req.URL.String(), norm.AllowHTTP, norm.AllowPrivate); err != nil {
				return err
			}
			prev := via[len(via)-1].URL
			if !sameOrigin(prev, req.URL) {
				req.Header.Del("Authorization")
				req.Header.Del("Proxy-Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}, nil
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func isIdempotent(req *http.Request) bool {
	switch req.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete:
		return true
	}
	return strings.TrimSpace(req.Header.Get("Idempotency-Key")) != ""
}

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func nonRetryableError(err error) bool {
	return errors.Is(err, ErrSSRFBlocked) ||
		errors.Is(err, ErrRedirectBlocked) ||
		errors.Is(err, ErrCircuitOpen) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

func (t *Transport) retryDelay(attempt int, resp *http.Response) time.Duration {
	if resp != nil {
		if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs >= 0 {
				d := time.Duration(secs) * time.Second
				if d > t.cfg.MaxRetryAfter {
					return t.cfg.MaxRetryAfter
				}
				return d
			}
			if when, err := http.ParseTime(ra); err == nil {
				d := when.Sub(clock.Effective(t.cfg.Clock).Now())
				if d < 0 {
					return 0
				}
				if d > t.cfg.MaxRetryAfter {
					return t.cfg.MaxRetryAfter
				}
				return d
			}
		}
	}
	d := t.cfg.RetryBaseDelay
	for i := 0; i < attempt && d < t.cfg.RetryMaxDelay; i++ {
		if d > t.cfg.RetryMaxDelay/2 {
			return t.cfg.RetryMaxDelay
		}
		d *= 2
	}
	if d > t.cfg.RetryMaxDelay {
		return t.cfg.RetryMaxDelay
	}
	return d
}

// RoundTrip validates the URL, enforces circuit breaking, injects traceparent,
// and retries idempotent failures safely.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, ErrSSRFBlocked
	}
	if err := ValidateTargetURL(req.URL.String(), t.cfg.AllowHTTP, t.cfg.AllowPrivate); err != nil {
		return nil, err
	}
	host := req.URL.Hostname()
	if err := t.breaker.Allow(host); err != nil {
		return nil, err
	}

	canRetry := t.cfg.MaxRetries > 0 && isIdempotent(req) &&
		(req.Body == nil || req.Body == http.NoBody || req.GetBody != nil)
	attempts := 1
	if canRetry {
		attempts += t.cfg.MaxRetries
	}

	var (
		resp *http.Response
		err  error
	)
	for i := 0; i < attempts; i++ {
		attemptReq := req.Clone(req.Context())
		if i > 0 && req.GetBody != nil {
			body, gbErr := req.GetBody()
			if gbErr != nil {
				return nil, gbErr
			}
			attemptReq.Body = body
		}
		if attemptReq.Header.Get("Traceparent") == "" {
			if tp := observability.TraceParent(attemptReq.Context()); tp != "" {
				attemptReq.Header.Set("Traceparent", tp)
			}
		}
		resp, err = t.base.RoundTrip(attemptReq)
		lastAttempt := i == attempts-1
		if err != nil {
			if lastAttempt || nonRetryableError(err) {
				t.breaker.Record(host, false)
				return nil, err
			}
			if sleepErr := clock.EffectiveTimer(t.cfg.Clock).Sleep(req.Context(), t.retryDelay(i, nil)); sleepErr != nil {
				t.breaker.Record(host, false)
				return nil, sleepErr
			}
			continue
		}
		if !isRetryableStatus(resp.StatusCode) || lastAttempt {
			t.breaker.Record(host, resp.StatusCode < http.StatusInternalServerError)
			return resp, nil
		}
		delay := t.retryDelay(i, resp)
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if sleepErr := clock.EffectiveTimer(t.cfg.Clock).Sleep(req.Context(), delay); sleepErr != nil {
			t.breaker.Record(host, false)
			return nil, sleepErr
		}
	}
	return resp, err
}

var sensitiveQueryKeys = map[string]bool{
	"token":         true,
	"access_token":  true,
	"refresh_token": true,
	"id_token":      true,
	"secret":        true,
	"client_secret": true,
	"key":           true,
	"api_key":       true,
	"apikey":        true,
	"password":      true,
	"sig":           true,
	"signature":     true,
	"code":          true,
}

var sensitiveHeaders = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
	"x-api-key":           true,
	"x-csrf-token":        true,
	"x-pangolin-context":  true,
}

// RedactURL removes userinfo and masks sensitive query parameter values.
func RedactURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "[INVALID_URL]"
	}
	u.User = nil
	if u.RawQuery != "" {
		q := u.Query()
		changed := false
		for k := range q {
			if sensitiveQueryKeys[strings.ToLower(k)] {
				q.Set(k, redactedValue)
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	return u.String()
}

// RedactHeaders returns a copy of h with authentication/secret header values masked.
func RedactHeaders(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for k, vals := range h {
		if sensitiveHeaders[strings.ToLower(k)] {
			out[k] = []string{redactedValue}
		} else {
			out[k] = append([]string(nil), vals...)
		}
	}
	return out
}
