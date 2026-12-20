package nested

import (
	"context"
	"encoding/json"
	"errors"
	db "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	web "github.com/pangolin-framework/pangolin/transport/http"
	"net/http/httptest"

	"testing"
	"time"
)

type cancelBegin struct {
	db.Resource
	stop func()
}

func (r cancelBegin) Begin(c C, o uow.EffectiveOptions) (C, uow.Transaction, error) {
	a, b, e := r.Resource.Begin(c, o)
	if e == nil {
		r.stop()
	}
	return a, b, e
}
func review(f *fixture, run func(string, func(*testing.T))) {

	count := func(t *testing.T) int { return one(t, f, "SELECT count(*) FROM items") }
	newopt := uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}
	run("limits", func(t *testing.T) {

		calls := 0
		must(f.m.Within(f.ctx, rw, func(c C) error {
			var rec func(C) error
			rec = func(x C) error {
				calls++
				e := f.nested(x, rec)
				if calls == 8 && errors.Is(e, uow.ErrDepthExceeded) {
					return nil
				}
				return e
			}
			must(f.nested(c, rec))
			eq(t, calls, 8)
			for i := 8; i < 128; i++ {
				check(t, f.nested(c, func(C) error { calls++; return expired }), expired)
			}
			check(t, f.nested(c, func(C) error { calls++; return nil }), uow.ErrDepthExceeded)
			return exec(c, "INSERT INTO items(id)VALUES(1)")
		}))
		eq(t, calls, 128)
		eq(t, count(t), 1)
		must(f.m.Within(f.ctx, rw, func(c C) error { return f.nested(c, func(C) error { calls++; return nil }) }))
		eq(t, calls, 129)
		t.Log("depth=8 total=128 denied 9 & 129, next root accepted")
	})
	run("cancel_during_begin", func(t *testing.T) {

		entered := false
		parent := f.m
		must(parent.Within(f.ctx, rw, func(c C) error {
			ctx, stop := context.WithCancel(c)
			defer stop()
			f.manager(cancelBegin{f.res, stop})

			inner := f.m.Within(ctx, newopt, func(x C) error { entered = true; eq(t, x.Err(), context.Canceled); return nil })
			eq(t, entered, false)
			check(t, inner, context.Canceled)
			t.Log("cancelled at Begin, entered", entered, "child", inner)
			eq(t, inner != nil, true)
			return nil
		}))
	})
	run("required_in_drain", func(t *testing.T) {

		start := make(chan error, 1)
		resume := make(chan struct{})
		done := make(chan error, 1)
		f.onEvent = func(c C, k string) error {
			go func() {
				e := f.m.Within(c, rw, func(x C) error { start <- exec(x, "INSERT INTO items(id)VALUES(2)"); <-resume; return expired })
				done <- e
			}()
			select {
			case e := <-start:
				return e
			case e := <-done:
				t.Fatalf("not entered %v", e)
			case <-time.After(time.Second * 4):
				t.Fatal("blocked")
			}
			return nil
		}
		e := f.m.Within(f.ctx, rw, func(c C) error { f.add(c, 1); return nil })
		rows := count(t)
		close(resume)
		late := <-done
		check(t, late, expired)
		eq(t, rows, 0)
		check(t, e, uow.ErrBusy)
		eq(t, len(f.appended), 0)
		eq(t, f.hooks, []string{"fail1:R", "end1:R"})
		t.Log("drain root", e, "rows before Required returned", rows, "late", late, "hooks", f.hooks, "outbox", f.appended)
	})
	run("independent_unknown", func(t *testing.T) {

		parent := f.m
		var d *cut
		if f.d.Engine == "sqlite" {
			f.manager(broken{f.res, "commit"})
		} else {
			d = &cut{}
			r, finish, e := target(f.ctx, f.d.Engine, dsn(f.d.Engine, false), d)
			must(e)
			defer finish()
			f.manager(r)
		}

		var outerID, innerID string
		e := parent.Within(f.ctx, rw, func(c C) error {
			s, _ := uow.Current(c)
			outerID = s.ID()
			child := f.m.Within(c, newopt, func(x C) error {
				v, _ := uow.Current(x)
				innerID = v.ID()
				return exec(x, "INSERT INTO items(id)VALUES(2)")
			})
			check(t, child, uow.ErrCommitUnknown)
			return child
		})
		if d != nil {
			eq(t, d.hit.Load(), 1)
			eq(t, d.got.Load() > 0, true)
		}
		eq(t, count(t), 1)
		eq(t, outerID != innerID, true)
		w := httptest.NewRecorder()
		web.WriteError(w, httptest.NewRequest("POST", "/orders", nil).WithContext(f.ctx), e)
		var p struct {
			OperationId, Code, Outcome, TransactionCode string
			RelatedTransactions                         []uow.Related
		}
		must(json.Unmarshal(w.Body.Bytes(), &p))
		eq(t, w.Code, 503)
		eq(t, p.OperationId, outerID)
		eq(t, p.Outcome, "rolled_back")
		eq(t, p.TransactionCode, "UOW_ROLLED_BACK")
		eq(t, p.Code, "UOW_COMMIT_UNKNOWN")
		eq(t, p.RelatedTransactions, []uow.Related{{OperationID: innerID, Outcome: "unknown", Code: "UOW_COMMIT_UNKNOWN"}})
		t.Log("parent", outerID, "independent unknown", innerID, "rows", count(t), "http", w.Code, w.Body.String())
	})
	run("scope_ids", func(t *testing.T) {

		called := 0
		var parent string
		must(f.m.Within(f.ctx, rw, func(c C) error {
			s, _ := uow.Current(c)
			parent = s.ID()
			for _, cause := range []error{nil, expired} {
				e := f.nested(c, func(x C) error {
					v, _ := uow.Current(x)
					must(v.OnDisposed(func(_ C, h uow.Completion) error {
						eq(t, h.OperationID, parent)
						called++
						if h.Outcome == uow.Committed {
							eq(t, h.ScopeID, parent+"/1")
						} else {
							eq(t, h.ScopeID, parent+"/2")
						}
						t.Log("root", parent, "hook operation", h.OperationID, "scope", h.ScopeID, "outcome", h.Outcome)
						return nil
					}))
					return cause
				})
				check(t, e, cause)
			}
			return nil
		}))
		eq(t, called, 2)
	})
	run("lock_after_undo", func(t *testing.T) {

		_, e := f.admin.Exec("INSERT INTO items(id)VALUES(7)")
		must(e)
		conn, e := f.admin.Conn(f.ctx)
		must(e)
		defer conn.Close()
		q := map[string]string{"sqlite": "PRAGMA busy_timeout=150", "mysql": "SET SESSION innodb_lock_wait_timeout=1", "postgres": "SET lock_timeout='200ms'"}[string(f.d.Engine)]
		_, e = conn.ExecContext(f.ctx, q)
		must(e)
		upd := "UPDATE items SET val=1 WHERE id=7"
		must(f.m.Within(f.ctx, rw, func(c C) error {
			e := f.nested(c, func(x C) error { must(exec(x, upd)); return expired })
			check(t, e, expired)
			_, e = conn.ExecContext(f.ctx, upd)
			eq(t, e != nil, f.d.Engine == "sqlite")
			t.Log("other writer after rollback to + release", e)
			return nil
		}))
		_, e = conn.ExecContext(f.ctx, upd)
		must(e)
		t.Log("other writer after root ok")
	})
	run("ddl_control", func(t *testing.T) {

		var ddl error
		e := f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			return f.nested(c, func(x C) error {
				f.add(x, 2)
				ddl = exec(x, "CREATE TABLE ddl(id INT PRIMARY KEY)")
				return expired
			})
		})
		var u uow.Error
		eq(t, errors.As(e, &u), true)
		check(t, ddl, uow.ErrStatement)
		eq(t, u.Outcome(), uow.RolledBack)
		eq(t, count(t), 0)
		eq(t, one(t, f, "SELECT count(*) FROM "+f.d.Table("pangolin_events", "outbox")), 0)
		t.Log("DDL", ddl, "root", u.Code(), u.Outcome(), "rows", count(t), "outbox", one(t, f, "SELECT count(*) FROM "+f.d.Table("pangolin_events", "outbox")), "hooks", f.hooks)
	})
}
