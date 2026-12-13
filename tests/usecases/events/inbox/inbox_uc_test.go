package inbox_test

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
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupInbox(t *testing.T, env *ucharness.Env, storeOpts ...eventsdb.StoreOption) (uow.UnitOfWorkManager, *eventsdb.Store, *distributed.Registry, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.EventsMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	reg, err := distributed.NewRegistry(distributed.Schema{Type: "order.paid", Version: 1})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	store, err := eventsdb.NewStore(env.WorkerDB, env.Dialect, outbox.Policy{
		Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 20 * time.Millisecond, RetryMax: 200 * time.Millisecond, MaxAttempts: 3,
	}, storeOpts...)
	if err != nil {
		t.Fatalf("eventsdb.NewStore: %v", err)
	}
	return env.NewWorkerUOW(), store, reg, ucharness.NewActors(t, env)
}

func makeEnvelope(ctx context.Context, id, producer string, payload map[string]any) distributed.Envelope {
	e, err := distributed.NewEnvelope(ctx, producer, "order.paid", 1, payload,
		distributed.WithEventID(id),
		distributed.WithCorrelationID("corr-"+id),
		distributed.WithCausationID("cause-"+id),
	)
	if err != nil {
		panic(err)
	}
	return e
}

func TestUC_IBX_01_PersistBeforeACKAndNoACKOnDBFailure(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		_, store, reg, actors := setupInbox(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		inTbl := env.Observer.Table("pangolin_events", "inbox")

		t.Run("happy-valid-event-persisted-before-ack", func(t *testing.T) {
			rcv, err := inbox.NewReceiver(store, reg, "billing-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
				return e.Producer, nil
			}, func(context.Context, error) {})
			if err != nil {
				t.Fatalf("NewReceiver: %v", err)
			}
			ev := makeEnvelope(ctx, "ibx-01-ok", "orders-svc", map[string]any{"total": 10})
			var persistedAtAck int64
			var ackCount atomic.Int64
			err = rcv.Receive(context.Background(), ev, func(context.Context) error {
				persistedAtAck = env.Observer.Count(t, inTbl, "event_id='ibx-01-ok'")
				ackCount.Add(1)
				return nil
			})
			if err != nil || ackCount.Load() != 1 || persistedAtAck != 1 {
				t.Fatalf("Receive err=%v ack=%d persistedAtAck=%d", err, ackCount.Load(), persistedAtAck)
			}
		})

		t.Run("negative-db-failure-prevents-ack", func(t *testing.T) {
			failStore := &failingPersistInboxStore{err: errors.New("db-down")}
			rcv, _ := inbox.NewReceiver(failStore, reg, "billing-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
				return e.Producer, nil
			}, func(context.Context, error) {})
			var ackCount atomic.Int64
			ev := makeEnvelope(ctx, "ibx-01-fail", "orders-svc", map[string]any{"total": 10})
			err := rcv.Receive(context.Background(), ev, func(context.Context) error {
				ackCount.Add(1)
				return nil
			})
			if err == nil || ackCount.Load() != 0 {
				t.Fatalf("expected error and ack=0 on DB failure, got err=%v ack=%d", err, ackCount.Load())
			}
		})

		t.Run("boundary-invalid-schema-rejected-before-ack", func(t *testing.T) {
			rcv, _ := inbox.NewReceiver(store, reg, "billing-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
				return e.Producer, nil
			}, func(context.Context, error) {})
			var ackCount atomic.Int64
			bad := makeEnvelope(ctx, "ibx-01-bad-schema", "orders-svc", map[string]any{"total": 10})
			bad.SchemaVersion = 99
			err := rcv.Receive(context.Background(), bad, func(context.Context) error {
				ackCount.Add(1)
				return nil
			})
			if !errors.Is(err, distributed.ErrSchemaUnsupported) || ackCount.Load() != 0 {
				t.Fatalf("err=%v ack=%d, want ErrSchemaUnsupported and ack=0", err, ackCount.Load())
			}
		})
	})
}

type failingPersistInboxStore struct{ err error }

func (f *failingPersistInboxStore) Persist(context.Context, string, distributed.Envelope, []byte, string) error {
	return f.err
}
func (f *failingPersistInboxStore) Candidate(context.Context, string) (*inbox.Candidate, error) {
	return nil, nil
}
func (f *failingPersistInboxStore) Lock(context.Context, inbox.Candidate) (bool, error) {
	return false, nil
}
func (f *failingPersistInboxStore) Processed(context.Context, inbox.Candidate) error { return nil }
func (f *failingPersistInboxStore) Retry(context.Context, inbox.Candidate, int, time.Duration) error {
	return nil
}

func TestUC_IBX_02_DeduplicationAndContentConflictQuarantine(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		_, store, reg, actors := setupInbox(t, env)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		inTbl := env.Observer.Table("pangolin_events", "inbox")

		var alerts atomic.Int64
		rcv, err := inbox.NewReceiver(store, reg, "billing-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
			return e.Producer, nil
		}, func(context.Context, error) {
			alerts.Add(1)
		})
		if err != nil {
			t.Fatalf("NewReceiver: %v", err)
		}

		ev1 := makeEnvelope(ctx, "Inv-1", "orders-svc", map[string]any{"amount": 100})
		if err := rcv.Receive(context.Background(), ev1, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("first Receive: %v", err)
		}

		t.Run("happy-identical-duplicate-acked-without-duplicate-row", func(t *testing.T) {
			var ackCount atomic.Int64
			if err := rcv.Receive(context.Background(), ev1, func(context.Context) error {
				ackCount.Add(1)
				return nil
			}); err != nil || ackCount.Load() != 1 {
				t.Fatalf("duplicate Receive err=%v ack=%d", err, ackCount.Load())
			}
			if cnt := env.Observer.Count(t, inTbl, "event_id='Inv-1'"); cnt != 1 {
				t.Fatalf("expected 1 row, got %d", cnt)
			}
		})

		t.Run("negative-same-id-different-content-returns-ErrContentConflict-and-quarantines", func(t *testing.T) {
			evConflict := makeEnvelope(ctx, "Inv-1", "orders-svc", map[string]any{"amount": 999})
			var ackCount atomic.Int64
			err := rcv.Receive(context.Background(), evConflict, func(context.Context) error {
				ackCount.Add(1)
				return nil
			})
			if !errors.Is(err, inbox.ErrContentConflict) {
				t.Fatalf("conflict err = %v, want ErrContentConflict", err)
			}
			if ackCount.Load() != 0 {
				t.Fatalf("conflicting delivery must NOT be acked (ack=%d)", ackCount.Load())
			}
			if alerts.Load() == 0 {
				t.Fatal("expected alert callback on content conflict")
			}
			// Original event row must NOT be overwritten (remains pending with original payload).
			var state, envelopeJSON string
			if err := env.Observer.Row(fmt.Sprintf("SELECT state, envelope FROM %s WHERE event_id='Inv-1' AND consumer_group='billing-grp'", inTbl)).Scan(&state, &envelopeJSON); err != nil {
				t.Fatalf("Observer scan original row: %v", err)
			}
			if state != "pending" {
				t.Fatalf("original row state = %q, want pending", state)
			}
		})

		t.Run("boundary-different-consumer-group-receives-same-event-independently", func(t *testing.T) {
			rcv2, _ := inbox.NewReceiver(store, reg, "analytics-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
				return e.Producer, nil
			}, func(context.Context, error) {})
			if err := rcv2.Receive(context.Background(), ev1, func(context.Context) error { return nil }); err != nil {
				t.Fatalf("second group Receive: %v", err)
			}
			if cnt := env.Observer.Count(t, inTbl, "event_id='Inv-1'"); cnt != 2 {
				t.Fatalf("expected 2 rows across 2 consumer groups, got %d", cnt)
			}
		})
	})
}

func TestUC_IBX_03_RowLockSameTxAndCrashBeforeCommitRunsOnce(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewSentinelClock()
		mgr, store, reg, actors := setupInbox(t, env, eventsdb.WithClock(clk))
		ctx := actors.AsUser(t, "t-alpha", "alice")
		seqStore := sequence.NewStore(env.Dialect)
		seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
		inTbl := env.Observer.Table("pangolin_events", "inbox")

		rcv, _ := inbox.NewReceiver(store, reg, "fulfill-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
			return e.Producer, nil
		}, func(context.Context, error) {})
		ev := makeEnvelope(ctx, "ibx-03-ev", "orders-svc", map[string]any{"item": "book"})
		if err := rcv.Receive(context.Background(), ev, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("Receive: %v", err)
		}

		bindFn := func(_ context.Context, c inbox.Candidate) (context.Context, error) {
			return actors.TryAsPrincipal(context.Background(), c.Envelope.TenantID, scope.PrincipalRef{ID: "worker", Kind: "service"}, scope.ScopeRef{
				TenantID: c.Envelope.TenantID, Kind: c.Envelope.ScopeKind, ID: c.Envelope.ScopeID,
			})
		}
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "worker", Kind: "service"}, 1)

		var attempt atomic.Int64
		w, err := inbox.NewWorker(store, mgr, "fulfill-grp", bindFn, func(work context.Context, _ distributed.Envelope) error {
			n := attempt.Add(1)
			if _, err := seqStore.Next(work, "ibx-03-biz", "2026"); err != nil {
				return err
			}
			if n == 1 {
				// Simulate crash/failure before commit on first attempt!
				return errors.New("crash-before-commit")
			}
			return nil
		}, 3, 10*time.Millisecond)
		if err != nil {
			t.Fatalf("NewWorker: %v", err)
		}

		t.Run("negative-crash-before-commit-rolls-back-business-and-keeps-pending", func(t *testing.T) {
			processed, err := w.Process(context.Background())
			if processed || err == nil {
				t.Fatalf("first Process = (%v, %v), want (false, error)", processed, err)
			}
			if env.Observer.Count(t, seqTbl, "name='ibx-03-biz'") != 0 {
				t.Fatal("crashed attempt left business sequence row")
			}
		})

		t.Run("happy-reprocess-commits-business-and-processed-atomically-once", func(t *testing.T) {
			clk.Advance(time.Second)
			processed, err := w.Process(context.Background())
			if err != nil || !processed {
				t.Fatalf("second Process = (%v, %v), want (true, nil)", processed, err)
			}
			var val int64
			_ = env.Observer.Row(fmt.Sprintf("SELECT value FROM %s WHERE name='ibx-03-biz'", seqTbl)).Scan(&val)
			if val != 1 {
				t.Fatalf("business seq value = %d, want 1", val)
			}
			if cnt := env.Observer.Count(t, inTbl, "event_id='ibx-03-ev' AND state='processed'"); cnt != 1 {
				t.Fatalf("expected state='processed', got %d", cnt)
			}
		})

		t.Run("boundary-no-remaining-work-returns-false-nil", func(t *testing.T) {
			processed, err := w.Process(context.Background())
			if err != nil || processed {
				t.Fatalf("idle Process = (%v, %v), want (false, nil)", processed, err)
			}
		})
	})
}

func TestUC_IBX_04_VerifyRejectsUntrustedProducer(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ibx_04")
	_, store, reg, actors := setupInbox(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	inTbl := env.Observer.Table("pangolin_events", "inbox")

	rcv, _ := inbox.NewReceiver(store, reg, "sec-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
		if e.Producer != "trusted-orders" {
			return "", scope.ErrDenied
		}
		return "trusted-orders", nil
	}, func(context.Context, error) {})

	t.Run("negative-untrusted-producer-rejected-no-persist-no-ack", func(t *testing.T) {
		var acked atomic.Bool
		ev := makeEnvelope(ctx, "ibx-04-rogue", "rogue-producer", map[string]any{"x": 1})
		err := rcv.Receive(context.Background(), ev, func(context.Context) error {
			acked.Store(true)
			return nil
		})
		if !errors.Is(err, scope.ErrDenied) || acked.Load() {
			t.Fatalf("err=%v acked=%v, want ErrDenied and false", err, acked.Load())
		}
		if env.Observer.Count(t, inTbl, "event_id='ibx-04-rogue'") != 0 {
			t.Fatal("untrusted producer event persisted")
		}
	})

	t.Run("negative-spoofed-verify-returning-different-producer-rejected", func(t *testing.T) {
		rcvMismatch, _ := inbox.NewReceiver(store, reg, "sec-grp", func(_ context.Context, _ distributed.Envelope) (string, error) {
			return "different-authenticated-producer", nil
		}, func(context.Context, error) {})
		ev := makeEnvelope(ctx, "ibx-04-spoof", "claimed-producer", map[string]any{"x": 1})
		if err := rcvMismatch.Receive(context.Background(), ev, func(context.Context) error { return nil }); err == nil {
			t.Fatal("expected producer mismatch between envelope and verified session to fail")
		}
	})

	t.Run("happy-trusted-matching-producer-accepted", func(t *testing.T) {
		ev := makeEnvelope(ctx, "ibx-04-ok", "trusted-orders", map[string]any{"x": 1})
		if err := rcv.Receive(context.Background(), ev, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("trusted producer Receive failed: %v", err)
		}
	})
}

func TestUC_IBX_06_ServiceReauthorizesScopeAndQuarantinesRevoked(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ibx_06")
	mgr, store, reg, actors := setupInbox(t, env)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	inTbl := env.Observer.Table("pangolin_events", "inbox")
	seqTbl := env.Observer.Table("pangolin_sequence", "sequences")
	seqStore := sequence.NewStore(env.Dialect)

	svcRef := scope.PrincipalRef{ID: "inbox-svc", Kind: "service"}
	actors.GrantTenant(t, "t-alpha", svcRef, 1)

	rcv, _ := inbox.NewReceiver(store, reg, "authz-grp", func(_ context.Context, e distributed.Envelope) (string, error) {
		return e.Producer, nil
	}, func(context.Context, error) {})

	evRevoked := makeEnvelope(ctx, "ibx-06-revoked", "orders-svc", map[string]any{"x": 1})
	evValid := makeEnvelope(ctx, "ibx-06-valid", "orders-svc", map[string]any{"x": 2})
	_ = rcv.Receive(context.Background(), evRevoked, func(context.Context) error { return nil })

	// Revoke service membership before processing evRevoked!
	actors.RevokeTenant(t, "t-alpha", svcRef)

	var handlerCalls atomic.Int64
	w, _ := inbox.NewWorker(store, mgr, "authz-grp", func(_ context.Context, c inbox.Candidate) (context.Context, error) {
		return actors.TryAsPrincipal(context.Background(), c.Envelope.TenantID, svcRef, scope.ScopeRef{
			TenantID: c.Envelope.TenantID, Kind: c.Envelope.ScopeKind, ID: c.Envelope.ScopeID,
		})
	}, func(work context.Context, _ distributed.Envelope) error {
		handlerCalls.Add(1)
		_, err := seqStore.Next(work, "ibx-06-seq", "2026")
		return err
	}, 1, 10*time.Millisecond)

	t.Run("negative-revoked-scope-fails-and-quarantines-without-running-handler", func(t *testing.T) {
		processed, err := w.Process(context.Background())
		if processed || err == nil {
			t.Fatalf("revoked Process = (%v, %v), want error", processed, err)
		}
		if handlerCalls.Load() != 0 || env.Observer.Count(t, seqTbl, "name='ibx-06-seq'") != 0 {
			t.Fatal("handler executed despite revoked scope")
		}
		var state string
		_ = env.Observer.Row(fmt.Sprintf("SELECT state FROM %s WHERE event_id='ibx-06-revoked'", inTbl)).Scan(&state)
		if state != "dead" {
			t.Fatalf("expected state='dead' (quarantined) after maxAttempts=1, got %q", state)
		}
	})

	t.Run("negative-unknown-scope-rejected", func(t *testing.T) {
		evUnknown := evValid
		evUnknown.ID = "ibx-06-unknown-scope"
		evUnknown.TenantID = "t-nonexistent"
		evUnknown.ScopeID = "t-nonexistent"
		_ = rcv.Receive(context.Background(), evUnknown, func(context.Context) error { return nil })
		processed, err := w.Process(context.Background())
		if processed || err == nil {
			t.Fatalf("unknown scope Process = (%v, %v)", processed, err)
		}
	})

	t.Run("happy-regranted-service-processes-valid-event", func(t *testing.T) {
		actors.GrantTenant(t, "t-alpha", svcRef, 2)
		_ = rcv.Receive(context.Background(), evValid, func(context.Context) error { return nil })
		processed, err := w.Process(context.Background())
		if err != nil || !processed || handlerCalls.Load() != 1 {
			t.Fatalf("valid Process = (%v, %v, calls=%d)", processed, err, handlerCalls.Load())
		}
	})
}

func TestUC_IBX_05_ExternalKeyStableAcrossRetriesAndDistinctByOperation(t *testing.T) {
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	ev := makeEnvelope(ctx, "ev-ext-1", "orders-svc", map[string]any{"amount": 100})

	t.Run("happy-identical-event-group-operation-produces-identical-key", func(t *testing.T) {
		k1, err1 := inbox.ExternalKey("billing-grp", ev, "stripe.charge")
		k2, err2 := inbox.ExternalKey("billing-grp", ev, "stripe.charge")
		if err1 != nil || err2 != nil || k1 == "" || k1 != k2 {
			t.Fatalf("ExternalKey unstable: (%q, %v) vs (%q, %v)", k1, err1, k2, err2)
		}
		// Distinct operation or consumer group produces distinct key.
		kOtherOp, _ := inbox.ExternalKey("billing-grp", ev, "stripe.refund")
		kOtherGrp, _ := inbox.ExternalKey("audit-grp", ev, "stripe.charge")
		if k1 == kOtherOp || k1 == kOtherGrp {
			t.Fatalf("ExternalKey collided across operation/group: %q / %q / %q", k1, kOtherOp, kOtherGrp)
		}
	})

	t.Run("negative-empty-group-event-id-or-operation-rejected", func(t *testing.T) {
		if _, err := inbox.ExternalKey("", ev, "stripe.charge"); err == nil {
			t.Fatal("expected empty group to fail")
		}
		if _, err := inbox.ExternalKey("billing-grp", ev, ""); err == nil {
			t.Fatal("expected empty operation to fail")
		}
		noID := ev
		noID.ID = ""
		if _, err := inbox.ExternalKey("billing-grp", noID, "stripe.charge"); err == nil {
			t.Fatal("expected empty event ID to fail")
		}
	})

	t.Run("boundary-different-tenant-same-event-id-yields-distinct-keys", func(t *testing.T) {
		betaEv := makeEnvelope(actors.AsUser(t, "t-beta", "bob"), "ev-ext-1", "orders-svc", map[string]any{"amount": 100})
		kA, _ := inbox.ExternalKey("billing-grp", ev, "charge")
		kB, _ := inbox.ExternalKey("billing-grp", betaEv, "charge")
		if kA == kB {
			t.Fatalf("ExternalKey collided across tenants: %q == %q", kA, kB)
		}
	})
}
