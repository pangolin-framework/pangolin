package local

import (
	"context"
	"errors"
	"fmt"
	"github.com/pangolin-framework/pangolin/internal/managedcopy"
	"reflect"
	"sort"
	"sync"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

var ErrEventLimit = errors.New("LOCAL_EVENT_LIMIT")
var ErrDepthLimit = errors.New("LOCAL_EVENT_DEPTH_LIMIT")
var ErrQueueRequired = errors.New("LOCAL_EVENT_UOW_REQUIRED")

type Limits struct{ MaxEventsPerUOW, MaxDispatchDepth int }
type Handler struct {
	Event    any
	Priority int
	Handle   func(context.Context, any) error
}
type Bus struct {
	limits   Limits
	handlers []Handler
	queue    *uow.ManagedFIFO[entry]
}

// NewBus seals registrations. Event specifies an example value's exact Go type.
func NewBus(limits Limits, handlers ...Handler) (*Bus, error) {
	if limits.MaxEventsPerUOW <= 0 || limits.MaxDispatchDepth <= 0 {
		return nil, fmt.Errorf("positive local event limits required")
	}
	b := &Bus{limits: limits, handlers: append([]Handler(nil), handlers...), queue: uow.NewManagedFIFO[entry](limits.MaxEventsPerUOW, ErrEventLimit)}
	for _, h := range b.handlers {
		if h.Event == nil || h.Handle == nil {
			return nil, fmt.Errorf("invalid local handler")
		}
	}
	sort.SliceStable(b.handlers, func(i, j int) bool { return b.handlers[i].Priority < b.handlers[j].Priority })
	return b, nil
}

var depthVar = ambient.New[int]()

type entry struct {
	Event any
	Depth int
}
type Queue struct {
	bus *Bus
	mu  sync.Mutex

	draining bool
	closed   bool
}

// Attach is for a Resource.Begin adapter. Each root owns a separate queue.
func (b *Bus) Attach(ctx context.Context) (context.Context, *Queue) {
	q := &Queue{bus: b}
	if b == nil || b.queue == nil {
		return ctx, q
	}
	ctx = b.queue.Attach(ctx)
	ctx = uow.AttachSlot(ctx, depthVar)
	return ctx, q
}
func (b *Bus) Enqueue(ctx context.Context, event any) error {
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	if b == nil || b.queue == nil {
		return uow.Fail(ctx, ErrQueueRequired)
	}
	if !b.queue.Bound(ctx) || event == nil {
		return uow.Fail(ctx, ErrQueueRequired)
	}
	depth := 0
	if n, ok := depthVar.Current(ctx); ok {
		depth = n + 1
	}
	if depth > b.limits.MaxDispatchDepth {
		return uow.Fail(ctx, ErrDepthLimit)
	}
	return b.queue.Append(ctx, entry{event, depth})
}

// Drain iterates FIFO and flushes each event's mutations, including new events.
func (q *Queue) Drain(ctx context.Context, flush func(context.Context) error) error {
	q.mu.Lock()
	if q.draining || q.closed {
		q.mu.Unlock()
		return uow.Fail(ctx, uow.ErrBusy)
	}
	q.draining = true
	q.mu.Unlock()
	defer func() { q.mu.Lock(); q.draining = false; q.closed = true; q.mu.Unlock() }()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		next, ok, err := q.bus.queue.Next(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		handlerContext := depthVar.With(ctx, next.Depth)
		for _, h := range q.bus.handlers {
			if reflect.TypeOf(h.Event) == reflect.TypeOf(next.Event) {
				arg, err := managedcopy.Copy(next.Event)
				if err != nil {
					return uow.Fail(ctx, err)
				}
				if err := uow.WithinHandler(handlerContext, func(child context.Context) error { return h.Handle(child, arg) }); err != nil {
					return uow.Fail(ctx, err)
				}
			}
		}
		if flush != nil {
			if err := flush(ctx); err != nil {
				return uow.Fail(ctx, err)
			}
		}
	}
}
