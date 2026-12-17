package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

// WorkGroup tracks admitted HTTP operations or worker claims across shutdown.
// An owner calls done only after releasing its transaction/lease resources.
type WorkGroup struct {
	mu     sync.Mutex
	closed bool
	next   uint64
	active map[uint64]*admission
	empty  chan struct{}
}

func NewWorkGroup() *WorkGroup {
	ch := make(chan struct{})
	close(ch)
	return &WorkGroup{active: map[uint64]*admission{}, empty: ch}
}
func (g *WorkGroup) Enter(ctx context.Context) (context.Context, func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if contextIsNil(ctx) {
		return nil, nil, fmt.Errorf("work context required")
	}
	if g.closed {
		return nil, nil, ErrAdmissionClosed
	}
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	if len(g.active) == 0 {
		g.empty = make(chan struct{})
	}
	g.next++
	id := g.next
	work, cancel := context.WithCancel(ctx)
	a := &admission{cancel: cancel, done: work.Done()}
	g.active[id] = a
	work = admissionVar.With(work, a)
	var once sync.Once
	done := func() {
		once.Do(func() {
			a.mu.Lock()
			a.finished = true
			a.notify = nil
			a.mu.Unlock()
			cancel()
			g.mu.Lock()
			defer g.mu.Unlock()
			delete(g.active, id)
			if len(g.active) == 0 {
				close(g.empty)
			}
		})
	}
	return work, done, nil
}
func (g *WorkGroup) Quiesce(context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	return nil
}
func (g *WorkGroup) Drain(ctx context.Context) error {
	if contextIsNil(ctx) {
		return fmt.Errorf("drain context required")
	}
	g.mu.Lock()
	empty := g.empty
	g.mu.Unlock()
	select {
	case <-empty:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ErrAdmissionClosed identifies work rejected before its handler started.
var ErrAdmissionClosed = errors.New("work admission closed")

type admission struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	done     <-chan struct{}
	notify   func(context.Context)
	finished bool
}

func (a *admission) cancelled() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

var admissionVar = ambient.New[*admission]()

// BeforeCancel registers one protocol shutdown notification on the current
// admitted work. The callback must honor its own deadline and must be safe
// to race normal peer disconnect. It does not run on ordinary completion.
func BeforeCancel(ctx context.Context, notify func(context.Context)) error {
	a, ok := admissionVar.Current(ctx)
	if !ok || notify == nil {
		return errors.New("admitted work and notification required")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.finished || a.notify != nil || a.cancelled() || ctx.Err() != nil {
		return errors.New("work ended or already registered")
	}
	a.notify = notify
	return nil
}

// Cancel gives all active protocols one shared, bounded opportunity to
// close gracefully. No application callback runs under the admission lock.
func (g *WorkGroup) Cancel() {
	g.mu.Lock()
	active := make([]*admission, 0, len(g.active))
	for _, a := range g.active {
		active = append(active, a)
	}
	g.mu.Unlock()
	ctx, stop := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer stop()
	done := make(chan struct{}, len(active))
	pending := 0
	for _, a := range active {
		a.mu.Lock()
		if a.finished {
			a.mu.Unlock()
			continue
		}
		a.finished = true
		notify := a.notify
		a.notify = nil
		a.mu.Unlock()
		if notify == nil || a.cancelled() {
			a.cancel()
			continue
		}
		pending++
		go func() {
			defer func() { recover(); a.cancel(); done <- struct{}{} }()
			if !a.cancelled() && ctx.Err() == nil {
				notify(ctx)
			}
		}()
	}
	for ; pending > 0; pending-- {
		select {
		case <-done:
		case <-ctx.Done():
			for _, a := range active {
				a.cancel()
			}
			return
		}
	}
}
