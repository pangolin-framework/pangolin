package ucharness

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/events/distributed"
)

// BrokerMode controls how RecordingBroker responds to Send calls.
type BrokerMode int

const (
	BrokerAck BrokerMode = iota
	BrokerNack
	BrokerUnroutable
	BrokerTimeout
)

var (
	ErrBrokerNack       = errors.New("BROKER_NACK")
	ErrBrokerUnroutable = errors.New("BROKER_UNROUTABLE")
)

// RecordingBroker implements distributed.BrokerPublisher with configurable ack/nack/unroutable/timeout behavior.
type RecordingBroker struct {
	mu      sync.Mutex
	mode    BrokerMode
	delay   time.Duration
	custom  error
	sent    []distributed.Envelope
	attempts []distributed.Envelope
}

// NewRecordingBroker creates a RecordingBroker defaulting to BrokerAck.
func NewRecordingBroker() *RecordingBroker {
	return &RecordingBroker{mode: BrokerAck}
}

// SetMode switches the broker's response mode.
func (b *RecordingBroker) SetMode(mode BrokerMode) {
	b.mu.Lock()
	b.mode = mode
	b.custom = nil
	b.mu.Unlock()
}

// SetCustomError sets an explicit error to return on Send.
func (b *RecordingBroker) SetCustomError(err error) {
	b.mu.Lock()
	b.custom = err
	b.mu.Unlock()
}

// SetDelay sets an artificial delay before responding.
func (b *RecordingBroker) SetDelay(d time.Duration) {
	b.mu.Lock()
	b.delay = d
	b.mu.Unlock()
}

// Send implements distributed.BrokerPublisher.
func (b *RecordingBroker) Send(ctx context.Context, env distributed.Envelope) error {
	b.mu.Lock()
	mode := b.mode
	delay := b.delay
	custom := b.custom
	b.attempts = append(b.attempts, env)
	b.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	if custom != nil {
		return custom
	}

	switch mode {
	case BrokerAck:
		b.mu.Lock()
		b.sent = append(b.sent, env)
		b.mu.Unlock()
		return nil
	case BrokerNack:
		return ErrBrokerNack
	case BrokerUnroutable:
		return ErrBrokerUnroutable
	case BrokerTimeout:
		return context.DeadlineExceeded
	default:
		return errors.New("unknown broker mode")
	}
}

// Sent returns a snapshot of all acknowledged envelopes.
func (b *RecordingBroker) Sent() []distributed.Envelope {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]distributed.Envelope, len(b.sent))
	copy(out, b.sent)
	return out
}

// Attempts returns a snapshot of all Send attempts (including failed ones).
func (b *RecordingBroker) Attempts() []distributed.Envelope {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]distributed.Envelope, len(b.attempts))
	copy(out, b.attempts)
	return out
}

// Reset clears recorded attempts and sent envelopes.
func (b *RecordingBroker) Reset() {
	b.mu.Lock()
	b.sent = nil
	b.attempts = nil
	b.mu.Unlock()
}
