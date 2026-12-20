package nested

import (
	"errors"
	"fmt"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"sync/atomic"
	"testing"
	"time"
)

func deep(f *fixture, run func(string, func(*testing.T))) {
	for _, how := range []string{"direct", "required", "nested"} {
		run("deep_admission_"+how, func(t *testing.T) {

			var entered []string
			e := f.m.Within(f.ctx, rw, func(c C) error {
				switch how {
				case "direct":
					s, _ := uow.Current(c)
					must(s.SetRollbackOnly(expired))
				case "required":
					check(t, f.m.Within(c, rw, func(C) error { return expired }), expired)
				default:
					check(t, f.nested(c, func(ch C) error { return uow.ForceRootRollback(ch, expired) }), expired)
				}
				for _, kind := range []string{"required", "new", "nested"} {
					cb := func(C) error { entered = append(entered, kind); return nil }
					var x error
					switch kind {
					case "required":
						x = f.m.Within(c, rw, cb)
					case "new":
						x = f.m.Within(c, uow.Options{Propagation: uow.RequiresNew, Mode: uow.ReadWrite}, cb)
					case "nested":
						x = f.nested(c, cb)
					}
					if !errors.Is(x, uow.ErrRollbackOnly) || !errors.Is(x, expired) {
						t.Errorf("missing signal %s err=%v", kind, x)
					}
				}
				return nil
			})
			check(t, e, uow.ErrRollbackOnly)
			eq(t, len(entered), 0)
		})
	}
	for _, kind := range []string{"required", "nested", "grandchild"} {
		run("deep_unfinished_"+kind, func(t *testing.T) {

			for i := 0; i < 6; i++ {
				ready, finish, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
				var count atomic.Int32
				child := func(ch C) error {
					s, _ := uow.Current(ch)
					must(s.OnFailed(func(C, uow.Completion) error { count.Add(1); return nil }))
					must(s.OnDisposed(func(C, uow.Completion) error { count.Add(10); return nil }))
					must(exec(ch, fmt.Sprintf("INSERT INTO items(id) VALUES(%d)", i)))
					close(ready)
					<-finish
					return expired
				}
				launch := func(c C) error {
					go func() {
						if kind == "required" {
							done <- f.m.Within(c, rw, child)
						} else {
							done <- f.nested(c, child)
						}
					}()
					<-ready
					return nil
				}
				err := f.m.Within(f.ctx, rw, func(c C) error {
					if kind == "grandchild" {
						return f.nested(c, launch)
					}
					return launch(c)
				})
				close(finish)
				cherr := <-done
				n := one(t, f, "SELECT count(*) FROM items")
				if n != 0 || count.Load() != 11 || err == nil || cherr == nil {
					t.Fatalf("unexpected parent=%v child=%v rows=%d callbacks=%d", err, cherr, n, count.Load())
				}
			}
		})
	}
	run("deep_inflight_new", func(t *testing.T) {

		ready, finish, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		e := f.m.Within(f.ctx, rw, func(c C) error {
			go func() {
				done <- f.m.Within(c, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(ind C) error { close(ready); <-finish; return exec(ind, "INSERT INTO items(id) VALUES(44)") })
			}()
			<-ready
			must(uow.ForceRootRollback(c, expired))
			close(finish)
			must(<-done)
			return nil
		})
		check(t, e, expired)
		eq(t, one(t, f, "SELECT count(*) FROM items WHERE id=44"), 1)
	})
	run("deep_depth_load", func(t *testing.T) {

		d := opts()
		d.MaxNestedDepth = 128
		m, e := uow.NewManager(f.res, d)
		must(e)
		f.m = m
		for _, n := range []int{64, 128} {
			start := time.Now()
			var rec func(C, int) error
			rec = func(c C, i int) error {
				if i == 0 {
					return nil
				}
				return f.nested(c, func(ch C) error {
					if e := exec(ch, fmt.Sprintf("INSERT INTO items(id) VALUES(%d)", i)); e != nil {
						return e
					}
					return rec(ch, i-1)
				})
			}
			must(f.m.Within(f.ctx, rw, func(c C) error { return rec(c, n) }))
			eq(t, one(t, f, "SELECT count(*) FROM items"), n)
			t.Log("nested writes", n, time.Since(start))
			_, e := f.admin.Exec("DELETE FROM items")
			must(e)
		}
	})
}
