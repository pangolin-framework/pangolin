package nested

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	ev "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	broker "github.com/pangolin-framework/pangolin/events/nats"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func limits(f *fixture, run func(string, func(*testing.T))) {
	run("deep_limits", func(t *testing.T) {

		d := opts()
		d.MaxNestedCount = 12
		m, initErr := uow.NewManager(&ev.Resource{Base: f.res, Local: f.bus, Publisher: f.pub}, d)
		must(initErr)
		f.m = m
		calls := 0
		var rec func(C, int) error
		rec = func(c C, i int) error {
			return f.nested(c, func(ch C) error {
				calls++
				if i == 8 {
					return rec(ch, 9)
				}
				if i > 8 {
					panic("depth exceeded")
				}
				return rec(ch, i+1)
			})
		}
		must(f.m.Within(f.ctx, rw, func(c C) error {
			f.add(c, 1)
			check(t, rec(c, 1), uow.ErrDepthExceeded)
			eq(t, calls, 8)
			must(uow.RollbackStatus(c))
			for range 4 {
				check(t, f.nested(c, func(ch C) error { calls++; return expired }), expired)
			}
			check(t, f.nested(c, func(C) error { panic("total exceeded") }), uow.ErrDepthExceeded)
			eq(t, calls, 12)
			must(uow.RollbackStatus(c))
			f.add(c, 2)
			return nil
		}))
		f.verify("1 2", "1 2", "1 2", "ok1:C ok2:C end1:C end2:C")
		must(f.m.Within(f.ctx, rw, func(c C) error { return f.nested(c, func(C) error { return nil }) }))
	})
	run("deep_load", func(t *testing.T) {

		start := time.Now()
		var wg sync.WaitGroup
		gate := make(chan struct{})
		var good, bad, end atomic.Int32
		for worker := range 8 {
			wg.Go(func() {
				<-gate
				for i := range 8 {
					id := worker*8 + i
					err := f.m.Within(f.ctx, rw, func(c C) error {
						e := f.nested(c, func(ch C) error {
							sc, _ := uow.Current(ch)
							must(sc.OnCompleted(func(C, uow.Completion) error { good.Add(1); return nil }))
							must(sc.OnFailed(func(C, uow.Completion) error { bad.Add(1); return nil }))
							must(sc.OnDisposed(func(C, uow.Completion) error { end.Add(1); return nil }))
							if e := exec(ch, fmt.Sprintf("INSERT INTO items(id) VALUES(%d)", id)); e != nil {
								return e
							}
							if id%2 == 1 {
								return expired
							}
							return nil
						})
						if id%2 == 1 && errors.Is(e, expired) {
							return nil
						}
						return e
					})
					if err != nil {
						t.Error(err)
					}
				}
			})
		}
		close(gate)
		wg.Wait()
		eq(t, one(t, f, "SELECT count(*) FROM items"), 32)
		eq(t, one(t, f, "SELECT sum(id) FROM items"), 992)
		eq(t, good.Load(), 32)
		eq(t, bad.Load(), 32)
		eq(t, end.Load(), 64)
		t.Log("8 workers x 8 independent roots, nested accepted/aborted", good.Load(), bad.Load(), time.Since(start))
	})
	run("deep_overlap_races", func(t *testing.T) {

		for range 32 {
			start, ready, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			var failed, end atomic.Int32
			err := f.m.Within(f.ctx, rw, func(c C) error {
				go func() {
					done <- f.nested(c, func(ch C) error {
						sc, _ := uow.Current(ch)
						must(sc.OnFailed(func(C, uow.Completion) error { failed.Add(1); return nil }))
						must(sc.OnDisposed(func(C, uow.Completion) error { end.Add(1); return nil }))
						must(exec(ch, "INSERT INTO items(id) VALUES(12)"))
						close(ready)
						<-start
						return expired
					})
				}()
				<-ready
				must(uow.ForceRootRollback(c, expired))
				close(start)
				return nil
			})
			check(t, err, expired)
			eq(t, <-done != nil, true)
			eq(t, failed.Load(), 1)
			eq(t, end.Load(), 1)
		}
		eq(t, one(t, f, "SELECT count(*) FROM items"), 0)
	})
	if os.Getenv("NESTED_JS") == "1" {
		run("deep_size", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(f.ctx, 20*time.Second)
			defer cancel()
			name := "sizes_" + string(f.d.Engine)
			b, e := broker.Connect("nats://127.0.0.1:4222", name, name)
			must(e)
			defer b.Close()
			must(b.Provision(ctx))
			const cap = 1 << 20
			for i, n := range []int{cap - 4096, cap, cap + 1} {
				env, e := distributed.NewEnvelope(ctx, "probe", "test.event", 1, map[string]string{"v": ""}, distributed.WithCorrelationID("op"), distributed.WithEventID(fmt.Sprint(name, i)))
				must(e)
				raw, e := distributed.Encode(env)
				must(e)
				env.Payload = json.RawMessage(`{"v":"` + strings.Repeat("x", n-len(raw)) + `"}`)
				raw, e = distributed.Encode(env)
				if n > cap {
					eq(t, e != nil, true)
					t.Log("envelope", n, e)
					continue
				}
				must(e)
				eq(t, len(raw), n)
				e = b.Send(ctx, env)
				t.Log("envelope", n, "direct JetStream send", e)
				eq(t, e != nil, n == cap)
			}
		})
	}
}
