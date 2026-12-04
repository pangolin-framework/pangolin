package webhook_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	whdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/scope"
	"io/fs"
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
	_ = st.DeleteSubscription(ctx, "t1", sub.ID)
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

type failingEncryptor struct{ err error }

func (f failingEncryptor) Encrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return nil, f.err
}
func (f failingEncryptor) Decrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return nil, f.err
}
