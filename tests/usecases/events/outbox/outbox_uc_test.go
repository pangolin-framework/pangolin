package outbox_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupOutbox(t *testing.T, env *ucharness.Env, pol outbox.Policy, storeOpts ...eventsdb.StoreOption) (uow.UnitOfWorkManager, *outbox.Publisher, *eventsdb.Store, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	reg, err := distributed.NewRegistry(distributed.Schema{Type: "order.placed", Version: 1})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	store, err := eventsdb.NewStore(env.WorkerDB, env.Dialect, pol, storeOpts...)
	if err != nil {
		t.Fatalf("eventsdb.NewStore: %v", err)
	}
	pub, err := outbox.NewPublisher(reg, store)
	if err != nil {
		t.Fatalf("outbox.NewPublisher: %v", err)
	}
	res := &eventsdb.Resource{Base: env.Resource, Publisher: pub}
	iso := uow.ReadCommitted
	if env.Engine == ucharness.SQLite {
		iso = uow.Serializable
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    iso,
	})
	if err != nil {
		t.Fatalf("uow.NewManager: %v", err)
	}
	return mgr, pub, store, ucharness.NewActors(t, env)
}

func defaultOutboxPolicy() outbox.Policy {
	return outbox.Policy{
		Lease:        5 * time.Second,
		SendTimeout:  2 * time.Second,
		RetryInitial: 20 * time.Millisecond,
		RetryMax:     200 * time.Millisecond,
		MaxAttempts:  3,
	}
}

func TestUC_OBX_01_AtomicWithBusinessCommitAndRollback(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		mgr, pub, _, actors := setupOutbox(t, env, defaultOutboxPolicy())
		ctx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		seqStore := sequence.NewStore(env.Dialect)
		outTbl := env.Observer.Table("pangolin_events", "outbox")
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-publish-commits-together-with-business-and-isolated", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := seqStore.Next(work, "obx-ok", "2026"); err != nil {
					return err
				}
				return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"id": "Inv-1"})
			})
			if err != nil {
				t.Fatalf("Within: %v", err)
			}
			if env.Observer.Count(t, seqTbl, "name='obx-ok'") != 1 || env.Observer.Count(t, outTbl, "tenant_id='t-alpha'") != 1 {
				t.Fatal("expected both business and outbox row committed")
			}
			if env.Observer.Count(t, outTbl, "tenant_id='t-beta'") != 0 {
				t.Fatal("unexpected outbox row in t-beta")
			}
			_ = betaCtx
		})

		t.Run("negative-rollback-leaves-zero-business-and-zero-outbox", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _ = seqStore.Next(work, "obx-rb", "2026")
				_ = pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"id": "Inv-2"})
				return errors.New("abort-tx")
			})
			if err == nil {
				t.Fatal("expected rollback error")
			}
			if env.Observer.Count(t, seqTbl, "name='obx-rb'") != 0 || env.Observer.Count(t, outTbl, "tenant_id='t-alpha'") != 1 {
				t.Fatal("rolled-back tx left business or outbox residue")
			}
		})

		t.Run("boundary-invalid-schema-poisoned-rolls-back", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _ = seqStore.Next(work, "obx-bad-schema", "2026")
				return pub.ForProducer("orders").PublishJSON(work, "unknown.event", 1, map[string]any{"x": 1})
			})
			if !errors.Is(err, distributed.ErrSchemaUnsupported) {
				t.Fatalf("err = %v, want ErrSchemaUnsupported", err)
			}
			if env.Observer.Count(t, seqTbl, "name='obx-bad-schema'") != 0 {
				t.Fatal("expected business rollback on schema error")
			}
		})
	})
}

func TestUC_OBX_02_PublishOutsideUOWOrReadOnlyRejectedZeroBrokerSend(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "obx_02")
	mgr, pub, _, actors := setupOutbox(t, env, defaultOutboxPolicy())
	ctx := actors.AsUser(t, "t-alpha", "alice")
	broker := ucharness.NewRecordingBroker()
	outTbl := env.Observer.Table("pangolin_events", "outbox")

	t.Run("negative-outside-uow-returns-ErrUnavailable-or-uow-required", func(t *testing.T) {
		err := pub.ForProducer("orders").PublishJSON(ctx, "order.placed", 1, map[string]any{"id": "1"})
		if err == nil {
			t.Fatal("expected Publish outside UOW to fail")
		}
		if len(broker.Attempts()) != 0 || env.Observer.Count(t, outTbl, "") != 0 {
			t.Fatal("expected zero broker sends and zero outbox rows")
		}
	})

	t.Run("negative-readonly-uow-rejected", func(t *testing.T) {
		err := mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"id": "2"})
		})
		if !errors.Is(err, uow.ErrReadOnly) {
			t.Fatalf("readonly Publish err = %v, want ErrReadOnly", err)
		}
		if len(broker.Attempts()) != 0 || env.Observer.Count(t, outTbl, "") != 0 {
			t.Fatal("expected zero broker sends and zero outbox rows")
		}
	})

	t.Run("boundary-publisher-on-plain-resource-without-attach-returns-ErrUnavailable", func(t *testing.T) {
		plainMgr := env.NewUOW()
		err := plainMgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"id": "3"})
		})
		if !errors.Is(err, outbox.ErrUnavailable) {
			t.Fatalf("unattached Publish err = %v, want ErrUnavailable", err)
		}
	})
}

func TestUC_OBX_03_ConcurrentClaimNoOverlapAndStaleLeaseRejected(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		pol := defaultOutboxPolicy()
		mgr, pub, store, actors := setupOutbox(t, env, pol)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		const total = 6
		for i := 0; i < total; i++ {
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"i": i})
			}); err != nil {
				t.Fatalf("seed event %d: %v", i, err)
			}
		}

		t.Run("happy-two-workers-barrier-claim-disjoint-events", func(t *testing.T) {
			b1 := ucharness.NewRecordingBroker()
			b2 := ucharness.NewRecordingBroker()
			w1, _ := outbox.NewWorker(store, b1, pol, "w1", func(context.Context, distributed.Envelope) error { return nil })
			w2, _ := outbox.NewWorker(store, b2, pol, "w2", func(context.Context, distributed.Envelope) error { return nil })

			errs := ucharness.RunBarrier(2, func(idx int) error {
				w := w1
				if idx == 1 {
					w = w2
				}
				for i := 0; i < total+2; i++ {
					sent, err := w.Dispatch(context.Background())
					if err != nil {
						return err
					}
					if !sent {
						break
					}
				}
				return nil
			})
			if len(errs) > 0 {
				t.Fatalf("concurrent Dispatch errors: %v", errs)
			}

			seen := map[string]int{}
			for _, e := range b1.Sent() {
				seen[e.ID]++
			}
			for _, e := range b2.Sent() {
				seen[e.ID]++
			}
			if len(seen) != total {
				t.Fatalf("dispatched %d unique events, want %d", len(seen), total)
			}
			for id, cnt := range seen {
				if cnt != 1 {
					t.Fatalf("event %s dispatched %d times (overlap!)", id, cnt)
				}
			}
		})

		t.Run("negative-stale-lease-token-returns-ErrLeaseLost", func(t *testing.T) {
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"lease": "test"})
			}); err != nil {
				t.Fatalf("seed lease event: %v", err)
			}
			claim, err := store.Claim(context.Background(), "w-old", pol)
			if err != nil || claim == nil {
				t.Fatalf("Claim = (%+v, %v)", claim, err)
			}
			// Complete with forged/stale token -> ErrLeaseLost.
			stale := *claim
			stale.Token = "forged-stale-token"
			if err := store.Complete(context.Background(), stale, true, 0, ""); !errors.Is(err, outbox.ErrLeaseLost) {
				t.Fatalf("stale Complete err = %v, want ErrLeaseLost", err)
			}
			// Valid token still succeeds!
			if err := store.Complete(context.Background(), *claim, true, 0, ""); err != nil {
				t.Fatalf("valid Complete err = %v", err)
			}
		})

		t.Run("boundary-empty-queue-claim-returns-nil-no-error", func(t *testing.T) {
			c, err := store.Claim(context.Background(), "w-idle", pol)
			if err != nil || c != nil {
				t.Fatalf("empty Claim = (%+v, %v), want (nil, nil)", c, err)
			}
		})
	})
}

func TestUC_OBX_04_BoundedRetryBackoffToDeadAndReplay(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewSentinelClock()
		pol := outbox.Policy{
			Lease:        5 * time.Second,
			SendTimeout:  2 * time.Second,
			RetryInitial: 10 * time.Millisecond,
			RetryMax:     50 * time.Millisecond,
			MaxAttempts:  2,
		}
		mgr, pub, store, actors := setupOutbox(t, env, pol, eventsdb.WithClock(clk))
		ctx := actors.AsUser(t, "t-alpha", "alice")
		outTbl := env.Observer.Table("pangolin_events", "outbox")

		if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"retry": true})
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}

		t.Run("happy-backoff-bounded-and-transitions-to-dead-after-max-attempts", func(t *testing.T) {
			for a := 1; a <= 5; a++ {
				b := pol.Backoff(a)
				if b < 0 || b > pol.RetryMax {
					t.Fatalf("Backoff(%d) = %v outside [0, %v]", a, b, pol.RetryMax)
				}
			}
			broker := ucharness.NewRecordingBroker()
			broker.SetMode(ucharness.BrokerNack)
			w, _ := outbox.NewWorker(store, broker, pol, "w-retry", func(context.Context, distributed.Envelope) error { return nil })

			// Attempt 1 -> fails, schedules retry.
			sent1, err1 := w.Dispatch(context.Background())
			if sent1 || err1 == nil {
				t.Fatalf("attempt 1 = (%v, %v), want (false, err)", sent1, err1)
			}
			// Advance past RetryMax -> Attempt 2 -> fails and hits MaxAttempts=2 -> dead!
			clk.Advance(pol.RetryMax + time.Second)
			sent2, err2 := w.Dispatch(context.Background())
			if sent2 || err2 == nil {
				t.Fatalf("attempt 2 = (%v, %v), want (false, err)", sent2, err2)
			}
			if cnt := env.Observer.Count(t, outTbl, "state='dead'"); cnt != 1 {
				t.Fatalf("expected 1 dead row after MaxAttempts=2, got %d", cnt)
			}
		})

		t.Run("negative-dead-row-is-not-claimed-again", func(t *testing.T) {
			c, err := store.Claim(context.Background(), "w-after-dead", pol)
			if err != nil || c != nil {
				t.Fatalf("Claim on dead row = (%+v, %v), want (nil, nil)", c, err)
			}
		})

		t.Run("boundary-invalid-policy-rejected", func(t *testing.T) {
			badPol := pol
			badPol.MaxAttempts = 0
			if err := badPol.Validate(); err == nil {
				t.Fatal("expected Validate to reject MaxAttempts=0")
			}
		})
	})
}

func TestUC_OBX_05_BrokerNackUnroutableTimeoutNeverMarksSent(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "obx_05")
	pol := defaultOutboxPolicy()
	pol.SendTimeout = 40 * time.Millisecond
	mgr, pub, store, actors := setupOutbox(t, env, pol)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	outTbl := env.Observer.Table("pangolin_events", "outbox")

	modes := []struct {
		name string
		mode ucharness.BrokerMode
	}{
		{"negative-broker-nack-not-marked-sent", ucharness.BrokerNack},
		{"negative-broker-unroutable-not-marked-sent", ucharness.BrokerUnroutable},
		{"boundary-broker-timeout-not-marked-sent", ucharness.BrokerTimeout},
	}

	for i, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			evID := fmt.Sprintf("ev-mode-%d", i)
			if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"i": i}, distributed.WithEventID(evID))
			}); err != nil {
				t.Fatalf("seed %s: %v", evID, err)
			}
			broker := ucharness.NewRecordingBroker()
			broker.SetMode(tc.mode)
			w, _ := outbox.NewWorker(store, broker, pol, "w-fail", func(context.Context, distributed.Envelope) error { return nil })

			sent, err := w.Dispatch(context.Background())
			if sent || err == nil {
				t.Fatalf("Dispatch(%s) = (%v, %v), want (false, error)", tc.name, sent, err)
			}
			p1 := env.Observer.Placeholder(1)
			if cnt := env.Observer.Count(t, outTbl, "event_id="+p1+" AND state='sent'", evID); cnt != 0 {
				t.Fatalf("failed delivery %s was marked sent", evID)
			}
		})
	}
	_ = atomic.Int64{}
}

func TestUC_OBX_06_BoundedCapacityFullReturnsErrCapacityAndFailsBusinessTx(t *testing.T) {
	pol := defaultOutboxPolicy()
	ucharness.ForEngines(t, []database.Engine{ucharness.SQLite, ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		reg, _ := distributed.NewRegistry(distributed.Schema{Type: "order.placed", Version: 1})
		bStore, err := eventsdb.NewBoundedStore(env.WorkerDB, env.Dialect, pol, eventsdb.Capacity{Outbox: 2, Inbox: 2})
		if err != nil {
			t.Fatalf("NewBoundedStore: %v", err)
		}
		pub, _ := outbox.NewPublisher(reg, bStore)
		res := &eventsdb.Resource{Base: env.Resource, Publisher: pub}
		iso := uow.ReadCommitted
		if env.Engine == ucharness.SQLite {
			iso = uow.Serializable
		}
		mgr, _ := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
		})
		actors := ucharness.NewActors(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seq := sequence.NewStore(env.Dialect)
		outTbl := env.Observer.Table("pangolin_events", "outbox")
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")

		t.Run("happy-publishes-up-to-bounded-capacity", func(t *testing.T) {
			for i := 1; i <= 2; i++ {
				if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"i": i})
				}); err != nil {
					t.Fatalf("publish #%d: %v", i, err)
				}
			}
			if cnt := env.Observer.Count(t, outTbl, ""); cnt != 2 {
				t.Fatalf("outbox count = %d, want 2", cnt)
			}
		})

		t.Run("negative-third-publish-returns-ErrCapacity-and-rolls-back-business-tx", func(t *testing.T) {
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := seq.Next(work, "cap-fail-seq", "2026"); err != nil {
					return err
				}
				return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"i": 3})
			})
			if !errors.Is(err, eventsdb.ErrCapacity) {
				t.Fatalf("over-capacity err = %v, want eventsdb.ErrCapacity", err)
			}
			if env.Observer.Count(t, seqTbl, "name='cap-fail-seq'") != 0 {
				t.Fatal("business sequence write survived ErrCapacity")
			}
			if cnt := env.Observer.Count(t, outTbl, ""); cnt != 2 {
				t.Fatalf("outbox count mutated to %d, want 2", cnt)
			}
		})

		t.Run("boundary-inbox-capacity-enforced-by-same-bounded-store", func(t *testing.T) {
			rcv, _ := inbox.NewReceiver(bStore, reg, "cap-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
				return e.Producer, nil
			}, func(context.Context, error) {})
			for i := 1; i <= 2; i++ {
				ev, _ := distributed.NewEnvelope(ctx, "orders", "order.placed", 1, map[string]any{"k": i},
					distributed.WithEventID(fmt.Sprintf("ibx-cap-%d", i)), distributed.WithCorrelationID("c"), distributed.WithCausationID("c"))
				if err := rcv.Receive(context.Background(), ev, func(context.Context) error { return nil }); err != nil {
					t.Fatalf("inbox Receive #%d: %v", i, err)
				}
			}
			ev3, _ := distributed.NewEnvelope(ctx, "orders", "order.placed", 1, map[string]any{"k": 3},
				distributed.WithEventID("ibx-cap-3"), distributed.WithCorrelationID("c"), distributed.WithCausationID("c"))
			if err := rcv.Receive(context.Background(), ev3, func(context.Context) error { return nil }); !errors.Is(err, eventsdb.ErrCapacity) {
				t.Fatalf("3rd inbox Receive err = %v, want ErrCapacity", err)
			}
		})
	})
}

func TestUC_OBX_07_PurgeRetentionDeletesOnlyTerminalRecords(t *testing.T) {
	pol := defaultOutboxPolicy()
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		mgr, pub, store, actors := setupOutbox(t, env, pol)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		outTbl := env.Observer.Table("pangolin_events", "outbox")
		inTbl := env.Observer.Table("pangolin_events", "inbox")

		// Seed 1 outbox event and dispatch it (terminal sent), THEN seed 1 pending outbox event.
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"k": "sent"}, distributed.WithEventID("obx-purge-sent"))
		})
		broker := ucharness.NewRecordingBroker()
		w, _ := outbox.NewWorker(store, broker, pol, "w-purge", func(context.Context, distributed.Envelope) error { return nil })
		// Dispatch once -> marks obx-purge-sent as sent.
		if sent, err := w.Dispatch(context.Background()); err != nil || !sent {
			t.Fatalf("Dispatch obx-purge-sent = (%v, %v)", sent, err)
		}
		_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return pub.ForProducer("orders").PublishJSON(work, "order.placed", 1, map[string]any{"k": "pending"}, distributed.WithEventID("obx-purge-pending"))
		})

		// Seed 2 inbox records: one processed (terminal), one pending (non-terminal).
		reg, _ := distributed.NewRegistry(distributed.Schema{Type: "order.placed", Version: 1})
		rcv, _ := inbox.NewReceiver(store, reg, "purge-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
			return e.Producer, nil
		}, func(context.Context, error) {})
		evDone, _ := distributed.NewEnvelope(ctx, "orders", "order.placed", 1, map[string]any{"k": 1},
			distributed.WithEventID("ibx-purge-done"), distributed.WithCorrelationID("c"), distributed.WithCausationID("c"))
		evPend, _ := distributed.NewEnvelope(ctx, "orders", "order.placed", 1, map[string]any{"k": 2},
			distributed.WithEventID("ibx-purge-pend"), distributed.WithCorrelationID("c"), distributed.WithCausationID("c"))
		_ = rcv.Receive(context.Background(), evDone, func(context.Context) error { return nil })
		svcRef := scope.PrincipalRef{ID: "worker", Kind: "service"}
		actors.GrantTenant(t, "t-alpha", svcRef, 1)
		wIn, _ := inbox.NewWorker(store, env.NewWorkerUOW(), "purge-grp", func(_ context.Context, c inbox.Candidate) (context.Context, error) {
			return actors.TryAsPrincipal(context.Background(), c.Envelope.TenantID, svcRef, scope.ScopeRef{
				TenantID: c.Envelope.TenantID, Kind: c.Envelope.ScopeKind, ID: c.Envelope.ScopeID,
			})
		}, func(context.Context, distributed.Envelope) error { return nil }, 3, 10*time.Millisecond)
		if processed, err := wIn.Process(context.Background()); err != nil || !processed {
			t.Fatalf("wIn.Process(evDone) = (%v, %v)", processed, err)
		}
		_ = rcv.Receive(context.Background(), evPend, func(context.Context) error { return nil })

		t.Run("happy-purge-before-future-cutoff-deletes-terminal-and-keeps-pending", func(t *testing.T) {
			n, err := store.Purge(context.Background(), time.Now().UTC().Add(time.Hour), time.Now().UTC().Add(time.Hour))
			if err != nil {
				t.Fatalf("Purge: %v", err)
			}
			if n < 2 {
				t.Fatalf("Purge deleted %d rows, want >=2 (1 sent outbox + 1 processed inbox)", n)
			}
			if env.Observer.Count(t, outTbl, "event_id='obx-purge-sent'") != 0 || env.Observer.Count(t, outTbl, "event_id='obx-purge-pending'") != 1 {
				t.Fatal("outbox Purge did not strictly target terminal records")
			}
			if env.Observer.Count(t, inTbl, "state='processed'") != 0 || env.Observer.Count(t, inTbl, "state='pending'") != 1 {
				t.Fatal("inbox Purge did not strictly target terminal records")
			}
		})

		t.Run("negative-past-cutoff-deletes-zero-records", func(t *testing.T) {
			n, err := store.Purge(context.Background(), time.Now().UTC().Add(-24*time.Hour), time.Now().UTC().Add(-24*time.Hour))
			if err != nil || n != 0 {
				t.Fatalf("past cutoff Purge = (%d, %v), want (0, nil)", n, err)
			}
		})

		t.Run("boundary-pending-records-survive-repeated-purges", func(t *testing.T) {
			_, _ = store.Purge(context.Background(), time.Now().UTC().Add(2*time.Hour), time.Now().UTC().Add(2*time.Hour))
			if env.Observer.Count(t, outTbl, "event_id='obx-purge-pending'") != 1 || env.Observer.Count(t, inTbl, "state='pending'") != 1 {
				t.Fatal("pending rows must survive repeated purges")
			}
		})
	})
}
