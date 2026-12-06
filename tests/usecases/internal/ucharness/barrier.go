package ucharness

import (
	"sync"
)

// Barrier synchronizes n goroutines at a common start gate and collects their errors.
type Barrier struct {
	n     int
	ready sync.WaitGroup
	start chan struct{}
	done  sync.WaitGroup

	mu   sync.Mutex
	errs []error
	once sync.Once
}

// NewBarrier creates a barrier for n concurrent workers.
func NewBarrier(n int) *Barrier {
	b := &Barrier{
		n:     n,
		start: make(chan struct{}),
	}
	b.ready.Add(n)
	return b
}

// Go launches a goroutine that waits at the barrier before running fn(index).
func (b *Barrier) Go(index int, fn func(idx int) error) {
	b.done.Add(1)
	go func() {
		defer b.done.Done()
		b.ready.Done()
		<-b.start
		if err := fn(index); err != nil {
			b.mu.Lock()
			b.errs = append(b.errs, err)
			b.mu.Unlock()
		}
	}()
}

// RunAll launches n goroutines running fn(0..n-1) simultaneously and returns all non-nil errors.
func RunBarrier(n int, fn func(idx int) error) []error {
	b := NewBarrier(n)
	for i := 0; i < n; i++ {
		b.Go(i, fn)
	}
	return b.Wait()
}

// Release waits until all n goroutines are poised at the gate, then releases them together.
func (b *Barrier) Release() {
	b.ready.Wait()
	b.once.Do(func() { close(b.start) })
}

// Wait releases the barrier (if not already released), waits for all workers, and returns errors.
func (b *Barrier) Wait() []error {
	b.Release()
	b.done.Wait()
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]error, len(b.errs))
	copy(out, b.errs)
	return out
}
