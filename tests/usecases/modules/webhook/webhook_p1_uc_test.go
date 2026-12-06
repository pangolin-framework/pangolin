package webhook_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_WH_08_PruneExpiredDeliveries(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		pol := webhook.DeliveryPolicy{
			MaxAttempts:             1,
			BaseBackoff:             time.Second,
			MaxBackoff:              10 * time.Second,
			CircuitBreakerThreshold: 10,
			Retention:               time.Hour,
			AllowHTTP:               true,
			AllowPrivateTargets:     true,
		}
		var failNext atomic.Bool
		hc := &http.Client{
			Transport: rtFunc(func(_ *http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				if failNext.Load() {
					rec.WriteHeader(http.StatusInternalServerError)
				} else {
					rec.WriteHeader(http.StatusOK)
				}
				return rec.Result(), nil
			}),
		}
		svc, actors := setupWebhook(t, env, clk, pol, webhook.WithHTTPClient(hc))
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		delTbl := env.Observer.Table("pangolin_webhook", "deliveries")

		if _, _, err := svc.CreateSubscription(alphaCtx, "https://prune.example.com/wh", []string{"order.paid"}); err != nil {
			t.Fatalf("CreateSubscription: %v", err)
		}

		t.Run("happy-prunes-expired-succeeded-and-dead-keeps-recent", func(t *testing.T) {
			// 1 succeeded + 1 dead delivery at t=0
			failNext.Store(false)
			if _, err := svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"n":1}`)); err != nil {
				t.Fatalf("Publish 1: %v", err)
			}
			if rep, err := svc.DeliverDue(context.Background(), 10); err != nil || rep.Succeeded != 1 {
				t.Fatalf("DeliverDue 1 = (%+v, %v)", rep, err)
			}

			failNext.Store(true)
			if _, err := svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"n":2}`)); err != nil {
				t.Fatalf("Publish 2: %v", err)
			}
			if rep, err := svc.DeliverDue(context.Background(), 10); err != nil || rep.Dead != 1 {
				t.Fatalf("DeliverDue 2 = (%+v, %v)", rep, err)
			}

			// Advance past retention (1h), then create 1 recent delivery at t=2h.
			clk.Advance(2 * time.Hour)
			failNext.Store(false)
			if _, err := svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"n":3}`)); err != nil {
				t.Fatalf("Publish 3: %v", err)
			}
			if rep, err := svc.DeliverDue(context.Background(), 10); err != nil || rep.Succeeded != 1 {
				t.Fatalf("DeliverDue 3 = (%+v, %v)", rep, err)
			}

			pruned, err := svc.PruneExpiredDeliveries(context.Background())
			if err != nil || pruned != 2 {
				t.Fatalf("PruneExpiredDeliveries = (%d, %v), want (2, nil)", pruned, err)
			}
			if got := env.Observer.Count(t, delTbl, "tenant_id='t-alpha'"); got != 1 {
				t.Fatalf("remaining deliveries = %d, want 1", got)
			}
		})

		t.Run("negative-nil-context-rejected-and-pending-not-pruned", func(t *testing.T) {
			if _, err := svc.PruneExpiredDeliveries(nil); !errors.Is(err, webhook.ErrInvalid) {
				t.Fatalf("nil ctx PruneExpiredDeliveries err = %v, want ErrInvalid", err)
			}
			// Enqueue a pending delivery (never delivered) and advance far past retention.
			if _, err := svc.Publish(alphaCtx, "order.paid", json.RawMessage(`{"n":"pending"}`)); err != nil {
				t.Fatalf("Publish pending: %v", err)
			}
			clk.Advance(24 * time.Hour)
			// Only the earlier recent completed delivery (at t=2h) is pruned; pending stays!
			pruned, err := svc.PruneExpiredDeliveries(context.Background())
			if err != nil || pruned != 1 {
				t.Fatalf("PruneExpiredDeliveries with pending = (%d, %v), want (1, nil)", pruned, err)
			}
			if got := env.Observer.Count(t, delTbl, "tenant_id='t-alpha' AND status='pending'"); got != 1 {
				t.Fatalf("pending deliveries = %d, want 1", got)
			}
		})

		t.Run("boundary-repeat-prune-and-zero-elapsed-returns-zero", func(t *testing.T) {
			pruned, err := svc.PruneExpiredDeliveries(context.Background())
			if err != nil || pruned != 0 {
				t.Fatalf("repeat PruneExpiredDeliveries = (%d, %v), want (0, nil)", pruned, err)
			}
		})
	})
}

func TestUC_WH_09_OpenAPIWebhooksExport(t *testing.T) {
	t.Run("happy-exports-openapi-31-webhooks-map-with-schemas", func(t *testing.T) {
		reg, err := webhook.NewEventRegistry(
			webhook.EventDefinition{
				Name:        "order.paid",
				Version:     "1",
				Description: "Emitted when an order payment settles",
				PayloadSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"order_id": map[string]any{"type": "string"},
					},
					"required": []string{"order_id"},
				},
			},
		)
		if err != nil {
			t.Fatalf("NewEventRegistry: %v", err)
		}
		oapi := reg.OpenAPIWebhooks()
		raw, err := json.Marshal(oapi)
		if err != nil {
			t.Fatalf("json.Marshal(OpenAPIWebhooks): %v", err)
		}
		var decoded map[string]map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		op, ok := decoded["order.paid"]["post"].(map[string]any)
		if !ok {
			t.Fatalf("missing post operation for order.paid: %+v", decoded)
		}
		if op["summary"] != "order.paid (1)" || op["description"] != "Emitted when an order payment settles" {
			t.Fatalf("unexpected operation metadata: %+v", op)
		}
		reqBody, _ := op["requestBody"].(map[string]any)
		if reqBody["required"] != true {
			t.Fatalf("expected required=true on requestBody: %+v", reqBody)
		}
	})

	t.Run("negative-duplicate-or-empty-event-name-rejected", func(t *testing.T) {
		if _, err := webhook.NewEventRegistry(webhook.EventDefinition{Name: "", Version: "1"}); !errors.Is(err, webhook.ErrInvalid) {
			t.Fatalf("empty event name err = %v, want ErrInvalid", err)
		}
		reg, err := webhook.NewEventRegistry(webhook.EventDefinition{Name: "order.paid", Version: "1"})
		if err != nil {
			t.Fatalf("NewEventRegistry: %v", err)
		}
		if err := reg.Register(webhook.EventDefinition{Name: "order.paid", Version: "1"}); !errors.Is(err, webhook.ErrInvalid) {
			t.Fatalf("duplicate Register err = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-empty-registry-and-nil-payload-schema-default-object", func(t *testing.T) {
		emptyReg, err := webhook.NewEventRegistry()
		if err != nil {
			t.Fatalf("empty NewEventRegistry: %v", err)
		}
		if got := emptyReg.OpenAPIWebhooks(); got == nil || len(got) != 0 {
			t.Fatalf("empty OpenAPIWebhooks = %#v, want empty non-nil map", got)
		}
		if err := emptyReg.Register(webhook.EventDefinition{Name: "ping.sent", Version: "1"}); err != nil {
			t.Fatalf("Register nil schema: %v", err)
		}
		exported := emptyReg.OpenAPIWebhooks()
		post := exported["ping.sent"].(map[string]any)["post"].(map[string]any)
		schema := post["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
		if schema["type"] != "object" {
			t.Fatalf("expected default schema type=object, got %+v", schema)
		}
	})
}
