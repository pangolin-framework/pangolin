package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/outbox"
	eventspg "github.com/pangolin-framework/pangolin/events/postgres"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func runOutboxInboxContract(t *testing.T, mgr uow.UnitOfWorkManager, pub *outbox.Publisher, obxStore outbox.Store, ibxStore inbox.Store, actors *ucharness.Actors) {
	t.Helper()
	ctx := actors.AsUser(t, "t-alpha", "alice")
	svcRef := scope.PrincipalRef{ID: "worker", Kind: "service"}
	actors.GrantTenant(t, "t-alpha", svcRef, 1)

	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		return pub.ForProducer("svc-a").PublishJSON(work, "contract.ev", 1, map[string]any{"k": "v"})
	}); err != nil {
		t.Fatalf("PublishJSON: %v", err)
	}

	broker := ucharness.NewRecordingBroker()
	pol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 20 * time.Millisecond, RetryMax: 100 * time.Millisecond, MaxAttempts: 3}
	wOut, err := outbox.NewWorker(obxStore, broker, pol, "w-contract", func(context.Context, distributed.Envelope) error { return nil })
	if err != nil {
		t.Fatalf("outbox.NewWorker: %v", err)
	}
	sent, err := wOut.Dispatch(context.Background())
	if err != nil || !sent || len(broker.Sent()) != 1 {
		t.Fatalf("Dispatch = (%v, %v, len=%d)", sent, err, len(broker.Sent()))
	}

	reg, _ := distributed.NewRegistry(distributed.Schema{Type: "contract.ev", Version: 1})
	rcv, err := inbox.NewReceiver(ibxStore, reg, "grp-contract", func(_ context.Context, e distributed.Envelope) (string, error) {
		return e.Producer, nil
	}, func(context.Context, error) {})
	if err != nil {
		t.Fatalf("NewReceiver: %v", err)
	}
	if err := rcv.Receive(context.Background(), broker.Sent()[0], func(context.Context) error { return nil }); err != nil {
		t.Fatalf("Receive: %v", err)
	}

	var handled int
	wIn, _ := inbox.NewWorker(ibxStore, mgr, "grp-contract", func(_ context.Context, c inbox.Candidate) (context.Context, error) {
		return actors.TryAsPrincipal(context.Background(), c.Envelope.TenantID, svcRef, scope.ScopeRef{
			TenantID: c.Envelope.TenantID, Kind: c.Envelope.ScopeKind, ID: c.Envelope.ScopeID,
		})
	}, func(context.Context, distributed.Envelope) error {
		handled++
		return nil
	}, 3, 20*time.Millisecond)
	processed, err := wIn.Process(context.Background())
	if err != nil || !processed || handled != 1 {
		t.Fatalf("Process = (%v, %v, handled=%d)", processed, err, handled)
	}
}

func TestUC_EVS_01_OutboxInboxContractParityAcrossDatabaseAndPostgres(t *testing.T) {
	pol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 20 * time.Millisecond, RetryMax: 100 * time.Millisecond, MaxAttempts: 3}
	reg, _ := distributed.NewRegistry(distributed.Schema{Type: "contract.ev", Version: 1})

	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
		)
		store, err := eventsdb.NewStore(env.DB, env.Dialect, pol)
		if err != nil {
			t.Fatalf("eventsdb.NewStore: %v", err)
		}
		pub, _ := outbox.NewPublisher(reg, store)
		res := &eventsdb.Resource{Base: env.Resource, Publisher: pub}
		iso := uow.ReadCommitted
		if env.Engine == ucharness.SQLite {
			iso = uow.Serializable
		}
		mgr, _ := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
		})
		actors := ucharness.NewActors(t, env)

		t.Run("happy-events-database-contract-passes", func(t *testing.T) {
			runOutboxInboxContract(t, mgr, pub, store, store, actors)
		})

		t.Run("negative-duplicate-inbox-delivery-does-not-reprocess", func(t *testing.T) {
			ctx := actors.AsUser(t, "t-alpha", "alice")
			ev, _ := distributed.NewEnvelope(ctx, "svc-a", "contract.ev", 1, map[string]any{"dup": 1},
				distributed.WithEventID("evs-dup"), distributed.WithCorrelationID("c-dup"), distributed.WithCausationID("c-dup"))
			rcv, err := inbox.NewReceiver(store, reg, "grp-dup", func(_ context.Context, e distributed.Envelope) (string, error) {
				return e.Producer, nil
			}, func(context.Context, error) {})
			if err != nil {
				t.Fatalf("NewReceiver: %v", err)
			}
			_ = rcv.Receive(context.Background(), ev, func(context.Context) error { return nil })
			_ = rcv.Receive(context.Background(), ev, func(context.Context) error { return nil })
			tbl := env.Observer.Table("pangolin_events", "inbox")
			if cnt := env.Observer.Count(t, tbl, "event_id='evs-dup' AND consumer_group='grp-dup'"); cnt != 1 {
				t.Fatalf("expected 1 deduplicated row, got %d", cnt)
			}
		})

		t.Run("boundary-postgres-adapter-parity-when-pg", func(t *testing.T) {
			if env.Engine != ucharness.Postgres {
				// On non-PG engines, verify eventsdb.NewStore rejects nil DB fail-closed.
				if _, err := eventsdb.NewStore(nil, env.Dialect, pol); err == nil {
					t.Fatal("expected eventsdb.NewStore(nil) to fail")
				}
				return
			}
			// On Postgres, also run the same contract using events/postgres.Store!
			pgMigFS, _ := eventspg.Migrations.Open(".")
			_ = pgMigFS
			pgStore, err := eventspg.NewStore(env.Pool, pol)
			if err != nil {
				t.Fatalf("eventspg.NewStore: %v", err)
			}
			pgPub, _ := outbox.NewPublisher(reg, pgStore)
			pgRes := &eventspg.Resource{Base: env.Resource, Publisher: pgPub}
			pgMgr, _ := uow.NewManager(pgRes, uow.DefaultOptions{
				DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.ReadCommitted,
			})
			runOutboxInboxContract(t, pgMgr, pgPub, pgStore, pgStore, actors)
			_ = migration.LockKey
			_ = database.EnginePostgres
		})
	})
}
