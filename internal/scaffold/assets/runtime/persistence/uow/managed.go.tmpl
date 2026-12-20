package uow

import (
	"context"
	"errors"
	"github.com/pangolin-framework/pangolin/internal/managedcopy"
	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"strings"
	"sync"
)

var ErrSnapshot = managedcopy.ErrSnapshot
var ErrRegistrySealed = errors.New("UOW_REGISTRY_SEALED")
var ErrDuplicateResource = errors.New("UOW_DUPLICATE_RESOURCE")

type Registry struct {
	pending []func(context.Context) error
	mu      sync.Mutex
	names   map[string]bool
	entries []func(context.Context) context.Context
	sealed  bool
}

func NewRegistry() *Registry { return &Registry{names: map[string]bool{}} }

type Managed[T any] struct {
	slot    *ambient.Var[*valueState[T]]
	combine func(T, T) (T, error)
	fork    func(T) T
}

func Register[T any](r *Registry, name string, initial T, combine func(T, T) (T, error)) (*Managed[T], error) {
	name = strings.TrimSpace(name)
	if r == nil || name == "" || combine == nil {
		return nil, ErrOptionsInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		return nil, ErrRegistrySealed
	}
	if r.names == nil {
		return nil, ErrOptionsInvalid
	}
	if r.names[name] {
		return nil, ErrDuplicateResource
	}
	saved, e := managedcopy.Copy(initial)
	if e != nil {
		return nil, e
	}
	h := &Managed[T]{slot: ambient.New[*valueState[T]](), fork: func(T) (zero T) { return }}
	h.combine = func(a, b T) (zero T, err error) {
		x, e := managedcopy.Copy(a)
		if e != nil {
			return zero, e
		}
		y, e := managedcopy.Copy(b)
		if e != nil {
			return zero, e
		}
		next, e := combine(x, y)
		if e != nil {
			return zero, e
		}
		return managedcopy.Copy(next)
	}
	r.names[name] = true
	r.entries = append(r.entries, func(c context.Context) context.Context { return h.attach(c, saved) })
	return h, nil
}
func NewManagedManager(base Resource, defaults DefaultOptions, r *Registry) (UnitOfWorkManager, error) {
	if r == nil {
		return nil, ErrOptionsInvalid
	}
	m, e := NewManager(base, defaults)
	if e != nil {
		return nil, e
	}
	return seal(m, r)
}
func NewManagedRoutingManager(resolver ResourceResolver, defaults DefaultOptions, r *Registry) (UnitOfWorkManager, error) {
	if r == nil {
		return nil, ErrOptionsInvalid
	}
	m, e := NewRoutingManager(resolver, defaults)
	if e != nil {
		return nil, e
	}
	return seal(m, r)
}
func seal(m UnitOfWorkManager, r *Registry) (UnitOfWorkManager, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sealed = true
	m.(*manager).pending = append([]func(context.Context) error(nil), r.pending...)
	m.(*manager).bindings = append([]func(context.Context) context.Context(nil), r.entries...)
	return m, nil
}
func (h *Managed[T]) attach(c context.Context, initial T) context.Context {
	return bindParticipant(c, h.slot, &valueState[T]{v: initial}, func(parent *valueState[T]) (*valueState[T], participant, error) {
		child := &valueState[T]{v: h.fork(parent.v)}
		return child, &staging[T]{parent: parent, child: child, combine: h.combine}, nil
	})
}

// No caller-provided function runs under the UOW mutex.
func (h *Managed[T]) access(c context.Context, write bool, visit func(*T) error) error {
	if h == nil || h.slot == nil {
		return ErrOptionsInvalid
	}
	if e := Check(c, write); e != nil {
		return e
	}
	v := currentView(c)
	r := v.root
	r.mu.Lock()
	defer r.mu.Unlock()
	if !v.active || !r.active {
		return ErrClosed
	}
	if r.completing && !isCompleting(c, r) {
		return ErrBusy
	}
	if e := v.guardLocked(); e != nil {
		return e
	}
	state, ok := h.slot.Current(c)
	if !ok {
		return ErrResourceMismatch
	}
	err := visit(&state.v)
	if write && err == nil {
		state.dirty = true
	}
	return err
}
func (h *Managed[T]) Load(c context.Context) (z T, e error) {
	e = h.access(c, false, func(x *T) error { z = *x; return nil })
	if e != nil {
		return z, e
	}
	return managedcopy.Copy(z)
}
func (h *Managed[T]) Store(c context.Context, in T) error {
	if e := Check(c, true); e != nil {
		return e
	}
	v, e := managedcopy.Copy(in)
	if e != nil {
		return Fail(c, e)
	}
	err := h.access(c, true, func(x *T) error { *x = v; return nil })
	if err == ErrResourceMismatch {
		return Fail(c, err)
	}
	return err
}

// ManagedFIFO uses the same staged installation. It owns every queued value.
// Its callbacks and consumers never receive a reference to the stored value.
type buffer[E any] struct {
	items  []E
	used   int
	closed bool
}
type ManagedFIFO[E any] struct {
	h        *Managed[buffer[E]]
	limit    int
	limitErr error
}

func NewManagedFIFO[E any](limit int, limitErr error) *ManagedFIFO[E] {
	if limitErr == nil {
		limitErr = ErrOptionsInvalid
	}
	h := &Managed[buffer[E]]{slot: ambient.New[*valueState[buffer[E]]]()}
	h.fork = func(p buffer[E]) buffer[E] { return buffer[E]{used: p.used} }
	h.combine = func(p, delta buffer[E]) (buffer[E], error) {
		if p.closed || delta.closed {
			return p, ErrClosed
		}
		if len(delta.items) == 0 {
			return p, nil
		}
		if delta.used != p.used+len(delta.items) {
			return p, ErrBusy
		}
		if limit > 0 && delta.used > limit {
			return p, limitErr
		}
		n := make([]E, 0, len(p.items)+len(delta.items))
		n = append(n, p.items...)
		n = append(n, delta.items...)
		return buffer[E]{items: n, used: delta.used}, nil
	}
	return &ManagedFIFO[E]{h, limit, limitErr}
}
func (q *ManagedFIFO[E]) Attach(c context.Context) context.Context {
	if v := currentView(c); v != nil {
		r := v.root
		r.mu.Lock()
		attaching := r.bindingPhase && r.active && v.active && r.top == nil
		r.mu.Unlock()
		if !attaching {
			markRollback(v, ErrBusy)
			return c
		}
	}
	if q.Bound(c) {
		return c
	}
	return q.h.attach(c, buffer[E]{})
}
func (q *ManagedFIFO[E]) Append(c context.Context, value E) error {
	if e := Check(c, true); e != nil {
		return e
	}
	frozen, e := managedcopy.Copy(value)
	if e != nil {
		return Fail(c, e)
	}
	err := q.h.access(c, true, func(b *buffer[E]) error {
		if b.closed {
			return ErrClosed
		}
		if q.limit > 0 && b.used >= q.limit {
			return q.limitErr
		}
		b.items = append(b.items, frozen)
		b.used++
		return nil
	})
	if err != nil && (err == q.limitErr || err == ErrResourceMismatch) {
		return Fail(c, err)
	}
	return err
}
func (q *ManagedFIFO[E]) Next(c context.Context) (item E, ok bool, err error) {
	if currentView(c) == nil && q.Bound(c) {
		// Direct unscoped Resource.Begin cannot enqueue any business data.
		return item, false, nil
	}
	err = q.h.access(c, false, func(b *buffer[E]) error {
		if b.closed {
			return ErrClosed
		}
		if len(b.items) == 0 {
			b.closed = true
			return nil
		}
		item = b.items[0]
		var zero E
		b.items[0] = zero
		b.items = b.items[1:]
		ok = true
		return nil
	})
	if err == nil && ok {
		item, err = managedcopy.Copy(item)
	}
	return
}

func (q *ManagedFIFO[E]) Bound(c context.Context) bool { _, ok := q.h.slot.Current(c); return ok }

// Pending holds repository writes in the active branch. Draining a child never
// consumes the parent's writes. Merging only transfers items still queued.
type Pending[T any] struct{ queue *ManagedFIFO[T] }

func RegisterPending[T any](r *Registry, name string, write func(context.Context, T) error) (*Pending[T], error) {
	name = strings.TrimSpace(name)
	if r == nil || name == "" || write == nil {
		return nil, ErrOptionsInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		return nil, ErrRegistrySealed
	}
	if r.names == nil {
		return nil, ErrOptionsInvalid
	}
	if r.names[name] {
		return nil, ErrDuplicateResource
	}
	q := NewManagedFIFO[T](0, nil)
	r.names[name] = true
	r.entries = append(r.entries, q.Attach)
	r.pending = append(r.pending, func(c context.Context) error {
		var items []T
		e := q.h.access(c, true, func(b *buffer[T]) error {
			items = b.items
			b.items = nil
			b.used -= len(items)
			return nil
		})
		if e != nil {
			return e
		}
		for _, item := range items {
			if e = write(c, item); e != nil {
				return Fail(c, e)
			}
		}
		return nil
	})
	return &Pending[T]{queue: q}, nil
}
func (p *Pending[T]) Append(ctx context.Context, item T) error { return p.queue.Append(ctx, item) }

func (m *manager) flushWork(c context.Context, flush func(context.Context) error) error {
	if currentView(c).options.Mode == ReadWrite {
		for _, drain := range m.pending {
			if e := drain(c); e != nil {
				return e
			}
		}
	}
	if flush != nil {
		return flush(c)
	}
	return nil
}
