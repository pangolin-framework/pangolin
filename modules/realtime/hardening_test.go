package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type memOutboxStore struct {
	mu       sync.Mutex
	appended []distributed.Envelope
	err      error
}

func (s *memOutboxStore) Append(_ context.Context, e distributed.Envelope, _ []byte) error {
	if s.err != nil {
		return s.err
	}
	s.mu.Lock()
	s.appended = append(s.appended, e)
	s.mu.Unlock()
	return nil
}
func (s *memOutboxStore) Claim(context.Context, string, outbox.Policy) (*outbox.Claim, error) {
	return nil, nil
}
func (s *memOutboxStore) Complete(context.Context, outbox.Claim, bool, time.Duration, string) error {
	return nil
}

type memOutboxResource struct{ publisher *outbox.Publisher }
type memOutboxTx struct{ queue *outbox.Queue }

func (r memOutboxResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	if r.publisher == nil {
		return ctx, memOutboxTx{}, nil
	}
	ctx, q := r.publisher.Attach(ctx)
	return ctx, memOutboxTx{queue: q}, nil
}
func (t memOutboxTx) BeforeCommit(ctx context.Context) error {
	if t.queue == nil {
		return nil
	}
	return t.queue.Flush(ctx)
}
func (memOutboxTx) Commit(context.Context) error   { return nil }
func (memOutboxTx) Rollback(context.Context) error { return nil }

func TestRealtimeModuleStopStopsIngressBeforeQuiesceAndChecksType(t *testing.T) {
	var hubRef *Hub
	var ingressSawHubAlive bool
	mod := &Module{
		Dependencies: []module.Ref{module.Of[moduleFoundation]()},
		Constructor: func(f *moduleFoundation) (*Hub, error) {
			h, err := newModuleHub(f.tag, nil)
			hubRef = h
			return h, err
		},
		StartIngress: func(context.Context, *Hub) (func(context.Context) error, error) {
			return func(ctx context.Context) error {
				// M8: At the moment stopIngress runs, Hub must NOT have been quiesced/cancelled yet!
				err := hubRef.AcceptEvent(ctx, distributed.Envelope{
					ID: "pre-quiesce", Type: EventType, SchemaVersion: 1, Producer: "m8-order",
					TenantID: "alpha", ScopeKind: "tenant", ScopeID: "alpha",
					Payload: json.RawMessage(`{"channel":"updates","data":1}`),
				})
				ingressSawHubAlive = err == nil
				return nil
			}, nil
		},
	}
	host := newModuleRuntime(t)
	if err := runtime.StartRoot(context.Background(), host, &moduleTestRoot{}, &moduleFoundation{tag: "m8-order"}, mod); err != nil {
		t.Fatal(err)
	}
	if err := host.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !ingressSawHubAlive {
		t.Fatal("M8: Hub was quiesced/cancelled before stopIngress ran!")
	}
	// After Stop completes, Hub MUST be closed/quiesced!
	if err := hubRef.AcceptEvent(context.Background(), distributed.Envelope{
		ID: "post-stop", Type: EventType, SchemaVersion: 1, Producer: "m8-order",
		TenantID: "alpha", ScopeKind: "tenant", ScopeID: "alpha",
		Payload: json.RawMessage(`{"channel":"updates","data":1}`),
	}); !errors.Is(err, ErrClosed) {
		t.Fatalf("M8: Hub still accepted events after Stop: %v", err)
	}

	// M8: Checked type assertion in Stop fails with ErrInvalid instead of panicking on wrong service type.
	badMod := &Module{}
	if err := badMod.Stop(context.Background(), wrongServiceRuntime{val: "not-a-hub"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("M8: expected ErrInvalid on wrong service type, got %v", err)
	}
	if err := badMod.Stop(context.Background(), wrongServiceRuntime{err: errors.New("resolve fail")}); err == nil {
		t.Fatal("M8: expected resolve error propagation")
	}
}

type wrongServiceRuntime struct {
	val any
	err error
}

func (r wrongServiceRuntime) Services() di.Resolver                          { return r }
func (r wrongServiceRuntime) OpenScope(context.Context) (di.Scope, error)    { return nil, nil }
func (r wrongServiceRuntime) Config() config.Reader                          { return nil }
func (r wrongServiceRuntime) Resolve(context.Context, di.Token) (any, error) { return r.val, r.err }

func TestRealtimePublishUnitCoverageWithoutPostgres(t *testing.T) {
	reg, err := distributed.NewRegistry(Schema())
	if err != nil {
		t.Fatal(err)
	}
	store := &memOutboxStore{}
	pub, err := outbox.NewPublisher(reg, store)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := newModuleHub("unit-pub", pub)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Cancel()

	mgr, err := uow.NewManager(memOutboxResource{publisher: pub}, uow.DefaultOptions{
		DefaultTimeout: 2 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}

	cred := identity.Credential{Kind: identity.BearerKind, Value: "alpha"}
	verified, _, err := hub.authenticate(context.Background(), cred)
	if err != nil {
		t.Fatal(err)
	}
	admitted, err := hub.bind(verified, tenantScope("alpha"), hub.options.Connect)
	if err != nil {
		t.Fatal(err)
	}
	dest := Destination{Scope: tenantScope("alpha"), Channel: "updates"}

	// Happy path stages into Outbox atomically on commit.
	var stagedID string
	err = mgr.Within(admitted, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(ctx context.Context) error {
		var perr error
		stagedID, perr = hub.Publish(ctx, dest, json.RawMessage(`{"n":42}`))
		return perr
	})
	if err != nil || stagedID == "" || len(store.appended) != 1 || store.appended[0].ID != stagedID {
		t.Fatalf("Publish happy path failed: id=%q appended=%d err=%v", stagedID, len(store.appended), err)
	}

	// ReadOnly UOW rejected.
	err = mgr.Within(admitted, uow.Options{Mode: uow.ReadOnly}, func(ctx context.Context) error {
		_, perr := hub.Publish(ctx, dest, json.RawMessage(`{"n":1}`))
		return perr
	})
	if !errors.Is(err, uow.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}

	// Negative destination & payload cases.
	for _, tc := range []struct {
		name string
		d    Destination
		data json.RawMessage
		want error
	}{
		{"unknown-channel", Destination{Scope: tenantScope("alpha"), Channel: "nope"}, json.RawMessage(`{}`), scope.ErrDenied},
		{"foreign-scope", Destination{Scope: tenantScope("beta"), Channel: "updates"}, json.RawMessage(`{}`), scope.ErrDenied},
		{"oversize", dest, json.RawMessage(`"` + strings.Repeat("a", 1025) + `"`), ErrInvalid},
		{"invalid-json", dest, json.RawMessage(`{bad`), ErrInvalid},
		{"long-user", Destination{Scope: tenantScope("alpha"), Channel: "updates", UserID: strings.Repeat("u", 257)}, json.RawMessage(`{}`), ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := mgr.Within(admitted, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(ctx context.Context) error {
				_, perr := hub.Publish(ctx, tc.d, tc.data)
				return perr
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("Publish(%s) = %v, want %v", tc.name, err, tc.want)
			}
		})
	}

	// Outbox unavailable when hub.outbox == nil.
	hubNoOutbox, err := newModuleHub("unit-no-outbox", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hubNoOutbox.Cancel()
	err = mgr.Within(admitted, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(ctx context.Context) error {
		_, perr := hubNoOutbox.Publish(ctx, dest, json.RawMessage(`{}`))
		return perr
	})
	if !errors.Is(err, outbox.ErrUnavailable) {
		t.Fatalf("expected outbox.ErrUnavailable, got %v", err)
	}

	// Outbox append failure fails UOW.
	store.err = errors.New("append failed")
	err = mgr.Within(admitted, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(ctx context.Context) error {
		_, perr := hub.Publish(ctx, dest, json.RawMessage(`{}`))
		return perr
	})
	if err == nil {
		t.Fatal("expected outbox append error to fail UOW")
	}
}

func TestRealtimePublishClockInjection(t *testing.T) {
	reg, err := distributed.NewRegistry(Schema())
	if err != nil {
		t.Fatal(err)
	}
	store := &memOutboxStore{}
	pub, err := outbox.NewPublisher(reg, store)
	if err != nil {
		t.Fatal(err)
	}
	fake := clock.NewSentinelFake()
	hub, err := newModuleHub("unit-clock", pub)
	if err != nil {
		t.Fatal(err)
	}
	hub.options.Clock = fake
	defer hub.Cancel()

	mgr, err := uow.NewManager(memOutboxResource{publisher: pub}, uow.DefaultOptions{
		DefaultTimeout: 2 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	cred := identity.Credential{Kind: identity.BearerKind, Value: "alpha"}
	verified, _, err := hub.authenticate(context.Background(), cred)
	if err != nil {
		t.Fatal(err)
	}
	admitted, err := hub.bind(verified, tenantScope("alpha"), hub.options.Connect)
	if err != nil {
		t.Fatal(err)
	}
	dest := Destination{Scope: tenantScope("alpha"), Channel: "updates"}

	if err := mgr.Within(admitted, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(ctx context.Context) error {
		_, perr := hub.Publish(ctx, dest, json.RawMessage(`{"step":1}`))
		return perr
	}); err != nil {
		t.Fatalf("first Publish failed: %v", err)
	}
	fake.Advance(5 * time.Minute)
	if err := mgr.Within(admitted, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(ctx context.Context) error {
		_, perr := hub.Publish(ctx, dest, json.RawMessage(`{"step":2}`))
		return perr
	}); err != nil {
		t.Fatalf("second Publish failed: %v", err)
	}
	if len(store.appended) != 2 {
		t.Fatalf("appended = %d, want 2", len(store.appended))
	}
	if !store.appended[0].OccurredAt.Equal(clock.SentinelTime) {
		t.Fatalf("first OccurredAt = %v, want %v", store.appended[0].OccurredAt, clock.SentinelTime)
	}
	wantSecond := clock.SentinelTime.Add(5 * time.Minute)
	if !store.appended[1].OccurredAt.Equal(wantSecond) {
		t.Fatalf("second OccurredAt = %v, want %v", store.appended[1].OccurredAt, wantSecond)
	}
}
