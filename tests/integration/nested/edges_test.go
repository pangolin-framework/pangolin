package nested

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	driver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/persistence/database"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"testing"
	"time"
)

func edges(f *fixture, run func(string, func(*testing.T))) {
	for _, success := range []bool{false, true} {
		run(fmt.Sprintf("late_outbox_success_%t", success), func(t *testing.T) {
			entered, resume, result := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			f.validate = func(p json.RawMessage) error {
				if string(p) == "{\"delay\":true}" {
					close(entered)
					<-resume
				}
				return nil
			}
			defer func() { f.validate = nil }()

			must(f.m.Within(f.ctx, rw, func(c C) error {
				f.add(c, 1)
				e := f.nested(c, func(ch C) error {
					env, e := distributed.NewEnvelope(ch, "probe", "test.event", 1, map[string]bool{"delay": true}, distributed.WithEventID("2"))
					must(e)
					go func() { result <- f.pub.Publish(ch, env) }()
					<-entered
					if success {
						return nil
					}
					return expired
				})
				close(resume)
				if success {
					must(e)
				} else {
					check(t, e, expired)
				}
				check(t, <-result, uow.ErrClosed)
				return nil
			}))
			f.verify("1", "1", "1", "ok1:C end1:C")
		})
	}
	if f.d.Engine != database.EngineSQLite {
		run("joint_disconnect", func(t *testing.T) {
			var cause error
			err := f.m.Within(f.ctx, rw, func(c C) error {
				f.add(c, 1)
				er := f.nested(c, func(ch C) error {
					f.add(ch, 2)
					if f.d.Engine == database.EnginePostgres {
						id := query(ch, "SELECT pg_backend_pid()")
						var ok bool
						must(f.admin.QueryRow("SELECT pg_terminate_backend($1,3000)", id).Scan(&ok))
						eq(t, ok, true)
					} else {
						id := query(ch, "SELECT CONNECTION_ID()")
						_, e := f.admin.Exec(fmt.Sprintf("KILL CONNECTION %d", id))
						must(e)
					}
					cause = exec(ch, "INSERT INTO items(id) VALUES(9)")
					eq(t, cause != nil, true)
					return nil
				})
				blocked(t, c, er, cause)
				return nil
			})
			var u uow.Error
			eq(t, errors.As(err, &u), true)
			check(t, err, cause)
			eq(t, u.Outcome() == uow.RolledBack || u.Outcome() == uow.Unknown, true)
			t.Log("disconnected root", u.Code(), u.Outcome())
			problem(t, err)
			if u.Outcome() == uow.Unknown {
				f.verify("", "", "", "fail1:U fail2:U end1:U end2:U")
			} else {
				f.verify("", "", "", "fail1:R fail2:R end1:R end2:R")
			}
			must(f.m.Within(f.ctx, rw, func(c C) error { return exec(c, "INSERT INTO items(id) VALUES(3)") }))
			eq(t, one(t, f, "SELECT count(*) FROM items WHERE id=3"), 1)
		})
	}
	switch f.d.Engine {
	case database.EnginePostgres:
		run("deferred_pg_constraint", func(t *testing.T) {
			_, err := f.admin.Exec("CREATE TABLE delayed(id INT UNIQUE DEFERRABLE INITIALLY DEFERRED); GRANT INSERT ON delayed TO pangolin_app")
			must(err)
			err = f.m.Within(f.ctx, rw, func(c C) error {
				f.add(c, 1)
				must(f.nested(c, func(ch C) error {
					f.add(ch, 2)
					return exec(ch, "INSERT INTO delayed VALUES(1),(1)")
				}))
				must(uow.RollbackStatus(c))
				return nil
			})
			var pg *pgconn.PgError
			eq(t, errors.As(err, &pg), true)
			eq(t, pg.Code, "23505")
			var root uow.Error
			eq(t, errors.As(err, &root), true)
			eq(t, root.Outcome(), uow.RolledBack)
			t.Log("commit", root.Code(), pg.Code)
			f.verify("", "", "1 2", "fail1:R fail2:R end1:R end2:R")
		})
	case database.EngineSQLite:
		run("sqlite_conflict_aborts_entire_tx", func(t *testing.T) {
			var dup error
			e := f.m.Within(f.ctx, rw, func(c C) error {
				f.add(c, 1)
				er := f.nested(c, func(ch C) error {
					f.add(ch, 2)
					dup = exec(ch, "INSERT OR ROLLBACK INTO items(id) VALUES(1)")
					eq(t, duplicate(dup), true)
					return nil
				})
				blocked(t, c, er, dup)
				return nil
			})
			var root uow.Error
			eq(t, errors.As(e, &root), true)
			t.Log("root", root.Code(), root.Outcome())
			problem(t, e)
			if root.Outcome() == uow.Unknown {
				f.verify("", "", "", "fail1:U fail2:U end1:U end2:U")
			} else {
				eq(t, root.Outcome(), uow.RolledBack)
				f.verify("", "", "", "fail1:R fail2:R end1:R end2:R")
			}
		})
	case database.EngineMySQL:
		run("real_innodb_deadlock", func(t *testing.T) {
			_, err := f.admin.Exec("CREATE TABLE lock_fixture(id int primary key, n int) ENGINE=InnoDB; INSERT INTO lock_fixture VALUES(1,0),(2,0),(3,0),(4,0),(5,0),(6,0),(7,0),(8,0),(9,0),(10,0),(11,0),(12,0)")
			must(err)
			ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
			defer cancel()
			other, err := f.admin.BeginTx(ctx, nil)
			must(err)
			defer other.Rollback()
			_, err = other.ExecContext(ctx, "UPDATE lock_fixture SET n=1 WHERE id BETWEEN 2 AND 12")
			must(err)
			var cause error
			e := f.m.Within(ctx, rw, func(c C) error {
				f.add(c, 1)
				must(exec(c, "UPDATE lock_fixture SET n=2 WHERE id=1"))
				er := f.nested(c, func(ch C) error {
					f.add(ch, 2)
					done := make(chan error, 1)
					go func() { _, e := other.ExecContext(ctx, "UPDATE lock_fixture SET n=3 WHERE id=1"); done <- e }()
					for {
						var n int
						must(f.admin.QueryRowContext(ctx, "SELECT COUNT(*) FROM performance_schema.data_lock_waits").Scan(&n))
						if n > 0 {
							break
						}
					}
					cause = exec(ch, "UPDATE lock_fixture SET n=4 WHERE id=2")
					var de *driver.MySQLError
					eq(t, errors.As(cause, &de), true)
					eq(t, de.Number, 1213)
					must(<-done)
					check(t, exec(ch, "INSERT INTO items(id) VALUES(88)"), uow.ErrRollbackOnly)
					return nil
				})
				blocked(t, c, er, cause)
				return nil
			})
			check(t, e, cause)
			must(other.Rollback())
			problem(t, e)
			f.verify("", "", "", "fail1:R fail2:R end1:R end2:R")
		})
	}
}
