package journeys_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestUC_JRN_06_OperationsBrokerOutageDrainAndGracefulShutdown(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		if env.Engine == ucharness.MySQL {
			t.Skip("UC-ENV: JRN-06 targets SQLite and PostgreSQL")
		}
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
		)

		clk := ucharness.NewSentinelClock()
		dReg, _ := distributed.NewRegistry(distributed.Schema{Type: "ops.ping", Version: 1})
		pol := outbox.Policy{
			Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: time.Millisecond, RetryMax: 5 * time.Millisecond, MaxAttempts: 5,
		}
		evStore, _ := eventsdb.NewStore(env.DB, env.Dialect, pol, eventsdb.WithClock(clk))
		pub, _ := outbox.NewPublisher(dReg, evStore)
		res := &eventsdb.Resource{Base: env.Resource, Publisher: pub}
		iso := uow.ReadCommitted
		if env.Engine == ucharness.SQLite {
			iso = uow.Serializable
		}
		mgr, _ := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
		})
		actors := ucharness.NewActors(t, env)
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		ctx := actors.AsUser(t, "t-alpha", "alice")

		broker := ucharness.NewRecordingBroker()
		worker, _ := outbox.NewWorker(evStore, broker, pol, "ops-worker", func(context.Context, distributed.Envelope) error { return nil })

		tp := sdktrace.NewTracerProvider()
		defer func() { _ = tp.Shutdown(context.Background()) }()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader()))
		defer func() { _ = mp.Shutdown(context.Background()) }()
		var logBuf stringsBuilder
		tel, _ := observability.New(tp, mp, &logBuf, "ops")

		obxTbl := env.Observer.Table("pangolin_events", "outbox")

		t.Run("happy-broker-outage-accumulates-then-recovery-drains-and-workgroup-drains", func(t *testing.T) {
			// 1. Stage 3 outbox events while broker is offline (BrokerNack).
			broker.SetMode(ucharness.BrokerNack)
			for i := 0; i < 3; i++ {
				_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
					return pub.ForProducer("ops").PublishJSON(work, "ops.ping", 1, map[string]int{"i": i})
				})
			}
			for i := 0; i < 3; i++ {
				_, _ = worker.Dispatch(context.Background())
			}
			if env.Observer.Count(t, obxTbl, "state='sent'") != 0 {
				t.Fatal("broker nack unexpectedly marked events sent")
			}
			alert := tel.Queue(context.Background(), "outbox", 3, 0, time.Second, 3, time.Minute)
			if !alert {
				t.Fatal("expected QUEUE_PRESSURE alert when pending == limit")
			}

			// 2. Broker recovers -> drain all 3 pending events to sent!
			broker.SetMode(ucharness.BrokerAck)
			clk.Advance(time.Second)
			for i := 0; i < 10; i++ {
				sent, err := worker.Dispatch(context.Background())
				if err != nil {
					t.Fatalf("recovery Dispatch %d: %v", i, err)
				}
				if !sent {
					break
				}
			}
			if env.Observer.Count(t, obxTbl, "state='sent'") != 3 {
				t.Fatalf("expected 3 sent events after recovery, got %d", env.Observer.Count(t, obxTbl, "state='sent'"))
			}

			// 3. In-flight WorkGroup operation + Health readiness flip + Drain!
			wg := runtime.NewWorkGroup()
			var ready atomic.Bool
			ready.Store(true)
			health := observability.Health{
				Ready:   ready.Load,
				Timeout: time.Second,
				Required: []func(context.Context) error{
					func(context.Context) error { return env.DB.Ping() },
				},
			}

			opStarted := make(chan struct{})
			releaseOp := make(chan struct{})
			var opDone sync.WaitGroup
			opDone.Add(1)
			go func() {
				defer opDone.Done()
				_, done, err := wg.Enter(context.Background())
				if err != nil {
					return
				}
				close(opStarted)
				<-releaseOp
				done()
			}()
			<-opStarted

			// Shutdown initiated: mark unready (/readyz 503, /livez stays 204), Quiesce, wait for Drain!
			ready.Store(false)
			_ = wg.Quiesce(context.Background())
			recReady := httptest.NewRecorder()
			health.ServeHTTP(recReady, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			recLive := httptest.NewRecorder()
			health.ServeHTTP(recLive, httptest.NewRequest(http.MethodGet, "/livez", nil))
			if recReady.Code != http.StatusServiceUnavailable || recLive.Code != http.StatusNoContent {
				t.Fatalf("during drain: /readyz=%d /livez=%d, want 503/204", recReady.Code, recLive.Code)
			}

			// New admission rejected after Quiesce!
			if _, _, err := wg.Enter(context.Background()); err == nil {
				t.Fatal("expected Enter after Quiesce to fail")
			}

			// Release in-flight op -> Drain completes cleanly!
			close(releaseOp)
			drainCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := wg.Drain(drainCtx); err != nil {
				t.Fatalf("Drain: %v", err)
			}
			opDone.Wait()
		})

		t.Run("negative-drain-times-out-if-inflight-work-never-finishes", func(t *testing.T) {
			wg := runtime.NewWorkGroup()
			_, done, _ := wg.Enter(context.Background())
			defer done()
			_ = wg.Quiesce(context.Background())
			shortCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
			defer cancel()
			if err := wg.Drain(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("timed-out Drain err = %v, want DeadlineExceeded", err)
			}
		})

		t.Run("boundary-zero-pending-outbox-dispatch-returns-false", func(t *testing.T) {
			sent, err := worker.Dispatch(context.Background())
			if err != nil || sent {
				t.Fatalf("idle Dispatch = (%v, %v), want (false, nil)", sent, err)
			}
		})
	})
}

type stringsBuilder struct{ b []byte }

func (s *stringsBuilder) Write(p []byte) (int, error) {
	s.b = append(s.b, p...)
	return len(p), nil
}
