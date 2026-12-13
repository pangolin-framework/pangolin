package webhook_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	webhookdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	whhttp "github.com/pangolin-framework/pangolin/modules/webhook/http"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newEventReg(t *testing.T) *webhook.EventRegistry {
	t.Helper()
	reg, err := webhook.NewEventRegistry(
		webhook.EventDefinition{Name: "order.paid", Version: "1", Description: "Order paid"},
		webhook.EventDefinition{Name: "order.shipped", Version: "1", Description: "Order shipped"},
	)
	if err != nil {
		t.Fatalf("NewEventRegistry: %v", err)
	}
	return reg
}

// webhookUC mirrors a deployment: the API service runs on the application role
// inside the transport Command path, and the dispatcher service runs on the
// worker role, which alone may claim and finalize deliveries of every tenant.
type webhookUC struct {
	app, worker *webhook.Service
	mgr         uow.UnitOfWorkManager
}

func (w webhookUC) CreateSubscription(ctx context.Context, targetURL string, events []string) (webhook.Subscription, string, error) {
	var (
		sub    webhook.Subscription
		secret string
	)
	err := ucharness.Exec(w.mgr, ctx, func(work context.Context) error {
		var err error
		sub, secret, err = w.app.CreateSubscription(work, targetURL, events)
		return err
	})
	return sub, secret, err
}

func (w webhookUC) RotateSecret(ctx context.Context, id string, grace time.Duration) (webhook.Subscription, string, error) {
	var (
		sub    webhook.Subscription
		secret string
	)
	err := ucharness.Exec(w.mgr, ctx, func(work context.Context) error {
		var err error
		sub, secret, err = w.app.RotateSecret(work, id, grace)
		return err
	})
	return sub, secret, err
}

func (w webhookUC) Publish(ctx context.Context, event string, payload json.RawMessage) (int, error) {
	return ucharness.InCommand(w.mgr, ctx, func(work context.Context) (int, error) { return w.app.Publish(work, event, payload) })
}

func (w webhookUC) DeliverDue(ctx context.Context, limit int) (webhook.DispatchReport, error) {
	return w.worker.DeliverDue(ctx, limit)
}

func (w webhookUC) PruneExpiredDeliveries(ctx context.Context) (int64, error) {
	return w.worker.PruneExpiredDeliveries(ctx)
}

func setupWebhook(t *testing.T, env *ucharness.Env, clk *ucharness.Clock, pol webhook.DeliveryPolicy, opts ...webhook.ServiceOption) (webhookUC, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.WebhookMigration(env.Engine),
	)
	allOpts := append([]webhook.ServiceOption{webhook.WithClock(clk)}, opts...)
	newService := func(db *sql.DB) *webhook.Service {
		st, err := webhookdb.NewStore(db, env.Dialect)
		if err != nil {
			t.Fatalf("webhookdb.NewStore: %v", err)
		}
		svc, err := webhook.NewService(newEventReg(t), st, pol, allOpts...)
		if err != nil {
			t.Fatalf("webhook.NewService: %v", err)
		}
		return svc
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return webhookUC{app: newService(env.AppDB), worker: newService(env.WorkerDB), mgr: env.NewUOW()}, actors
}

func TestUC_WH_01_SubscribeRegisteredEventAndURLValidation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		pol := webhook.DefaultDeliveryPolicy() // AllowHTTP=false, AllowPrivateTargets=false
		svc, actors := setupWebhook(t, env, clk, pol)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		tbl := env.Observer.Table("pangolin_webhook", "subscriptions")

		t.Run("happy-registered-event-https-public-url-creates-subscription", func(t *testing.T) {
			sub, sec, err := svc.CreateSubscription(alphaCtx, "https://hooks.example.com/events", []string{"order.paid"})
			if err != nil || sub.ID == "" || sec == "" {
				t.Fatalf("CreateSubscription = (%+v, %q, %v)", sub, sec, err)
			}
			if env.Observer.Count(t, tbl, "id='"+sub.ID+"'") != 1 {
				t.Fatal("subscription not persisted")
			}
		})

		t.Run("negative-unregistered-event-http-and-private-ip-rejected", func(t *testing.T) {
			if _, _, err := svc.CreateSubscription(alphaCtx, "https://hooks.example.com/events", []string{"unknown.ev"}); !errors.Is(err, webhook.ErrInvalid) {
				t.Fatalf("unregistered event err = %v, want ErrInvalid", err)
			}
			if _, _, err := svc.CreateSubscription(alphaCtx, "http://hooks.example.com/events", []string{"order.paid"}); !errors.Is(err, webhook.ErrSSRFBlocked) {
				t.Fatalf("http URL err = %v, want ErrSSRFBlocked", err)
			}
			if _, _, err := svc.CreateSubscription(alphaCtx, "https://127.0.0.1/hook", []string{"order.paid"}); !errors.Is(err, webhook.ErrSSRFBlocked) && !errors.Is(err, webhook.ErrInvalid) {
				t.Fatalf("private IP URL err = %v", err)
			}
		})

		t.Run("boundary-empty-events-list-rejected", func(t *testing.T) {
			if _, _, err := svc.CreateSubscription(alphaCtx, "https://hooks.example.com/events", nil); !errors.Is(err, webhook.ErrInvalid) {
				t.Fatalf("empty events err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_WH_02_PublishTenantIsolatedAndDeliverDueStandardWebhooksSigned(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		pol := webhook.DefaultDeliveryPolicy()
		pol.AllowHTTP = true
		pol.AllowPrivateTargets = true

		type captured struct {
			url     string
			headers http.Header
			body    []byte
		}
		var mu sync.Mutex
		var got []captured
		hc := &http.Client{
			Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
				b, _ := io.ReadAll(req.Body)
				mu.Lock()
				got = append(got, captured{url: req.URL.String(), headers: req.Header.Clone(), body: b})
				mu.Unlock()
				rec := httptest.NewRecorder()
				rec.WriteHeader(http.StatusOK)
				return rec.Result(), nil
			}),
		}

		svc, actors := setupWebhook(t, env, clk, pol, webhook.WithHTTPClient(hc))
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		_, secAlpha, _ := svc.CreateSubscription(alphaCtx, "https://alpha.example.com/wh", []string{"order.paid"})
		_, _, _ = svc.CreateSubscription(betaCtx, "https://beta.example.com/wh", []string{"order.paid"})

		t.Run("happy-publish-creates-only-alpha-delivery-and-verify-signature-passes", func(t *testing.T) {
			cnt, err := svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"order":"o-1"}`))
			if err != nil || cnt != 1 {
				t.Fatalf("Publish = (%d, %v), want 1", cnt, err)
			}
			rep, err := svc.DeliverDue(context.Background(), 10)
			if err != nil || rep.Succeeded != 1 {
				t.Fatalf("DeliverDue = (%+v, %v)", rep, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(got) != 1 || got[0].url != "https://alpha.example.com/wh" {
				t.Fatalf("delivered to wrong URLs: %+v", got)
			}
			if err := webhook.VerifySignature(secAlpha, got[0].headers, got[0].body, time.Minute, clk.Now()); err != nil {
				t.Fatalf("VerifySignature failed: %v", err)
			}
		})

		t.Run("negative-tampered-body-fails-VerifySignature", func(t *testing.T) {
			mu.Lock()
			hdr := got[0].headers
			mu.Unlock()
			if err := webhook.VerifySignature(secAlpha, hdr, []byte(`{"order":"tampered"}`), time.Minute, clk.Now()); !errors.Is(err, webhook.ErrInvalidSignature) {
				t.Fatalf("tampered VerifySignature err = %v, want ErrInvalidSignature", err)
			}
		})

		t.Run("boundary-publish-unsubscribed-event-creates-zero-deliveries", func(t *testing.T) {
			cnt, err := svc.Publish(alphaCtx, "order.shipped", json.RawMessage(`{"order":"o-1"}`))
			if err != nil || cnt != 0 {
				t.Fatalf("Publish unsubscribed = (%d, %v), want 0", cnt, err)
			}
		})
	})
}

func TestUC_WH_03_RotateSecretDualSignaturesInGraceThenNewOnly(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "wh_03")
	clk := ucharness.NewDefaultClock()
	pol := webhook.DefaultDeliveryPolicy()
	pol.AllowHTTP = true
	pol.AllowPrivateTargets = true

	var lastHdr http.Header
	var lastBody []byte
	hc := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			lastHdr = req.Header.Clone()
			lastBody, _ = io.ReadAll(req.Body)
			rec := httptest.NewRecorder()
			rec.WriteHeader(http.StatusOK)
			return rec.Result(), nil
		}),
	}
	svc, actors := setupWebhook(t, env, clk, pol, webhook.WithHTTPClient(hc))
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	sub, oldSec, _ := svc.CreateSubscription(alphaCtx, "https://rot.example.com/wh", []string{"order.paid"})
	_, newSec, err := svc.RotateSecret(alphaCtx, sub.ID, 5*time.Minute)
	if err != nil || newSec == oldSec {
		t.Fatalf("RotateSecret: (%q, %v)", newSec, err)
	}

	t.Run("happy-during-grace-both-old-and-new-secrets-verify", func(t *testing.T) {
		_, _ = svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"step":1}`))
		_, _ = svc.DeliverDue(context.Background(), 10)
		if err := webhook.VerifySignature(oldSec, lastHdr, lastBody, time.Minute, clk.Now()); err != nil {
			t.Fatalf("old secret failed during grace: %v", err)
		}
		if err := webhook.VerifySignature(newSec, lastHdr, lastBody, time.Minute, clk.Now()); err != nil {
			t.Fatalf("new secret failed during grace: %v", err)
		}
	})

	t.Run("negative-after-grace-old-secret-rejected-only-new-verifies", func(t *testing.T) {
		clk.Advance(6 * time.Minute)
		_, _ = svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"step":2}`))
		_, _ = svc.DeliverDue(context.Background(), 10)
		if err := webhook.VerifySignature(oldSec, lastHdr, lastBody, time.Minute, clk.Now()); !errors.Is(err, webhook.ErrInvalidSignature) {
			t.Fatalf("old secret after grace err = %v, want ErrInvalidSignature", err)
		}
		if err := webhook.VerifySignature(newSec, lastHdr, lastBody, time.Minute, clk.Now()); err != nil {
			t.Fatalf("new secret after grace failed: %v", err)
		}
	})

	t.Run("boundary-expired-timestamp-header-rejected-by-VerifySignature", func(t *testing.T) {
		if err := webhook.VerifySignature(newSec, lastHdr, lastBody, time.Second, clk.Now().Add(time.Minute)); !errors.Is(err, webhook.ErrTimestampExpired) {
			t.Fatalf("expired ts err = %v, want ErrTimestampExpired", err)
		}
	})
}

func TestUC_WH_04_ExponentialBackoffAndCircuitBreakerDisablesSubscription(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "wh_04")
	clk := ucharness.NewDefaultClock()
	pol := webhook.DeliveryPolicy{
		MaxAttempts:             2,
		BaseBackoff:             time.Second,
		MaxBackoff:              10 * time.Second,
		CircuitBreakerThreshold: 2,
		Retention:               time.Hour,
		AllowHTTP:               true,
		AllowPrivateTargets:     true,
	}
	hc := &http.Client{
		Transport: rtFunc(func(_ *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			rec.WriteHeader(http.StatusServiceUnavailable)
			return rec.Result(), nil
		}),
	}
	svc, actors := setupWebhook(t, env, clk, pol, webhook.WithHTTPClient(hc))
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	subsTbl := env.Observer.Table("pangolin_webhook", "subscriptions")

	sub, _, _ := svc.CreateSubscription(alphaCtx, "https://flaky.example.com/wh", []string{"order.paid"})
	_, _ = svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"n":1}`))

	t.Run("happy-retry-with-backoff-then-circuit-breaker-opens-on-threshold", func(t *testing.T) {
		rep1, err := svc.DeliverDue(context.Background(), 10)
		if err != nil || rep1.Retried != 1 {
			t.Fatalf("attempt 1 = (%+v, %v), want Retried=1", rep1, err)
		}
		// Before backoff elapsed, nothing due!
		repEarly, _ := svc.DeliverDue(context.Background(), 10)
		if repEarly.Attempted != 0 {
			t.Fatalf("expected backoff to defer attempt 2, got %+v", repEarly)
		}
		clk.Advance(2 * time.Second)
		rep2, err := svc.DeliverDue(context.Background(), 10)
		if err != nil || rep2.Dead != 1 || rep2.CircuitOpened != 1 {
			t.Fatalf("attempt 2 = (%+v, %v), want Dead=1 CircuitOpened=1", rep2, err)
		}
		if env.Observer.Count(t, subsTbl, "id='"+sub.ID+"' AND active=0") != 1 {
			t.Fatal("expected subscription circuit breaker to set active=0")
		}
	})

	t.Run("negative-disabled-subscription-receives-zero-new-deliveries", func(t *testing.T) {
		cnt, err := svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"n":2}`))
		if err != nil || cnt != 0 {
			t.Fatalf("Publish to circuit-broken sub = (%d, %v), want 0", cnt, err)
		}
	})

	t.Run("boundary-nil-registry-rejected-at-construction", func(t *testing.T) {
		st, _ := webhookdb.NewStore(env.AppDB, env.Dialect)
		if _, err := webhook.NewService(nil, st, pol); !errors.Is(err, webhook.ErrInvalid) {
			t.Fatalf("nil registry err = %v, want ErrInvalid", err)
		}
	})
}

func TestUC_WH_05_SSRFBlockedIPsAndNoRedirectFollowing(t *testing.T) {
	t.Run("negative-loopback-metadata-and-rfc1918-blocked-at-dial-and-check", func(t *testing.T) {
		client := webhook.NewSSRFProtectedClient(time.Second, false)
		for _, target := range []string{
			"https://127.0.0.1/hook",
			"https://169.254.169.254/latest/meta-data",
			"https://10.0.0.5/internal",
			"https://192.168.1.10/admin",
		} {
			req, _ := http.NewRequest(http.MethodPost, target, nil)
			if _, err := client.Do(req); !errors.Is(err, webhook.ErrSSRFBlocked) {
				t.Fatalf("SSRF target %s err = %v, want ErrSSRFBlocked", target, err)
			}
		}
	})

	t.Run("negative-redirect-302-refused-with-ErrRedirectBlocked", func(t *testing.T) {
		client := webhook.NewSSRFProtectedClient(time.Second, true)
		client.Transport = rtFunc(func(_ *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			rec.Header().Set("Location", "http://127.0.0.1/secret")
			rec.WriteHeader(http.StatusFound)
			return rec.Result(), nil
		})
		req, _ := http.NewRequest(http.MethodPost, "https://public.example.com/hook", nil)
		if _, err := client.Do(req); !errors.Is(err, webhook.ErrRedirectBlocked) {
			t.Fatalf("redirect err = %v, want ErrRedirectBlocked", err)
		}
	})

	t.Run("boundary-IsBlockedIP-classifies-private-vs-public-accurately", func(t *testing.T) {
		if err := webhook.ValidateTargetURL("https://hooks.example.com/v1", false, false); err != nil {
			t.Fatalf("valid public URL failed: %v", err)
		}
		if err := webhook.ValidateTargetURL("http://hooks.example.com/v1", false, false); !errors.Is(err, webhook.ErrSSRFBlocked) && !errors.Is(err, webhook.ErrInvalid) {
			t.Fatalf("http without AllowHTTP err = %v", err)
		}
	})
}

func TestUC_WH_06_SecretsEncryptedAtRestViaKeyring(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		rawKey := make([]byte, 32)
		_, _ = rand.Read(rawKey)
		enc, _ := keyring.StaticEncryptor("wh-k1", rawKey)

		pol := webhook.DefaultDeliveryPolicy()
		svc, actors := setupWebhook(t, env, clk, pol, webhook.WithEncryptor(enc))
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		subsTbl := env.Observer.Table("pangolin_webhook", "subscriptions")

		var sub webhook.Subscription
		var rawSec string
		t.Run("happy-db-stores-ciphertext-never-plaintext-and-delivers-with-decrypted-secret", func(t *testing.T) {
			var err error
			sub, rawSec, err = svc.CreateSubscription(alphaCtx, "https://enc.example.com/wh", []string{"order.paid"})
			if err != nil {
				t.Fatalf("CreateSubscription: %v", err)
			}
			var storedPrimary string
			p1 := env.Observer.Placeholder(1)
			if err := env.Observer.Row("SELECT primary_secret FROM "+subsTbl+" WHERE id="+p1, sub.ID).Scan(&storedPrimary); err != nil {
				t.Fatalf("scan primary_secret: %v", err)
			}
			if storedPrimary == rawSec || strings.Contains(storedPrimary, rawSec) {
				t.Fatalf("DB stored plaintext webhook secret: %q", storedPrimary)
			}
		})

		t.Run("negative-json-marshal-omits-PrimarySecret-and-SecondarySecret", func(t *testing.T) {
			b, _ := json.Marshal(sub)
			if strings.Contains(string(b), rawSec) {
				t.Fatal("Subscription JSON serialized PrimarySecret")
			}
		})

		t.Run("boundary-rotated-secondary-secret-also-encrypted-at-rest", func(t *testing.T) {
			_, newSec, err := svc.RotateSecret(alphaCtx, sub.ID, time.Minute)
			if err != nil {
				t.Fatalf("RotateSecret: %v", err)
			}
			var storedSec string
			p1 := env.Observer.Placeholder(1)
			_ = env.Observer.Row("SELECT secondary_secret FROM "+subsTbl+" WHERE id="+p1, sub.ID).Scan(&storedSec)
			if storedSec == "" || strings.Contains(storedSec, rawSec) || strings.Contains(storedSec, newSec) {
				t.Fatalf("secondary_secret leaked plaintext: %q", storedSec)
			}
		})
	})
}

func TestUC_WH_07_TwoConcurrentDispatchersDoNotDoubleDeliver(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		pol := webhook.DefaultDeliveryPolicy()
		pol.AllowHTTP = true
		pol.AllowPrivateTargets = true

		var deliveries atomic.Int64
		var deliveryMu sync.Mutex
		seenIDs := map[string]int{}
		expectedIDs := map[string]bool{}
		hc := &http.Client{
			Transport: rtFunc(func(request *http.Request) (*http.Response, error) {
				deliveries.Add(1)
				deliveryMu.Lock()
				seenIDs[request.Header.Get(webhook.HeaderWebhookID)]++
				deliveryMu.Unlock()
				rec := httptest.NewRecorder()
				rec.WriteHeader(http.StatusOK)
				return rec.Result(), nil
			}),
		}
		svc1, actors := setupWebhook(t, env, clk, pol, webhook.WithHTTPClient(hc))
		st2, err := webhookdb.NewStore(env.WorkerDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		svc2, err := webhook.NewService(newEventReg(t), st2, pol, webhook.WithClock(clk), webhook.WithHTTPClient(hc))
		if err != nil {
			t.Fatal(err)
		}
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")

		if _, _, err := svc1.CreateSubscription(alphaCtx, "https://conc.example.com/wh", []string{"order.paid"}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 6; i++ {
			if n, err := svc1.Publish(alphaCtx, "order.paid", json.RawMessage(`{"i":1}`)); err != nil || n != 1 {
				t.Fatalf("publish count=%d err=%v", n, err)
			}
		}

		rows := env.Observer.Rows(t, "SELECT id FROM "+env.Observer.Table("pangolin_webhook", "deliveries"))
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			expectedIDs[id] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if len(expectedIDs) != 6 {
			t.Fatal("expected six distinct persisted deliveries")
		}
		t.Run("happy-two-dispatchers-via-barrier-deliver-each-exactly-once", func(t *testing.T) {
			var totalSucc atomic.Int64
			errs := ucharness.RunBarrier(2, func(idx int) error {
				s := svc1.worker
				if idx == 1 {
					s = svc2
				}
				rep, err := s.DeliverDue(context.Background(), 10)
				if err != nil {
					return err
				}
				totalSucc.Add(int64(rep.Succeeded))
				return nil
			})
			if len(errs) > 0 || totalSucc.Load() != 6 || deliveries.Load() != 6 {
				t.Fatalf("errs=%v succ=%d httpCalls=%d, want 6/6", errs, totalSucc.Load(), deliveries.Load())
			}
			deliveryMu.Lock()
			defer deliveryMu.Unlock()
			if len(seenIDs) != len(expectedIDs) {
				t.Fatalf("unexpected delivery identities: %v", seenIDs)
			}
			for id := range expectedIDs {
				if seenIDs[id] != 1 {
					t.Fatalf("delivery %s sent %d times", id, seenIDs[id])
				}
			}
		})

		t.Run("negative-no-due-deliveries-returns-zero-attempted", func(t *testing.T) {
			rep, err := svc1.DeliverDue(context.Background(), 10)
			if err != nil || rep.Attempted != 0 {
				t.Fatalf("idle DeliverDue = (%+v, %v)", rep, err)
			}
		})

		t.Run("boundary-zero-limit-deliver-due-handled-safely", func(t *testing.T) {
			rep, err := svc1.DeliverDue(context.Background(), 0)
			if err != nil && !errors.Is(err, webhook.ErrInvalid) {
				t.Fatalf("DeliverDue(0) unexpected err = %v", err)
			}
			_ = rep
		})
	})
}

func TestUC_WH_10_HTTPManagementPermissionsAndScopeIsolation(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "wh_10")
	clk := ucharness.NewDefaultClock()
	svc, actors := setupWebhook(t, env, clk, webhook.DefaultDeliveryPolicy())

	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(webhook.RegisterPermissions))
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}

	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	betaCtx := actors.AsUser(t, "t-beta", "bob")
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: webhook.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: webhook.PermissionRead, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "bob", Kind: "user"}), Permission: webhook.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "bob", Kind: "user"}), Permission: webhook.PermissionRead, Decision: policy.Allow})

	h, err := whhttp.NewHandler(svc.app, authz)
	if err != nil {
		t.Fatalf("whhttp.NewHandler: %v", err)
	}

	call := func(ctx context.Context, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	var subID string
	t.Run("happy-alpha-creates-and-lists-subscriptions-isolated-from-beta", func(t *testing.T) {
		recCreate := call(alphaCtx, http.MethodPost, "/webhooks/subscriptions", `{"target_url":"https://a.example.com/wh","events":["order.paid"]}`)
		if recCreate.Code != http.StatusCreated {
			t.Fatalf("create sub=%d (%s)", recCreate.Code, recCreate.Body.String())
		}
		var out struct {
			Subscription webhook.Subscription `json:"subscription"`
		}
		_ = json.Unmarshal(recCreate.Body.Bytes(), &out)
		subID = out.Subscription.ID

		recListBeta := call(betaCtx, http.MethodGet, "/webhooks/subscriptions", "")
		if recListBeta.Code != http.StatusOK || strings.Contains(recListBeta.Body.String(), "a.example.com") {
			t.Fatalf("beta leaked alpha sub: %d (%s)", recListBeta.Code, recListBeta.Body.String())
		}
	})

	t.Run("negative-beta-cannot-delete-alpha-sub-and-unauthorized-gets-403", func(t *testing.T) {
		recDel := call(betaCtx, http.MethodDelete, "/webhooks/subscriptions/"+subID, "")
		if recDel.Code != http.StatusNotFound && recDel.Code != http.StatusNoContent {
			t.Fatalf("beta delete alpha sub=%d", recDel.Code)
		}
		// Alpha's subscription MUST still exist intact!
		recAlpha := call(alphaCtx, http.MethodGet, "/webhooks/subscriptions", "")
		if !strings.Contains(recAlpha.Body.String(), subID) {
			t.Fatalf("beta delete affected alpha sub: %s", recAlpha.Body.String())
		}
		noPerm := actors.AsUser(t, "t-alpha", "charlie")
		if rec := call(noPerm, http.MethodGet, "/webhooks/subscriptions", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("noPerm GET=%d, want 403", rec.Code)
		}
	})

	t.Run("boundary-invalid-json-returns-400", func(t *testing.T) {
		if rec := call(alphaCtx, http.MethodPost, "/webhooks/subscriptions", "{bad"); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad JSON=%d, want 400", rec.Code)
		}
	})
}
