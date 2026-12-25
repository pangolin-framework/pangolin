package httpclient

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

// ErrCircuitOpen reports that an outbound call was shed because the host's
// circuit breaker is currently open.
var ErrCircuitOpen = errors.New("HTTPCLIENT_CIRCUIT_OPEN")

// BreakerState represents the current state of one host's circuit breaker.
type BreakerState uint8

const (
	BreakerClosed BreakerState = iota
	BreakerOpen
	BreakerHalfOpen
)

// BreakerConfig configures per-host circuit breaking backed by kernel/clock.
type BreakerConfig struct {
	FailureThreshold  int
	Cooldown          time.Duration
	HalfOpenMaxProbes int
	Clock             clock.Clock
}

type hostBreaker struct {
	state            BreakerState
	failures         int
	openedAt         time.Time
	halfOpenInFlight int
}

// CircuitBreaker tracks outbound failure streaks per host.
type CircuitBreaker struct {
	mu                sync.Mutex
	failureThreshold  int
	cooldown          time.Duration
	halfOpenMaxProbes int
	clk               clock.Clock
	hosts             map[string]*hostBreaker
}

// NewCircuitBreaker constructs a per-host CircuitBreaker with safe defaults.
func NewCircuitBreaker(cfg BreakerConfig) *CircuitBreaker {
	threshold := cfg.FailureThreshold
	if threshold <= 0 {
		threshold = 5
	}
	cooldown := cfg.Cooldown
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	probes := cfg.HalfOpenMaxProbes
	if probes <= 0 {
		probes = 1
	}
	return &CircuitBreaker{
		failureThreshold:  threshold,
		cooldown:          cooldown,
		halfOpenMaxProbes: probes,
		clk:               cfg.Clock,
		hosts:             map[string]*hostBreaker{},
	}
}

func normalizeHost(host string) string {
	return strings.ToLower(strings.TrimSpace(host))
}

func (cb *CircuitBreaker) entryLocked(host string) *hostBreaker {
	h := normalizeHost(host)
	b, ok := cb.hosts[h]
	if !ok {
		b = &hostBreaker{state: BreakerClosed}
		cb.hosts[h] = b
	}
	return b
}

// Allow admits a request to host or fails fast with ErrCircuitOpen.
func (cb *CircuitBreaker) Allow(host string) error {
	if cb == nil {
		return nil
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	b := cb.entryLocked(host)
	switch b.state {
	case BreakerClosed:
		return nil
	case BreakerOpen:
		if clock.Since(cb.clk, b.openedAt) >= cb.cooldown {
			b.state = BreakerHalfOpen
			b.halfOpenInFlight = 1
			return nil
		}
		return ErrCircuitOpen
	case BreakerHalfOpen:
		if b.halfOpenInFlight >= cb.halfOpenMaxProbes {
			return ErrCircuitOpen
		}
		b.halfOpenInFlight++
		return nil
	default:
		return nil
	}
}

// Record updates host's breaker state after an attempt finishes.
func (cb *CircuitBreaker) Record(host string, success bool) {
	if cb == nil {
		return
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	b := cb.entryLocked(host)
	if success {
		b.state = BreakerClosed
		b.failures = 0
		b.openedAt = time.Time{}
		b.halfOpenInFlight = 0
		return
	}
	switch b.state {
	case BreakerHalfOpen:
		b.state = BreakerOpen
		b.openedAt = clock.Effective(cb.clk).Now()
		b.halfOpenInFlight = 0
	case BreakerClosed:
		b.failures++
		if b.failures >= cb.failureThreshold {
			b.state = BreakerOpen
			b.openedAt = clock.Effective(cb.clk).Now()
			b.failures = 0
		}
	}
}

// State reports the current BreakerState for host.
func (cb *CircuitBreaker) State(host string) BreakerState {
	if cb == nil {
		return BreakerClosed
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	b, ok := cb.hosts[normalizeHost(host)]
	if !ok {
		return BreakerClosed
	}
	return b.state
}
