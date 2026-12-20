package nested

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	driver "github.com/go-sql-driver/mysql"
	db "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	web "github.com/pangolin-framework/pangolin/transport/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type expireBegin struct{ db.Resource }

func (r expireBegin) Begin(c C, o uow.EffectiveOptions) (C, uow.Transaction, error) {
	w, tx, e := r.Resource.Begin(c, o)
	if e == nil {
		<-c.Done()
	}
	return w, tx, e
}
func fixed(f *fixture, run func(string, func(*testing.T))) {
	test := func(n string, fn func(*testing.T)) {
		run("lifecycle_"+n, func(t *testing.T) { fn(t) })
	}
	count := func(t *testing.T) int { return one(t, f, "SELECT count(*) FROM items") }
	test("deadline_begin", func(t *testing.T) {
		parent := f.m
		f.manager(expireBegin{f.res})

		must(parent.Within(f.ctx, rw, func(c C) error {
			for range 6 {
				e := f.m.Within(c, uow.Options{Propagation: uow.RequiresNew, Mode: uow.ReadWrite, Timeout: 150 * time.Millisecond}, func(C) error { t.Fatal("late admission"); return nil })
				check(t, e, context.DeadlineExceeded)
			}
			t.Log("6 expired Begin attempts rejected; next write in parent")
			return exec(c, "INSERT INTO items(id)VALUES(1)")
		}))
		eq(t, count(t), 1)
	})
	test("handler_lifetime", func(t *testing.T) {
		var stale C
		var scope uow.Scope
		var calls []string
		f.onEvent = func(c C, k string) error {
			if k == "1" {
				stale = c
				scope, _ = uow.Current(c)
				return scope.OnCompleted(func(C, uow.Completion) error { calls = append(calls, k); return nil })
			}
			check(t, scope.OnCompleted(func(C, uow.Completion) error { calls = append(calls, "late"); return nil }), uow.ErrClosed)
			check(t, uow.Check(stale, true), uow.ErrClosed)
			return f.m.Within(c, rw, func(x C) error {
				s, _ := uow.Current(x)
				return s.OnCompleted(func(C, uow.Completion) error { calls = append(calls, k); return nil })
			})
		}
		must(f.m.Within(f.ctx, rw, func(c C) error { f.add(c, 1); return f.nested(c, func(x C) error { f.add(x, 2); return nil }) }))
		eq(t, calls, []string{"1", "2"})
		f.verify("1 2", "1 2", "1 2", "ok1:C ok2:C end1:C end2:C")
	})
	test("ancestor_hooks", func(t *testing.T) {
		var ids []string
		var root string
		must(f.m.Within(f.ctx, rw, func(c C) error {
			s, _ := uow.Current(c)
			root = s.ID()
			e := f.nested(c, func(x C) error {
				must(f.nested(x, func(y C) error {
					v, _ := uow.Current(y)
					fn := func(_ C, h uow.Completion) error {
						eq(t, h.Outcome, uow.RolledBack)
						eq(t, h.OperationID, root)
						ids = append(ids, h.ScopeID)
						return nil
					}
					must(v.OnFailed(fn))
					return v.OnDisposed(fn)
				}))
				return expired
			})
			check(t, e, uow.ErrNestedRolledBack)
			return nil
		}))
		eq(t, ids, []string{root + "/2", root + "/2"})
	})
	test("joined_unknown", func(t *testing.T) {
		parent := f.m
		f.manager(broken{f.res, "commit"})

		e := parent.Within(f.ctx, rw, func(c C) error {
			child := f.m.Within(c, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(x C) error { return exec(x, "INSERT INTO items(id)VALUES(7)") })
			check(t, child, uow.ErrCommitUnknown)
			must(uow.ForceRootRollback(c, expired))
			return errors.Join(expired, child, child)
		})
		var u uow.Error
		eq(t, errors.As(e, &u), true)
		eq(t, u.Code(), "UOW_ROLLBACK_ONLY")
		eq(t, len(uow.RelatedTransactions(u)), 1)
		w := httptest.NewRecorder()
		web.WriteError(w, httptest.NewRequest("POST", "/orders", nil), e)
		var p struct {
			Code, TransactionCode, Outcome string
			RelatedTransactions            []uow.Related
		}
		must(json.Unmarshal(w.Body.Bytes(), &p))
		eq(t, w.Code, 503)
		eq(t, p.Code, "UOW_COMMIT_UNKNOWN")
		eq(t, p.TransactionCode, u.Code())
		eq(t, p.Outcome, "rolled_back")
		eq(t, p.RelatedTransactions, uow.RelatedTransactions(u))
		eq(t, strings.Contains(w.Body.String(), "private_sql_marker"), false)
		eq(t, count(t), 1)
	})
	test("transaction_guard", func(t *testing.T) {
		for _, q := range []string{"COMMIT", "SET autocommit=1", "TRUNCATE TABLE items", "SELECT 1; COMMIT", "/*! COMMIT */", "SAVEPOINT custom"} {
			e := f.m.Within(f.ctx, rw, func(c C) error {
				must(exec(c, "INSERT INTO items(id)VALUES(99)"))
				x, er := db.Current(c)
				must(er)
				check(t, x.QueryRow(c, q).Scan(new(int)), uow.ErrStatement)
				return nil
			})
			check(t, e, uow.ErrRollbackOnly)
			eq(t, count(t), 0)
		}
	})
	if f.d.Engine == "sqlite" {
		test("writer", func(t *testing.T) {
			must(f.m.Within(f.ctx, rw, func(c C) error {
				must(f.nested(c, func(C) error { return nil }))
				opt := uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}
				must(f.m.Within(c, opt, func(x C) error { return exec(x, "INSERT INTO items(id)VALUES(7)") }))
				check(t, f.nested(c, func(x C) error { must(exec(x, "UPDATE items SET val=1 WHERE id=7")); return expired }), expired)
				check(t, f.m.Within(c, opt, func(C) error { t.Fatal("writer"); return nil }), uow.ErrSQLiteWriterConflict)
				return nil
			}))
			eq(t, count(t), 1)
		})
	}
	if f.d.Engine == "mysql" {
		test("permissions", func(t *testing.T) {
			pw := os.Getenv("NESTED_SECRET")
			_, e := f.admin.Exec("CREATE USER 'dml'@'%' IDENTIFIED BY '" + pw + "';GRANT SELECT,INSERT,UPDATE,DELETE ON probe.* TO 'dml'@'%'")
			must(e)
			var engine string
			must(f.admin.QueryRow("SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA='probe' AND TABLE_NAME='items'").Scan(&engine))
			eq(t, engine, "InnoDB")
			pool, e := sql.Open("mysql", "dml:"+pw+"@tcp(127.0.0.1:3306)/probe")
			must(e)
			defer pool.Close()
			_, e = pool.Exec("CREATE TABLE denied_ddl(k INT)")
			var m *driver.MySQLError
			eq(t, errors.As(e, &m), true)
			eq(t, m.Number, 1142)
			tx, e := pool.Begin()
			must(e)
			defer tx.Rollback()
			for _, q := range []string{"INSERT INTO items(id) VALUES(1)", "SAVEPOINT s", "INSERT INTO items(id)VALUES(2)", "ROLLBACK TO SAVEPOINT s", "RELEASE SAVEPOINT s"} {
				_, e = tx.Exec(q)
				must(e)
			}
			must(tx.Commit())
			eq(t, count(t), 1)
			t.Log("InnoDB DML-only user DDL refused 1142, savepoint OK")
		})
	}
}
