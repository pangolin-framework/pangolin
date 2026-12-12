package webhook_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/webhook"
	webhookdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type finalizeFault struct {
	webhook.Store
	fail  bool
	cause error
}

func (s *finalizeFault) FinalizeDelivery(ctx context.Context, p webhook.FinalizeDeliveryParams) (webhook.FinalizeDeliveryResult, error) {
	if s.fail {
		s.fail = false
		return webhook.FinalizeDeliveryResult{}, s.cause
	}
	return s.Store.FinalizeDelivery(ctx, p)
}

func TestUC_WH_11_FinalizeAtomicityLeaseFenceAndExternalRetry(t *testing.T) {
	for _, variant := range []string{"negative-finalize-step-two-failure-rolls-back-both-rows", "boundary-old-lease-cannot-finalize-new-claim", "happy-http-success-db-failure-retries-stable-delivery-id"} {
		t.Run(variant, func(t *testing.T) {
			ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
				ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine), ucharness.ScopeMigration(env.Engine), ucharness.WebhookMigration(env.Engine))
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				actors := ucharness.NewActors(t, env)
				owner := actors.AsUser(t, "t-alpha", "alice")
				// Claim/finalize run as the dispatcher (worker role); the owner
				// subscribes and publishes through the application role UOW.
				store, err := webhookdb.NewStore(env.WorkerDB, env.Dialect)
				if err != nil {
					t.Fatal(err)
				}
				appStore, err := webhookdb.NewStore(env.AppDB, env.Dialect)
				if err != nil {
					t.Fatal(err)
				}
				clk := ucharness.NewDefaultClock()
				pol := webhook.DefaultDeliveryPolicy()
				fault := &finalizeFault{Store: store, cause: errors.New("injected finalize outage")}
				var received []string
				svc, err := webhook.NewService(newEventReg(t), fault, pol, webhook.WithClock(clk), webhook.WithHTTPClient(&http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
					received = append(received, r.Header.Get(webhook.HeaderWebhookID))
					return &http.Response{StatusCode: 200, Body: http.NoBody, Header: make(http.Header)}, nil
				})}))
				if err != nil {
					t.Fatal(err)
				}
				appSvc, err := webhook.NewService(newEventReg(t), appStore, pol, webhook.WithClock(clk))
				if err != nil {
					t.Fatal(err)
				}
				owners := webhookUC{app: appSvc, worker: svc, mgr: env.NewUOW()}
				sub, _, err := owners.CreateSubscription(owner, "https://partner.example.com/hook", []string{"order.paid"})
				if err != nil {
					t.Fatal(err)
				}
				if n, err := owners.Publish(owner, "order.paid", json.RawMessage(`{"order":1}`)); err != nil || n != 1 {
					t.Fatalf("publish=%d %v", n, err)
				}
				deliveries := env.Observer.Table("pangolin_webhook", "deliveries")
				subs := env.Observer.Table("pangolin_webhook", "subscriptions")
				if strings.HasPrefix(variant, "happy-") {
					fault.fail = true
					rep, err := svc.DeliverDue(ctx, 1)
					if !errors.Is(err, fault.cause) || rep.PersistErrors != 1 || rep.Succeeded != 0 || len(received) != 1 {
						t.Fatalf("unconfirmed result=%+v %v received=%v", rep, err, received)
					}
					if env.Observer.Count(t, deliveries, "status='pending' AND attempts=0 AND lease_token<>''") != 1 {
						t.Fatal("failed finalize lost pending lease")
					}
					if rep, err := svc.DeliverDue(ctx, 1); err != nil || rep.Attempted != 0 {
						t.Fatalf("lease bypass=%+v %v", rep, err)
					}
					clk.Advance(31 * time.Second)
					rep, err = svc.DeliverDue(ctx, 1)
					if err != nil || rep.Succeeded != 1 || len(received) != 2 || received[0] == "" || received[0] != received[1] {
						t.Fatalf("retry=%+v %v ids=%v", rep, err, received)
					}
					if env.Observer.Count(t, deliveries, "status='succeeded' AND attempts=1 AND lease_token=''") != 1 {
						t.Fatal("retry not durable")
					}
					return
				}
				claimed, err := store.ClaimDueDeliveries(ctx, clk.Now(), clk.Now().Add(30*time.Second), 1)
				if err != nil || len(claimed) != 1 {
					t.Fatalf("claim=%v %v", claimed, err)
				}
				old := claimed[0]
				current := old
				if strings.HasPrefix(variant, "boundary-") {
					clk.Advance(31 * time.Second)
					claimed, err = store.ClaimDueDeliveries(ctx, clk.Now(), clk.Now().Add(30*time.Second), 1)
					if err != nil || len(claimed) != 1 {
						t.Fatalf("reclaim=%v %v", claimed, err)
					}
					current = claimed[0]
					old.Status = webhook.DeliverySucceeded
					old.Attempts = 1
					if _, err := store.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{Delivery: old, Now: clk.Now(), Outcome: webhook.FinalizeSuccess}); !errors.Is(err, webhook.ErrLeaseLost) {
						t.Fatalf("old lease=%v", err)
					}
				} else {
					env.Observer.Exec(t, "UPDATE "+subs+" SET consecutive_failures=1")
					// A real statement failure occurs after the delivery UPDATE and before the
					// subscription reset; the independent observer must see neither committed.
					var install, remove []string
					switch env.Engine {
					case ucharness.Postgres:
						install = []string{"CREATE FUNCTION uc_wh_fault() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'uc finalize fault'; END $$", "CREATE TRIGGER uc_wh_fault BEFORE UPDATE ON " + subs + " FOR EACH ROW EXECUTE FUNCTION uc_wh_fault()"}
						remove = []string{"DROP TRIGGER uc_wh_fault ON " + subs, "DROP FUNCTION uc_wh_fault()"}
					case ucharness.MySQL:
						install = []string{"CREATE TRIGGER uc_wh_fault BEFORE UPDATE ON " + subs + " FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='uc finalize fault'"}
						remove = []string{"DROP TRIGGER uc_wh_fault"}
					default:
						install = []string{"CREATE TRIGGER uc_wh_fault BEFORE UPDATE ON " + subs + " BEGIN SELECT RAISE(ABORT,'uc finalize fault'); END"}
						remove = []string{"DROP TRIGGER uc_wh_fault"}
					}
					for _, q := range install {
						env.Observer.Exec(t, q)
					}
					next := current
					next.Status = webhook.DeliverySucceeded
					next.Attempts = 1
					if _, err := store.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{Delivery: next, Now: clk.Now(), Outcome: webhook.FinalizeSuccess}); err == nil {
						t.Fatal("statement fault accepted")
					}
					if env.Observer.Count(t, deliveries, "status='pending' AND attempts=0 AND lease_token<>''") != 1 || env.Observer.Count(t, subs, "consecutive_failures=1") != 1 {
						t.Fatal("partial finalize escaped transaction")
					}
					for _, q := range remove {
						env.Observer.Exec(t, q)
					}
				}
				current.Status = webhook.DeliverySucceeded
				current.Attempts = 1
				if _, err := store.FinalizeDelivery(ctx, webhook.FinalizeDeliveryParams{Delivery: current, Now: clk.Now(), Outcome: webhook.FinalizeSuccess}); err != nil {
					t.Fatal(err)
				}
				if env.Observer.Count(t, deliveries, "status='succeeded' AND attempts=1 AND lease_token=''") != 1 || env.Observer.Count(t, subs, "consecutive_failures=0") != 1 {
					t.Fatal("finalize outcome not durable")
				}
				_ = sub
			})
		})
	}
}
