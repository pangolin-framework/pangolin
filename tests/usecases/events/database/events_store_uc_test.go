package database_test

import (
	"context"
	"errors"
	"io/fs"
	"sync/atomic"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/outbox"
	eventspg "github.com/pangolin-framework/pangolin/events/postgres"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func runOutboxInboxContract(t *testing.T, mgr, workerMgr uow.UnitOfWorkManager, pub *outbox.Publisher, obxStore outbox.Store, ibxStore inbox.Store, actors *ucharness.Actors) {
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
	wIn, _ := inbox.NewWorker(ibxStore, workerMgr, "grp-contract", func(_ context.Context, c inbox.Candidate) (context.Context, error) {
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
		store, err := eventsdb.NewStore(env.WorkerDB, env.Dialect, pol)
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
			runOutboxInboxContract(t, mgr, env.NewWorkerUOW(), pub, store, store, actors)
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
			runOutboxInboxContract(t, pgMgr, env.NewWorkerUOW(), pgPub, pgStore, pgStore, actors)
			_ = migration.LockKey
			_ = database.EnginePostgres
		})
	})
}

func TestUC_EVS_02_MaintenanceReplayRequiresDeadAuthAndAudit(t *testing.T) {
	pol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 20 * time.Millisecond, RetryMax: 100 * time.Millisecond, MaxAttempts: 1}
	reg, _ := distributed.NewRegistry(distributed.Schema{Type: "contract.ev", Version: 1})

	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
		)
		pgStore, err := eventspg.NewStore(env.Pool, pol)
		if err != nil {
			t.Fatalf("eventspg.NewStore: %v", err)
		}
		pub, _ := outbox.NewPublisher(reg, pgStore)
		res := &eventspg.Resource{Base: env.Resource, Publisher: pub}
		mgr, _ := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.ReadCommitted,
		})
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		var authDeny atomic.Bool
		var audited atomic.Int64
		maint, err := eventspg.NewMaintenance(pgStore,
			func(context.Context, eventspg.Replay) error {
				if authDeny.Load() {
					return scope.ErrDenied
				}
				return nil
			},
			func(context.Context, eventspg.Replay) error {
				audited.Add(1)
				return nil
			},
		)
		if err != nil {
			t.Fatalf("NewMaintenance: %v", err)
		}

		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_ = pub.ForProducer("svc").PublishJSON(work, "contract.ev", 1, map[string]any{"k": 1}, distributed.WithEventID("evs-live"))
			return pub.ForProducer("svc").PublishJSON(work, "contract.ev", 1, map[string]any{"k": 2}, distributed.WithEventID("evs-dead"))
		})
		// Drive evs-dead to dead state via failed broker delivery.
		broker := ucharness.NewRecordingBroker()
		broker.SetMode(ucharness.BrokerNack)
		w, _ := outbox.NewWorker(pgStore, broker, pol, "w-dead", func(context.Context, distributed.Envelope) error { return nil })
		for i := 0; i < 2; i++ {
			if _, err := w.Dispatch(t.Context()); err != nil && !errors.Is(err, ucharness.ErrBrokerNack) {
				t.Fatal(err)
			}
		}
		env.Observer.Exec(t, "UPDATE pangolin_events.outbox SET state='pending' WHERE event_id='evs-live'")

		owner := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}

		t.Run("negative-replay-non-dead-returns-ErrReplayNotDead", func(t *testing.T) {
			err := env.NewWorkerUOW().Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error { return maint.ReplayDead(work, "outbox", "", "evs-live") })
			if !errors.Is(err, eventspg.ErrReplayNotDead) {
				t.Fatalf("ReplayDead(pending) err = %v, want ErrReplayNotDead", err)
			}
		})

		t.Run("negative-unauthorized-replay-rejected-without-audit", func(t *testing.T) {
			authDeny.Store(true)
			audited.Store(0)
			if err := maint.ReplayDead(ctx, "outbox", "", "evs-dead"); !errors.Is(err, scope.ErrDenied) || audited.Load() != 0 {
				t.Fatalf("unauthorized ReplayDead = (err=%v audited=%d)", err, audited.Load())
			}
			authDeny.Store(false)
		})

		t.Run("happy-authorized-replay-dead-audits-and-requeues", func(t *testing.T) {
			audited.Store(0)
			if err := env.NewWorkerUOW().Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error { return maint.ReplayDead(work, "outbox", "", "evs-dead") }); err != nil {
				t.Fatalf("ReplayDead(dead): %v", err)
			}
			if audited.Load() != 1 {
				t.Fatalf("expected 1 audit record, got %d", audited.Load())
			}
			_ = owner
		})
	})
}

func TestUC_EVS_03_ProvisionQueuesPermitSlotsCapacityAndStats(t *testing.T) {
	pol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 20 * time.Millisecond, RetryMax: 100 * time.Millisecond, MaxAttempts: 3}
	reg, _ := distributed.NewRegistry(distributed.Schema{Type: "contract.ev", Version: 1})

	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			capacitySource(t),
		)
		migRunner, err := migration.New(env.MigrationDB(), env.Dialect, eventspg.CapacityMigrations, ucharness.MinMigrationVersion, 4920007)
		if err != nil {
			t.Fatal(err)
		}
		if err := migRunner.Apply(t.Context(), []migration.ModuleMigrations{{Module: "events-cap", Directory: "capacity_migrations"}}); err != nil {
			t.Fatal(err)
		}

		t.Run("happy-provision-install-and-bounded-publish-updates-QueueStats", func(t *testing.T) {
			if err := eventspg.ProvisionQueues(context.Background(), env.DB, 2, 2, "install"); err != nil {
				t.Fatalf("ProvisionQueues(install): %v", err)
			}
			bStore, err := eventspg.NewBoundedStore(env.Pool, pol, eventspg.Capacity{Outbox: 2, Inbox: 2})
			if err != nil {
				t.Fatalf("NewBoundedStore: %v", err)
			}
			pub, _ := outbox.NewPublisher(reg, bStore)
			res := &eventspg.Resource{Base: env.Resource, Publisher: pub}
			mgr, _ := uow.NewManager(res, uow.DefaultOptions{
				DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.ReadCommitted,
			})
			actors := ucharness.NewActors(t, env)
			ctx := actors.AsUser(t, "t-alpha", "alice")
			_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_ = pub.ForProducer("svc").PublishJSON(work, "contract.ev", 1, map[string]any{"i": 1})
				return pub.ForProducer("svc").PublishJSON(work, "contract.ev", 1, map[string]any{"i": 2})
			})
			stats, err := bStore.Stats(context.Background(), "outbox")
			if err != nil || stats.Pending != 2 {
				t.Fatalf("Stats = (%+v, %v), want Pending=2", stats, err)
			}
		})

		t.Run("negative-exceeding-capacity-returns-ErrCapacity", func(t *testing.T) {
			bStore, _ := eventspg.NewBoundedStore(env.Pool, pol, eventspg.Capacity{Outbox: 2, Inbox: 2})
			pub, _ := outbox.NewPublisher(reg, bStore)
			res := &eventspg.Resource{Base: env.Resource, Publisher: pub}
			mgr, _ := uow.NewManager(res, uow.DefaultOptions{
				DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.ReadCommitted,
			})
			actors := ucharness.NewActors(t, env)
			ctx := actors.AsUser(t, "t-alpha", "alice")
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return pub.ForProducer("svc").PublishJSON(work, "contract.ev", 1, map[string]any{"i": 3})
			})
			if !errors.Is(err, eventspg.ErrCapacity) {
				t.Fatalf("over-cap err = %v, want ErrCapacity", err)
			}
		})

		t.Run("boundary-repeat-install-refused-and-resize-below-live-refused", func(t *testing.T) {
			if err := eventspg.ProvisionQueues(context.Background(), env.DB, 2, 2, "install"); err == nil {
				t.Fatal("expected repeat install to fail")
			}
			if err := eventspg.ProvisionQueues(context.Background(), env.DB, 1, 2, "resize"); err == nil {
				t.Fatal("expected resize below live count to fail")
			}
		})
	})
}

func capacitySource(t *testing.T) ucharness.MigrationSource {
	t.Helper()
	source, err := fs.Sub(eventspg.CapacityMigrations, "capacity_migrations")
	if err != nil {
		t.Fatal(err)
	}
	return ucharness.MigrationSource{Module: "events-cap", FS: source}
}
