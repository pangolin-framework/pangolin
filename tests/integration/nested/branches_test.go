package nested

import (
	"encoding/json"
	"errors"
	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"testing"
)

var rejected = errors.New("custom validation failed")

func (f *fixture) delay(started, resume chan struct{}) {
	f.validate = func(_ json.RawMessage) error { close(started); <-resume; return nil }
}
func boundaryTests(f *fixture, run func(string, func(*testing.T))) {
	for _, mode := range []string{"required", "command", "explicit", "return", "duplicate"} {
		run("nearest_"+mode, func(t *testing.T) {
			must(f.m.Within(f.ctx, rw, func(c C) error {
				f.add(c, 1)
				e := f.nested(c, func(ch C) error {
					var cause error = expired
					op := func(x C) error {
						f.add(x, 2)
						switch mode {
						case "explicit":
							s, _ := uow.Current(x)
							return s.SetRollbackOnly(expired)
						case "duplicate":
							cause = exec(x, "INSERT INTO items(id) VALUES(1)")
							eq(t, duplicate(cause), true)
							return nil
						}
						return expired
					}
					var e error
					if mode == "command" {
						e = application.Command(ch, f.m, op)
					} else {
						e = f.m.Within(ch, rw, op)
					}
					if mode == "return" {
						return e
					}
					if mode == "explicit" || mode == "duplicate" {
						must(e)
					} else {
						check(t, e, expired)
					}
					check(t, uow.RollbackStatus(ch), cause)
					check(t, exec(ch, "INSERT INTO items(id) VALUES(9)"), cause)
					check(t, f.bus.Enqueue(ch, "bad"), cause)
					s, _ := uow.Current(ch)
					check(t, s.OnCompleted(func(C, uow.Completion) error { return nil }), cause)
					return nil
				})
				var localErr *uow.NestedRollbackError
				eq(t, errors.As(e, &localErr), true)
				if mode != "duplicate" {
					check(t, e, expired)
				}
				must(uow.RollbackStatus(c))
				eq(t, query(c, "SELECT COUNT(*) FROM items"), 1)
				f.add(c, 3)
				return nil
			}))
			f.verify("1 3", "1 3", "1 3", "ok1:C ok3:C end1:C fail2:R end2:R end3:C")
		})
	}
	run("nearest_grandchild", func(t *testing.T) {
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			must(f.nested(c, func(ch C) error {
				f.add(ch, 2)
				e := f.nested(ch, func(cc C) error {
					check(t, application.Command(cc, f.m, func(r C) error { f.add(r, 3); return expired }), expired)
					return nil
				})
				check(t, e, expired)
				must(uow.RollbackStatus(ch))
				f.add(ch, 4)
				return nil
			}))
			f.add(c, 5)
			return nil
		}))
		f.verify("1 2 4 5", "1 2 4 5", "1 2 4 5", "ok1:C ok2:C ok4:C ok5:C end1:C end2:C fail3:R end3:R end4:C end5:C")
	})
	run("root_escalation_through_two_children", func(t *testing.T) {
		e := f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			e := f.nested(c, func(ch C) error {
				f.add(ch, 2)
				e := f.nested(ch, func(cc C) error {
					f.add(cc, 3)
					return application.Command(cc, f.m, func(r C) error { must(uow.ForceRootRollback(r, expired)); return nil })
				})
				blocked(t, ch, e, expired)
				return nil
			})
			blocked(t, c, e, expired)
			check(t, f.bus.Enqueue(c, "bad"), uow.ErrRollbackOnly)
			return nil
		})
		check(t, e, expired)
		check(t, e, uow.ErrRollbackOnly)
		f.verify("", "", "", "fail1:R fail2:R fail3:R end1:R end2:R end3:R")
	})
	run("required_options_still_fatal", func(t *testing.T) {
		e := f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			e := f.nested(c, func(ch C) error {
				check(t, f.m.Within(ch, uow.Options{Transaction: uow.NonTransactional}, func(C) error { panic("ran") }), uow.ErrOptionsConflict)
				return nil
			})
			blocked(t, c, e, uow.ErrOptionsConflict)
			return nil
		})
		check(t, e, uow.ErrRollbackOnly)
		f.verify("", "", "", "fail1:R end1:R")
	})
	run("nested_from_completion", func(t *testing.T) {
		f.onEvent = func(c C, k string) error {
			check(t, f.nested(c, func(C) error { panic("ran") }), uow.ErrBusy)
			return nil
		}
		e := f.m.Within(f.ctx, rw, func(c C) error { f.add(c, 1); return nil })
		check(t, e, uow.ErrBusy)
		f.verify("", "", "1", "fail1:R end1:R")
	})
	run("multiple_siblings_cannot_bypass_limit", func(t *testing.T) {
		e := f.m.Within(f.ctx, rw, func(c C) error {
			for i := 1; i <= 4; i++ {
				must(f.nested(c, func(ch C) error { f.add(ch, i); return nil }))
			}
			er := f.nested(c, func(ch C) error { return f.bus.Enqueue(ch, "5") })
			blocked(t, c, er, local.ErrEventLimit)
			return nil
		})
		check(t, e, local.ErrEventLimit)
		f.verify("", "", "", "fail1:R fail2:R fail3:R fail4:R end1:R end2:R end3:R end4:R")
	})
	run("parent_delay_during_child", func(t *testing.T) {
		started, resume, res := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		f.delay(started, resume)
		defer func() { f.validate = nil }()
		e := f.m.Within(f.ctx, rw, func(c C) error {
			ev, er := distributed.NewEnvelope(c, "probe", "test.event", 1, map[string]bool{"delay": true})
			must(er)
			go func() { res <- f.pub.Publish(c, ev) }()
			<-started
			er = f.nested(c, func(ch C) error { close(resume); check(t, <-res, uow.ErrBusy); return nil })
			blocked(t, c, er, uow.ErrBusy)
			return nil
		})
		check(t, e, uow.ErrBusy)
		f.verify("", "", "", "")
	})
}
