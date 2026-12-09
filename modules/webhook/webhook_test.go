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
