package ratelimit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	_ "time/tzdata"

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
	}, WithClock(func() time.Time { return now }))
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
	lt, err := NewLoginThrottler(store, policy, WithLoginClock(func() time.Time { return now }))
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
