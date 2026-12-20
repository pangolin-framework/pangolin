package nested

import (
	"context"
	"encoding/json"
	"fmt"
	js "github.com/nats-io/nats.go"
	ev "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	broker "github.com/pangolin-framework/pangolin/events/nats"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"strings"
	"testing"
	"time"
)

func budget(t *testing.T, f *fixture, extra int) {
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	name := fmt.Sprintf("s_%s_%d", f.d.Engine, extra+1)
	b, e := broker.Connect("nats://127.0.0.1:4222", name, name)
	must(e)
	defer b.Close()
	must(b.Provision(ctx))
	nc, e := js.Connect("nats://127.0.0.1:4222")
	must(e)
	defer nc.Close()
	cap := int(nc.MaxPayload())
	policy := outbox.Policy{Lease: time.Minute, SendTimeout: 5 * time.Second, RetryInitial: time.Second, RetryMax: time.Minute, MaxAttempts: 3}
	store, e := ev.NewStore(f.admin, f.d, policy)
	must(e)
	headers := func(id string) int {
		m := js.NewMsg("")
		m.Header.Set(js.MsgIdHdr, id)
		m.Header.Set(js.ExpectedStreamHdr, name)
		return m.Size()
	}
	reg, e := distributed.NewRegistry(distributed.Schema{Type: "test.event", Version: 1, Validate: func(json.RawMessage) error { return nil }})
	must(e)
	original := f.pub
	defer func() { f.pub = original }()
	f.pub, e = outbox.NewPublisherWithAdmission(reg, store, b.CheckPayload)
	must(e)
	f.manager(f.res)
	id := name + "x"
	overhead := headers(id)
	n := cap - overhead + extra
	er := f.m.Within(ctx, rw, func(c C) error {
		must(exec(c, "INSERT INTO items(id)VALUES(98)"))
		return f.nested(c, func(ch C) error {
			env, e := distributed.NewEnvelope(ch, "probe", "test.event", 1, map[string]string{"v": ""}, distributed.WithEventID(id), distributed.WithTraceParent("00-12345678901234567890123456789012-1234567890123456-01"))
			must(e)
			raw, e := distributed.Encode(env)
			must(e)
			env.Payload = json.RawMessage(`{"v":"` + strings.Repeat("x", n-len(raw)) + `"}`)
			raw, e = distributed.Encode(env)
			must(e)
			eq(t, len(raw), n)
			return f.pub.Publish(ch, env)
		})
	})
	out := f.d.Table("pangolin_events", "outbox")
	rows := one(t, f, "SELECT count(*) FROM "+out)
	eq(t, one(t, f, "SELECT count(*) FROM items"), rows)
	t.Log("payload", n, "headers", overhead, "cap", cap, "rows", rows, "root", er)
	if extra > 0 {
		eq(t, rows, 0)
		check(t, er, uow.ErrRollbackOnly)
		check(t, er, js.ErrMaxPayload)
		return
	}
	must(er)
	eq(t, rows, 1)
	w, e := outbox.NewWorker(store, b, policy, "probe", func(C, distributed.Envelope) error { return nil })
	must(e)
	sent, e := w.Dispatch(ctx)
	t.Log("worker sent", sent, "error", e)
	if extra > 0 {
		check(t, e, js.ErrMaxPayload)
		eq(t, sent, false)
	} else {
		must(e)
		eq(t, sent, true)
	}
	eq(t, one(t, f, "SELECT count(*) FROM "+out+" WHERE state='sent'"), map[bool]int{true: 1}[sent])
}
