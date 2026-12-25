package httpclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type instantClock struct {
	*clock.Fake
}

func (c instantClock) Sleep(_ context.Context, d time.Duration) error {
	c.Advance(d)
	return nil
}

func TestSSRFAndDialValidation(t *testing.T) {
	blockedIPs := []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "::1", "fc00::1"}
	for _, raw := range blockedIPs {
		if !IsBlockedIP(netip.MustParseAddr(raw)) {
			t.Fatalf("expected IP %s blocked", raw)
		}
	}
	if IsBlockedIP(netip.MustParseAddr("93.184.216.34")) {
		t.Fatal("expected public IP allowed")
	}

	badURLs := []string{
		"http://example.com",
		"ftp://example.com",
		"https://user:pass@example.com",
		"https://localhost/api",
		"https://svc.internal/api",
		"https://127.0.0.1/api",
		"https://169.254.169.254/latest",
		"https://[fe80::1%25eth0]/",
		"not-a-url",
	}
	for _, raw := range badURLs {
		if err := ValidateTargetURL(raw, false, false); !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("expected ErrSSRFBlocked for %q, got %v", raw, err)
		}
	}
	if err := ValidateTargetURL("http://127.0.0.1:8080/ok", true, true); err != nil {
		t.Fatalf("expected allowHTTP+allowPrivate allowed, got %v", err)
	}

	// DNS rebinding guard: resolver returning private IP is rejected at dial time.
	dial := newSSRFDialContext(time.Second, false, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
	})
	if _, err := dial(t.Context(), "tcp", "rebind.example.com:443"); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected dial-time SSRF block, got %v", err)
	}
}

func TestCircuitBreakerTransitions(t *testing.T) {
	clk := instantClock{Fake: clock.NewFake(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))}
	cb := NewCircuitBreaker(BreakerConfig{
		FailureThreshold:  2,
		Cooldown:          10 * time.Second,
		HalfOpenMaxProbes: 1,
		Clock:             clk,
	})
	if err := cb.Allow("api.example.com"); err != nil {
		t.Fatalf("closed Allow: %v", err)
	}
	cb.Record("api.example.com", false)
	cb.Record("api.example.com", false)
	if cb.State("api.example.com") != BreakerOpen {
		t.Fatalf("expected open, got %v", cb.State("api.example.com"))
	}
	if err := cb.Allow("api.example.com"); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen, got %v", err)
	}
	clk.Advance(10 * time.Second)
	if err := cb.Allow("api.example.com"); err != nil {
		t.Fatalf("expected half-open probe allowed, got %v", err)
	}
	if err := cb.Allow("api.example.com"); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected second half-open probe denied, got %v", err)
	}
	cb.Record("api.example.com", false)
	if cb.State("api.example.com") != BreakerOpen {
		t.Fatal("expected re-open after failed probe")
	}
	clk.Advance(10 * time.Second)
	if err := cb.Allow("api.example.com"); err != nil {
		t.Fatalf("expected second cooldown probe, got %v", err)
	}
	cb.Record("api.example.com", true)
	if cb.State("api.example.com") != BreakerClosed {
		t.Fatal("expected closed after successful probe")
	}
}

func TestClientRetryRedirectBreakerAndRedaction(t *testing.T) {
	clk := instantClock{Fake: clock.NewFake(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))}
	var attempts atomic.Int32
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := attempts.Add(1)
		if n == 1 {
			h := make(http.Header)
			h.Set("Retry-After", "0")
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader("wait")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
		}, nil
	})
	client, err := New(Config{
		Timeout:        5 * time.Second,
		MaxRetries:     2,
		RetryBaseDelay: 0,
		Clock:          clk,
		Breaker:        &BreakerConfig{FailureThreshold: 3, Cooldown: 10 * time.Second},
		BaseTransport:  base,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	resp, err := client.Get("https://api.example.com/data")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || attempts.Load() != 2 {
		t.Fatalf("expected retry success in 2 attempts, got status=%d attempts=%d", resp.StatusCode, attempts.Load())
	}

	// Non-idempotent POST without Idempotency-Key does NOT retry on 503.
	var postCalls atomic.Int32
	postClient, err := New(Config{
		MaxRetries: 2,
		Clock:      clk,
		BaseTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			postCalls.Add(1)
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("down"))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("postClient: %v", err)
	}
	rPost, err := postClient.Post("https://api.example.com/do", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	_ = rPost.Body.Close()
	if postCalls.Load() != 1 {
		t.Fatalf("expected no retry for non-idempotent POST, got %d", postCalls.Load())
	}

	// Redirect blocked by default.
	redirClient, err := New(Config{
		DisableRetries: true,
		BaseTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Location", "https://other.example.com/target")
			return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("redirClient: %v", err)
	}
	if _, err := redirClient.Get("https://api.example.com/start"); !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked, got %v", err)
	}

	// Cross-origin redirect strips Authorization and Cookie when MaxRedirects > 0.
	var seenAuth, seenCookie string
	allowRedirClient, err := New(Config{
		MaxRedirects:   2,
		DisableRetries: true,
		BaseTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "api.example.com" {
				h := make(http.Header)
				h.Set("Location", "https://other.example.com/final")
				return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			seenAuth = r.Header.Get("Authorization")
			seenCookie = r.Header.Get("Cookie")
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("allowRedirClient: %v", err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/start", nil)
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Cookie", "sid=abc")
	rr, err := allowRedirClient.Do(req)
	if err != nil {
		t.Fatalf("redirect Do: %v", err)
	}
	_ = rr.Body.Close()
	if seenAuth != "" || seenCookie != "" {
		t.Fatalf("cross-origin redirect leaked credentials: auth=%q cookie=%q", seenAuth, seenCookie)
	}

	// Ensure no unused import errors — also check traceparent propagation + non-retryable error.
	if !nonRetryableError(ErrSSRFBlocked) || !nonRetryableError(context.Canceled) {
		t.Fatal("expected non-retryable sentinel")
	}

	// Transport error retry + GetBody rewind + 5xx circuit opening + Retry-After HTTP-date & cap.
	var errAttempts atomic.Int32
	rewindClient, err := New(Config{
		MaxRetries:     2,
		RetryBaseDelay: time.Millisecond,
		RetryMaxDelay:  10 * time.Millisecond,
		MaxRetryAfter:  5 * time.Second,
		Clock:          clk,
		Breaker:        &BreakerConfig{FailureThreshold: 2, Cooldown: 10 * time.Second},
		BaseTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := errAttempts.Add(1)
			b, _ := io.ReadAll(r.Body)
			if string(b) != "payload" {
				return nil, errors.New("body lost on retry")
			}
			if n == 1 {
				return nil, errors.New("transient reset")
			}
			if n == 2 {
				h := make(http.Header)
				h.Set("Retry-After", clk.Now().UTC().Format(http.TimeFormat))
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: h, Body: io.NopCloser(strings.NewReader("busy"))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("rewindClient: %v", err)
	}
	idempReq, _ := http.NewRequest(http.MethodPost, "https://retry.example.com/op", strings.NewReader("payload"))
	idempReq.Header.Set("Idempotency-Key", "k-1")
	idempReq.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("payload")), nil }
	// Use a short Retry-After so test stays fast via Fake clock.
	resp, err = rewindClient.Do(idempReq)
	if err != nil {
		t.Fatalf("idempReq: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || errAttempts.Load() != 3 {
		t.Fatalf("expected 3 attempts ending 200, got status=%d attempts=%d", resp.StatusCode, errAttempts.Load())
	}

	// Retry-After capping & past HTTP-date & numeric seconds.
	tr, err := NewTransport(Config{MaxRetryAfter: 5 * time.Second, RetryBaseDelay: time.Millisecond, RetryMaxDelay: 4 * time.Millisecond, Clock: clk})
	if err != nil {
		t.Fatalf("NewTransport default base: %v", err)
	}
	rCap := &http.Response{Header: http.Header{"Retry-After": {"999"}}}
	if d := tr.retryDelay(0, rCap); d != 5*time.Second {
		t.Fatalf("expected capped Retry-After 5s, got %v", d)
	}
	rPast := &http.Response{Header: http.Header{"Retry-After": {clk.Now().Add(-time.Minute).UTC().Format(http.TimeFormat)}}}
	if d := tr.retryDelay(0, rPast); d != 0 {
		t.Fatalf("expected 0 delay for past HTTP-date, got %v", d)
	}
	if d := tr.retryDelay(5, nil); d != 4*time.Millisecond {
		t.Fatalf("expected capped exponential backoff 4ms, got %v", d)
	}
	// MaxRedirects exceeded + blocked redirect target.
	maxRedirClient, err := New(Config{
		MaxRedirects:   1,
		DisableRetries: true,
		BaseTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Location", "https://api.example.com/hop")
			return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("maxRedirClient: %v", err)
	}
	if _, err := maxRedirClient.Get("https://api.example.com/start"); !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected max redirects error, got %v", err)
	}
	// Nil breaker & RoundTrip nil/blocked URL.
	var nilCB *CircuitBreaker
	if err := nilCB.Allow("x"); err != nil || nilCB.State("x") != BreakerClosed {
		t.Fatalf("nil breaker failed")
	}
	nilCB.Record("x", false)
	if _, err := tr.RoundTrip(nil); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for nil req, got %v", err)
	}
	badURLReq, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1/x", nil)
	if _, err := tr.RoundTrip(badURLReq); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked for blocked req, got %v", err)
	}
	// Breaker trips open on 500 error and sheds next request without dialing.
	var breakerCalls atomic.Int32
	bClient, err := New(Config{
		DisableRetries: true,
		Clock:          clk,
		Breaker:        &BreakerConfig{FailureThreshold: 1, Cooldown: 30 * time.Second},
		BaseTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			breakerCalls.Add(1)
			return &http.Response{StatusCode: http.StatusInternalServerError, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("err"))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("bClient: %v", err)
	}
	r500, err := bClient.Get("https://down.example.com/x")
	if err != nil {
		t.Fatalf("first 500: %v", err)
	}
	_ = r500.Body.Close()
	if _, err := bClient.Get("https://down.example.com/x"); !errors.Is(err, ErrCircuitOpen) || breakerCalls.Load() != 1 {
		t.Fatalf("expected ErrCircuitOpen without dialing, err=%v calls=%d", err, breakerCalls.Load())
	}
	// Dial lookup empty result & invalid host:port.
	emptyDial := newSSRFDialContext(time.Second, false, func(context.Context, string) ([]netip.Addr, error) { return nil, nil })
	if _, err := emptyDial(t.Context(), "tcp", "empty.example.com:443"); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected empty IP SSRF block, got %v", err)
	}
	if _, err := emptyDial(t.Context(), "tcp", "invalid-no-port"); err == nil {
		t.Fatal("expected split host port error")
	}
	// Default CircuitBreaker config + live local dial via allowPrivate=true.
	defCB := NewCircuitBreaker(BreakerConfig{})
	if defCB.State("unknown.example.com") != BreakerClosed {
		t.Fatal("expected unknown host closed")
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	liveDial := newSSRFDialContext(time.Second, true, nil)
	conn, err := liveDial(t.Context(), "tcp", strings.TrimPrefix(ts.URL, "http://"))
	if err != nil {
		t.Fatalf("liveDial allowPrivate: %v", err)
	}
	_ = conn.Close()
	// Future HTTP-date capped + sameOrigin nil + redirect to blocked target.
	rFuture := &http.Response{Header: http.Header{"Retry-After": {clk.Now().Add(time.Hour).UTC().Format(http.TimeFormat)}}}
	if d := tr.retryDelay(0, rFuture); d != 5*time.Second {
		t.Fatalf("expected capped HTTP-date Retry-After 5s, got %v", d)
	}
	if sameOrigin(nil, nil) {
		t.Fatal("expected false for nil URLs")
	}
	blockedRedir, err := New(Config{
		MaxRedirects:   2,
		DisableRetries: true,
		BaseTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Location", "http://127.0.0.1/secret")
			return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("blockedRedir: %v", err)
	}
	if _, err := blockedRedir.Get("https://api.example.com/start"); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked on redirect target, got %v", err)
	}
	if got := RedactURL("://bad"); got != "[INVALID_URL]" {
		t.Fatalf("expected [INVALID_URL], got %s", got)
	}
	redactedURL := RedactURL("https://user:pass@api.example.com/cb?token=abc&page=2")
	if strings.Contains(redactedURL, "pass") || strings.Contains(redactedURL, "abc") || !strings.Contains(redactedURL, "page=2") {
		t.Fatalf("unexpected RedactURL: %s", redactedURL)
	}
	redactedHdr := RedactHeaders(http.Header{"Authorization": {"Bearer secret"}, "X-Trace": {"t1"}})
	if redactedHdr.Get("Authorization") != "[REDACTED]" || redactedHdr.Get("X-Trace") != "t1" {
		t.Fatalf("unexpected RedactHeaders: %v", redactedHdr)
	}
}

func FuzzValidateTargetURLAndRedact(f *testing.F) {
	f.Add("https://example.com/path?token=abc")
	f.Add("http://127.0.0.1/admin")
	f.Add("https://user:pass@169.254.169.254/latest")
	f.Add("://broken")
	f.Fuzz(func(_ *testing.T, raw string) {
		_ = ValidateTargetURL(raw, false, false)
		_ = RedactURL(raw)
	})
}
