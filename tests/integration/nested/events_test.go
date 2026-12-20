package nested

import (
	"context"
	"errors"

	driver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"testing"
)

func duplicate(e error) bool {
	switch x := e.(type) {
	case *pgconn.PgError:
		return x.Code == "23505"
	case *driver.MySQLError:
		return x.Number == 1062
	case interface{ Code() int }:
		return x.Code() == 1555 || x.Code() == 2067
	}
	return false
}
func eventCases(f *fixture, run func(string, func(*testing.T))) {
	run("local_rollback_and_continue", func(t *testing.T) {
		var old C
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			e := f.nested(c, func(ch C) error {
				old = ch
				f.add(ch, 2)
				s, _ := uow.Current(ch)
				must(s.SaveChanges(ch))
				return expired
			})
			check(t, e, expired)
			eq(t, errors.Is(e, uow.ErrRollbackOnly), false)
			must(uow.RollbackStatus(c))
			check(t, f.bus.Enqueue(old, "stale"), uow.ErrClosed)
			check(t, exec(old, "INSERT INTO items(id) VALUES (9)"), uow.ErrClosed)
			f.add(c, 3)
			eq(t, len(f.hooks)+len(f.events), 0)
			return nil
		}))
		f.verify("1 3", "1 3", "1 3", "ok1:C ok3:C end1:C fail2:R end2:R end3:C")
	})
	run("two_levels_restore_budget_and_fifo", func(t *testing.T) {
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			check(t, f.nested(c, func(ch C) error {
				f.add(ch, 2)
				must(f.nested(ch, func(cc C) error { f.add(cc, 3); return nil }))
				return expired
			}), expired)
			must(f.nested(c, func(ch C) error {
				f.add(ch, 5)
				must(f.nested(ch, func(cc C) error { f.add(cc, 4); return nil }))
				return nil
			}))
			f.add(c, 6)
			eq(t, len(f.hooks)+len(f.events), 0)
			return nil
		}))
		f.verify("1 4 5 6", "1 4 5 6", "1 5 4 6", "ok1:C ok5:C ok4:C ok6:C end1:C fail2:R fail3:R end2:R end3:R end5:C end4:C end6:C")
	})
	run("grandchild_failure_parent_also_fails", func(t *testing.T) {
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			check(t, f.nested(c, func(ch C) error {
				f.add(ch, 2)
				check(t, f.nested(ch, func(cc C) error { f.add(cc, 3); return expired }), expired)
				return expired
			}), expired)
			return nil
		}))
		f.verify("1", "1", "1", "ok1:C end1:C fail2:R end2:R fail3:R end3:R")
	})
	run("child_success_outer_fails", func(t *testing.T) {
		e := f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			must(f.nested(c, func(ch C) error { f.add(ch, 2); return nil }))
			return expired
		})
		check(t, e, expired)
		f.verify("", "", "", "fail1:R fail2:R end1:R end2:R")
	})
	run("duplicate_swallowed", func(t *testing.T) {
		var dup error
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			e := f.nested(c, func(ch C) error {
				f.add(ch, 2)
				dup = exec(ch, "INSERT INTO items(id) VALUES(1)")
				eq(t, duplicate(dup), true)
				check(t, exec(ch, "INSERT INTO items(id) VALUES(8)"), dup)
				return nil
			})
			check(t, e, dup)
			must(uow.RollbackStatus(c))
			eq(t, query(c, "SELECT count(*) FROM items"), 1)
			f.add(c, 3)
			return nil
		}))
		f.verify("1 3", "1 3", "1 3", "ok1:C ok3:C end1:C fail2:R end2:R end3:C")
	})
	for _, mode := range []string{"explicit", "resource", "overlap", "parent_hook", "event_limit", "invalid_owner", "db_error", "panic", "cancel", "already_doomed"} {
		run("force_"+mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			var cause error
			var rootID string
			e := f.m.Within(ctx, rw, func(c C) error {
				f.add(c, 1)
				s, _ := uow.Current(c)
				rootID = s.ID()
				if mode == "already_doomed" {
					cause = expired
					must(s.SetRollbackOnly(expired))
				}
				var nestedErr error
				func() {
					defer func() {
						if v := recover(); v != nil {
							if v != "probe panic" {
								panic(v)
							}
							nestedErr = uow.RollbackStatus(c)
						}
					}()
					nestedErr = f.nested(c, func(ch C) error {
						if mode == "already_doomed" {
							t.Fatal("callback started")
						}
						f.add(ch, 2)
						switch mode {
						case "explicit":
							cause = expired
							must(uow.ForceRootRollback(ch, expired))
						case "resource":
							cause = uow.ErrResourceMismatch
							check(t, uow.CheckResource(ch, "foreign", true), cause)
						case "overlap":
							cause = uow.ErrBusy
							done := make(chan error, 1)
							go func() { done <- exec(c, "INSERT INTO items(id) VALUES(8)") }()
							check(t, <-done, cause)
						case "parent_hook":
							cause = uow.ErrBusy
							check(t, s.OnCompleted(func(C, uow.Completion) error { panic("leaked") }), cause)
						case "event_limit":
							cause = local.ErrEventLimit
							must(f.bus.Enqueue(ch, "x"))
							must(f.bus.Enqueue(ch, "y"))
							check(t, f.bus.Enqueue(ch, "z"), cause)
						case "invalid_owner":
							env, er := distributed.NewEnvelope(ch, "probe", "test.event", 1, map[string]int{})
							must(er)
							env.TenantID = "other"
							cause = f.pub.Publish(ch, env)
							eq(t, cause != nil, true)
						case "db_error":
							cause = exec(ch, "INSERT INTO no_such_table VALUES(1)")
							eq(t, cause != nil, true)
						case "panic":
							cause = uow.ErrRollbackOnly
							panic("probe panic")
						case "cancel":
							cause = context.Canceled
							cancel()
						}
						return nil
					})
				}()
				blocked(t, c, nestedErr, cause)
				return nil
			})
			check(t, e, cause)
			var failure uow.Error
			eq(t, errors.As(e, &failure), true)
			eq(t, failure.OperationID(), rootID)
			if mode != "cancel" {
				check(t, e, uow.ErrRollbackOnly)
				eq(t, failure.Outcome(), uow.RolledBack)
			}
			t.Logf("root %s outcome=%v", failure.Code(), failure.Outcome())
			p := problem(t, e)
			eq(t, p.OperationID, rootID)
			if mode == "already_doomed" {
				f.verify("", "", "", "fail1:R end1:R")
			} else if failure.Outcome() == uow.Unknown {
				f.verify("", "", "", "fail1:U fail2:U end1:U end2:U")
			} else {
				f.verify("", "", "", "fail1:R fail2:R end1:R end2:R")
			}
		})
	}
	run("deferred_handler_failure", func(t *testing.T) {
		f.onEvent = func(c C, k string) error {
			if k == "2" {
				return expired
			}
			return nil
		}
		e := f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			must(f.nested(c, func(ch C) error { f.add(ch, 2); return nil }))
			eq(t, len(f.events), 0)
			return nil
		})
		check(t, e, expired)
		f.verify("", "", "1 2", "fail1:R fail2:R end1:R end2:R")
	})
	run("outbox_flush_failure", func(t *testing.T) {
		e := f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			return f.nested(c, func(ch C) error {
				f.add(ch, 2)
				ev, er := distributed.NewEnvelope(ch, "probe", "test.event", 1, map[string]int{}, distributed.WithEventID("1"))
				must(er)
				return f.pub.Publish(ch, ev)
			})
		})
		eq(t, e != nil, true)
		t.Logf("root error %s", e)
		var fail uow.Error
		eq(t, errors.As(e, &fail), true)
		eq(t, fail.Outcome(), uow.RolledBack)
		f.verify("", "", "1 2", "fail1:R fail2:R end1:R end2:R")
	})
	for _, mode := range []string{"cleanup", "commit"} {
		run(mode+"_ack_lost", func(t *testing.T) {
			f.manager(broken{f.res, mode})
			e := f.m.Within(f.ctx, rw, func(c C) error {
				f.add(c, 1)
				e := f.nested(c, func(ch C) error {
					f.add(ch, 2)
					if mode == "cleanup" {
						must(uow.ForceRootRollback(ch, expired))
					}
					return nil
				})
				if mode == "cleanup" {
					blocked(t, c, e, expired)
				} else {
					must(e)
				}
				return nil
			})
			check(t, e, lost)
			p := problem(t, e)
			eq(t, p.Outcome, "unknown")
			eq(t, p.Status, 503)
			if mode == "cleanup" {
				eq(t, p.Code, "UOW_CLEANUP_FAILED")
				f.verify("", "", "", "fail1:U fail2:U end1:U end2:U")
			} else {
				eq(t, p.Code, "UOW_COMMIT_UNKNOWN")
				f.verify("1 2", "1 2", "1 2", "fail1:U fail2:U end1:U end2:U")
			}
		})
	}
	run("hook_isolation", func(t *testing.T) {
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			check(t, f.nested(c, func(ch C) error {
				s, _ := uow.Current(ch)
				must(s.OnFailed(func(C, uow.Completion) error { panic("test") }))
				must(s.OnDisposed(func(C, uow.Completion) error { return errors.New("observer") }))
				f.add(ch, 2)
				return expired
			}), expired)
			return nil
		}))
		f.verify("1", "1", "1", "ok1:C end1:C fail2:R end2:R")
	})

}
