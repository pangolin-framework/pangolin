package nested

import (
	"context"
	"encoding/json"
	"errors"
	ev "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"testing"
	"time"
)

type mutableEvent struct {
	Fields map[string][]string
	Raw    []byte
	Link   *string
}

func valueOf(x string) mutableEvent {
	return mutableEvent{map[string][]string{"k": {x}}, []byte(x), &x}
}
func change(a mutableEvent) { a.Fields["k"][0] = "bad"; a.Raw[0] = '!'; *a.Link = "oops" }
func good(t *testing.T, x mutableEvent, s string) {
	eq(t, x.Fields["k"][0], s)
	eq(t, string(x.Raw), s)
	eq(t, *x.Link, s)
}
func install(f *fixture, r *uow.Registry, bus *local.Bus) {
	m, e := uow.NewManagedManager(&ev.Resource{Base: f.res, Local: bus, Publisher: f.pub}, uow.DefaultOptions{DefaultTimeout: 15 * time.Second, CleanupTimeout: time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 3, DefaultIsolation: uow.Serializable}, r)
	must(e)
	f.m = m
}
func publicTests(f *fixture, run func(string, func(*testing.T))) {
	run("untouched_value", func(t *testing.T) {
		reg := uow.NewRegistry()
		invoked := 0
		h, e := uow.Register(reg, "text", "old", func(a, b string) (string, error) { invoked++; return b, nil })
		must(e)
		install(f, reg, f.bus)
		must(f.m.Within(f.ctx, rw, func(c C) error {
			must(f.nested(c, func(ch C) error { f.add(ch, 1); return nil }))
			x, e := h.Load(c)
			must(e)
			eq(t, x, "old")
			eq(t, invoked, 0)
			must(f.nested(c, func(ch C) error { return h.Store(ch, "") }))
			x, e = h.Load(c)
			must(e)
			eq(t, x, "")
			eq(t, invoked, 1)
			must(f.nested(c, func(ch C) error { return f.nested(ch, func(cc C) error { return h.Store(cc, "grandchild") }) }))
			x, e = h.Load(c)
			must(e)
			eq(t, x, "grandchild")
			eq(t, invoked, 3)
			return nil
		}))
		f.verify("1", "1", "1", "ok1:C end1:C")
	})
	run("validator_mutation_rejected", func(t *testing.T) {
		f.validate = func(p json.RawMessage) error { p[2] = 'X'; return nil }
		defer func() { f.validate = nil }()
		e := f.m.Within(f.ctx, rw, func(c C) error {
			env, err := distributed.NewEnvelope(c, "probe", "test.event", 1, map[string]int{"id": 1})
			must(err)
			before := string(env.Payload)
			err = f.pub.Publish(c, env)
			eq(t, string(env.Payload), before)
			return err
		})
		check(t, e, distributed.ErrSchemaUnsupported)
		f.verify("", "", "", "")
	})
	run("queue_delivery_after_two_level_rejection", func(t *testing.T) {
		reg := uow.NewRegistry()
		h, e := uow.Register(reg, "amount", 1, func(a, b int) (int, error) {
			if a == 1 && b == 5 {
				return 0, rejected
			}
			return a + b, nil
		})
		must(e)
		install(f, reg, f.bus)
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			check(t, f.nested(c, func(ch C) error {
				f.add(ch, 2)
				must(h.Store(ch, 2))
				return f.nested(ch, func(cc C) error { f.add(cc, 3); return h.Store(cc, 3) })
			}), rejected)
			x, e := h.Load(c)
			must(e)
			eq(t, x, 1)
			f.add(c, 4)
			return nil
		}))
		f.verify("1 4", "1 4", "1 4", "ok1:C ok4:C end1:C fail2:R fail3:R end2:R end3:R end4:C")
	})
	for _, mode := range []string{"accept", "reject", "panic", "invalid_result", "reject_second"} {
		run("public_"+mode, func(t *testing.T) {
			reg := uow.NewRegistry()
			var savedP, savedC, savedResult mutableEvent
			h, e := uow.Register(reg, "notes", valueOf("outer"), func(parent, child mutableEvent) (mutableEvent, error) {
				good(t, parent, "outer")
				good(t, child, "inner")
				change(parent)
				change(child)
				savedP = parent
				savedC = child
				if mode == "reject" {
					return parent, rejected
				}
				if mode == "panic" {
					panic("bad merger")
				}
				savedResult = valueOf("new")
				return savedResult, nil
			})
			must(e)
			second, e := uow.Register[any](reg, "rank", 1, func(a, b any) (any, error) {
				if mode == "invalid_result" {
					return make(chan bool), nil
				}
				if mode == "reject_second" {
					return 0, rejected
				}
				return a.(int) + b.(int), nil
			})
			must(e)
			install(f, reg, f.bus)
			e = f.m.Within(f.ctx, rw, func(c C) error {
				f.add(c, 1)
				var er error
				var stale C
				func() {
					defer func() {
						if p := recover(); p != nil {
							if mode != "panic" || p != "bad merger" {
								panic(p)
							}
							er = uow.RollbackStatus(c)
						}
					}()
					er = f.nested(c, func(ch C) error {
						stale = ch
						v := valueOf("inner")
						must(h.Store(ch, v))
						change(v)
						w, e := h.Load(ch)
						must(e)
						good(t, w, "inner")
						change(w)
						must(second.Store(ch, 2))
						f.add(ch, 2)
						return nil
					})
				}()
				_, se := h.Load(stale)
				check(t, se, uow.ErrClosed)
				if mode == "panic" {
					blocked(t, c, er, uow.ErrRollbackOnly)
					return nil
				}
				change(savedP)
				change(savedC)
				if savedResult.Link != nil {
					change(savedResult)
				}
				y, e := h.Load(c)
				must(e)
				z, e := second.Load(c)
				must(e)
				if mode == "accept" {
					must(er)
					good(t, y, "new")
					eq(t, z, 3)
				} else {
					var failed *uow.NestedRollbackError
					eq(t, errors.As(er, &failed), true)
					if mode == "invalid_result" {
						check(t, er, uow.ErrSnapshot)
					} else {
						check(t, er, rejected)
					}
					good(t, y, "outer")
					eq(t, z, 1)
					must(uow.RollbackStatus(c))
				}
				return nil
			})
			if mode == "panic" {
				check(t, e, uow.ErrRollbackOnly)
				f.verify("", "", "", "fail1:R fail2:R end1:R end2:R")
				return
			}
			must(e)
			if mode == "accept" {
				f.verify("1 2", "1 2", "1 2", "ok1:C ok2:C end1:C end2:C")
			} else {
				f.verify("1", "1", "1", "ok1:C end1:C fail2:R end2:R")
			}
		})
	}
	run("handler_and_publisher_snapshot", func(t *testing.T) {
		seen := 0
		bus, e := local.NewBus(local.Limits{MaxEventsPerUOW: 10, MaxDispatchDepth: 4},
			local.Handler{Event: mutableEvent{}, Priority: 1, Handle: func(c C, v any) error { x := v.(mutableEvent); good(t, x, "child"); change(x); seen++; return nil }},
			local.Handler{Event: mutableEvent{}, Priority: 2, Handle: func(c C, v any) error { good(t, v.(mutableEvent), "child"); seen++; return nil }})
		must(e)
		install(f, uow.NewRegistry(), bus)
		must(f.m.Within(f.ctx, rw, func(c C) error {
			x := valueOf("child")
			env, e := distributed.NewEnvelope(c, "probe", "test.event", 1, map[string]string{"name": "safe"}, distributed.WithEventID("snap"))
			must(e)
			must(f.nested(c, func(ch C) error {
				must(bus.Enqueue(ch, x))
				must(f.pub.Publish(ch, env))
				change(x)
				for i := range env.Payload {
					env.Payload[i] = 'x'
				}
				return nil
			}))
			eq(t, seen, 0)
			return nil
		}))
		eq(t, seen, 2)
		var raw []byte
		must(f.admin.QueryRow("SELECT envelope FROM " + f.d.Table("pangolin_events", "outbox") + " WHERE event_id='snap'").Scan(&raw))
		got, e := distributed.Decode(raw)
		must(e)
		eq(t, string(got.Payload), "{\"name\":\"safe\"}")
		t.Log("handler count", seen, "stored", string(got.Payload))
	})
	run("invalid_local_value", func(t *testing.T) {
		e := f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			err := f.nested(c, func(ch C) error {
				check(t, f.bus.Enqueue(ch, struct{ F func() }{func() {}}), uow.ErrSnapshot)
				return nil
			})
			blocked(t, c, err, uow.ErrSnapshot)
			return nil
		})
		check(t, e, uow.ErrRollbackOnly)
		f.verify("", "", "", "fail1:R end1:R")
	})
	run("child_rollback_then_root_unknown", func(t *testing.T) {
		f.manager(broken{f.res, "commit"})
		e := f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			check(t, f.nested(c, func(ch C) error { f.add(ch, 2); return expired }), expired)
			f.add(c, 3)
			return nil
		})
		check(t, e, lost)
		f.verify("1 3", "1 3", "1 3", "fail1:U fail3:U end1:U fail2:R end2:R end3:U")
	})
	run("handler_generates_local_and_outbox", func(t *testing.T) {
		f.onEvent = func(c context.Context, k string) error {
			if k == "2" {
				must(f.bus.Enqueue(c, "4"))
				ev, e := distributed.NewEnvelope(c, "probe", "test.event", 1, map[string]int{"id": 4}, distributed.WithEventID("4"))
				must(e)
				return f.pub.Publish(c, ev)
			}
			return nil
		}
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			must(f.nested(c, func(ch C) error { f.add(ch, 2); return nil }))
			f.add(c, 3)
			return nil
		}))
		eq(t, f.appended, "[1 2 3 4]")
		f.verify("1 2 3", "1 2 3 4", "1 2 3 4", "ok1:C ok2:C ok3:C end1:C end2:C end3:C")
	})
}
