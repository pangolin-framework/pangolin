// Package jetstream connects the realtime Hub to independent NATS consumers.
package jetstream

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/nats"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/realtime"
	"github.com/pangolin-framework/pangolin/observability"
)

// Route sends realtime events to a dedicated stream and preserves the existing
// route for all other events in the shared Outbox.
type Route struct {
	Realtime distributed.BrokerPublisher
	Default  distributed.BrokerPublisher
}

func (r Route) Send(ctx context.Context, event distributed.Envelope) error {
	target := r.Default
	if event.Type == realtime.EventType {
		target = r.Realtime
	}
	if target == nil {
		return realtime.ErrInvalid
	}
	if err := target.Send(ctx, event); err != nil {
		return err
	}
	if event.Type == realtime.EventType {
		observability.Record(ctx, "realtime_broker_accepted")
	}
	return nil
}

type liveSubscription interface {
	Next(context.Context) (nats.LiveDelivery, error)
	Close(context.Context) error
}

type Receiver struct {
	sub      liveSubscription
	hub      *realtime.Hub
	clock    clock.TimerClock
	cancel   context.CancelFunc
	done     chan struct{}
	cleanup  sync.Once
	closeErr error
}

// StartOption customizes Receiver startup.
type StartOption func(*Receiver)

// WithClock injects a Clock/TimerClock for receiver retry backoff sleeps.
func WithClock(c clock.Clock) StartOption {
	return func(r *Receiver) {
		if c != nil {
			r.clock = clock.EffectiveTimer(c)
		}
	}
}

// Start creates the consumer before returning readiness. Only this receiver
// consumes its consumer identity. Broker connections are owned by composition.
func Start(ctx context.Context, broker *nats.Broker, hub *realtime.Hub, dedupCapacity int, opts ...StartOption) (*Receiver, error) {
	if hub == nil || dedupCapacity <= 0 {
		return nil, realtime.ErrInvalid
	}
	sub, err := broker.SubscribeLive(ctx)
	if err != nil {
		return nil, err
	}
	return startSubscription(ctx, sub, hub, dedupCapacity, opts...), nil
}

func startSubscription(ctx context.Context, sub liveSubscription, hub *realtime.Hub, dedupCapacity int, opts ...StartOption) *Receiver {
	run, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r := &Receiver{sub: sub, hub: hub, cancel: cancel, done: make(chan struct{})}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	r.clock = clock.EffectiveTimer(r.clock)
	go r.run(run, dedupCapacity)
	return r
}

func (r *Receiver) run(ctx context.Context, capacity int) {
	defer close(r.done)
	ids := make([]string, capacity)
	recent := make(map[string]struct{}, capacity)
	cursor := 0
	for ctx.Err() == nil {
		fetch, finish := context.WithTimeout(ctx, 2*time.Second)
		item, err := r.sub.Next(fetch)
		finish()
		if err != nil {
			_ = clock.EffectiveTimer(r.clock).Sleep(ctx, 250*time.Millisecond)
			continue
		}
		if item.Invalid {
			_ = item.Reject()
			continue
		}
		id := item.Envelope.ID
		if _, duplicate := recent[id]; !duplicate {
			err = r.hub.AcceptEvent(ctx, item.Envelope)
			if err != nil {
				if errors.Is(err, realtime.ErrInvalid) {
					_ = item.Reject()
				}
				continue
			}
			delete(recent, ids[cursor])
			recent[id] = struct{}{}
			ids[cursor] = id
			cursor = (cursor + 1) % len(ids)
		}
		ack, finish := context.WithTimeout(ctx, time.Second)
		if err := item.Ack(ack); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "realtime node acknowledgement failed")
		}
		finish()
	}
}

func (r *Receiver) Quiesce(context.Context) error { r.cancel(); return nil }
func (r *Receiver) Cancel()                       { r.cancel() }

func (r *Receiver) Drain(ctx context.Context) error {
	select {
	case <-r.done:
		return nil
	default:
	}
	if ctx == nil {
		<-r.done
		return nil
	}
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

const closeCleanupTimeout = 2 * time.Second

func (r *Receiver) Close(ctx context.Context) error {
	r.cancel()
	err := r.Drain(ctx)
	r.cleanup.Do(func() {
		if r.sub == nil {
			return
		}
		base := ctx
		if base == nil {
			base = context.Background()
		}
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(base), closeCleanupTimeout)
		defer stop()
		r.closeErr = r.sub.Close(cleanupCtx)
	})
	return errors.Join(err, r.closeErr)
}
