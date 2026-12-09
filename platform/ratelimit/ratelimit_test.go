package ratelimit

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

func TestAlgorithmsFixedSlidingTokenAndCalendar(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	base := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

	// 1. Fixed Window
	for i := range 3 {
		d, err := store.AllowFixedWindow(ctx, "fw", 3, 1, time.Minute, base.Add(time.Duration(i)*time.Second))
		if err != nil || !d.Allowed || d.Remaining != int64(2-i) {
			t.Fatalf("fw allow %d: %+v err=%v", i, d, err)
		}
	}
	d, err := store.AllowFixedWindow(ctx, "fw", 3, 1, time.Minute, base.Add(10*time.Second))
	if err != nil || d.Allowed || d.RetryAfter <= 0 {
		t.Fatalf("fw deny expected: %+v err=%v", d, err)
	}
	d, err = store.AllowFixedWindow(ctx, "fw", 3, 1, time.Minute, base.Add(time.Minute))
	if err != nil || !d.Allowed || d.Remaining != 2 {
		t.Fatalf("fw next window expected allow: %+v err=%v", d, err)
	}

	// 2. Sliding Window
	for range 4 {
		d, err = store.AllowSlidingWindow(ctx, "sw", 4, 1, time.Minute, base)
		if err != nil || !d.Allowed {
			t.Fatalf("sw fill failed: %+v err=%v", d, err)
		}
	}
	// Halfway into next window: previous weight = 0.5 -> effective = 2.0 -> 2 more allowed, 3rd denied.
	half := base.Add(90 * time.Second)
	for i := range 2 {
		d, err = store.AllowSlidingWindow(ctx, "sw", 4, 1, time.Minute, half)
		if err != nil || !d.Allowed {
			t.Fatalf("sw half allow %d failed: %+v err=%v", i, d, err)
		}
	}
	d, err = store.AllowSlidingWindow(ctx, "sw", 4, 1, time.Minute, half)
	if err != nil || d.Allowed {
		t.Fatalf("sw half deny expected: %+v err=%v", d, err)
	}
	// Jump 2+ windows ahead -> clean reset.
	d, err = store.AllowSlidingWindow(ctx, "sw", 4, 1, time.Minute, base.Add(5*time.Minute))
	if err != nil || !d.Allowed || d.Remaining != 3 {
		t.Fatalf("sw reset expected: %+v err=%v", d, err)
	}

	// 3. Token Bucket (limit 2 per 2s = 1 token/sec, burst 3)
	for i := range 3 {
		d, err = store.AllowTokenBucket(ctx, "tb", 2, 3, 1, 2*time.Second, base)
		if err != nil || !d.Allowed || d.Remaining != int64(2-i) {
			t.Fatalf("tb burst %d: %+v err=%v", i, d, err)
		}
	}
	d, err = store.AllowTokenBucket(ctx, "tb", 2, 3, 1, 2*time.Second, base)
	if err != nil || d.Allowed || d.RetryAfter < time.Second {
		t.Fatalf("tb empty deny expected: %+v err=%v", d, err)
	}
	// Wait 1s -> 1 token refilled.
	d, err = store.AllowTokenBucket(ctx, "tb", 2, 3, 1, 2*time.Second, base.Add(time.Second))
	if err != nil || !d.Allowed {
		t.Fatalf("tb refill allow expected: %+v err=%v", d, err)
	}

	// 4. Calendar Window with Tenant Timezone (Asia/Taipei UTC+8)
	taipei, err := time.LoadLocation("Asia/Taipei")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-12-04 15:59:30 UTC == 2026-12-04 23:59:30 Asia/Taipei
	beforeMidnight := time.Date(2026, 12, 4, 15, 59, 30, 0, time.UTC)
	label1, end1, err := CalendarWindowBounds(CalendarDay, taipei, beforeMidnight)
	if err != nil || label1 != "2026-12-04" || !end1.Equal(time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("taipei calendar day bounds: label=%q end=%v err=%v", label1, end1, err)
	}
	// 31 seconds later -> 2026-12-05 00:00:01 Asia/Taipei (new calendar day in Taipei!)
	afterMidnight := beforeMidnight.Add(31 * time.Second)
	label2, _, err := CalendarWindowBounds(CalendarDay, taipei, afterMidnight)
	if err != nil || label2 != "2026-12-05" {
		t.Fatalf("taipei next day expected 2026-12-05, got %q err=%v", label2, err)
	}
	// Calendar Month bounds.
	mLabel, mEnd, err := CalendarWindowBounds(CalendarMonth, taipei, beforeMidnight)
	if err != nil || mLabel != "2026-12" || !mEnd.Equal(time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("taipei calendar month bounds: label=%q end=%v err=%v", mLabel, mEnd, err)
	}
	if _, _, err := CalendarWindowBounds(FixedWindow, nil, beforeMidnight); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for non-calendar algorithm, got %v", err)
	}
}

type errStore struct{ err error }

func (e errStore) AllowFixedWindow(context.Context, string, int64, int64, time.Duration, time.Time) (Decision, error) {
	return Decision{}, e.err
}
func (e errStore) AllowSlidingWindow(context.Context, string, int64, int64, time.Duration, time.Time) (Decision, error) {
	return Decision{}, e.err
}
func (e errStore) AllowTokenBucket(context.Context, string, int64, int64, int64, time.Duration, time.Time) (Decision, error) {
	return Decision{}, e.err
}
func (e errStore) AllowCalendarWindow(context.Context, string, int64, int64, time.Time, time.Time) (Decision, error) {
	return Decision{}, e.err
}

func TestEngineLayeredPoliciesAndFailureModes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 15, 59, 0, 0, time.UTC)
	taipei, _ := time.LoadLocation("Asia/Taipei")

	engine, err := NewEngine(NewMemoryStore(), []Rule{
		{Name: "global-rps", Dimension: DimensionGlobal, Algorithm: FixedWindow, Limit: 100, Window: time.Minute},
		{Name: "free-daily", Dimension: DimensionEdition, Edition: "free", Algorithm: CalendarDay, Limit: 2},
		{Name: "tenant-sliding", Dimension: DimensionTenant, Algorithm: SlidingWindow, Limit: 10, Window: time.Minute},
		{Name: "org-tb", Dimension: DimensionOrganization, Algorithm: TokenBucket, Limit: 5, Burst: 5, Window: time.Minute},
		{Name: "user-fw", Dimension: DimensionUser, Algorithm: FixedWindow, Limit: 5, Window: time.Minute},
	}, WithClock(clock.Func(func() time.Time { return now })))
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.BindEndpoint("POST /api/export", Rule{
		Name: "export-ip", Dimension: DimensionIP, Algorithm: FixedWindow, Limit: 1, Window: time.Minute,
	}); err != nil {
		t.Fatal(err)
	}

	subFree := Subject{
		Endpoint:       "GET /api/books",
		Edition:        "free",
		TenantID:       "t1",
		OrganizationID: "org1",
		UserID:         "u1",
		ClientIP:       "203.0.113.1",
		Location:       taipei,
	}
	for i := range 2 {
		d, err := engine.Allow(ctx, subFree)
		if err != nil || !d.Allowed {
			t.Fatalf("free allow %d failed: %+v err=%v", i, d, err)
		}
	}
	d, err := engine.Allow(ctx, subFree)
	if err != nil || d.Allowed || d.Rule != "free-daily" {
		t.Fatalf("expected free-daily denial, got %+v err=%v", d, err)
	}
	// Pro edition is unaffected by free-daily rule.
	subPro := subFree
	subPro.Edition = "pro"
	d, err = engine.Allow(ctx, subPro)
	if err != nil || !d.Allowed {
		t.Fatalf("pro should be allowed, got %+v err=%v", d, err)
	}
	// Endpoint rule triggers on POST /api/export.
	subExport := subPro
	subExport.Endpoint = "POST /api/export"
	if d, err := engine.Allow(ctx, subExport); err != nil || !d.Allowed {
		t.Fatalf("export first failed: %+v err=%v", d, err)
	}
	if d, err := engine.Allow(ctx, subExport); err != nil || d.Allowed || d.Rule != "export-ip" {
		t.Fatalf("export second expected export-ip denial: %+v err=%v", d, err)
	}

	// FailClosed vs FailOpen on backend errors.
	boom := errors.New("redis down")
	var hooked atomic.Int32
	closedEng, _ := NewEngine(errStore{err: boom}, []Rule{
		{Name: "g", Dimension: DimensionGlobal, Algorithm: FixedWindow, Limit: 1, Window: time.Minute},
	}, WithFailureMode(FailClosed), WithErrorHook(func(context.Context, error) { hooked.Add(1) }))
	if _, err := closedEng.Allow(ctx, Subject{}); !errors.Is(err, ErrBackendUnavailable) || hooked.Load() != 1 {
		t.Fatalf("expected ErrBackendUnavailable + hook, got err=%v hooked=%d", err, hooked.Load())
	}

	openEng, _ := NewEngine(errStore{err: boom}, []Rule{
		{Name: "g", Dimension: DimensionGlobal, Algorithm: FixedWindow, Limit: 1, Window: time.Minute},
	}, WithFailureMode(FailOpen), WithErrorHook(func(context.Context, error) { hooked.Add(1) }))
	if d, err := openEng.Allow(ctx, Subject{}); err != nil || !d.Allowed || hooked.Load() != 2 {
		t.Fatalf("expected FailOpen allow + hook, got d=%+v err=%v hooked=%d", d, err, hooked.Load())
	}
}

type scopeStubProvider struct{}

func (scopeStubProvider) Kinds() []string { return []string{"org.organization"} }
func (scopeStubProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (scopeStubProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestHTTPMiddlewareHeadersAndProblemDetails(t *testing.T) {
	engine, err := NewEngine(NewMemoryStore(), []Rule{
		{Name: "ip-limit", Dimension: DimensionIP, Algorithm: FixedWindow, Limit: 2, Window: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := pghttp.NewClientResolver([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	handler := pghttp.ClientMiddleware(resolver)(Middleware(engine,
		WithEndpointResolver(func(r *http.Request) string { return r.Method + " " + r.URL.Path }),
		WithEditionResolver(func(context.Context) string { return "pro" }),
		WithLocationResolver(func(context.Context) *time.Location { return time.UTC }),
	)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	}, scopeStubProvider{})
	scopedCtx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-1"})

	doReq := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/items", nil).WithContext(scopedCtx)
		req.RemoteAddr = "10.0.0.5:12345"
		req.Header.Set("X-Forwarded-For", "198.51.100.42")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	r1 := doReq()
	if r1.Code != http.StatusOK || r1.Header().Get("RateLimit-Limit") != "2" || r1.Header().Get("RateLimit-Remaining") != "1" {
		t.Fatalf("r1 unexpected: code=%d headers=%v", r1.Code, r1.Header())
	}
	r2 := doReq()
	if r2.Code != http.StatusOK || r2.Header().Get("RateLimit-Remaining") != "0" {
		t.Fatalf("r2 unexpected: code=%d headers=%v", r2.Code, r2.Header())
	}
	r3 := doReq()
	if r3.Code != http.StatusTooManyRequests || r3.Header().Get("Retry-After") == "" {
		t.Fatalf("r3 expected 429 + Retry-After: code=%d headers=%v", r3.Code, r3.Header())
	}
	var body map[string]any
	if err := json.Unmarshal(r3.Body.Bytes(), &body); err != nil || body["code"] != "RATE_LIMIT_EXCEEDED" {
		t.Fatalf("unexpected 429 problem body: %s", r3.Body.String())
	}

	// FailClosed backend failure returns 503 Problem Details.
	failEng, _ := NewEngine(errStore{err: errors.New("down")}, []Rule{
		{Name: "g", Dimension: DimensionGlobal, Algorithm: FixedWindow, Limit: 1, Window: time.Minute},
	})
	rec503 := httptest.NewRecorder()
	Middleware(failEng)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(rec503, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", rec503.Code)
	}

	// Sentinel clock (year 2099): RateLimit-Reset must be computed from engine.now(), not wall clock!
	sentinelFake := clock.NewSentinelFake()
	sentEng, err := NewEngine(NewMemoryStore(), []Rule{
		{Name: "g-sent", Dimension: DimensionGlobal, Algorithm: FixedWindow, Limit: 5, Window: time.Minute},
	}, WithClock(sentinelFake))
	if err != nil {
		t.Fatal(err)
	}
	recSent := httptest.NewRecorder()
	Middleware(sentEng)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(recSent, httptest.NewRequest(http.MethodGet, "/sentinel", nil))
	if recSent.Code != http.StatusOK || recSent.Header().Get("RateLimit-Reset") != "60" {
		t.Fatalf("sentinel RateLimit-Reset = %q (code=%d), want 60", recSent.Header().Get("RateLimit-Reset"), recSent.Code)
	}
}

func TestLoginThrottlerThreeDimensionsAndFamiliarExemption(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	policy := LoginThrottlePolicy{
		AccountSourceThreshold: 2,
		AccountSourceWindow:    15 * time.Minute,
		AccountSourceBaseDelay: 2 * time.Second,
		AccountSourceMaxDelay:  30 * time.Second,

		SourceThreshold: 4,
		SourceWindow:    15 * time.Minute,
		SourceBaseDelay: 5 * time.Second,
		SourceMaxDelay:  60 * time.Second,

		AccountThreshold: 3,
		AccountWindow:    30 * time.Minute,
		AccountBaseDelay: 10 * time.Second,
		AccountMaxDelay:  60 * time.Second,

		FamiliarTTL: 24 * time.Hour,
	}
	store := NewMemoryLoginThrottleStore()
	lt, err := NewLoginThrottler(store, policy, WithLoginClock(clock.Func(func() time.Time { return now })))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Alice logs in successfully from her home IP -> home IP becomes a familiar source.
	if d, err := lt.Reserve(ctx, "t1", "Alice@Example.com", "203.0.113.10"); err != nil || !d.Allowed {
		t.Fatalf("initial reserve failed: %+v err=%v", d, err)
	}
	if err := lt.RecordSuccess(ctx, "t1", "alice@example.com", "203.0.113.10"); err != nil {
		t.Fatal(err)
	}

	// Distributed botnet attacks alice@example.com from 3 unfamiliar IPs -> triggers account-dimension throttle!
	for _, botIP := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"} {
		d, err := lt.Reserve(ctx, "t1", "alice@example.com", botIP)
		if err != nil || !d.Allowed {
			t.Fatalf("bot attempt from %s should have been allowed up to threshold: %+v err=%v", botIP, d, err)
		}
	}
	// 4th bot IP is blocked by account dimension!
	dBot, err := lt.Reserve(ctx, "t1", "alice@example.com", "198.51.100.4")
	if err != nil || dBot.Allowed || dBot.Dimension != "account" || dBot.RetryAfter != 10*time.Second {
		t.Fatalf("expected account throttle on unfamiliar bot IP, got %+v err=%v", dBot, err)
	}

	// Meanwhile, Alice on her FAMILIAR home IP is NOT locked out by the account-dimension attack!
	dAlice, err := lt.Reserve(ctx, "t1", "alice@example.com", "203.0.113.10")
	if err != nil || !dAlice.Allowed || !dAlice.FamiliarSource {
		t.Fatalf("expected familiar source exemption for Alice, got %+v err=%v", dAlice, err)
	}

	// However, if Alice's familiar IP itself fails repeatedly (>= AccountSourceThreshold=2),
	// (account, source) dimension STILL throttles with exponential backoff!
	dAlice2, _ := lt.Reserve(ctx, "t1", "alice@example.com", "203.0.113.10")
	if !dAlice2.Allowed {
		t.Fatalf("2nd attempt reaches threshold and sets backoff for 3rd, got %+v", dAlice2)
	}
	dAlice3, _ := lt.Reserve(ctx, "t1", "alice@example.com", "203.0.113.10")
	if dAlice3.Allowed || dAlice3.Dimension != "account_source" || dAlice3.RetryAfter != 2*time.Second {
		t.Fatalf("expected 2s account_source backoff, got %+v", dAlice3)
	}
	// Advance 2s -> allowed again -> next failure triggers 4s exponential backoff (2s * 2^1).
	now = now.Add(2 * time.Second)
	dAlice4, _ := lt.Reserve(ctx, "t1", "alice@example.com", "203.0.113.10")
	if !dAlice4.Allowed {
		t.Fatalf("expected allow after backoff elapsed, got %+v", dAlice4)
	}
	dAlice5, _ := lt.Reserve(ctx, "t1", "alice@example.com", "203.0.113.10")
	if dAlice5.Allowed || dAlice5.RetryAfter != 4*time.Second {
		t.Fatalf("expected 4s exponential backoff, got %+v", dAlice5)
	}

	// Source-dimension password spraying across many accounts from one IP.
	sprayIP := "192.0.2.99"
	for _, acc := range []string{"u1", "u2", "u3", "u4"} {
		d, err := lt.Reserve(ctx, "t1", acc, sprayIP)
		if err != nil || !d.Allowed {
			t.Fatalf("spray %s failed: %+v err=%v", acc, d, err)
		}
	}
	dSpray, _ := lt.Reserve(ctx, "t1", "u5", sprayIP)
	if dSpray.Allowed || dSpray.Dimension != "source" || dSpray.RetryAfter != 5*time.Second {
		t.Fatalf("expected source-dimension throttle, got %+v", dSpray)
	}

	// Atomic pre-deduction under concurrency: threshold=2 allows at most 2 concurrent reserves.
	racePolicy := DefaultLoginThrottlePolicy()
	racePolicy.AccountSourceThreshold = 2
	raceLT, _ := NewLoginThrottler(NewMemoryLoginThrottleStore(), racePolicy)
	var allowed atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if d, err := raceLT.Reserve(ctx, "t1", "bob", "198.51.100.77"); err == nil && d.Allowed {
				allowed.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if allowed.Load() != 2 {
		t.Fatalf("atomic pre-deduction expected exactly 2 allowed before backoff, got %d", allowed.Load())
	}
}

func TestValidationAndHTTPLoginHelpers(t *testing.T) {
	if ErrRateLimited.Error() != "RATE_LIMIT_EXCEEDED" || ErrLoginThrottled.Error() != "LOGIN_THROTTLED" || ErrBackendUnavailable.Error() != "RATE_LIMIT_UNAVAILABLE" {
		t.Fatal("unexpected error codes")
	}
	if err := (Rule{}).Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty rule: %v", err)
	}
	if err := (Rule{Name: "x", Dimension: "bad", Algorithm: FixedWindow, Limit: 1, Window: time.Second}).Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad dim: %v", err)
	}
	if err := (Rule{Name: "x", Dimension: DimensionGlobal, Algorithm: "bad", Limit: 1, Window: time.Second}).Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad alg: %v", err)
	}
	if err := (Rule{Name: "x", Dimension: DimensionGlobal, Algorithm: FixedWindow, Limit: 1}).Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing window: %v", err)
	}
	if _, err := NewEngine(nil, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store: %v", err)
	}
	eng, _ := NewEngine(NewMemoryStore(), nil)
	if err := eng.BindEndpoint("", Rule{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad bind: %v", err)
	}
	if _, err := NewLoginThrottler(nil, DefaultLoginThrottlePolicy()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil login store: %v", err)
	}
	badPol := DefaultLoginThrottlePolicy()
	badPol.FamiliarTTL = 0
	if _, err := NewLoginThrottler(NewMemoryLoginThrottleStore(), badPol); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad policy: %v", err)
	}

	// ReserveHTTP / RecordSuccessHTTP via ClientResolver middleware.
	lt, _ := NewLoginThrottler(NewMemoryLoginThrottleStore(), DefaultLoginThrottlePolicy())
	if _, err := lt.ReserveHTTP(context.Background(), "t1", "a"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid without ClientInfo, got %v", err)
	}
	if err := lt.RecordSuccessHTTP(context.Background(), "t1", "a"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid without ClientInfo, got %v", err)
	}
	cr, _ := pghttp.NewClientResolver(nil)
	pghttp.ClientMiddleware(cr)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d, err := lt.ReserveHTTP(r.Context(), "t1", "a"); err != nil || !d.Allowed {
			t.Errorf("ReserveHTTP failed: %+v err=%v", d, err)
		}
		if err := lt.RecordSuccessHTTP(r.Context(), "t1", "a"); err != nil {
			t.Errorf("RecordSuccessHTTP failed: %v", err)
		}
	})).ServeHTTP(httptest.NewRecorder(), func() *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = "198.51.100.8:5555"
		return req
	}())

	// Nil engine middleware passes through.
	recNil := httptest.NewRecorder()
	Middleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})).ServeHTTP(recNil, httptest.NewRequest(http.MethodGet, "/", nil))
	if recNil.Code != http.StatusAccepted {
		t.Fatalf("expected 202 on nil engine, got %d", recNil.Code)
	}

	// Store invalid inputs & cancelled context.
	ms := NewMemoryStore()
	now := time.Now().UTC()
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ms.AllowFixedWindow(nil, "k", 1, 1, time.Second, now); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ms.AllowFixedWindow(cancelled, "k", 1, 1, time.Second, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := ms.AllowSlidingWindow(nil, "k", 1, 1, time.Second, now); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ms.AllowSlidingWindow(cancelled, "k", 1, 1, time.Second, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := ms.AllowTokenBucket(nil, "k", 1, 1, 1, time.Second, now); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ms.AllowTokenBucket(cancelled, "k", 1, 1, 1, time.Second, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := ms.AllowCalendarWindow(nil, "k", 1, 1, now.Add(time.Minute), now); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := ms.AllowCalendarWindow(cancelled, "k", 1, 1, now.Add(time.Minute), now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if d, err := ms.AllowCalendarWindow(ctx, "cal", 1, 1, now.Add(time.Minute), now); err != nil || !d.Allowed {
		t.Fatal(d, err)
	}
	if d, err := ms.AllowCalendarWindow(ctx, "cal", 1, 1, now.Add(time.Minute), now); err != nil || d.Allowed {
		t.Fatal(d, err)
	}

	// Engine invalid args & non-matching rules.
	if _, err := eng.Allow(nil, Subject{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eng.Allow(cancelled, Subject{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if d, err := eng.Allow(ctx, Subject{}); err != nil || !d.Allowed {
		t.Fatal(d, err)
	}
	if BackoffDelay(100, 1, time.Second, 5*time.Second) != 5*time.Second {
		t.Fatal("expected capped backoff")
	}
	if _, err := lt.Reserve(ctx, "", "", "1.2.3.4"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := lt.RecordSuccess(ctx, "", "", "1.2.3.4"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	mls := NewMemoryLoginThrottleStore()
	if _, err := mls.Reserve(cancelled, "", "a", "s", DefaultLoginThrottlePolicy(), now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := mls.RecordSuccess(cancelled, "", "a", "s", DefaultLoginThrottlePolicy(), now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	// Extra edge coverage: error interface methods, explicit cost/burst, Validate branches, empty tenant loginKeys, RecordSuccess decrement.
	type httpErr interface {
		Code() string
		HTTPStatus() int
	}
	if he, ok := ErrRateLimited.(httpErr); !ok || he.Code() != "RATE_LIMIT_EXCEEDED" || he.HTTPStatus() != http.StatusTooManyRequests {
		t.Fatal("rateLimitError methods")
	}
	rCustom := Rule{Name: "custom", Dimension: DimensionGlobal, Algorithm: TokenBucket, Limit: 10, Burst: 15, Cost: 2, Window: time.Minute}
	if rCustom.effectiveCost() != 2 || rCustom.effectiveBurst() != 15 {
		t.Fatal("custom cost/burst")
	}
	for _, mod := range []func(*LoginThrottlePolicy){
		func(p *LoginThrottlePolicy) { p.AccountSourceThreshold = 0 },
		func(p *LoginThrottlePolicy) { p.SourceThreshold = 0 },
		func(p *LoginThrottlePolicy) { p.AccountThreshold = 0 },
	} {
		p := DefaultLoginThrottlePolicy()
		mod(&p)
		if err := p.Validate(); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	// Empty tenant uses _global key; 2 attempts + RecordSuccess decrements counter cleanly.
	_, _ = mls.Reserve(ctx, "", "acct", "1.1.1.1", DefaultLoginThrottlePolicy(), now)
	_, _ = mls.Reserve(ctx, "", "acct", "1.1.1.1", DefaultLoginThrottlePolicy(), now)
	if err := mls.RecordSuccess(ctx, "", "acct", "1.1.1.1", DefaultLoginThrottlePolicy(), now); err != nil {
		t.Fatal(err)
	}
	// Dimension rules skipped when subject fields empty.
	engAll, _ := NewEngine(NewMemoryStore(), []Rule{
		{Name: "ed", Dimension: DimensionEdition, Algorithm: FixedWindow, Limit: 5, Window: time.Minute},
		{Name: "tn", Dimension: DimensionTenant, Algorithm: FixedWindow, Limit: 5, Window: time.Minute},
		{Name: "og", Dimension: DimensionOrganization, Algorithm: FixedWindow, Limit: 5, Window: time.Minute},
		{Name: "us", Dimension: DimensionUser, Algorithm: FixedWindow, Limit: 5, Window: time.Minute},
		{Name: "ip", Dimension: DimensionIP, Algorithm: FixedWindow, Limit: 5, Window: time.Minute},
	})
	if d, err := engAll.Allow(ctx, Subject{}); err != nil || !d.Allowed {
		t.Fatal(d, err)
	}
}

func TestDefaultRulePartitionedWithWildcardAcrossEndpoints(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	eng, err := NewEngine(NewMemoryStore(), []Rule{
		{Name: "ip-default", Dimension: DimensionIP, Algorithm: FixedWindow, Limit: 2, Window: time.Minute},
	}, WithClock(clock.Func(func() time.Time { return now })))
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.BindEndpoint("POST /v1/export", Rule{
		Name: "export-only", Dimension: DimensionIP, Algorithm: FixedWindow, Limit: 1, Window: time.Minute,
	}); err != nil {
		t.Fatal(err)
	}

	// Requests across distinct endpoints must share the default rule counter ("*").
	if d, err := eng.Allow(ctx, Subject{Endpoint: "GET /v1/path-a", ClientIP: "203.0.113.9"}); err != nil || !d.Allowed || d.Remaining != 1 {
		t.Fatalf("path-a expected allow rem=1, got %+v err=%v", d, err)
	}
	if d, err := eng.Allow(ctx, Subject{Endpoint: "GET /v1/path-b", ClientIP: "203.0.113.9"}); err != nil || !d.Allowed || d.Remaining != 0 {
		t.Fatalf("path-b expected allow rem=0, got %+v err=%v", d, err)
	}
	if d, err := eng.Allow(ctx, Subject{Endpoint: "GET /v1/path-c", ClientIP: "203.0.113.9"}); err != nil || d.Allowed || d.Rule != "ip-default" {
		t.Fatalf("path-c expected denial by ip-default, got %+v err=%v", d, err)
	}

	// Endpoint-bound rule stays partitioned to POST /v1/export for another IP.
	if d, err := eng.Allow(ctx, Subject{Endpoint: "POST /v1/export", ClientIP: "203.0.113.10"}); err != nil || !d.Allowed {
		t.Fatalf("export first expected allow, got %+v err=%v", d, err)
	}
	// Another path is NOT affected by export-only and uses remaining default quota (2/2).
	if d, err := eng.Allow(ctx, Subject{Endpoint: "GET /v1/other", ClientIP: "203.0.113.10"}); err != nil || !d.Allowed || d.Remaining != 0 {
		t.Fatalf("other path expected allow rem=0, got %+v err=%v", d, err)
	}
	// A third IP hitting POST /v1/export twice is denied by export-only on the 2nd call.
	if d, err := eng.Allow(ctx, Subject{Endpoint: "POST /v1/export", ClientIP: "203.0.113.11"}); err != nil || !d.Allowed {
		t.Fatalf("export first (.11) expected allow, got %+v err=%v", d, err)
	}
	if d, err := eng.Allow(ctx, Subject{Endpoint: "POST /v1/export", ClientIP: "203.0.113.11"}); err != nil || d.Allowed || d.Rule != "export-only" {
		t.Fatalf("export second (.11) expected export-only deny, got %+v err=%v", d, err)
	}
}

func TestRuleValidateCostOverflowAndMemoryStoreBoundsGC(t *testing.T) {
	// Rule.Validate rejects Cost > Limit and Cost > effectiveBurst().
	badRules := []Rule{
		{Name: "fw-cost", Dimension: DimensionGlobal, Algorithm: FixedWindow, Limit: 5, Cost: 6, Window: time.Minute},
		{Name: "sw-cost", Dimension: DimensionGlobal, Algorithm: SlidingWindow, Limit: 5, Cost: 6, Window: time.Minute},
		{Name: "cal-cost", Dimension: DimensionGlobal, Algorithm: CalendarDay, Limit: 5, Cost: 6},
		{Name: "tb-cost-def-burst", Dimension: DimensionGlobal, Algorithm: TokenBucket, Limit: 5, Cost: 6, Window: time.Minute},
		{Name: "tb-cost-exp-burst", Dimension: DimensionGlobal, Algorithm: TokenBucket, Limit: 5, Burst: 8, Cost: 9, Window: time.Minute},
	}
	for _, r := range badRules {
		if err := r.Validate(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for rule %+v, got %v", r, err)
		}
	}
	// TokenBucket with Cost <= Burst (even if Cost > Limit) is valid.
	if err := (Rule{Name: "tb-ok", Dimension: DimensionGlobal, Algorithm: TokenBucket, Limit: 5, Burst: 10, Cost: 8, Window: time.Minute}).Validate(); err != nil {
		t.Fatalf("expected valid token bucket rule, got %v", err)
	}

	// Signed int64 overflow protection across FixedWindow, SlidingWindow, CalendarWindow.
	ctx := context.Background()
	ms := NewMemoryStore()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	halfPlus := int64(math.MaxInt64/2) + 1

	d, err := ms.AllowFixedWindow(ctx, "ov-fw", math.MaxInt64, halfPlus, time.Minute, now)
	if err != nil || !d.Allowed {
		t.Fatalf("fw overflow 1: %+v %v", d, err)
	}
	d, err = ms.AllowFixedWindow(ctx, "ov-fw", math.MaxInt64, halfPlus, time.Minute, now)
	if err != nil || d.Allowed {
		t.Fatalf("fw overflow 2 must deny instead of wrapping negative: %+v %v", d, err)
	}

	d, err = ms.AllowSlidingWindow(ctx, "ov-sw", math.MaxInt64, halfPlus, time.Minute, now)
	if err != nil || !d.Allowed {
		t.Fatalf("sw overflow 1: %+v %v", d, err)
	}
	d, err = ms.AllowSlidingWindow(ctx, "ov-sw", math.MaxInt64, halfPlus, time.Minute, now)
	if err != nil || d.Allowed {
		t.Fatalf("sw overflow 2 must deny instead of wrapping negative: %+v %v", d, err)
	}

	d, err = ms.AllowCalendarWindow(ctx, "ov-cal", math.MaxInt64, halfPlus, now.Add(time.Hour), now)
	if err != nil || !d.Allowed {
		t.Fatalf("cal overflow 1: %+v %v", d, err)
	}
	d, err = ms.AllowCalendarWindow(ctx, "ov-cal", math.MaxInt64, halfPlus, now.Add(time.Hour), now)
	if err != nil || d.Allowed {
		t.Fatalf("cal overflow 2 must deny instead of wrapping negative: %+v %v", d, err)
	}

	// Pre-1970 timestamps work cleanly with floorDivMod.
	preEpoch := time.Date(1969, 12, 31, 23, 59, 30, 0, time.UTC)
	if d, err := ms.AllowSlidingWindow(ctx, "pre-epoch", 2, 1, time.Minute, preEpoch); err != nil || !d.Allowed {
		t.Fatalf("pre-epoch sliding window: %+v %v", d, err)
	}

	// MemoryStore capacity guard + expired GC.
	bounded := NewMemoryStore()
	bounded.maxEntries = 3
	if _, err := bounded.AllowFixedWindow(ctx, "k1", 5, 1, time.Second, now); err != nil {
		t.Fatal(err)
	}
	if _, err := bounded.AllowSlidingWindow(ctx, "k2", 5, 1, time.Second, now); err != nil {
		t.Fatal(err)
	}
	if _, err := bounded.AllowTokenBucket(ctx, "k3", 5, 5, 1, time.Second, now); err != nil {
		t.Fatal(err)
	}
	// Existing key still allowed when full.
	if d, err := bounded.AllowFixedWindow(ctx, "k1", 5, 1, time.Second, now); err != nil || !d.Allowed {
		t.Fatalf("existing key at capacity failed: %+v %v", d, err)
	}
	// 4th distinct key fails closed with ErrBackendUnavailable while none expired.
	if _, err := bounded.AllowCalendarWindow(ctx, "k4", 5, 1, now.Add(time.Minute), now); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("expected ErrBackendUnavailable when full, got %v", err)
	}
	// Advance time past expiry of k1, k2, k3 -> GC reclaims them and k4 succeeds!
	later := now.Add(5 * time.Second)
	if d, err := bounded.AllowCalendarWindow(ctx, "k4", 5, 1, later.Add(time.Minute), later); err != nil || !d.Allowed {
		t.Fatalf("expected GC to reclaim expired entries, got %+v %v", d, err)
	}
	// Periodic GC every memoryGCInterval ops cleans expired entries.
	bounded.maxEntries = 100
	bounded.ops = memoryGCInterval - 1
	if _, err := bounded.AllowFixedWindow(ctx, "periodic", 5, 1, time.Second, later.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(bounded.calendar) != 0 {
		t.Fatalf("expected periodic GC to remove expired calendar entry, remaining=%d", len(bounded.calendar))
	}
}

func TestLoginThrottleRecordSuccessRefundAndKeyDisjointness(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	pol := LoginThrottlePolicy{
		AccountSourceThreshold: 5,
		AccountSourceWindow:    15 * time.Minute,
		AccountSourceBaseDelay: 2 * time.Second,
		AccountSourceMaxDelay:  30 * time.Second,

		SourceThreshold: 3,
		SourceWindow:    15 * time.Minute,
		SourceBaseDelay: 5 * time.Second,
		SourceMaxDelay:  60 * time.Second,

		AccountThreshold: 3,
		AccountWindow:    30 * time.Minute,
		AccountBaseDelay: 10 * time.Second,
		AccountMaxDelay:  60 * time.Second,

		FamiliarTTL: 24 * time.Hour,
	}

	// 1. Key disjointness: empty tenant ("") vs literal "_global", plus colon escaping.
	asG, srcG, accG, famG := loginKeys("", "a", "b")
	asLit, srcLit, accLit, famLit := loginKeys("_global", "a", "b")
	if asG == asLit || srcG == srcLit || accG == accLit || famG == famLit {
		t.Fatalf("global and _global keys collided: %q vs %q", asG, asLit)
	}
	as1, _, _, _ := loginKeys("t", "a:b", "c")
	as2, _, _, _ := loginKeys("t", "a", "b:c")
	if as1 == as2 {
		t.Fatalf("colon delimiter collision: %q == %q", as1, as2)
	}

	// 2. Familiar RecordSuccess MUST NOT refund accKey (preventing familiar logins from draining botnet account lockouts).
	store := NewMemoryLoginThrottleStore()
	lt, _ := NewLoginThrottler(store, pol, WithLoginClock(clock.Func(func() time.Time { return now })))

	// Establish familiar source.
	if _, err := lt.Reserve(ctx, "t1", "alice", "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := lt.RecordSuccess(ctx, "t1", "alice", "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	// 3 unfamiliar bots trigger account lockout (attempts == 3, nextAllowed = now+10s).
	for _, ip := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"} {
		if d, err := lt.Reserve(ctx, "t1", "alice", ip); err != nil || !d.Allowed {
			t.Fatalf("bot %s expected allow: %+v %v", ip, d, err)
		}
	}
	// Familiar source logs in 3 times successfully; accKey MUST NOT be refunded!
	for range 3 {
		if d, err := lt.Reserve(ctx, "t1", "alice", "10.0.0.1"); err != nil || !d.Allowed || !d.FamiliarSource {
			t.Fatalf("familiar reserve failed: %+v %v", d, err)
		}
		if err := lt.RecordSuccess(ctx, "t1", "alice", "10.0.0.1"); err != nil {
			t.Fatal(err)
		}
	}
	// 4th unfamiliar bot MUST still be blocked by account dimension!
	if d, err := lt.Reserve(ctx, "t1", "alice", "198.51.100.4"); err != nil || d.Allowed || d.Dimension != "account" {
		t.Fatalf("familiar RecordSuccess drained account counter! got %+v err=%v", d, err)
	}

	// 3. Unfamiliar RecordSuccess hitting threshold clears nextAllowed when attempts drops below threshold.
	// SourceThreshold=3: 2 failures + 3rd succeeds -> attempts drops 3->2 (<3) -> nextAllowed cleared immediately!
	sprayIP := "192.0.2.50"
	_, _ = lt.Reserve(ctx, "t1", "u1", sprayIP)
	_, _ = lt.Reserve(ctx, "t1", "u2", sprayIP)
	d3, err := lt.Reserve(ctx, "t1", "u3", sprayIP)
	if err != nil || !d3.Allowed {
		t.Fatalf("3rd attempt expected allow (sets nextAllowed): %+v %v", d3, err)
	}
	if err := lt.RecordSuccess(ctx, "t1", "u3", sprayIP); err != nil {
		t.Fatal(err)
	}
	// Immediate next attempt from same IP must NOT be blocked because attempts refunded to 2 < 3!
	if d4, err := lt.Reserve(ctx, "t1", "u4", sprayIP); err != nil || !d4.Allowed {
		t.Fatalf("expected nextAllowed cleared after refund below threshold, got %+v err=%v", d4, err)
	}

	// 4. Refund when attempts remains >= threshold tightens/recomputes nextAllowed cleanly.
	now = now.Add(time.Hour)
	ip2 := "192.0.2.51"
	for _, acc := range []string{"a1", "a2", "a3"} {
		_, _ = lt.Reserve(ctx, "t1", acc, ip2)
	}
	// Wait past 5s backoff so 4th attempt is allowed (attempts=4, nextAllowed=now+10s).
	now = now.Add(6 * time.Second)
	if d, err := lt.Reserve(ctx, "t1", "a4", ip2); err != nil || !d.Allowed {
		t.Fatalf("4th attempt after backoff: %+v %v", d, err)
	}
	if err := lt.RecordSuccess(ctx, "t1", "a4", ip2); err != nil {
		t.Fatal(err)
	}
	// Attempts dropped 4->3 (still == threshold=3), so nextAllowed tightened from 10s to 5s!
	if d, err := lt.Reserve(ctx, "t1", "a5", ip2); err != nil || d.Allowed || d.RetryAfter != 5*time.Second {
		t.Fatalf("expected tightened 5s backoff, got %+v err=%v", d, err)
	}

	// 5. Capacity guard on MemoryLoginThrottleStore counters & familiar map.
	bounded := NewMemoryLoginThrottleStore()
	bounded.maxEntries = 3
	if _, err := bounded.Reserve(ctx, "t1", "acc1", "src1", pol, now); err != nil {
		t.Fatal(err)
	}
	// Now counters has 3 entries (as, src, acc). Another distinct user fails closed.
	if _, err := bounded.Reserve(ctx, "t1", "acc2", "src2", pol, now); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("expected ErrBackendUnavailable when counters full, got %v", err)
	}
	// Familiar map evicts earliest-expiring when full.
	bounded.maxEntries = 2
	_ = bounded.RecordSuccess(ctx, "t1", "acc1", "src1", pol, now)
	_ = bounded.RecordSuccess(ctx, "t1", "acc2", "src2", pol, now.Add(time.Second))
	_ = bounded.RecordSuccess(ctx, "t1", "acc3", "src3", pol, now.Add(2*time.Second))
	if len(bounded.familiar) != 2 {
		t.Fatalf("expected bounded familiar map len 2, got %d", len(bounded.familiar))
	}
}

func FuzzRateLimitAllowAndLoginThrottle(f *testing.F) {
	f.Add("GET /v1/books", "tenant-1", "alice@example.com", "203.0.113.1", int64(5), int64(1), int64(60))
	f.Add("POST /v1/a:b{c}", "_global", "bob:1", "2001:db8::1", int64(100), int64(2), int64(1))
	f.Add("", "", "user", "127.0.0.1", int64(math.MaxInt64), int64(math.MaxInt64/2), int64(10))

	f.Fuzz(func(t *testing.T, endpoint, tenantID, account, source string, limit, cost, winSec int64) {
		if limit <= 0 || cost <= 0 || winSec <= 0 || winSec > 86400 {
			return
		}
		if cost > limit {
			cost = limit
		}
		ctx := context.Background()
		now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
		win := time.Duration(winSec) * time.Second
		ms := NewMemoryStore()

		r := Rule{
			Name:      "fuzz-rule",
			Dimension: DimensionIP,
			Algorithm: FixedWindow,
			Limit:     limit,
			Cost:      cost,
			Window:    win,
		}
		if err := r.Validate(); err != nil {
			t.Fatalf("unexpected rule validate err: %v", err)
		}
		eng, err := NewEngine(ms, []Rule{r}, WithClock(clock.NewFake(now)))
		if err != nil {
			t.Fatal(err)
		}
		dec, err := eng.Allow(ctx, Subject{Endpoint: endpoint, TenantID: tenantID, ClientIP: source})
		if err != nil {
			t.Fatalf("engine Allow error: %v", err)
		}
		if dec.Remaining < 0 {
			t.Fatalf("negative remaining: %+v", dec)
		}
		// Exercise sliding window and token bucket directly without panicking or negative remaining.
		if _, err := ms.AllowSlidingWindow(ctx, "sw:"+tenantID+":"+source, limit, cost, win, now); err != nil {
			t.Fatalf("sliding window error: %v", err)
		}
		if _, err := ms.AllowTokenBucket(ctx, "tb:"+tenantID+":"+source, limit, limit, cost, win, now); err != nil {
			t.Fatalf("token bucket error: %v", err)
		}
		// Exercise login throttler reserve + record success cleanly.
		lt, err := NewLoginThrottler(NewMemoryLoginThrottleStore(), DefaultLoginThrottlePolicy(), WithLoginClock(clock.NewFake(now)))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = lt.Reserve(ctx, tenantID, account, source)
		_ = lt.RecordSuccess(ctx, tenantID, account, source)
	})
}
