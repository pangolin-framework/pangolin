package ratelimit_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

func TestUC_RL_01_MultiDimensionalFixedWindowAndHTTP429RetryAfter(t *testing.T) {
	clk := ucharness.NewDefaultClock()
	store := ratelimit.NewMemoryStore()
	eng, err := ratelimit.NewEngine(store, []ratelimit.Rule{
		{Name: "global", Dimension: ratelimit.DimensionGlobal, Algorithm: ratelimit.FixedWindow, Limit: 100, Window: time.Minute},
		{Name: "tenant", Dimension: ratelimit.DimensionTenant, Algorithm: ratelimit.FixedWindow, Limit: 4, Window: time.Minute},
		{Name: "user", Dimension: ratelimit.DimensionUser, Algorithm: ratelimit.FixedWindow, Limit: 2, Window: time.Minute},
		{Name: "ip", Dimension: ratelimit.DimensionIP, Algorithm: ratelimit.FixedWindow, Limit: 5, Window: time.Minute},
	}, ratelimit.WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	if err := eng.BindEndpoint("GET /api/orders", ratelimit.Rule{
		Name: "endpoint", Dimension: ratelimit.DimensionGlobal, Algorithm: ratelimit.FixedWindow, Limit: 10, Window: time.Minute,
	}); err != nil {
		t.Fatalf("BindEndpoint: %v", err)
	}

	actors := ucharness.NewActors(t, nil)
	aliceAlpha := actors.AsUser(t, "t-alpha", "alice")
	bobAlpha := actors.AsUser(t, "t-alpha", "bob")
	aliceBeta := actors.AsUser(t, "t-beta", "alice")

	cr, _ := phttp.NewClientResolver([]string{"10.0.0.0/8"})
	mw := ratelimit.Middleware(eng)
	handler := phttp.ClientMiddleware(cr)(mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	doReq := func(ctx context.Context, remoteIP string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/orders", nil).WithContext(ctx)
		req.RemoteAddr = remoteIP + ":1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	t.Run("happy-user-within-limit-passes-then-3rd-returns-429-with-retry-after", func(t *testing.T) {
		for i := 0; i < 2; i++ {
			rec := doReq(aliceAlpha, "198.51.100.1")
			if rec.Code != http.StatusOK {
				t.Fatalf("req #%d status=%d, want 200", i+1, rec.Code)
			}
		}
		// 3rd request for alice exceeds user limit=2 -> 429 + Retry-After!
		rec3 := doReq(aliceAlpha, "198.51.100.1")
		if rec3.Code != http.StatusTooManyRequests {
			t.Fatalf("3rd req status=%d, want 429", rec3.Code)
		}
		if rec3.Header().Get("Retry-After") == "" {
			t.Fatal("expected non-empty Retry-After header on 429")
		}
	})

	t.Run("negative-tenant-limit-blocks-bob-after-tenant-cap-reached", func(t *testing.T) {
		// aliceAlpha made 3 calls (2 allowed + 1 hitting user limit), leaving 1 slot in tenant=4.
		passed := 0
		for i := 0; i < 3; i++ {
			rec := doReq(bobAlpha, "198.51.100.2")
			if rec.Code == http.StatusOK {
				passed++
			}
		}
		if passed != 1 {
			t.Fatalf("bob in t-alpha passed=%d, want 1 (remaining tenant capacity)", passed)
		}
		// t-beta is completely isolated!
		if rec := doReq(aliceBeta, "198.51.100.3"); rec.Code != http.StatusOK {
			t.Fatalf("t-beta affected by t-alpha rate limit: status=%d", rec.Code)
		}
	})

	t.Run("boundary-window-resets-after-duration", func(t *testing.T) {
		clk.Advance(time.Minute + time.Second)
		if rec := doReq(aliceAlpha, "198.51.100.1"); rec.Code != http.StatusOK {
			t.Fatalf("after window reset status=%d, want 200", rec.Code)
		}
	})
}

func TestUC_RL_02_Concurrent50RequestsLimit10(t *testing.T) {
	clk := ucharness.NewDefaultClock()
	eng, err := ratelimit.NewEngine(ratelimit.NewMemoryStore(), []ratelimit.Rule{
		{Name: "cap10", Dimension: ratelimit.DimensionTenant, Algorithm: ratelimit.FixedWindow, Limit: 10, Window: time.Minute},
	}, ratelimit.WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	t.Run("happy-50-concurrent-requests-exactly-10-allowed", func(t *testing.T) {
		var allowed, denied atomic.Int64
		errs := ucharness.RunBarrier(50, func(int) error {
			d, err := eng.Allow(context.Background(), ratelimit.Subject{TenantID: "t-alpha"})
			if err != nil {
				return err
			}
			if d.Allowed {
				allowed.Add(1)
			} else {
				denied.Add(1)
			}
			return nil
		})
		if len(errs) > 0 {
			t.Fatalf("Allow errors: %v", errs)
		}
		if allowed.Load() != 10 || denied.Load() != 40 {
			t.Fatalf("allowed=%d denied=%d, want 10/40", allowed.Load(), denied.Load())
		}
	})

	t.Run("negative-zero-or-negative-limit-rule-rejected", func(t *testing.T) {
		if _, err := ratelimit.NewEngine(ratelimit.NewMemoryStore(), []ratelimit.Rule{
			{Name: "bad", Dimension: ratelimit.DimensionTenant, Algorithm: ratelimit.FixedWindow, Limit: 0, Window: time.Minute},
		}); !errors.Is(err, ratelimit.ErrInvalid) {
			t.Fatalf("invalid rule err = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-distinct-tenant-unaffected-by-saturated-alpha", func(t *testing.T) {
		d, err := eng.Allow(context.Background(), ratelimit.Subject{TenantID: "t-beta"})
		if err != nil || !d.Allowed {
			t.Fatalf("t-beta Allow = (%+v, %v), want Allowed=true", d, err)
		}
	})
}

type failingRLStore struct{ err error }

func (f failingRLStore) AllowFixedWindow(context.Context, string, int64, int64, time.Duration, time.Time) (ratelimit.Decision, error) {
	return ratelimit.Decision{}, f.err
}
func (f failingRLStore) AllowSlidingWindow(context.Context, string, int64, int64, time.Duration, time.Time) (ratelimit.Decision, error) {
	return ratelimit.Decision{}, f.err
}
func (f failingRLStore) AllowTokenBucket(context.Context, string, int64, int64, int64, time.Duration, time.Time) (ratelimit.Decision, error) {
	return ratelimit.Decision{}, f.err
}
func (f failingRLStore) AllowCalendarWindow(context.Context, string, int64, int64, time.Time, time.Time) (ratelimit.Decision, error) {
	return ratelimit.Decision{}, f.err
}

func TestUC_RL_04_FailureModesFailClosedVsFailOpenAndErrorHook(t *testing.T) {
	errDown := errors.New("redis-timeout")
	rule := []ratelimit.Rule{{Name: "r", Dimension: ratelimit.DimensionGlobal, Algorithm: ratelimit.FixedWindow, Limit: 5, Window: time.Minute}}

	t.Run("negative-fail-closed-denies-and-invokes-error-hook", func(t *testing.T) {
		var hookCalls atomic.Int64
		var hookErr error
		eng, _ := ratelimit.NewEngine(failingRLStore{err: errDown}, rule,
			ratelimit.WithFailureMode(ratelimit.FailClosed),
			ratelimit.WithErrorHook(func(_ context.Context, err error) {
				hookCalls.Add(1)
				hookErr = err
			}),
		)
		d, err := eng.Allow(context.Background(), ratelimit.Subject{TenantID: "t-alpha"})
		if !errors.Is(err, ratelimit.ErrBackendUnavailable) || d.Allowed {
			t.Fatalf("FailClosed Allow = (%+v, %v), want Allowed=false and ErrBackendUnavailable", d, err)
		}
		if hookCalls.Load() != 1 || !errors.Is(hookErr, errDown) {
			t.Fatalf("errorHook calls=%d err=%v", hookCalls.Load(), hookErr)
		}
	})

	t.Run("happy-fail-open-allows-and-invokes-error-hook", func(t *testing.T) {
		var hookCalls atomic.Int64
		eng, _ := ratelimit.NewEngine(failingRLStore{err: errDown}, rule,
			ratelimit.WithFailureMode(ratelimit.FailOpen),
			ratelimit.WithErrorHook(func(context.Context, error) { hookCalls.Add(1) }),
		)
		d, err := eng.Allow(context.Background(), ratelimit.Subject{TenantID: "t-alpha"})
		if err != nil || !d.Allowed || hookCalls.Load() != 1 {
			t.Fatalf("FailOpen Allow = (%+v, %v, hook=%d)", d, err, hookCalls.Load())
		}
	})

	t.Run("boundary-nil-store-rejected-at-construction", func(t *testing.T) {
		if _, err := ratelimit.NewEngine(nil, rule); !errors.Is(err, ratelimit.ErrInvalid) {
			t.Fatalf("nil store err = %v, want ErrInvalid", err)
		}
	})
}

type spyLoginThrottleStore struct {
	inner        *ratelimit.MemoryLoginThrottleStore
	accountHashes []string
}

func (s *spyLoginThrottleStore) Reserve(ctx context.Context, tenantID, accountHash, sourceKey string, policy ratelimit.LoginThrottlePolicy, now time.Time) (ratelimit.LoginDecision, error) {
	s.accountHashes = append(s.accountHashes, accountHash)
	return s.inner.Reserve(ctx, tenantID, accountHash, sourceKey, policy, now)
}
func (s *spyLoginThrottleStore) RecordSuccess(ctx context.Context, tenantID, accountHash, sourceKey string, policy ratelimit.LoginThrottlePolicy, now time.Time) error {
	return s.inner.RecordSuccess(ctx, tenantID, accountHash, sourceKey, policy, now)
}

func TestUC_RL_05_LoginThrottlerThreeDimensionsBackoffResetAndHashedAccount(t *testing.T) {
	clk := ucharness.NewDefaultClock()
	pol := ratelimit.LoginThrottlePolicy{
		AccountSourceThreshold: 2, AccountSourceWindow: time.Minute, AccountSourceBaseDelay: 5 * time.Second, AccountSourceMaxDelay: 30 * time.Second,
		SourceThreshold: 4, SourceWindow: time.Minute, SourceBaseDelay: 5 * time.Second, SourceMaxDelay: 30 * time.Second,
		AccountThreshold: 3, AccountWindow: time.Minute, AccountBaseDelay: 5 * time.Second, AccountMaxDelay: 30 * time.Second,
		FamiliarTTL: time.Hour,
	}
	spy := &spyLoginThrottleStore{inner: ratelimit.NewMemoryLoginThrottleStore()}
	th, err := ratelimit.NewLoginThrottler(spy, pol, ratelimit.WithLoginClock(clk.Now))
	if err != nil {
		t.Fatalf("NewLoginThrottler: %v", err)
	}
	ctx := context.Background()

	t.Run("happy-hashes-account-enforces-account-source-backoff-and-resets-on-success", func(t *testing.T) {
		const email = "Alice@Example.com"
		// 2 failures allowed within threshold=2; 3rd throttled on account_source with RetryAfter > 0.
		for i := 0; i < 2; i++ {
			d, err := th.Reserve(ctx, "t-alpha", email, "198.51.100.1")
			if err != nil || !d.Allowed {
				t.Fatalf("attempt #%d = (%+v, %v)", i+1, d, err)
			}
		}
		d3, err := th.Reserve(ctx, "t-alpha", email, "198.51.100.1")
		if err != nil || d3.Allowed || d3.Dimension != "account_source" || d3.RetryAfter <= 0 {
			t.Fatalf("3rd attempt = (%+v, %v), want throttled on account_source with RetryAfter>0", d3, err)
		}
		// Verify raw email PII was hashed before touching store!
		wantHash := ratelimit.HashLoginAccount(email)
		for _, h := range spy.accountHashes {
			if h != wantHash || h == email {
				t.Fatalf("store received unhashed/wrong account identifier: %q", h)
			}
		}

		// RecordSuccess resets streak!
		if err := th.RecordSuccess(ctx, "t-alpha", email, "198.51.100.1"); err != nil {
			t.Fatalf("RecordSuccess: %v", err)
		}
		dAfter, err := th.Reserve(ctx, "t-alpha", email, "198.51.100.1")
		if err != nil || !dAfter.Allowed {
			t.Fatalf("post-RecordSuccess Reserve = (%+v, %v), want Allowed=true", dAfter, err)
		}
	})

	t.Run("negative-source-spraying-and-distributed-account-dimensions-throttle", func(t *testing.T) {
		// Password spraying across 4 different accounts from one IP -> 5th hits "source".
		for i := 0; i < 4; i++ {
			d, _ := th.Reserve(ctx, "t-alpha", "spray-"+string(rune('a'+i))+"@ex.com", "203.0.113.9")
			if !d.Allowed {
				t.Fatalf("spray #%d unexpectedly blocked: %+v", i, d)
			}
		}
		dSpray, _ := th.Reserve(ctx, "t-alpha", "spray-e@ex.com", "203.0.113.9")
		if dSpray.Allowed || dSpray.Dimension != "source" {
			t.Fatalf("5th spray attempt = %+v, want throttled on source", dSpray)
		}

		// Distributed brute-force across 3 different IPs on one account -> 4th hits "account".
		for i := 0; i < 3; i++ {
			d, _ := th.Reserve(ctx, "t-alpha", "victim@ex.com", "203.0.113."+string(rune('1'+i)))
			if !d.Allowed {
				t.Fatalf("dist #%d unexpectedly blocked: %+v", i, d)
			}
		}
		dDist, _ := th.Reserve(ctx, "t-alpha", "victim@ex.com", "203.0.113.99")
		if dDist.Allowed || dDist.Dimension != "account" {
			t.Fatalf("4th distributed attempt = %+v, want throttled on account", dDist)
		}
	})

	t.Run("boundary-backoff-delay-is-capped-at-maxDelay", func(t *testing.T) {
		if d := ratelimit.BackoffDelay(100, 2, time.Second, 15*time.Second); d != 15*time.Second {
			t.Fatalf("BackoffDelay = %v, want capped 15s", d)
		}
	})
}

func TestUC_RL_03_CalendarWindowSwitchesAtTenantTimezoneMidnight(t *testing.T) {
	tpe, err := time.LoadLocation("Asia/Taipei")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	// 2026-06-14 15:59:30 UTC == 2026-06-14 23:59:30 Asia/Taipei; 60s later is 2026-06-15 00:00:30 Asia/Taipei!
	clk := ucharness.NewClock(time.Date(2026, 6, 14, 15, 59, 30, 0, time.UTC))
	store := ratelimit.NewMemoryStore()
	eng, err := ratelimit.NewEngine(store, []ratelimit.Rule{
		{Name: "daily-quota", Dimension: ratelimit.DimensionTenant, Algorithm: ratelimit.CalendarDay, Limit: 1},
	}, ratelimit.WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	t.Run("happy-calendar-day-resets-at-tenant-midnight-not-utc-midnight", func(t *testing.T) {
		sub := ratelimit.Subject{TenantID: "t-alpha", Location: tpe}
		d1, err := eng.Allow(context.Background(), sub)
		if err != nil || !d1.Allowed {
			t.Fatalf("before midnight Allow = (%+v, %v)", d1, err)
		}
		dBlocked, _ := eng.Allow(context.Background(), sub)
		if dBlocked.Allowed {
			t.Fatal("2nd request before Taipei midnight should be blocked")
		}

		// Advance 60s across Asia/Taipei midnight (still June 14 in UTC!).
		clk.Advance(time.Minute)
		dAfter, err := eng.Allow(context.Background(), sub)
		if err != nil || !dAfter.Allowed {
			t.Fatalf("after Taipei midnight Allow = (%+v, %v), want Allowed=true", dAfter, err)
		}
	})

	t.Run("negative-different-timezone-has-different-calendar-boundary", func(t *testing.T) {
		ny, _ := time.LoadLocation("America/New_York")
		now := time.Date(2026, 6, 14, 16, 5, 0, 0, time.UTC)
		lblTPE, _, err1 := ratelimit.CalendarWindowBounds(ratelimit.CalendarDay, tpe, now)
		lblNY, _, err2 := ratelimit.CalendarWindowBounds(ratelimit.CalendarDay, ny, now)
		if err1 != nil || err2 != nil || lblTPE == lblNY {
			t.Fatalf("expected distinct labels for TPE vs NY at 16:05 UTC: %q vs %q (%v/%v)", lblTPE, lblNY, err1, err2)
		}
	})

	t.Run("boundary-non-calendar-algorithm-returns-ErrInvalid-in-CalendarWindowBounds", func(t *testing.T) {
		if _, _, err := ratelimit.CalendarWindowBounds(ratelimit.FixedWindow, time.UTC, time.Now()); !errors.Is(err, ratelimit.ErrInvalid) {
			t.Fatalf("non-calendar CalendarWindowBounds err = %v, want ErrInvalid", err)
		}
	})
}
