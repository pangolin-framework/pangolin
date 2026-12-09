package webhook_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/webhook"
	whdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestWebhookCoverageEdges(t *testing.T) {
	if err := webhook.RegisterPermissions(nil); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := webhook.NewEventRegistry(webhook.EventDefinition{}); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	reg, _ := webhook.NewEventRegistry(webhook.EventDefinition{Name: "ev.a", Version: "v1"})
	if err := reg.Register(webhook.EventDefinition{Name: "ev.a", Version: "v1"}); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal("duplicate event should fail")
	}
	if oapi := reg.OpenAPIWebhooks(); oapi["ev.a"] == nil {
		t.Fatal("default schema OpenAPI export")
	}

	// SignPayload & VerifySignature error paths.
	if _, err := webhook.SignPayload("badprefix", "id", time.Now(), nil); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := webhook.SignPayload("whsec_short", "id", time.Now(), nil); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	sec, _ := webhook.GenerateSecret()
	now := time.Now().UTC()
	if err := webhook.VerifySignature(sec, nil, nil, 0, now); !errors.Is(err, webhook.ErrInvalidSignature) {
		t.Fatal(err)
	}
	h := make(http.Header)
	if err := webhook.VerifySignature(sec, h, nil, 0, now); !errors.Is(err, webhook.ErrInvalidSignature) {
		t.Fatal(err)
	}
	h.Set(webhook.HeaderWebhookID, "m1")
	h.Set(webhook.HeaderWebhookTimestamp, "notanint")
	h.Set(webhook.HeaderWebhookSignature, "v1,abc")
	if err := webhook.VerifySignature(sec, h, nil, 0, now); !errors.Is(err, webhook.ErrInvalidSignature) {
		t.Fatal(err)
	}
	h.Set(webhook.HeaderWebhookTimestamp, "1700000000")
	if err := webhook.VerifySignature(sec, h, nil, time.Minute, time.Unix(1700000000, 0).UTC()); !errors.Is(err, webhook.ErrInvalidSignature) {
		t.Fatal(err)
	}
	if err := webhook.VerifySignature("bad", h, nil, time.Minute, time.Unix(1700000000, 0).UTC()); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}

	// IsBlockedIP & ValidateTargetURL edges.
	if webhook.IsBlockedIP(netip.MustParseAddr("93.184.216.34")) {
		t.Fatal("public IP should not be blocked")
	}
	if !webhook.IsBlockedIP(netip.MustParseAddr("100.64.0.1")) {
		t.Fatal("CGNAT IP should be blocked")
	}
	if !webhook.IsBlockedIP(netip.MustParseAddr("198.18.0.1")) {
		t.Fatal("benchmark IP should be blocked")
	}
	if err := webhook.ValidateTargetURL("://bad", false, false); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if err := webhook.ValidateTargetURL("ftp://example.com/h", false, false); !errors.Is(err, webhook.ErrSSRFBlocked) {
		t.Fatal(err)
	}

	// Redirect block on SSRF client.
	ssrfCli := webhook.NewSSRFProtectedClient(0, false)
	if err := ssrfCli.CheckRedirect(nil, nil); !errors.Is(err, webhook.ErrRedirectBlocked) {
		t.Fatal(err)
	}

	// Service defaults, validation errors, inactive subscription delivery -> dead.
	pol := webhook.DefaultDeliveryPolicy()
	if pol.MaxAttempts != 5 {
		t.Fatal("DefaultDeliveryPolicy")
	}
	if _, err := webhook.NewService(nil, nil, pol); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}

	res, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "whcov.db"), MaxOpen: 2})
	defer res.Pool().Close()
	d := res.Dialect()
	r, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wh": whdb.MigrationsFor(d.Engine)}), 4700006, 5000000)
	ctx := context.Background()
	_ = r.Apply(ctx, []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}})
	st, _ := whdb.NewStore(res.Pool(), d)

	svc, _ := webhook.NewService(reg, st, webhook.DeliveryPolicy{}, webhook.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(nil)), Header: make(http.Header)}, nil
		}),
	}))
	if svc.Store() != st {
		t.Fatal("Store() mismatch")
	}
	tCtx := tenantCtx(t, "t1")
	if _, _, err := svc.CreateSubscription(ctx, "https://hooks.example.com/a", []string{"ev.a"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := svc.CreateSubscription(tCtx, "https://hooks.example.com/a", nil); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := svc.CreateSubscription(tCtx, "https://hooks.example.com/a", []string{"unknown"}); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := svc.RotateSecret(ctx, "id", time.Hour); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := svc.RotateSecret(tCtx, "", 0); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := svc.RotateSecret(tCtx, "missing", time.Hour); !errors.Is(err, webhook.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.Publish(ctx, "ev.a", json.RawMessage(`{}`)); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Publish(tCtx, "ev.a", json.RawMessage(`{bad`)); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.Publish(tCtx, "unknown", json.RawMessage(`{}`)); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.DeliverDue(nil, 10); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := svc.PruneExpiredDeliveries(nil); !errors.Is(err, webhook.ErrInvalid) {
		t.Fatal(err)
	}

	// Delivery for a deleted/inactive subscription marks Dead.
	sub, _, _ := svc.CreateSubscription(tCtx, "https://hooks.example.com/a", []string{"ev.a"})
	_, _ = svc.Publish(tCtx, "ev.a", json.RawMessage(`{}`))
	// Delete only the subscription row directly (leave pending delivery) to exercise inactive/missing sub path.
	_, _ = res.Pool().ExecContext(ctx, "DELETE FROM pangolin_webhook_subscriptions WHERE id = ?", sub.ID)
	if rep, err := svc.DeliverDue(ctx, 0); err != nil || rep.Dead != 1 {
		t.Fatalf("expected Dead=1 for deleted sub, got %+v %v", rep, err)
	}

	// Multiple registered events exercises List() sorting; failing encryptor exercises seal/open error branches.
	_ = reg.Register(webhook.EventDefinition{Name: "ev.b", Version: "v1"})
	if len(reg.List()) != 2 {
		t.Fatal("expected 2 sorted events")
	}
	boom := errors.New("enc fail")
	svcEncErr, _ := webhook.NewService(reg, st, pol, webhook.WithEncryptor(failingEncryptor{err: boom}))
	if _, _, err := svcEncErr.CreateSubscription(tCtx, "https://hooks.example.com/a", []string{"ev.a"}); !errors.Is(err, boom) {
		t.Fatalf("expected encrypt error on Create, got %v", err)
	}
	sub2, _, _ := svc.CreateSubscription(tCtx, "https://hooks.example.com/a", []string{"ev.a"})
	if _, _, err := svcEncErr.RotateSecret(tCtx, sub2.ID, time.Hour); !errors.Is(err, boom) {
		t.Fatalf("expected encrypt error on Rotate, got %v", err)
	}
	// Publish & DeliverDue with failing decryptor hits openSecret error + retry branch.
	_, _ = svc.Publish(tCtx, "ev.a", json.RawMessage(`{}`))
	if rep, err := svcEncErr.DeliverDue(ctx, 10); err != nil || rep.Retried != 1 {
		t.Fatalf("expected retry on decrypt failure, got %+v %v", rep, err)
	}
	// Successful delivery after prior failure resets ConsecutiveFailures to 0!
	sub2.ConsecutiveFailures = 1
	_ = st.UpdateSubscription(ctx, sub2)
	_, _ = svc.Publish(tCtx, "ev.a", json.RawMessage(`{}`))
	if rep, err := svc.DeliverDue(ctx, 10); err != nil || rep.Succeeded < 1 {
		t.Fatalf("expected recovery delivery, got %+v %v", rep, err)
	}
	// Closed DB errors on Store calls.
	_ = res.Pool().Close()
	if _, _, err := svc.CreateSubscription(tCtx, "https://hooks.example.com/a", []string{"ev.a"}); err == nil {
		t.Fatal("expected DB error")
	}
	if _, _, err := svc.RotateSecret(tCtx, sub2.ID, time.Hour); err == nil {
		t.Fatal("expected DB error")
	}
	if _, err := svc.Publish(tCtx, "ev.a", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected DB error")
	}
	if _, err := svc.DeliverDue(ctx, 10); err == nil {
		t.Fatal("expected DB error")
	}
}

type anyScopeStub struct{}

func (anyScopeStub) Kinds() []string { return []string{"tenant", "org.organization"} }
func (anyScopeStub) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (anyScopeStub) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func scopeCtx(t *testing.T, tid, kind, id string) context.Context {
	t.Helper()
	r, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
	}, anyScopeStub{})
	ctx, err := r.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: kind, ID: id})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type transientErrStore struct {
	webhook.Store
	getErr error
}

func (t transientErrStore) GetSubscription(context.Context, string, string, string, string) (webhook.Subscription, bool, error) {
	return webhook.Subscription{}, false, t.getErr
}

func TestWebhookHardeningSSRFScopesLeaseAndConcurrency(t *testing.T) {
	// 1. Extended SSRF blocked CIDRs + trailing-dot bypass prevention.
	blockedIPs := []string{
		"0.0.0.0", "0.1.2.3",
		"100.64.0.1", "192.0.0.1", "198.18.0.1",
		"240.0.0.1", "255.255.255.255",
		"64:ff9b::192.0.2.1", "64:ff9b:1::1",
		"100::1", "2001::1", "2002:c000:0201::1",
		"::192.0.2.1", "fec0::1",
	}
	for _, ipStr := range blockedIPs {
		if !webhook.IsBlockedIP(netip.MustParseAddr(ipStr)) {
			t.Fatalf("expected IsBlockedIP(%s) == true", ipStr)
		}
	}
	for _, badURL := range []string{
		"https://localhost./hook",
		"https://sub.localhost../hook",
		"https://metadata.internal./hook",
		"https://0.0.0.1/hook",
		"https://[64:ff9b::7f00:1]/hook",
		"https://[2002:7f00:0001::]/hook",
		"https://[fe80::1%25eth0]/hook",
		"https://.../hook",
	} {
		if err := webhook.ValidateTargetURL(badURL, false, false); err == nil {
			t.Fatalf("expected SSRF/invalid rejection for %q", badURL)
		}
	}

	// 2. Cross-scope isolation inside the SAME tenant (org-a vs org-b).
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "wh_hard.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"wh": whdb.MigrationsFor(d.Engine)}), 4700006, 5000000)
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "wh", Directory: "wh"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := whdb.NewStore(res.Pool(), d)
	reg, _ := webhook.NewEventRegistry(webhook.EventDefinition{Name: "ev.1", Version: "v1"})

	var deliverCount atomic.Int32
	var clockMu sync.Mutex
	curNow := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	getClock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		v := curNow
		curNow = curNow.Add(time.Millisecond)
		return v
	}
	failHTTP := atomic.Bool{}
	var onAttempt func()
	svc, _ := webhook.NewService(reg, st, webhook.DeliveryPolicy{
		MaxAttempts:             50, // tests backoff shift cap > 30
		BaseBackoff:             time.Second,
		MaxBackoff:              time.Minute,
		CircuitBreakerThreshold: 100,
	}, webhook.WithClock(clock.Func(getClock)), webhook.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			deliverCount.Add(1)
			if onAttempt != nil {
				onAttempt()
			}
			code := http.StatusOK
			if failHTTP.Load() {
				code = http.StatusInternalServerError
			}
			return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(nil)), Header: make(http.Header)}, nil
		}),
	}))

	orgA := scopeCtx(t, "t1", "org.organization", "org-a")
	orgB := scopeCtx(t, "t1", "org.organization", "org-b")
	subA, _, err := svc.CreateSubscription(orgA, "https://hooks.example.com/a", []string{"ev.1"})
	if err != nil {
		t.Fatal(err)
	}
	// orgB in same tenant t1 MUST NOT rotate or publish to orgA's subscription!
	if _, _, err := svc.RotateSecret(orgB, subA.ID, time.Hour); !errors.Is(err, webhook.ErrNotFound) {
		t.Fatalf("cross-scope RotateSecret expected ErrNotFound, got %v", err)
	}
	if n, err := svc.Publish(orgB, "ev.1", json.RawMessage(`{}`)); err != nil || n != 0 {
		t.Fatalf("cross-scope Publish leaked to orgA: n=%d err=%v", n, err)
	}

	// 3. Concurrent RotateSecret during failing DeliverDue MUST NOT lose the newly rotated secret!
	failHTTP.Store(true)
	if n, err := svc.Publish(orgA, "ev.1", json.RawMessage(`{"x":1}`)); err != nil || n != 1 {
		t.Fatalf("Publish orgA: %d %v", n, err)
	}
	var rotatedPrimary string
	onAttempt = func() {
		// Simulate RotateSecret occurring mid-delivery before DeliverDue updates failure count!
		rotSub, _, rerr := svc.RotateSecret(orgA, subA.ID, time.Hour)
		if rerr == nil {
			rotatedPrimary = rotSub.PrimarySecret
		}
		onAttempt = nil
	}
	rep, err := svc.DeliverDue(context.Background(), 10)
	if err != nil || rep.Retried != 1 {
		t.Fatalf("DeliverDue failed: %+v %v", rep, err)
	}
	gotSub, ok, err := st.GetSubscription(context.Background(), "t1", "org.organization", "org-a", subA.ID)
	if err != nil || !ok || gotSub.PrimarySecret != rotatedPrimary || gotSub.ConsecutiveFailures != 1 {
		t.Fatalf("RotateSecret was clobbered by DeliverDue! got=%+v wantPrimary=%q", gotSub, rotatedPrimary)
	}

	// 4. Backoff shift cap when del.Attempts > 35 never overflows!
	_, _ = res.Pool().ExecContext(context.Background(), "UPDATE pangolin_webhook_deliveries SET attempts = 40, next_attempt_at = ? WHERE subscription_id = ?",
		time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano), subA.ID)
	repCap, err := svc.DeliverDue(context.Background(), 10)
	if err != nil || repCap.Retried != 1 {
		t.Fatalf("high-attempt backoff cap failed: %+v %v", repCap, err)
	}

	// 5. Transient GetSubscription error retries instead of marking DeliveryDead!
	transSvc, _ := webhook.NewService(reg, transientErrStore{Store: st, getErr: errors.New("temp db hiccup")}, webhook.DefaultDeliveryPolicy())
	_, _ = res.Pool().ExecContext(context.Background(), "UPDATE pangolin_webhook_deliveries SET next_attempt_at = ?, lease_token = '', lease_until = NULL WHERE subscription_id = ?",
		time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano), subA.ID)
	repTrans, err := transSvc.DeliverDue(context.Background(), 10)
	if err != nil || repTrans.Retried != 1 || repTrans.Dead != 0 {
		t.Fatalf("transient GetSubscription err should retry not kill: %+v %v", repTrans, err)
	}

	// 6. Barrier concurrency: two workers running DeliverDue simultaneously NEVER double-deliver!
	failHTTP.Store(false)
	deliverCount.Store(0)
	_, _ = res.Pool().ExecContext(context.Background(), "DELETE FROM pangolin_webhook_deliveries")
	if _, err := svc.Publish(orgA, "ev.1", json.RawMessage(`{"once":true}`)); err != nil {
		t.Fatal(err)
	}
	clockMu.Lock()
	curNow = curNow.Add(5 * time.Second)
	clockMu.Unlock()
	start := make(chan struct{})
	var wg sync.WaitGroup
	var totalSucceeded atomic.Int32
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, _ := svc.DeliverDue(context.Background(), 10)
			totalSucceeded.Add(int32(r.Succeeded))
		}()
	}
	close(start)
	wg.Wait()
	if deliverCount.Load() != 1 || totalSucceeded.Load() != 1 {
		t.Fatalf("concurrent DeliverDue double-delivered! httpCalls=%d succeeded=%d", deliverCount.Load(), totalSucceeded.Load())
	}
}

func FuzzValidateTargetURLAndSSRF(f *testing.F) {
	f.Add("https://hooks.example.com/v1", false, false)
	f.Add("https://localhost./hook", false, false)
	f.Add("https://127.0.0.1/hook", false, false)
	f.Add("https://[64:ff9b::127.0.0.1]/hook", false, false)
	f.Add("https://[::ffff:169.254.169.254]/latest", false, false)
	f.Add("http://0.0.0.0/hook", true, false)
	f.Add("https://user:pass@hooks.example.com/v1", false, true)
	f.Add("ftp://hooks.example.com/v1", true, true)

	f.Fuzz(func(t *testing.T, rawURL string, allowHTTP, allowPrivate bool) {
		err := webhook.ValidateTargetURL(rawURL, allowHTTP, allowPrivate)
		if err == nil && !allowPrivate {
			// Verify no blocked literal IP or trailing-dot localhost slipped through.
			if u, perr := http.NewRequest(http.MethodPost, rawURL, nil); perr == nil && u.URL != nil {
				host := u.URL.Hostname()
				if ip, iperr := netip.ParseAddr(host); iperr == nil && webhook.IsBlockedIP(ip) {
					t.Fatalf("SSRF bypass: %q parsed blocked IP %s", rawURL, ip)
				}
			}
		}
	})
}

type failingEncryptor struct{ err error }

func (f failingEncryptor) Encrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return nil, f.err
}
func (f failingEncryptor) Decrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return nil, f.err
}
