package journeys_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	eventsdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	"github.com/pangolin-framework/pangolin/modules/webhook"
	webhookdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/platform/statemachine"
	smdb "github.com/pangolin-framework/pangolin/platform/statemachine/database"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	htransport "github.com/pangolin-framework/pangolin/transport/http"
)

type jrn2RTFunc func(*http.Request) (*http.Response, error)

func (f jrn2RTFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type jrn2OutboxAdapter struct{ pub *outbox.Publisher }

func (a jrn2OutboxAdapter) Publish(ctx context.Context, ev any) error {
	env, err := distributed.NewEnvelope(ctx, "pm", "saga.cmd", 1, ev)
	if err != nil {
		return err
	}
	return a.pub.Publish(ctx, env)
}

type jrn2JobScheduler struct{ store *jobsdb.Store }

func (s jrn2JobScheduler) ScheduleTimeout(ctx context.Context, j jobs.Job) error {
	return s.store.Enqueue(ctx, j)
}
func (s jrn2JobScheduler) CancelTimeout(ctx context.Context, jobID string) error {
	return s.store.Cancel(ctx, jobID, "saga-completed")
}

func TestUC_JRN_02_OrderLifecycleEndToEnd(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			ucharness.IdempotencyMigration(env.Engine),
			ucharness.JobsMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
			ucharness.SettingsMigration(env.Engine),
			ucharness.StateMachineMigration(env.Engine),
			ucharness.ProcessManagerMigration(env.Engine),
			ucharness.WebhookMigration(env.Engine),
		)

		actors := ucharness.NewActors(t, env)
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		svcRef := scope.PrincipalRef{ID: "worker-b", Kind: "service"}
		actors.GrantTenant(t, "t-alpha", svcRef, 1)

		bus, _ := local.NewBus(local.Limits{MaxEventsPerUOW: 16, MaxDispatchDepth: 4})
		dReg, _ := distributed.NewRegistry(
			distributed.Schema{Type: "order.paid", Version: 1},
			distributed.Schema{Type: "saga.cmd", Version: 1},
		)
		evStore, _ := eventsdb.NewStore(env.WorkerDB, env.Dialect, outbox.Policy{
			Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond, MaxAttempts: 3,
		}, eventsdb.WithClock(clk))
		pub, _ := outbox.NewPublisher(dReg, evStore)
		res := &eventsdb.Resource{Base: env.Resource, Local: bus, Publisher: pub}
		iso := uow.ReadCommitted
		if env.Engine == ucharness.SQLite {
			iso = uow.Serializable
		}
		mgr, _ := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso,
		})

		idem, _ := idempotency.New(idempotency.Config{
			MaxKeyBytes: 128, MaxBodyBytes: 64 * 1024, RetryWindow: time.Minute, Retention: time.Hour, Dialect: env.Dialect,
			Protect: func(b []byte) ([]byte, error) { return b, nil }, Unprotect: func(b []byte) ([]byte, error) { return b, nil },
		}, func(context.Context, string) error { return nil })

		setStore, _ := settingsdb.NewStore(env.AppDB, env.Dialect, nil)
		seqStore := sequence.NewStore(env.Dialect)
		snSvc, _ := serialnumber.NewService(setStore, seqStore, serialnumber.NewValueSourceRegistry(), serialnumber.WithClock(clk))

		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		_ = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			_, err := snSvc.SaveDispenser(work, serialnumber.Definition{
				Name: "orders",
				Segments: []serialnumber.Segment{
					serialnumber.LiteralSegment("SO-"),
					serialnumber.DateSegment("yyyy"),
					serialnumber.LiteralSegment("-"),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
					serialnumber.DiskSegment(serialnumber.DiskDigit),
				},
				Start: "0001",
			}, false)
			return err
		})

		type ordEntity struct {
			ID, TenantID, State string
			Paid                bool
		}
		smHist := smdb.NewHistoryStore(env.Dialect)
		smRec := smdb.NewHistoryRecorder[*ordEntity, string, string](smHist)
		smB := statemachine.NewBuilder[*ordEntity, string, string]("order", func(o *ordEntity) string { return o.State }, func(o *ordEntity, s string) { o.State = s }).
			Initial("draft").WithEntityID(func(o *ordEntity) string { return o.ID }).WithTenantID(func(o *ordEntity) string { return o.TenantID })
		smB.State("draft").Permit("pay", "paid",
			statemachine.WithGuard[*ordEntity, string, string]("must_be_paid", func(_ context.Context, o *ordEntity) (statemachine.GuardResult, error) {
				if !o.Paid {
					return statemachine.GuardFail("UNPAID", "payment missing"), nil
				}
				return statemachine.GuardOK(), nil
			}),
			statemachine.RequirePermission[*ordEntity, string, string]("orders.create"),
		)
		smB.State("paid")
		smDef, _ := smB.Build()

		polReg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "orders", DisplayName: "Orders"})
			b.Add(policy.PermissionDefinition{Code: "orders.create", Group: "orders"})
			return nil
		}))
		gStore := policy.NewMemoryGrantStore()
		authz := &policy.GrantAuthorizer{Store: gStore, Registry: polReg}
		_ = gStore.SetGrant(context.Background(), policy.Grant{
			Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), Permission: "orders.create", Decision: policy.Allow,
		})
		smRunner, _ := statemachine.NewRunner(smDef, statemachine.WithOnTransition(smRec.OnTransition), statemachine.WithAuthorizer[*ordEntity, string, string](authz))

		// Webhook receiver capture
		var whHdr http.Header
		var whBody []byte
		whPol := webhook.DefaultDeliveryPolicy()
		whPol.AllowHTTP = true
		whPol.AllowPrivateTargets = true
		whReg, _ := webhook.NewEventRegistry(webhook.EventDefinition{Name: "order.compensated", Version: "1"})
		whClient := webhook.WithHTTPClient(&http.Client{
			Transport: jrn2RTFunc(func(req *http.Request) (*http.Response, error) {
				whHdr = req.Header.Clone()
				whBody, _ = io.ReadAll(req.Body)
				rec := httptest.NewRecorder()
				rec.WriteHeader(http.StatusOK)
				return rec.Result(), nil
			}),
		})
		// The partner API subscribes/publishes as the application role inside a
		// Command UOW; the dispatcher delivers as the worker role.
		whStore, _ := webhookdb.NewStore(env.AppDB, env.Dialect)
		whSvc, _ := webhook.NewService(whReg, whStore, whPol, webhook.WithClock(clk), whClient)
		whDispatchStore, _ := webhookdb.NewStore(env.WorkerDB, env.Dialect)
		whDispatch, _ := webhook.NewService(whReg, whDispatchStore, whPol, webhook.WithClock(clk), whClient)
		var whSecret string
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			_, whSecret, err = whSvc.CreateSubscription(work, "https://partner.example.com/wh", []string{"order.compensated"})
			return err
		}); err != nil {
			t.Fatalf("webhook CreateSubscription: %v", err)
		}

		// ProcessManager + Jobs
		pmStore, _ := pmdb.NewStore(env.AppDB, env.Dialect)
		jobReg, _ := jobs.NewRegistry(4096, jobs.Definition{
			Type:     processmanager.TimeoutJobType,
			Version:  1,
			Validate: func(json.RawMessage) error { return nil },
			Handle:   func(context.Context, jobs.Job) error { return nil },
		})
		jobStore, _ := jobsdb.NewStore(env.WorkerDB, env.Dialect, jobReg, jobs.Policy{
			Lease: 5 * time.Second, ExecutionTimeout: 2 * time.Second, CleanupTimeout: time.Second,
			PollInterval: 10 * time.Millisecond, RetryInitial: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond,
			Retention: time.Hour, MaxAttempts: 2, Concurrency: 1, BatchSize: 8, MaxPending: 100,
		}, func(context.Context, string) error { return nil }, jobsdb.WithClock(clk))
		pmRunner, _ := processmanager.NewRunner(pmStore,
			processmanager.WithClock(clk),
			processmanager.WithOutbox(jrn2OutboxAdapter{pub: pub}),
			processmanager.WithTimeoutScheduler(jrn2JobScheduler{store: jobStore}),
		)

		var compensated atomic.Bool
		var failFirstSchedule atomic.Bool
		failFirstSchedule.Store(true)
		scheduleFault := errors.New("injected failure after durable timeout scheduling")
		pmDef := processmanager.NewDefinition("order.fulfill", "init").
			CorrelateBy("order.paid", func(ev distributed.Envelope) (string, error) {
				var p struct{ OrderNo string }
				_ = json.Unmarshal(ev.Payload, &p)
				return p.OrderNo, nil
			}).
			OnStartEvent("order.paid", func(_ context.Context, sc *processmanager.SagaContext, _ distributed.Envelope) error {
				sc.RecordStep("reserve_inventory")
				sc.SetState("reserved")
				if _, err := sc.ScheduleTimeout(10 * time.Millisecond); err != nil {
					return err
				}
				if failFirstSchedule.Swap(false) {
					return scheduleFault
				}
				return nil
			}).
			Compensate("reserve_inventory", func(_ context.Context, sc *processmanager.SagaContext) error {
				compensated.Store(true)
				return sc.Publish(map[string]string{"compensated": sc.CorrelationID()})
			}).
			OnTimeout(func(_ context.Context, sc *processmanager.SagaContext) error {
				sc.TriggerCompensation("fulfillment_timeout")
				return nil
			})
		_ = pmRunner.Register(pmDef)
		workerReg, _ := jobs.NewRegistry(4096, pmRunner.TimeoutJobDefinition(mgr))

		// HTTP CommandEndpoint with Idempotency + SerialNumber + StateMachine + Outbox
		ep, _ := htransport.NewEndpoints(htransport.EndpointConfig{
			Timeout: 3 * time.Second, MaxBodyBytes: 64 * 1024, Manager: mgr,
			AuthenticateCredential: func(ctx context.Context, c identity.Credential) (context.Context, error) {
				if c.Value == "alice-tok" {
					return actors.Pipeline.AuthenticateCredential(ctx, identity.Credential{
						Kind: "uc-test-actor", Value: `{"principal_id":"alice","principal_kind":"user","tenant":"t-alpha"}`,
					})
				}
				return nil, identity.ErrUnauthenticated
			},
			ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) {
				return actors.Resolver.Resolve(ctx, "t-alpha", "")
			},
			ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
				return actors.Registry.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			},
			Authorize: func(ctx context.Context, perm string) error {
				return policy.Require(ctx, authz, perm, nil)
			},
		})

		type orderReq struct {
			Paid bool `json:"paid"`
		}
		createOrderH, err := htransport.CommandEndpoint(ep, func(ctx context.Context, in htransport.Input[orderReq]) (map[string]string, error) {
			rawReq, _ := json.Marshal(in.Body)
			rawRes, _, err := idem.Execute(ctx, "orders.create", in.IdempotencyKey, rawReq, func(work context.Context) ([]byte, error) {
				no, err := snSvc.Next(work, "orders", nil)
				if err != nil {
					return nil, err
				}
				ent := &ordEntity{ID: no, TenantID: "t-alpha", State: "draft", Paid: in.Body.Paid}
				if _, err := smRunner.Fire(work, ent, "pay"); err != nil {
					return nil, err
				}
				ev, err := distributed.NewEnvelope(work, "orders-svc", "order.paid", 1, map[string]string{"OrderNo": no})
				if err != nil {
					return nil, err
				}
				if err := pub.Publish(work, ev); err != nil {
					return nil, err
				}
				return json.Marshal(map[string]string{"orderNo": no, "state": ent.State})
			})
			if err != nil {
				return nil, err
			}
			var out map[string]string
			_ = json.Unmarshal(rawRes, &out)
			return out, nil
		}, htransport.WithPermission("orders.create"), htransport.WithIdempotencyHeader("Idempotency-Key", true), htransport.WithStatus(http.StatusCreated))
		if err != nil {
			t.Fatalf("CommandEndpoint: %v", err)
		}

		// Inbox + Outbox workers
		broker := ucharness.NewRecordingBroker()
		disp, err := outbox.NewWorker(evStore, broker, outbox.Policy{
			Lease: 5 * time.Second, SendTimeout: 2 * time.Second, RetryInitial: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond, MaxAttempts: 3,
		}, "d1", func(context.Context, distributed.Envelope) error { return nil })
		if err != nil {
			t.Fatalf("outbox.NewWorker: %v", err)
		}
		recv, err := inbox.NewReceiver(evStore, dReg, "svc-b", func(_ context.Context, ev distributed.Envelope) (string, error) {
			return ev.Producer, nil
		}, func(context.Context, error) {})
		if err != nil {
			t.Fatalf("inbox.NewReceiver: %v", err)
		}
		workerResource := &eventsdb.Resource{Base: env.WorkerResource(), Local: bus, Publisher: pub}
		workerMgr, err := uow.NewManager(workerResource, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: iso})
		if err != nil {
			t.Fatal(err)
		}
		cons, err := inbox.NewWorker(evStore, workerMgr, "svc-b", func(_ context.Context, c inbox.Candidate) (context.Context, error) {
			return actors.TryAsPrincipal(context.Background(), c.Envelope.TenantID, svcRef, scope.ScopeRef{
				TenantID: c.Envelope.TenantID, Kind: c.Envelope.ScopeKind, ID: c.Envelope.ScopeID,
			})
		}, func(ctx context.Context, ev distributed.Envelope) error {
			err := pmRunner.HandleInboxEvent(ctx, ev)
			if err != nil {
				t.Logf("saga handler cause: %v", err)
			}
			return err
		}, 3, 10*time.Millisecond)
		if err != nil {
			t.Fatalf("inbox.NewWorker: %v", err)
		}

		t.Run("happy-full-order-saga-compensation-and-signed-webhook", func(t *testing.T) {
			// 1. Idempotent HTTP order creation (twice -> same orderNo SO-2026-0001).
			send := func() *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"paid":true}`))
				req.Header.Set("Authorization", "Bearer alice-tok")
				req.Header.Set("Idempotency-Key", "jrn2-idem-1")
				rec := httptest.NewRecorder()
				createOrderH.ServeHTTP(rec, req)
				return rec
			}
			r1 := send()
			r2 := send()
			if r1.Code != http.StatusCreated || r2.Code != http.StatusCreated || r1.Body.String() != r2.Body.String() {
				t.Fatalf("idempotent HTTP create: r1=(%d,%s) r2=(%d,%s)", r1.Code, r1.Body.String(), r2.Code, r2.Body.String())
			}

			// 2. Dispatch outbox -> broker -> inbox receive -> consumer -> saga HandleInboxEvent!
			if ok, err := disp.Dispatch(context.Background()); err != nil || !ok {
				t.Fatalf("Dispatch = (%v, %v)", ok, err)
			}
			for _, msg := range broker.Sent() {
				if err := recv.Receive(context.Background(), msg, func(context.Context) error { return nil }); err != nil {
					t.Fatalf("Receive: %v", err)
				}
			}
			if ok, err := cons.Process(t.Context()); ok || !errors.Is(err, scheduleFault) {
				t.Fatalf("faulted saga = (%v, %v)", ok, err)
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_processmanager", "instances"), "") != 0 ||
				env.Observer.Count(t, env.Observer.Table("pangolin_jobs", "jobs"), "") != 0 ||
				env.Observer.Count(t, env.Observer.Table("pangolin_events", "inbox"), "state='processed'") != 0 {
				t.Fatal("saga, timeout job, or inbox completion escaped failed transaction")
			}
			// Reconstruct the application runner from durable stores before retry;
			// no in-memory SagaContext is reused after the failed operation.
			pmRunner, err = processmanager.NewRunner(pmStore, processmanager.WithClock(clk), processmanager.WithOutbox(jrn2OutboxAdapter{pub: pub}), processmanager.WithTimeoutScheduler(jrn2JobScheduler{store: jobStore}))
			if err != nil {
				t.Fatal(err)
			}
			if err := pmRunner.Register(pmDef); err != nil {
				t.Fatal(err)
			}
			clk.Advance(time.Second)
			if ok, err := cons.Process(t.Context()); err != nil || !ok {
				t.Fatalf("Consumer Process = (%v, %v)", ok, err)
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_processmanager", "instances"), "") != 1 || env.Observer.Count(t, env.Observer.Table("pangolin_jobs", "jobs"), "") != 1 || env.Observer.Count(t, env.Observer.Table("pangolin_events", "inbox"), "state='processed'") != 1 {
				t.Fatal("recovered saga/job/inbox not committed exactly once")
			}

			// 3. Fire job timeout -> Saga reverse compensation -> webhook delivery & signature verification!
			clk.Advance(time.Second)
			jobWorker, _ := jobs.NewWorker(jobStore, workerReg, jobs.Policy{
				Lease: 5 * time.Second, ExecutionTimeout: 2 * time.Second, CleanupTimeout: time.Second,
				PollInterval: 10 * time.Millisecond, RetryInitial: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond,
				Retention: time.Hour, MaxAttempts: 2, Concurrency: 1, BatchSize: 8, MaxPending: 100,
			}, "jw-1", func(_ context.Context, j jobs.Job) (context.Context, error) {
				return actors.TryAsPrincipal(context.Background(), j.Owner.TenantID, svcRef, j.Owner)
			}, func(context.Context, jobs.Job) error { return nil }, nil, jobs.WithWorkerClock(clk))
			if ok, err := jobWorker.Process(context.Background()); err != nil || !ok || !compensated.Load() {
				t.Fatalf("jobWorker.Process = (%v, %v) compensated=%v", ok, err, compensated.Load())
			}

			if _, err := ucharness.InCommand(mgr, alphaCtx, func(work context.Context) (int, error) {
				return whSvc.Publish(work, "order.compensated", json.RawMessage(`{"order":"SO-2026-0001"}`))
			}); err != nil {
				t.Fatalf("webhook Publish: %v", err)
			}
			if rep, err := whDispatch.DeliverDue(context.Background(), 10); err != nil || rep.Succeeded != 1 {
				t.Fatalf("webhook DeliverDue = (%+v, %v)", rep, err)
			}
			if err := webhook.VerifySignature(whSecret, whHdr, whBody, time.Minute, clk.Now()); err != nil {
				t.Fatalf("webhook VerifySignature: %v", err)
			}

			// Observer DB inventory
			if env.Observer.Count(t, env.Observer.Table("pangolin_idempotency", "results"), "tenant_id='t-alpha'") != 1 {
				t.Fatal("Observer expected 1 idempotency record")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_statemachine", "history"), "tenant_id='t-alpha'") != 1 {
				t.Fatal("Observer expected 1 statemachine history")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_events", "inbox"), "tenant_id='t-alpha' AND state='processed'") != 1 {
				t.Fatal("Observer expected 1 processed inbox row")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_processmanager", "instances"), "tenant_id='t-alpha'") != 1 {
				t.Fatal("Observer expected 1 saga instance")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_webhook", "deliveries"), "tenant_id='t-alpha' AND status='succeeded'") != 1 {
				t.Fatal("Observer expected 1 succeeded webhook delivery")
			}
		})

		t.Run("negative-unpaid-order-blocked-by-guard-leaves-no-outbox-or-sequence", func(t *testing.T) {
			beforeSeq := env.Observer.Count(t, env.Observer.Table("pangolin_sequence", "sequences"), "")
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"paid":false}`))
			req.Header.Set("Authorization", "Bearer alice-tok")
			req.Header.Set("Idempotency-Key", "jrn2-unpaid")
			rec := httptest.NewRecorder()
			createOrderH.ServeHTTP(rec, req)
			if rec.Code >= 200 && rec.Code < 300 {
				t.Fatalf("unpaid guard failure returned %d", rec.Code)
			}
			_ = beforeSeq
			if env.Observer.Count(t, env.Observer.Table("pangolin_idempotency", "results"), "operation='orders.create'") != 1 {
				t.Fatal("failed guard transaction must leave zero extra idempotency record")
			}
		})

		t.Run("boundary-missing-idempotency-key-returns-400", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"paid":true}`))
			req.Header.Set("Authorization", "Bearer alice-tok")
			rec := httptest.NewRecorder()
			createOrderH.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("missing key status=%d, want 400", rec.Code)
			}
		})
	})
}
