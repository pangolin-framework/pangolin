package runtime

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

type registeredRoot struct {
	rootStoreModule
	group *WorkGroup
}

func (r *registeredRoot) Start(_ context.Context, rt module.Runtime) error {
	return RegisterParticipant(rt, r.group)
}

func TestRegisteredParticipant(t *testing.T) {
	ctx := t.Context()
	g := NewWorkGroup()
	h := newRootTestHost(t)
	if e := StartRoot(ctx, h, &registeredRoot{group: g}); e != nil {
		t.Fatal(e)
	}
	if e := h.Stop(ctx); e != nil {
		t.Fatal(e)
	}
	if _, _, e := g.Enter(ctx); !errors.Is(e, ErrAdmissionClosed) {
		t.Fatal(e)
	}
	for _, fail := range []bool{false, true} {
		g := NewWorkGroup()
		work, done, e := g.Enter(ctx)
		if e != nil {
			t.Fatal(e)
		}
		go func() { <-work.Done(); done() }()
		h, e := New(Options{DrainTimeout: 10 * time.Millisecond, CleanupTimeout: time.Second}, settings())
		if e != nil {
			t.Fatal(e)
		}
		sentinel := errors.New("failure")
		var captured module.Runtime
		e = h.Start(ctx, []module.Module{{Name: "listener", Version: "0.1.0", Start: func(_ context.Context, r module.Runtime) error {
			captured = r
			if err := RegisterParticipant(r, g); err != nil {
				return err
			}
			if RegisterParticipant(r, g) == nil || RegisterParticipant(r, (*WorkGroup)(nil)) == nil {
				t.Fatal("bad registration accepted")
			}
			if fail {
				return sentinel
			}
			return nil
		}}})
		if fail && !errors.Is(e, sentinel) || !fail && e != nil {
			t.Fatal(e)
		}
		if RegisterParticipant(captured, NewWorkGroup()) == nil {
			t.Fatal("late registration")
		}
		if !fail {
			e = h.Stop(ctx)
		}
		if !errors.Is(e, context.DeadlineExceeded) || work.Err() == nil {
			t.Fatal(e, work.Err())
		}
		if e = h.Stop(ctx); e != nil {
			t.Fatal(e)
		}
	}
}

func TestBeforeCancelLifetime(t *testing.T) {
	g := NewWorkGroup()
	ctx := t.Context()
	if BeforeCancel(ctx, func(context.Context) {}) == nil {
		t.Fatal("untracked work")
	}
	normal, finish, _ := g.Enter(ctx)
	if BeforeCancel(normal, func(context.Context) { t.Error("normal completion notified") }) != nil {
		t.Fatal("registration")
	}
	finish()
	if BeforeCancel(normal, func(context.Context) {}) == nil {
		t.Fatal("late registration")
	}
	c, done, _ := g.Enter(ctx)
	defer done()
	notified := make(chan struct{})
	if err := BeforeCancel(c, func(deadline context.Context) { close(notified); <-deadline.Done() }); err != nil {
		t.Fatal(err)
	}
	if BeforeCancel(c, func(context.Context) {}) == nil {
		t.Fatal("duplicate registration")
	}
	other, release, _ := g.Enter(ctx)
	defer release()
	if err := BeforeCancel(other, func(context.Context) { panic("broken protocol") }); err != nil {
		t.Fatal(err)
	}
	g.Cancel()
	g.Cancel()
	select {
	case <-notified:
	default:
		t.Fatal("no notification")
	}
	if c.Err() == nil || other.Err() == nil {
		t.Fatal("unfinished cancellation")
	}
}

type listenerParticipant struct {
	*WorkGroup
	net.Listener
}

func (p *listenerParticipant) Quiesce(ctx context.Context) error {
	return errors.Join(p.WorkGroup.Quiesce(ctx), p.Listener.Close())
}

func TestRegisteredListenerStartFailure(t *testing.T) {
	for _, mode := range []string{"same", "later", "panic", "stop"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			h, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, settings())
			if err != nil {
				t.Fatal(err)
			}
			sentinel := errors.New("start failure")
			var listener net.Listener
			defer func() {
				if listener != nil {
					_ = listener.Close()
				}
			}()
			first := module.Module{Name: "a", Version: "0.1.0", Start: func(_ context.Context, rt module.Runtime) error {
				var e error
				listener, e = net.Listen("tcp", "127.0.0.1:0")
				if e != nil {
					return e
				}
				if e = RegisterParticipant(rt, &listenerParticipant{NewWorkGroup(), listener}); e != nil {
					return e
				}
				if mode == "same" {
					return sentinel
				}
				if mode == "panic" {
					panic(sentinel)
				}
				return nil
			}}
			last := module.Module{Name: "b", Version: "0.1.0", Start: func(context.Context, module.Runtime) error {
				if mode == "later" {
					return sentinel
				}
				return nil
			}}
			var recovered any
			func() { defer func() { recovered = recover() }(); err = h.Start(ctx, []module.Module{first, last}) }()
			switch mode {
			case "panic":
				if recovered != sentinel {
					t.Fatal(recovered)
				}
			case "stop":
				if err != nil || !h.Ready() {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, sentinel) {
					t.Fatal(err)
				}
			}
			if mode != "stop" && h.Ready() {
				t.Fatal("ready after failure")
			}
			if e := h.Stop(ctx); e != nil {
				t.Fatal(e)
			}
			if listener == nil {
				t.Fatal("no listener")
			}
			if err := listener.Close(); !errors.Is(err, net.ErrClosed) {
				t.Fatal("listener not closed by host", err)
			}
		})
	}
}

func TestReviewDuplicateHostParticipant(t *testing.T) {
	p := NewWorkGroup()
	if _, err := New(Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, settings(), p, p); err == nil {
		t.Error("host accepted duplicate shutdown owner")
	}
}

func TestReviewAlreadyCancelledWork(t *testing.T) {
	g := NewWorkGroup()
	parent, cancel := context.WithCancel(t.Context())
	c, done, err := g.Enter(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if err = BeforeCancel(c, func(context.Context) { t.Error("peer already gone, notification too late") }); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-c.Done()
	g.Cancel()
}
