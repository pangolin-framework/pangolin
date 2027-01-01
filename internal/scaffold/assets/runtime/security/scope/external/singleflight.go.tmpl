package external

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type flightCall struct {
	done chan struct{}
	snap signedSnapshot
	err  error
}

type flightGroup struct {
	mu      sync.Mutex
	calls   map[string]*flightCall
	onShare func() // optional deterministic test hook invoked when a waiter joins an active flight
}

func newFlightGroup() *flightGroup {
	return &flightGroup{calls: make(map[string]*flightCall)}
}

// do deduplicates concurrent fetches for key. The underlying fn executes under
// a detached context bounded by timeout so canceling the leader request never
// poisons other waiters, while each waiter still honors its own ctx.Done().
func (g *flightGroup) do(ctx context.Context, key string, timeout time.Duration, fn func(context.Context) (signedSnapshot, error)) (signedSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return signedSnapshot{}, err
	}
	g.mu.Lock()
	if existing, ok := g.calls[key]; ok {
		hook := g.onShare
		g.mu.Unlock()
		if hook != nil {
			hook()
		}
		select {
		case <-ctx.Done():
			return signedSnapshot{}, ctx.Err()
		case <-existing.done:
			return existing.snap, existing.err
		}
	}
	call := &flightCall{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	go func() {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				call.err = fmt.Errorf("external authority fetch panicked: %v", r)
			}
			g.mu.Lock()
			delete(g.calls, key)
			g.mu.Unlock()
			close(call.done)
		}()
		call.snap, call.err = fn(fetchCtx)
	}()

	select {
	case <-ctx.Done():
		return signedSnapshot{}, ctx.Err()
	case <-call.done:
		return call.snap, call.err
	}
}
