package webhook_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/webhook"
	whdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	whhttp "github.com/pangolin-framework/pangolin/modules/webhook/http"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubProv struct{}

func (stubProv) Kinds() []string { return []string{"tenant"} }
func (stubProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func tenantCtx(t *testing.T, tid string) context.Context {
	t.Helper()
	r, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
	}, stubProv{})
	ctx, err := r.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type allowAuth struct{}

func (allowAuth) Authorize(context.Context, string) error { return nil }

func TestWebhookSSRFDualSecretRotationBackoffCircuitBreakerAndHTTP(t *testing.T) {
	pb := policy.NewDefinitionBuilder()
	if err := webhook.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}

	// SSRF validation tests (production defaults: HTTPS only, no private/metadata/localhost).
	for _, blocked := range []string{
		"http://example.com/hook",
		"https://127.0.0.1/hook",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.5/hook",
		"https://localhost/hook",
		"https://user:pass@example.com/hook",
	} {
		if err := webhook.ValidateTargetURL(blocked, false, false); !errors.Is(err, webhook.ErrSSRFBlocked) {
			t.Fatalf("expected SSRF block for %q, got %v", blocked, err)
		}
	}
	if err := webhook.ValidateTargetURL("https://hooks.example.com/v1", false, false); err != nil {
		t.Fatalf("valid public https URL rejected: %v", err)
	}

	// Set up SQLite DB with migration 4700006_webhook.sql + KeyRing envelope encryption.
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wh.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"webhook": whdb.MigrationsFor(dialect.Engine),
	}), 4700006, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "webhook", Directory: "webhook"}}); err != nil {
		t.Fatal(err)
	}
	store, err := whdb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	krStore, _ := keyring.NewMemoryStore()
	krMgr, err := keyring.NewManager(krStore)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatal(err)
	}

	reg, err := webhook.NewEventRegistry(webhook.EventDefinition{
		Name:          "order.created",
		Version:       "v1",
		Description:   "Emitted when an order is created.",
		PayloadSchema: map[string]any{"type": "object", "properties": map[string]any{"order_id": map[string]any{"type": "string"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if oapi := reg.OpenAPIWebhooks(); oapi["order.created"] == nil {
		t.Fatalf("expected OpenAPI webhook export, got %+v", oapi)
	}

	// In-process RoundTripper receiver (sandbox/hermetic safe) verifying Standard Webhooks signatures.
	var failMode atomic.Bool
	var lastHeaders http.Header
	var lastBody []byte
	targetURL := "https://hooks.example.com/receiver"
	fakeClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			lastHeaders = r.Header.Clone()
			lastBody, _ = io.ReadAll(r.Body)
			code := http.StatusOK
			if failMode.Load() {
				code = http.StatusInternalServerError
			}
			return &http.Response{
				StatusCode: code,
				Body:       io.NopCloser(bytes.NewReader(nil)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	// Verify dial-time SSRF guard rejects loopback/metadata before opening any socket.
	ssrfClient := webhook.NewSSRFProtectedClient(time.Second, false)
	if _, err := ssrfClient.Get("http://169.254.169.254/latest/meta-data"); !errors.Is(err, webhook.ErrSSRFBlocked) {
		t.Fatalf("expected dial-time ErrSSRFBlocked, got %v", err)
	}

	now := time.Date(2026, 12, 4, 14, 0, 0, 0, time.UTC)
	pol := webhook.DeliveryPolicy{
		MaxAttempts:             3,
		BaseBackoff:             5 * time.Second,
		MaxBackoff:              30 * time.Second,
		CircuitBreakerThreshold: 2,
		Retention:               24 * time.Hour,
	}
	svc, err := webhook.NewService(reg, store, pol,
		webhook.WithEncryptor(enc),
		webhook.WithHTTPClient(fakeClient),
		webhook.WithClock(clock.Func(func() time.Time { return now })),
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenantCtx(t, "t1")

	// Create subscription -> rotate secret -> verify BOTH old and new secrets verify during grace period!
	sub, secret1, err := svc.CreateSubscription(ctx, targetURL, []string{"order.created"})
	if err != nil {
		t.Fatal(err)
	}
	if sub.PrimarySecret == secret1 {
		t.Fatal("stored PrimarySecret must be encrypted, not plaintext")
	}
	_, secret2, err := svc.RotateSecret(ctx, sub.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	n, err := svc.Publish(ctx, "order.created", json.RawMessage(`{"order_id":"ord-1"}`))
	if err != nil || n != 1 {
		t.Fatalf("Publish failed: n=%d err=%v", n, err)
	}
	rep, err := svc.DeliverDue(ctx, 10)
	if err != nil || rep.Succeeded != 1 {
		dels, _ := store.ListSubscriptionDeliveries(ctx, "t1", "tenant", "t1", sub.ID, 5)
		t.Fatalf("DeliverDue failed: %+v err=%v dels=%+v", rep, err, dels)
	}
	// Receiver verifies with BOTH secret1 (secondary during overlap) and secret2 (primary)!
	if err := webhook.VerifySignature(secret1, lastHeaders, lastBody, 5*time.Minute, now); err != nil {
		t.Fatalf("secondary secret verification failed during overlap: %v", err)
	}
	if err := webhook.VerifySignature(secret2, lastHeaders, lastBody, 5*time.Minute, now); err != nil {
		t.Fatalf("primary secret verification failed: %v", err)
	}
	if err := webhook.VerifySignature(secret2, lastHeaders, lastBody, 5*time.Minute, now.Add(10*time.Minute)); !errors.Is(err, webhook.ErrTimestampExpired) {
		t.Fatalf("expected ErrTimestampExpired outside tolerance, got %v", err)
	}

	// Failure -> backoff retry -> circuit breaker opens at threshold 2!
	failMode.Store(true)
	_, _ = svc.Publish(ctx, "order.created", json.RawMessage(`{"order_id":"ord-2"}`))
	rep1, _ := svc.DeliverDue(ctx, 10)
	if rep1.Retried != 1 || rep1.CircuitOpened != 0 {
		t.Fatalf("attempt 1 expected retry: %+v", rep1)
	}
	now = now.Add(6 * time.Second)
	rep2, _ := svc.DeliverDue(ctx, 10)
	if rep2.Dead != 1 || rep2.CircuitOpened != 1 {
		t.Fatalf("attempt 2 expected circuit breaker open + dead: %+v", rep2)
	}
	subAfter, _, _ := store.GetSubscription(ctx, "t1", "tenant", "t1", sub.ID)
	if subAfter.Active || subAfter.DisabledReason != "circuit_breaker" {
		t.Fatalf("expected subscription disabled by circuit_breaker, got %+v", subAfter)
	}

	// Prune deliveries older than retention.
	now = now.Add(48 * time.Hour)
	pruned, err := svc.PruneExpiredDeliveries(ctx)
	if err != nil || pruned != 2 {
		t.Fatalf("expected 2 pruned deliveries, got %d err=%v", pruned, err)
	}

	// HTTP API smoke check.
	h, err := whhttp.NewHandler(svc, allowAuth{})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/webhooks/events", nil).WithContext(ctx))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /webhooks/events: %d", rec.Code)
	}
	recCreate := httptest.NewRecorder()
	h.ServeHTTP(recCreate, httptest.NewRequest(http.MethodPost, "/webhooks/subscriptions", bytes.NewBufferString(`{"target_url":"`+targetURL+`","events":["order.created"]}`)).WithContext(ctx))
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("POST /webhooks/subscriptions: %d %s", recCreate.Code, recCreate.Body.String())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type faultWebhookStore struct {
	*whdb.Store
	getSubErr     error
	updateDelErr  func(del webhook.Delivery, call int) error
	recordSuccErr error
	recordFailErr error
	renewErr      error
	markDeadErr   error
	updateCalls   atomic.Int32
	renewCalls    atomic.Int32
}

func (f *faultWebhookStore) GetSubscription(ctx context.Context, tenantID, scopeKind, scopeID, id string) (webhook.Subscription, bool, error) {
	if f.getSubErr != nil {
		return webhook.Subscription{}, false, f.getSubErr
	}
	return f.Store.GetSubscription(ctx, tenantID, scopeKind, scopeID, id)
}

func (f *faultWebhookStore) UpdateDelivery(ctx context.Context, del webhook.Delivery) error {
	c := int(f.updateCalls.Add(1))
	if f.updateDelErr != nil {
		if err := f.updateDelErr(del, c); err != nil {
			return err
		}
	}
	return f.Store.UpdateDelivery(ctx, del)
}

func (f *faultWebhookStore) RecordDeliverySuccess(ctx context.Context, tenantID, scopeKind, scopeID, subscriptionID string, updatedAt time.Time) error {
	if f.recordSuccErr != nil {
		return f.recordSuccErr
	}
	return f.Store.RecordDeliverySuccess(ctx, tenantID, scopeKind, scopeID, subscriptionID, updatedAt)
}

func (f *faultWebhookStore) RecordDeliveryFailure(ctx context.Context, tenantID, scopeKind, scopeID, subscriptionID string, threshold int, updatedAt time.Time) (bool, bool, error) {
	if f.recordFailErr != nil {
		return false, true, f.recordFailErr
	}
	return f.Store.RecordDeliveryFailure(ctx, tenantID, scopeKind, scopeID, subscriptionID, threshold, updatedAt)
}

func (f *faultWebhookStore) RenewDeliveryLease(ctx context.Context, id, leaseToken string, now, leaseUntil time.Time) error {
	f.renewCalls.Add(1)
	if f.renewErr != nil {
		return f.renewErr
	}
	return f.Store.RenewDeliveryLease(ctx, id, leaseToken, now, leaseUntil)
}

func (f *faultWebhookStore) MarkDeliveryDeadIfPending(ctx context.Context, id string, expectedAttempts int, completedAt time.Time) error {
	if f.markDeadErr != nil {
		return f.markDeadErr
	}
	return f.Store.MarkDeliveryDeadIfPending(ctx, id, expectedAttempts, completedAt)
}

type plainNonLeaseFaultStore struct {
	webhook.Store
	updateSubErr error
}

func (p *plainNonLeaseFaultStore) UpdateSubscription(ctx context.Context, sub webhook.Subscription) error {
	if p.updateSubErr != nil {
		return p.updateSubErr
	}
	return p.Store.UpdateSubscription(ctx, sub)
}

func setupWebhookTestDB(t *testing.T) (*whdb.Store, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wh_r567.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"wh": whdb.MigrationsFor(d.Engine),
	}), 4700006, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}}); err != nil {
		t.Fatal(err)
	}
	st, err := whdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	return st, func() { _ = res.Pool().Close() }
}

func TestWebhookLeaseFencingPersistenceErrorsAndBatchRenewal(t *testing.T) {
	ctx := context.Background()
	sec := "whsec_MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE="
	okClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
	})}
	failClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusInternalServerError, Header: make(http.Header), Body: http.NoBody}, nil
	})}
	pol := webhook.DeliveryPolicy{AllowHTTP: true, AllowPrivateTargets: true, MaxAttempts: 3, CircuitBreakerThreshold: 2}
	evReg, _ := webhook.NewEventRegistry()

	seedSubAndDel := func(t *testing.T, st *whdb.Store, t0 time.Time, subID, delID string, active bool) {
		t.Helper()
		_ = st.CreateSubscription(ctx, webhook.Subscription{
			ID: subID, TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			TargetURL: "http://127.0.0.1:8080/hook", Events: []string{"ev"},
			PrimarySecret: sec, Active: active, CreatedAt: t0, UpdatedAt: t0,
		})
		if err := st.EnqueueDelivery(ctx, webhook.Delivery{
			ID: delID, SubscriptionID: subID, TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			EventName: "ev", Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
			NextAttemptAt: t0, CreatedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. R-06: HTTP 200 + UpdateDelivery DB error -> MUST NOT count Succeeded, MUST return err!
	t.Run("R06_UpdateDeliveryErrorSurfaced", func(t *testing.T) {
		st, cleanup := setupWebhookTestDB(t)
		defer cleanup()
		fk := clock.NewFake(clock.SentinelTime)
		seedSubAndDel(t, st, fk.Now(), "s1", "d1", true)
		fs := &faultWebhookStore{Store: st, updateDelErr: func(webhook.Delivery, int) error { return errors.New("db write fail") }}
		svc, _ := webhook.NewService(evReg, fs, pol, webhook.WithClock(fk), webhook.WithHTTPClient(okClient))
		rep, err := svc.DeliverDue(ctx, 10)
		if err == nil || rep.Succeeded != 0 || rep.PersistErrors != 1 {
			t.Fatalf("got rep=%+v err=%v, want PersistErrors=1 Succeeded=0 err!=nil", rep, err)
		}
		// RecordDeliverySuccess error also surfaced after durable UpdateDelivery.
		fs.updateDelErr = nil
		fs.recordSuccErr = errors.New("sub update fail")
		fk.Advance(time.Minute)
		rep2, err2 := svc.DeliverDue(ctx, 10)
		if err2 == nil || rep2.Succeeded != 1 || rep2.PersistErrors != 1 {
			t.Fatalf("RecordDeliverySuccess fail: rep=%+v err=%v", rep2, err2)
		}
	})

	// 2. R-05 & R-06: Stale lease on HTTP 200 and HTTP 500 -> LeaseLost=1, err=nil, circuit breaker untouched!
	t.Run("R05_LeaseLostOnSuccessAndFailureDoesNotMutateBreaker", func(t *testing.T) {
		st, cleanup := setupWebhookTestDB(t)
		defer cleanup()
		fk := clock.NewFake(clock.SentinelTime)
		seedSubAndDel(t, st, fk.Now(), "s1", "d1", true)
		fs := &faultWebhookStore{Store: st, updateDelErr: func(webhook.Delivery, int) error { return webhook.ErrLeaseLost }}

		svcOK, _ := webhook.NewService(evReg, fs, pol, webhook.WithClock(fk), webhook.WithHTTPClient(okClient))
		rep, err := svcOK.DeliverDue(ctx, 10)
		if err != nil || rep.LeaseLost != 1 || rep.Succeeded != 0 {
			t.Fatalf("lease lost on 200: rep=%+v err=%v", rep, err)
		}

		fk.Advance(time.Minute)
		svcFail, _ := webhook.NewService(evReg, fs, pol, webhook.WithClock(fk), webhook.WithHTTPClient(failClient))
		rep2, err2 := svcFail.DeliverDue(ctx, 10)
		if err2 != nil || rep2.LeaseLost != 1 || rep2.Retried != 0 || rep2.CircuitOpened != 0 {
			t.Fatalf("lease lost on 500: rep=%+v err=%v", rep2, err2)
		}
		sub, _, _ := st.GetSubscription(ctx, "t1", "tenant", "t1", "s1")
		if sub.ConsecutiveFailures != 0 || !sub.Active {
			t.Fatalf("stale worker mutated circuit breaker: %+v", sub)
		}
	})

	// 3. R-06: Failure branches (GetSubscription err, inactive sub, RecordDeliveryFailure err, second UpdateDelivery err, non-lease UpdateSubscription err).
	t.Run("R06_AllFailurePersistenceBranches", func(t *testing.T) {
		st, cleanup := setupWebhookTestDB(t)
		defer cleanup()
		fk := clock.NewFake(clock.SentinelTime)
		seedSubAndDel(t, st, fk.Now(), "s1", "d1", true)

		// GetSubscription error + UpdateDelivery error & ErrLeaseLost.
		fs := &faultWebhookStore{
			Store:        st,
			getSubErr:    errors.New("sub lookup fail"),
			updateDelErr: func(webhook.Delivery, int) error { return errors.New("upd fail") },
		}
		svc, _ := webhook.NewService(evReg, fs, pol, webhook.WithClock(fk), webhook.WithHTTPClient(failClient))
		if rep, err := svc.DeliverDue(ctx, 10); err == nil || rep.PersistErrors != 1 {
			t.Fatalf("getSub+upd fail: rep=%+v err=%v", rep, err)
		}
		fk.Advance(time.Minute)
		fs.updateDelErr = func(webhook.Delivery, int) error { return webhook.ErrLeaseLost }
		if rep, err := svc.DeliverDue(ctx, 10); err != nil || rep.LeaseLost != 1 {
			t.Fatalf("getSub+leaseLost: rep=%+v err=%v", rep, err)
		}

		// Inactive sub + UpdateDelivery error & ErrLeaseLost.
		fk.Advance(time.Minute)
		fs.getSubErr = nil
		sub, _, _ := st.GetSubscription(ctx, "t1", "tenant", "t1", "s1")
		sub.Active = false
		_ = st.UpdateSubscription(ctx, sub)
		fs.updateDelErr = func(webhook.Delivery, int) error { return errors.New("dead upd fail") }
		if rep, err := svc.DeliverDue(ctx, 10); err == nil || rep.PersistErrors != 1 || rep.Dead != 0 {
			t.Fatalf("inactive+upd fail: rep=%+v err=%v", rep, err)
		}
		fk.Advance(time.Minute)
		fs.updateDelErr = func(webhook.Delivery, int) error { return webhook.ErrLeaseLost }
		if rep, err := svc.DeliverDue(ctx, 10); err != nil || rep.LeaseLost != 1 || rep.Dead != 0 {
			t.Fatalf("inactive+leaseLost: rep=%+v err=%v", rep, err)
		}

		// HTTP 500 + UpdateDelivery DB error, then RecordDeliveryFailure DB error, then breaker-dead follow-up UpdateDelivery error.
		fk.Advance(time.Minute)
		sub.Active = true
		sub.ConsecutiveFailures = 1 // threshold is 2 -> next failure trips breaker
		_ = st.UpdateSubscription(ctx, sub)
		fs.updateDelErr = func(webhook.Delivery, int) error { return errors.New("fail upd err") }
		if rep, err := svc.DeliverDue(ctx, 10); err == nil || rep.PersistErrors != 1 {
			t.Fatalf("500+upd fail: rep=%+v err=%v", rep, err)
		}
		fk.Advance(time.Minute)
		fs.updateDelErr = nil
		fs.recordFailErr = errors.New("rec fail err")
		if rep, err := svc.DeliverDue(ctx, 10); err == nil || rep.PersistErrors != 1 {
			t.Fatalf("500+recordFail err: rep=%+v err=%v", rep, err)
		}
		// Breaker-opened conditional dead mark DB error vs ErrLeaseLost (taken over by racing worker).
		fk.Advance(time.Minute)
		fs.recordFailErr = nil
		fs.markDeadErr = errors.New("breaker dead mark fail")
		if rep, err := svc.DeliverDue(ctx, 10); err == nil || rep.CircuitOpened != 1 || rep.PersistErrors != 1 || rep.Retried != 1 {
			t.Fatalf("breaker MarkDeliveryDeadIfPending fail: rep=%+v err=%v", rep, err)
		}
		// If another worker already claimed/completed delivery (ErrLeaseLost), do NOT report persist error or clobber it!
		stRace, cleanupRace := setupWebhookTestDB(t)
		defer cleanupRace()
		seedSubAndDel(t, stRace, fk.Now(), "s-race", "d-race", true)
		subRace, _, _ := stRace.GetSubscription(ctx, "t1", "tenant", "t1", "s-race")
		subRace.ConsecutiveFailures = 1 // threshold is 2 -> 1st attempt trips breaker while Attempts(1) < MaxAttempts(3)
		_ = stRace.UpdateSubscription(ctx, subRace)
		fsRace := &faultWebhookStore{Store: stRace, markDeadErr: webhook.ErrLeaseLost}
		svcRace, _ := webhook.NewService(evReg, fsRace, pol, webhook.WithClock(fk), webhook.WithHTTPClient(failClient))
		if rep, err := svcRace.DeliverDue(ctx, 10); err != nil || rep.CircuitOpened != 1 || rep.PersistErrors != 0 || rep.Retried != 1 || rep.Dead != 0 {
			t.Fatalf("breaker MarkDeliveryDeadIfPending leaseLost: rep=%+v err=%v", rep, err)
		}
		// Successful MarkDeliveryDeadIfPending transitions delivery cleanly to DeliveryDead!
		fk.Advance(time.Minute)
		subRace.Active = true
		subRace.ConsecutiveFailures = 1
		_ = stRace.UpdateSubscription(ctx, subRace)
		fsRace.markDeadErr = nil
		if rep, err := svcRace.DeliverDue(ctx, 10); err != nil || rep.CircuitOpened != 1 || rep.PersistErrors != 0 || rep.Dead != 1 {
			t.Fatalf("breaker MarkDeliveryDeadIfPending ok: rep=%+v err=%v", rep, err)
		}

		// Non-LeaseStore UpdateSubscription errors on success & failure.
		st2, cleanup2 := setupWebhookTestDB(t)
		defer cleanup2()
		seedSubAndDel(t, st2, fk.Now(), "s2", "d2", true)
		sub2, _, _ := st2.GetSubscription(ctx, "t1", "tenant", "t1", "s2")
		sub2.ConsecutiveFailures = 1
		_ = st2.UpdateSubscription(ctx, sub2)
		plain := &plainNonLeaseFaultStore{Store: st2, updateSubErr: errors.New("plain sub err")}
		svcPlainOK, _ := webhook.NewService(evReg, plain, pol, webhook.WithClock(fk), webhook.WithHTTPClient(okClient))
		if rep, err := svcPlainOK.DeliverDue(ctx, 10); err == nil || rep.Succeeded != 1 || rep.PersistErrors != 1 {
			t.Fatalf("plain 200 UpdateSubscription err: rep=%+v err=%v", rep, err)
		}
		seedSubAndDel(t, st2, fk.Now(), "s2", "d3", true)
		sub2.Active = true
		sub2.ConsecutiveFailures = 1
		_ = st2.UpdateSubscription(ctx, sub2)
		svcPlainFail, _ := webhook.NewService(evReg, plain, pol, webhook.WithClock(fk), webhook.WithHTTPClient(failClient))
		if rep, err := svcPlainFail.DeliverDue(ctx, 10); err == nil || rep.PersistErrors != 1 || rep.CircuitOpened != 1 || rep.Dead != 1 {
			t.Fatalf("plain 500 UpdateSubscription err + breaker dead: rep=%+v err=%v", rep, err)
		}
		// Non-lease plain store when second UpdateDelivery to DeliveryDead also fails.
		seedSubAndDel(t, st2, fk.Now(), "s2", "d4", true)
		sub2.Active = true
		sub2.ConsecutiveFailures = 1
		_ = st2.UpdateSubscription(ctx, sub2)
		plainDeadFail := &plainNonLeaseFaultStore{Store: &faultWebhookStore{
			Store: st2,
			updateDelErr: func(_ webhook.Delivery, call int) error {
				if call == 2 {
					return errors.New("plain dead upd err")
				}
				return nil
			},
		}}
		svcPlainDeadFail, _ := webhook.NewService(evReg, plainDeadFail, pol, webhook.WithClock(fk), webhook.WithHTTPClient(failClient))
		if rep, err := svcPlainDeadFail.DeliverDue(ctx, 10); err == nil || rep.PersistErrors != 1 || rep.Retried != 1 {
			t.Fatalf("plain breaker second UpdateDelivery fail: rep=%+v err=%v", rep, err)
		}
	})

	// 4. R-07: Batch lease expiration prevents duplicate send of d2; mid-batch lease renewal extends d2 before sending!
	t.Run("R07_BatchLeaseExpirySkipAndMidBatchRenewal", func(t *testing.T) {
		st, cleanup := setupWebhookTestDB(t)
		defer cleanup()
		fk := clock.NewFake(clock.SentinelTime)
		t0 := fk.Now()
		seedSubAndDel(t, st, t0.Add(-2*time.Second), "s1", "d1", true)
		_ = st.EnqueueDelivery(ctx, webhook.Delivery{
			ID: "d2", SubscriptionID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			EventName: "ev", Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
			NextAttemptAt: t0.Add(-1 * time.Second), CreatedAt: t0,
		})

		firstEntered := make(chan struct{})
		releaseFirst := make(chan struct{})
		var blockedOnce atomic.Bool
		var d2Hits atomic.Int32
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			id := r.Header.Get(webhook.HeaderWebhookID)
			if id == "d1" && blockedOnce.CompareAndSwap(false, true) {
				close(firstEntered)
				<-releaseFirst
			}
			if id == "d2" {
				d2Hits.Add(1)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
		})
		svc, _ := webhook.NewService(evReg, st, pol, webhook.WithClock(fk), webhook.WithHTTPClient(&http.Client{Transport: rt}))

		var wg sync.WaitGroup
		var rep1 webhook.DispatchReport
		wg.Add(1)
		go func() {
			defer wg.Done()
			rep1, _ = svc.DeliverDue(ctx, 50)
		}()
		<-firstEntered
		fk.Advance(35 * time.Second) // exceed 30s batch lease!
		rep2, err2 := svc.DeliverDue(ctx, 50)
		if err2 != nil || rep2.Succeeded != 2 {
			t.Fatalf("worker 2 takeover: rep=%+v err=%v", rep2, err2)
		}
		close(releaseFirst)
		wg.Wait()
		if d2Hits.Load() != 1 || rep1.LeaseLost != 2 || rep1.Succeeded != 0 {
			t.Fatalf("R-07 failed: d2Hits=%d rep1=%+v", d2Hits.Load(), rep1)
		}

		// Mid-batch renewal: delivery 1 takes 20s (<30s lease, <15s remaining) -> RenewDeliveryLease called for d2!
		t1 := fk.Now()
		_ = st.EnqueueDelivery(ctx, webhook.Delivery{
			ID: "d3", SubscriptionID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			EventName: "ev", Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
			NextAttemptAt: t1.Add(-2 * time.Second), CreatedAt: t1,
		})
		_ = st.EnqueueDelivery(ctx, webhook.Delivery{
			ID: "d4", SubscriptionID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
			EventName: "ev", Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
			NextAttemptAt: t1.Add(-1 * time.Second), CreatedAt: t1,
		})
		fs := &faultWebhookStore{Store: st}
		slowRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get(webhook.HeaderWebhookID) == "d3" {
				fk.Advance(20 * time.Second)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
		})
		svcRenew, _ := webhook.NewService(evReg, fs, pol, webhook.WithClock(fk), webhook.WithHTTPClient(&http.Client{Transport: slowRT}))
		repR, errR := svcRenew.DeliverDue(ctx, 50)
		if errR != nil || repR.Succeeded != 2 || fs.renewCalls.Load() != 1 {
			t.Fatalf("mid-batch renewal: rep=%+v err=%v renewCalls=%d", repR, errR, fs.renewCalls.Load())
		}

		// Renewal returning ErrLeaseLost or DB error skips sending d6!
		for _, rerr := range []error{webhook.ErrLeaseLost, errors.New("renew db err")} {
			stR, cleanupR := setupWebhookTestDB(t)
			t2 := fk.Now()
			seedSubAndDel(t, stR, t2.Add(-2*time.Second), "s1", "d5", true)
			_ = stR.EnqueueDelivery(ctx, webhook.Delivery{
				ID: "d6", SubscriptionID: "s1", TenantID: "t1", ScopeKind: "tenant", ScopeID: "t1",
				EventName: "ev", Payload: json.RawMessage(`{}`), Status: webhook.DeliveryPending,
				NextAttemptAt: t2.Add(-1 * time.Second), CreatedAt: t2,
			})
			fsR := &faultWebhookStore{Store: stR, renewErr: rerr}
			slow2 := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get(webhook.HeaderWebhookID) == "d5" {
					fk.Advance(20 * time.Second)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
			})
			svcR2, _ := webhook.NewService(evReg, fsR, pol, webhook.WithClock(fk), webhook.WithHTTPClient(&http.Client{Transport: slow2}))
			repR2, errR2 := svcR2.DeliverDue(ctx, 50)
			cleanupR()
			if errors.Is(rerr, webhook.ErrLeaseLost) {
				if errR2 != nil || repR2.LeaseLost != 1 || repR2.Succeeded != 1 {
					t.Fatalf("renew leaseLost: rep=%+v err=%v", repR2, errR2)
				}
			} else {
				if errR2 == nil || repR2.PersistErrors != 1 || repR2.Succeeded != 1 {
					t.Fatalf("renew db err: rep=%+v err=%v", repR2, errR2)
				}
			}
		}
	})
}
