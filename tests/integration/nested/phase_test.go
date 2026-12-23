package nested

import (
	"errors"
	db "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"sync/atomic"
	"testing"
)

type waiting struct {
	db.Resource
	calls, releases atomic.Int32
	ready, resume   chan struct{}
	commit          bool
}
type holding struct {
	uow.Transaction
	r *waiting
}

func (h holding) Release(c C) error {
	h.r.releases.Add(1)
	if rel, ok := h.Transaction.(interface{ Release(C) error }); ok {
		return rel.Release(c)
	}
	return nil
}
func (h holding) Commit(c C) error { close(h.r.ready); <-h.r.resume; return h.Transaction.Commit(c) }
func (w *waiting) Begin(c C, o uow.EffectiveOptions) (C, uow.Transaction, error) {
	if w.calls.Add(1) == 2 {
		close(w.ready)
		<-w.resume
	}
	a, b, e := w.Resource.Begin(c, o)
	if e == nil && w.commit {
		return a, holding{b, w}, nil
	}
	return a, b, e
}
func phase(f *fixture, run func(string, func(*testing.T))) {

	run("deep_opening_new", func(t *testing.T) {
		r := &waiting{Resource: f.res, ready: make(chan struct{}), resume: make(chan struct{})}
		m, e := uow.NewManager(r, opts())
		must(e)

		done := make(chan error, 1)
		var entered atomic.Bool
		er := m.Within(f.ctx, rw, func(c C) error {
			go func() {
				done <- m.Within(c, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(ch C) error { entered.Store(true); return exec(ch, "INSERT INTO items(id) VALUES(76)") })
			}()
			<-r.ready
			must(uow.ForceRootRollback(c, expired))
			close(r.resume)
			x := <-done

			check(t, x, uow.ErrRollbackOnly)
			check(t, x, expired)

			return nil
		})
		check(t, er, expired)
		rows := one(t, f, "SELECT count(*) FROM items")
		t.Log("recheck", "entered", entered.Load(), "rows", rows)
		eq(t, entered.Load(), false)
		eq(t, rows, 0)
	})
	run("deep_late_force", func(t *testing.T) {
		r := &waiting{Resource: f.res, ready: make(chan struct{}), resume: make(chan struct{}), commit: true}
		m, e := uow.NewManager(r, opts())
		must(e)

		done := make(chan error, 1)
		cch := make(chan C, 1)
		go func() {
			done <- m.Within(f.ctx, rw, func(c C) error { cch <- c; return exec(c, "INSERT INTO items(id) VALUES(71)") })
		}()
		c := <-cch
		<-r.ready
		err := uow.ForceRootRollback(c, expired)
		close(r.resume)
		must(<-done)
		eq(t, one(t, f, "SELECT count(*) FROM items"), 1)
		eq(t, r.releases.Load(), 1)
		t.Log("late force returned", err, "rows", 1, "released", r.releases.Load())

		check(t, err, uow.ErrBusy)
		check(t, uow.ForceRootRollback(c, expired), uow.ErrClosed)

	})
	run("deep_unfinished_cursor", func(t *testing.T) {

		done := make(chan error, 1)
		ready, resume := make(chan struct{}), make(chan struct{})
		var hooks atomic.Int32
		err := f.m.Within(f.ctx, rw, func(c C) error {
			go func() {
				done <- f.nested(c, func(ch C) error {
					sc, _ := uow.Current(ch)
					must(sc.OnFailed(func(C, uow.Completion) error { hooks.Add(1); return nil }))
					must(sc.OnDisposed(func(C, uow.Completion) error { hooks.Add(1); return nil }))
					must(exec(ch, "INSERT INTO items(id)VALUES(5)"))
					x, e := db.Current(ch)
					must(e)
					rows, e := x.Query(ch, "SELECT id FROM items")
					must(e)
					close(ready)
					<-resume
					rows.Close()
					return expired
				})
			}()
			<-ready
			return nil
		})
		close(resume)
		child := <-done
		var u uow.Error
		eq(t, errors.As(err, &u), true)
		eq(t, child != nil, true)
		eq(t, hooks.Load(), 2)
		t.Log("abandoned rows", u.Code(), u.Outcome())
		eq(t, one(t, f, "SELECT count(*) FROM items"), 0)
		must(f.m.Within(f.ctx, rw, func(c C) error { return exec(c, "INSERT INTO items(id)VALUES(5)") }))
		eq(t, one(t, f, "SELECT count(*) FROM items"), 1)
	})
}
