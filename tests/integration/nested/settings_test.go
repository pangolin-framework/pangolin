package nested

import (
	"errors"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/settings"
	store "github.com/pangolin-framework/pangolin/platform/settings/database"
	"io/fs"
	"strings"
	"testing"
)

func reviewMore(f *fixture, run func(string, func(*testing.T))) {

	run("settings", func(t *testing.T) {

		files := store.MigrationsFor(f.d.Engine)
		paths, e := fs.Glob(files, "*.sql")
		must(e)
		for _, p := range paths {
			b, e := fs.ReadFile(files, p)
			must(e)
			_, e = f.admin.Exec(strings.Split(string(b), "-- +goose Down")[0])
			must(e)
		}
		var events []string
		s, e := store.NewStore(f.admin, f.d, settings.PublisherFunc(func(c C, v settings.Change) error { events = append(events, v.Key); return nil }))
		must(e)
		put := func(c C, key string) error { _, e := s.Put(c, settings.Layer{}, key, []byte("7")); return e }
		f.onEvent = func(c C, k string) error {
			return f.m.Within(c, rw, func(x C) error {
				v, _ := uow.Current(x)
				e := v.OnCompleted(func(C, uow.Completion) error { return nil })
				must(e)
				check(t, uow.ForceRootRollback(x, expired), uow.ErrBusy)
				t.Log("completion registration", e)
				return put(x, "drain")
			})
		}
		must(f.m.Within(f.ctx, rw, func(c C) error {
			must(put(c, "root"))
			must(f.nested(c, func(x C) error { return put(x, "child") }))
			check(t, f.nested(c, func(x C) error { must(put(x, "discard")); return expired }), expired)
			return f.bus.Enqueue(c, "s")
		}))
		table := f.d.Table("pangolin_settings", "entries")
		for _, key := range []string{"root", "child", "discard", "drain"} {
			eq(t, one(t, f, "SELECT count(*) FROM "+table+" WHERE setting_key='"+key+"'"), map[bool]int{true: 1}[key != "discard"])
			t.Log(key, "persisted", one(t, f, "SELECT count(*) FROM "+table+" WHERE setting_key='"+key+"'"))
		}
		eq(t, events, []string{"root", "child", "drain"})
		t.Log("published", events)
		for _, mode := range []string{"active", "swallow", "propagate"} {
			abort := func(c C) error {
				e := s.RunAtomic(c, func(p settings.WritableProvider) error {
					_, e := p.Put(c, settings.Layer{}, mode, []byte("8"))
					must(e)
					return expired
				})
				check(t, e, expired)
				if mode == "propagate" {
					return e
				}
				return nil
			}
			f.onEvent = func(c C, _ string) error { return f.m.Within(c, rw, abort) }
			e := f.m.Within(f.ctx, rw, func(c C) error {
				if mode == "active" {
					return abort(c)
				}
				return f.bus.Enqueue(c, "test")
			})
			check(t, e, expired)
			eq(t, one(t, f, "SELECT count(*) FROM "+table+" WHERE setting_key='"+mode+"'"), 0)
			t.Log("RunAtomic rejected", mode, "root", e, "rows", one(t, f, "SELECT count(*) FROM "+table+" WHERE setting_key='"+mode+"'"))
		}
	})
	run("local_nil", func(t *testing.T) {

		must(f.m.Within(f.ctx, rw, func(c C) error {
			e := f.nested(c, func(x C) error { v, _ := uow.Current(x); return v.SetRollbackOnly(nil) })
			var rolled *uow.NestedRollbackError
			check(t, e, uow.ErrNestedRollbackOnly)
			check(t, e, uow.ErrNestedRolledBack)
			eq(t, errors.Is(e, uow.ErrRollbackOnly), false)
			must(uow.RollbackStatus(c))
			t.Log("local", errors.As(e, &rolled), "IsRollbackOnly", errors.Is(e, uow.ErrRollbackOnly), "parent status", uow.RollbackStatus(c))
			return exec(c, "INSERT INTO items(id)VALUES(1)")
		}))
		eq(t, one(t, f, "SELECT count(*) FROM items"), 1)
	})
	run("parent_before_required", func(t *testing.T) {

		entered := false
		e := f.m.Within(f.ctx, rw, func(c C) error {
			must(exec(c, "INSERT INTO items(id)VALUES(1)"))
			return f.m.Within(c, rw, func(x C) error {
				return f.nested(x, func(z C) error { entered = true; return exec(z, "INSERT INTO items(id)VALUES(2)") })
			})
		})
		must(e)
		eq(t, entered, true)
		eq(t, one(t, f, "SELECT count(*) FROM items"), 2)
		t.Log("nested inside synchronous Required root", e, "entered", entered, "rows", one(t, f, "SELECT count(*) FROM items"))
	})
	run("concurrent_required", func(t *testing.T) {

		ready := make(chan struct{})
		resume := make(chan struct{})
		done := make(chan error, 1)
		entered := false
		e := f.m.Within(f.ctx, rw, func(c C) error {
			go func() { done <- f.m.Within(c, rw, func(x C) error { close(ready); <-resume; return nil }) }()
			<-ready
			e := f.nested(c, func(z C) error { entered = true; return exec(z, "INSERT INTO items(id)VALUES(2)") })
			close(resume)
			must(<-done)
			return e
		})
		check(t, e, uow.ErrBusy)
		eq(t, entered, false)
		eq(t, one(t, f, "SELECT count(*) FROM items"), 0)
		t.Log("sibling while Required active", e, "entered", entered, "rows", one(t, f, "SELECT count(*) FROM items"))
	})
}
