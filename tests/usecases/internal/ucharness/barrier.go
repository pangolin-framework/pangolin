package ucharness

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Barrier bounds both rendezvous and completion. Use a separate barrier at the
// actual contested read/claim/commit point when a start gate is insufficient.
type Barrier struct {
	ctx    context.Context
	cancel context.CancelFunc
	ready  chan struct{}
	start  chan struct{}
	done   chan struct{}
	n      int
	mu     sync.Mutex
	errs   []error
	once   sync.Once
}

func NewBarrier(n int) *Barrier { return NewBarrierContext(context.Background(), n) }

func NewBarrierContext(ctx context.Context, n int) *Barrier {
	if n <= 0 {
		panic("barrier needs at least one participant")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	b := &Barrier{ctx: ctx, cancel: cancel, start: make(chan struct{}), ready: make(chan struct{}, n), done: make(chan struct{}, n), n: n}
	return b
}

func (b *Barrier) Go(index int, fn func(int) error) {
	go func() {
		defer func() { b.done <- struct{}{} }()
		b.ready <- struct{}{}
		select {
		case <-b.ctx.Done():
			b.record(b.ctx.Err())
			return
		case <-b.start:
		}
		b.record(fn(index))
	}()
}

func (b *Barrier) record(err error) {
	if err == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.errs = append(b.errs, err)
}

func (b *Barrier) Release() {
	b.once.Do(func() {
		for i := 0; i < b.n; i++ {
			select {
			case <-b.ready:
			case <-b.ctx.Done():
				b.record(fmt.Errorf("barrier rendezvous: %w", b.ctx.Err()))
				return
			}
		}
		close(b.start)
	})
}

func (b *Barrier) Wait() []error {
	defer b.cancel()
	b.Release()
	for i := 0; i < b.n; i++ {
		select {
		case <-b.done:
		case <-b.ctx.Done():
			b.record(fmt.Errorf("barrier completion: %w", b.ctx.Err()))
			return b.errors()
		}
	}
	return b.errors()
}

func (b *Barrier) errors() []error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]error(nil), b.errs...)
}

func RunBarrier(n int, fn func(int) error) []error {
	b := NewBarrier(n)
	for i := 0; i < n; i++ {
		b.Go(i, fn)
	}
	return b.Wait()
}
