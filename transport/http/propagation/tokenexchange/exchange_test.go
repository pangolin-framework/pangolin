package tokenexchange

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTokenExchangeValidation(t *testing.T) {
	if _, err := New(Config{TokenEndpoint: "http://idp.example.com/token"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected HTTPS requirement, got %v", err)
	}
	if _, err := New(Config{TokenEndpoint: "ftp://idp.example.com/token"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected scheme rejection, got %v", err)
	}
	if _, err := New(Config{TokenEndpoint: "https://u:p@idp.example.com/token"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected userinfo rejection, got %v", err)
	}
}

func TestTokenExchangeCacheCoalesceFailClosedAndMask(t *testing.T) {
	clk := clock.NewFake(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	var exchanges atomic.Int32
	var downstreamAuth atomic.Value
	downstreamAuth.Store("")

	release := make(chan struct{})
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			n := exchanges.Add(1)
			if n == 1 {
				<-release
			}
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Atoken-exchange") ||
				!strings.Contains(string(body), "audience=orders-api") ||
				!strings.Contains(string(body), "scope=read+write") {
				return &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("bad form"))}, nil
			}
			tok := `{"access_token":"ex-tok-1","expires_in":120}`
			if n > 1 {
				tok = `{"access_token":"ex-tok-2","expires_in":120}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(tok)),
			}, nil
		}
		downstreamAuth.Store(r.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})

	rt, err := New(Config{
		TokenEndpoint: "https://idp.example.com/token",
		ClientID:      "svc-a",
		ClientSecret:  "super-secret-xyz",
		Audience:      "orders-api",
		Scopes:        []string{"write", "read", "read"},
		ExpirySkew:    30 * time.Second,
		Clock:         clk,
		Base:          base,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Singleflight coalescing across two concurrent calls with same subject token.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, "https://orders.example.com/list", nil)
			req.Header.Set("Authorization", "Bearer subj-token-1")
			resp, err := rt.RoundTrip(req)
			errs[idx] = err
			if resp != nil {
				_ = resp.Body.Close()
			}
		}(i)
	}
	close(release)
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("concurrent RoundTrip errs: %v", errs)
	}
	if exchanges.Load() != 1 || downstreamAuth.Load().(string) != "Bearer ex-tok-1" {
		t.Fatalf("expected 1 coalesced exchange and ex-tok-1, got exchanges=%d auth=%q", exchanges.Load(), downstreamAuth.Load().(string))
	}

	// Cached hit before expiry skew.
	req, _ := http.NewRequest(http.MethodGet, "https://orders.example.com/list", nil)
	req.Header.Set("Authorization", "Bearer subj-token-1")
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("cached RoundTrip: %v", err)
	}
	_ = resp.Body.Close()
	if exchanges.Load() != 1 {
		t.Fatalf("expected cache hit, got %d exchanges", exchanges.Load())
	}

	// Advance past TTL - ExpirySkew (90s) -> re-exchanges.
	clk.Advance(91 * time.Second)
	resp, err = rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("re-exchange RoundTrip: %v", err)
	}
	_ = resp.Body.Close()
	if exchanges.Load() != 2 || downstreamAuth.Load().(string) != "Bearer ex-tok-2" {
		t.Fatalf("expected re-exchange ex-tok-2, got exchanges=%d auth=%q", exchanges.Load(), downstreamAuth.Load().(string))
	}

	// Missing subject token fails closed.
	noTokReq, _ := http.NewRequest(http.MethodGet, "https://orders.example.com/list", nil)
	if _, err := rt.RoundTrip(noTokReq); !errors.Is(err, ErrMissingSubjectToken) {
		t.Fatalf("expected ErrMissingSubjectToken, got %v", err)
	}

	// Failing exchange masks secrets and NEVER forwards original token.
	forwarded := false
	failRT, err := New(Config{
		TokenEndpoint: "https://idp.example.com/token",
		ClientSecret:  "top-secret-999",
		Clock:         clk,
		Base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/token" {
				return nil, errors.New("echo subj-raw-tok and top-secret-999")
			}
			forwarded = true
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("failRT: %v", err)
	}
	failReq, _ := http.NewRequest(http.MethodGet, "https://orders.example.com/list", nil)
	failReq.Header.Set("Authorization", "Bearer subj-raw-tok")
	_, err = failRT.RoundTrip(failReq)
	if !errors.Is(err, ErrExchangeFailed) || forwarded {
		t.Fatalf("expected fail-closed ErrExchangeFailed without forwarding, err=%v forwarded=%v", err, forwarded)
	}
	if strings.Contains(err.Error(), "subj-raw-tok") || strings.Contains(err.Error(), "top-secret-999") {
		t.Fatalf("secret leaked in error: %v", err)
	}

	// Redirect on token endpoint is blocked.
	redirRT, err := New(Config{
		TokenEndpoint: "https://idp.example.com/token",
		Clock:         clk,
		Base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Location", "https://evil.example.com/steal")
			return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("redirRT: %v", err)
	}
	if _, err := redirRT.RoundTrip(failReq); !errors.Is(err, ErrExchangeFailed) {
		t.Fatalf("expected redirect blocked error, got %v", err)
	}

	// AllowInsecureHTTP, Resource, non-200 status, malformed JSON, missing fields, cache eviction, nil req.
	httpRT, err := New(Config{
		TokenEndpoint:     "http://idp.local/token",
		AllowInsecureHTTP: true,
		Resource:          "urn:orders",
		MaxCacheEntries:   1,
		ExpirySkew:        -1,
		Clock:             clk,
		SubjectToken: func(*http.Request) (string, error) {
			return "custom-a", nil
		},
		Base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/token" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"tok-a","expires_in":60}`)),
				}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}),
	})
	if err != nil {
		t.Fatalf("httpRT: %v", err)
	}
	if _, err := httpRT.RoundTrip(nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for nil req, got %v", err)
	}
	rHTTP, err := httpRT.RoundTrip(failReq)
	if err != nil {
		t.Fatalf("httpRT ok: %v", err)
	}
	_ = rHTTP.Body.Close()

	// Cache eviction with second subject token.
	httpRT.cfg.SubjectToken = func(*http.Request) (string, error) { return "custom-b", nil }
	rHTTP2, err := httpRT.RoundTrip(failReq)
	if err != nil {
		t.Fatalf("httpRT eviction: %v", err)
	}
	_ = rHTTP2.Body.Close()

	// Non-200, invalid JSON, missing access_token.
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"status 500", http.StatusInternalServerError, `error`},
		{"bad json", http.StatusOK, `{bad`},
		{"empty token", http.StatusOK, `{"access_token":"","expires_in":60}`},
		{"zero expiry", http.StatusOK, `{"access_token":"x","expires_in":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badRT, err := New(Config{
				TokenEndpoint: "https://idp.example.com/token",
				Clock:         clk,
				Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}, nil
				}),
			})
			if err != nil {
				t.Fatalf("badRT: %v", err)
			}
			if _, err := badRT.RoundTrip(failReq); !errors.Is(err, ErrExchangeFailed) {
				t.Fatalf("expected ErrExchangeFailed for %s, got %v", tc.name, err)
			}
		})
	}
}
