// Package outbox provides transaction-staged publishing and fenced delivery.
package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"bytes"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/observability"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var ErrUnavailable = errors.New("OUTBOX_UNAVAILABLE")
var ErrLeaseLost = errors.New("OUTBOX_LEASE_LOST")

type Policy struct {
	Lease, SendTimeout, RetryInitial, RetryMax time.Duration
	MaxAttempts                                int
	JitterFraction                             float64
}

func (p Policy) Validate() error {
	if p.Lease <= 0 || p.SendTimeout <= 0 || p.SendTimeout >= p.Lease || p.RetryInitial <= 0 || p.RetryMax < p.RetryInitial || p.MaxAttempts <= 0 || !(p.JitterFraction >= 0 && p.JitterFraction <= 1) {
		return fmt.Errorf("invalid outbox retry policy")
	}
	return nil
}
func (p Policy) Backoff(attempt int) time.Duration {
	d := p.RetryInitial
	for n := 1; n < attempt && d < p.RetryMax; n++ {
		if d > p.RetryMax/2 {
			d = p.RetryMax
			break
		}
		d *= 2
	}
	if d > p.RetryMax {
		d = p.RetryMax
	}
	if p.JitterFraction > 0 {
		d = time.Duration(float64(d) * (1 - p.JitterFraction + 2*p.JitterFraction*rand.Float64()))
	}
	if d > p.RetryMax {
		d = p.RetryMax
	}
	return d
}

type Claim struct {
	Envelope distributed.Envelope
	Token    string
	Attempts int
}
type Store interface {
	Append(context.Context, distributed.Envelope, []byte) error
	Claim(context.Context, string, Policy) (*Claim, error)
	Complete(context.Context, Claim, bool, time.Duration, string) error
}
type Publisher struct {
	admission func(string, int) error
	registry  *distributed.Registry
	store     Store
	queue     *uow.ManagedFIFO[string]
}

func NewPublisher(registry *distributed.Registry, store Store) (*Publisher, error) {
	return newPublisher(registry, store, nil)
}

// NewPublisherWithAdmission checks the frozen envelope against the transport budget before enqueue.
func NewPublisherWithAdmission(registry *distributed.Registry, store Store, check func(string, int) error) (*Publisher, error) {
	if check == nil {
		return nil, ErrUnavailable
	}
	return newPublisher(registry, store, check)
}
func newPublisher(registry *distributed.Registry, store Store, check func(string, int) error) (*Publisher, error) {
	if registry == nil || store == nil {
		return nil, ErrUnavailable
	}
	return &Publisher{admission: check, registry: registry, store: store, queue: uow.NewManagedFIFO[string](0, nil)}, nil
}

type Queue struct {
	publisher *Publisher
	mu        sync.Mutex

	closed bool
}

func (p *Publisher) Attach(ctx context.Context) (context.Context, *Queue) {
	q := &Queue{publisher: p}
	if p == nil || p.queue == nil {
		return ctx, q
	}
	ctx = p.queue.Attach(ctx)
	return ctx, q
}
func (p *Publisher) Publish(ctx context.Context, event any) error {
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	if p == nil || p.queue == nil {
		return uow.Fail(ctx, ErrUnavailable)
	}
	if !p.queue.Bound(ctx) {
		return uow.Fail(ctx, ErrUnavailable)
	}
	e, ok := event.(distributed.Envelope)
	if !ok {
		return uow.Fail(ctx, distributed.ErrSchemaUnsupported)
	}
	if e.TraceParent == "" {
		e.TraceParent = observability.TraceParent(ctx)
	}
	b, _ := scope.Current(ctx)
	if e.TenantID != b.Ref.TenantID || e.ScopeKind != b.Ref.Kind || e.ScopeID != b.Ref.ID {
		return uow.Fail(ctx, scope.ErrDenied)
	}
	// Own the wire bytes before calling any validator. Validate a detached copy.
	raw, err := distributed.Encode(e)
	if err != nil {
		return uow.Fail(ctx, err)
	}
	checked, err := distributed.Decode(raw)
	if err != nil {
		return uow.Fail(ctx, err)
	}
	validated, err := p.registry.Encode(checked)
	if err != nil {
		return uow.Fail(ctx, err)
	}
	if !bytes.Equal(raw, validated) {
		return uow.Fail(ctx, distributed.ErrSchemaUnsupported)
	}
	if p.admission != nil {
		if e := p.admission(checked.ID, len(raw)); e != nil {
			return uow.Fail(ctx, e)
		}
	}
	return p.queue.Append(ctx, string(raw))
}
func (q *Queue) Flush(ctx context.Context) error {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return uow.ErrClosed
	}
	q.closed = true
	q.mu.Unlock()
	for {
		s, ok, e := q.publisher.queue.Next(ctx)
		if e != nil {
			return e
		}
		if !ok {
			return nil
		}
		raw := []byte(s)
		env, e := distributed.Decode(raw)
		if e != nil {
			return uow.Fail(ctx, e)
		}
		if e := q.publisher.store.Append(ctx, env, raw); e != nil {
			return uow.Fail(ctx, e)
		}
	}
}

type Worker struct {
	store     Store
	broker    distributed.BrokerPublisher
	policy    Policy
	name      string
	authorize func(context.Context, distributed.Envelope) error
}

func NewWorker(store Store, broker distributed.BrokerPublisher, policy Policy, name string, authorize func(context.Context, distributed.Envelope) error) (*Worker, error) {
	if store == nil || broker == nil || name == "" || authorize == nil {
		return nil, ErrUnavailable
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &Worker{store, broker, policy, name, authorize}, nil
}
func (w *Worker) Dispatch(ctx context.Context) (sent bool, dispatchErr error) {
	claim, err := w.store.Claim(ctx, w.name, w.policy)
	if err != nil || claim == nil {
		return false, err
	}
	ctx = observability.WithOperation(observability.Restore(ctx, claim.Envelope.TraceParent), claim.Envelope.CorrelationID)
	ctx = observability.WithMessage(ctx, "event", claim.Envelope.ID)
	ctx, finish := observability.Start(ctx, "outbox")
	defer func() { finish(dispatchErr) }()
	err = w.authorize(ctx, claim.Envelope)
	if err == nil {
		send, cancel := context.WithTimeout(ctx, w.policy.SendTimeout)
		err = w.broker.Send(send, claim.Envelope)
		cancel()
	}
	code := ""
	if err != nil {
		code = "DELIVERY_FAILED"
		if claim.Attempts >= w.policy.MaxAttempts {
			slog.ErrorContext(ctx, "outbox delivery dead", "event_id", claim.Envelope.ID, "attempts", claim.Attempts)
		}
	}
	cleanupTimeout := 5 * time.Second
	if w.policy.Lease > 0 && w.policy.Lease < cleanupTimeout {
		cleanupTimeout = w.policy.Lease
	}
	if cleanupTimeout < time.Second {
		cleanupTimeout = time.Second
	}
	completeCtx, stopComplete := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer stopComplete()
	finishErr := w.store.Complete(completeCtx, *claim, err == nil, w.policy.Backoff(claim.Attempts), code)
	return err == nil && finishErr == nil, errors.Join(err, finishErr)
}
