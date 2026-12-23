package nested

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	ev "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/inbox"
	broker "github.com/pangolin-framework/pangolin/events/nats"
	"github.com/pangolin-framework/pangolin/events/outbox"
	db "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	s "github.com/pangolin-framework/pangolin/tools/vogen/fixture/shipment"
	"os"
	"testing"
	"time"
)

func crossFlow(t *testing.T, f *fixture) {
	ctx, cancel := context.WithTimeout(f.ctx, 12*time.Second)
	defer cancel()
	policy := outbox.Policy{Lease: time.Minute, SendTimeout: 3 * time.Second, RetryInitial: time.Second, RetryMax: time.Minute, MaxAttempts: 3}
	store, e := ev.NewStore(f.admin, f.d, policy)
	must(e)
	decode := func(v int, p []byte) (s.Batch, error) {
		var x s.Batch
		var e error
		if v == 1 {
			e = x.ReadV1(p)
		} else if v == 2 {
			e = x.ReadV2(p)
		} else {
			e = distributed.ErrSchemaUnsupported
		}
		return x, e
	}
	schema := func(v int) distributed.Schema {
		return distributed.Schema{Type: "catalog", Version: v, Validate: func(p json.RawMessage) error { _, e := decode(v, p); return e }}
	}
	registry, e := distributed.NewRegistry(schema(1), schema(2))
	must(e)
	name := "catalogs_" + string(f.d.Engine)
	br, e := broker.Connect("nats://127.0.0.1:4222", name, name)
	must(e)
	defer br.Close()
	must(br.Provision(ctx))
	pub, e := outbox.NewPublisherWithAdmission(registry, store, br.CheckPayload)
	must(e)
	m, e := uow.NewManager(&ev.Resource{Base: f.res, Publisher: pub}, opts())
	must(e)

	f.m = m
	sub, e := br.Subscribe("verify")
	must(e)
	defer sub.Close()
	w, e := outbox.NewWorker(store, br, policy, "probe", func(c C, env distributed.Envelope) error {
		if env.TenantID != "t1" {
			return scope.ErrDenied
		}
		return nil
	})
	must(e)
	send := func(c C, v int, id string, raw []byte) error {
		env, e := distributed.NewEnvelope(c, "probe", "catalog", v, json.RawMessage(raw), distributed.WithEventID(id))
		must(e)
		return pub.Publish(c, env)
	}
	offer := s.Sample("Updated")
	a, e := offer.EncodeV1()
	must(e)
	b, e := offer.EncodeV2()
	must(e)
	err := m.Within(ctx, rw, func(c C) error {
		n := f.nested(c, func(ch C) error { return send(ch, 2, "bad", a) })
		check(t, n, uow.ErrRollbackOnly)
		return nil
	})
	check(t, err, uow.ErrRollbackOnly)
	must(m.Within(ctx, rw, func(c C) error {
		must(send(c, 1, "catalog1", a))
		check(t, f.nested(c, func(ch C) error { must(send(ch, 2, "discard", b)); return expired }), expired)
		return f.nested(c, func(ch C) error { return send(ch, 2, "catalog2", b) })
	}))
	out := f.d.Table("pangolin_events", "outbox")
	eq(t, one(t, f, "SELECT count(*) FROM "+out), 2)
	for _, id := range []string{"catalog1", "catalog2"} {
		var raw []byte
		must(f.admin.QueryRow("SELECT envelope FROM " + out + " WHERE event_id='" + id + "'").Scan(&raw))
		env, e := registry.Decode(raw)
		must(e)
		if id == "catalog1" {
			eq(t, bytes.Equal(a, env.Payload), true)
		} else {
			eq(t, bytes.Equal(b, env.Payload), true)
		}
	}
	for i := 0; i < 3; i++ {
		sent, e := w.Dispatch(ctx)
		must(e)
		eq(t, sent, i < 2)
	}
	receiver, e := inbox.NewReceiver(store, registry, name, func(_ C, env distributed.Envelope) (string, error) {
		if env.Producer != "probe" {
			return "", scope.ErrDenied
		}
		return env.Producer, nil
	}, func(C, error) { t.Error("conflict") })
	must(e)
	for i := 0; i < 2; i++ {
		del, e := sub.Next(ctx)
		must(e)
		must(receiver.Receive(ctx, del.Envelope, del.Ack))
		must(receiver.Receive(ctx, del.Envelope, func(C) error { return nil }))
	}
	workerRes := f.res
	if f.d.Engine == db.EnginePostgres {
		password := os.Getenv("NESTED_SECRET")
		_, e = f.admin.Exec("ALTER ROLE pangolin_worker LOGIN PASSWORD '" + password + "'; GRANT INSERT ON items TO pangolin_worker")
		must(e)
		pool, e := pgxpool.New(ctx, "postgres://pangolin_worker:"+password+"@127.0.0.1:"+os.Getenv("NESTED_PG")+"/postgres?sslmode=disable")
		must(e)
		defer pool.Close()
		workerRes = &postgres.Resource{Pool: pool}
	}
	wm, e := uow.NewManager(workerRes, opts())
	must(e)

	resolver := scope.NewTenantResolver(func(C) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "processor", Kind: "service"}, "t1", true
	})
	iw, e := inbox.NewWorker(store, wm, name, func(c C, x inbox.Candidate) (C, error) {
		return resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	}, func(c C, env distributed.Envelope) error {
		original := bytes.Clone(env.Payload)
		z, e := decode(env.SchemaVersion, env.Payload)
		must(e)
		upgraded, e := s.Upgrade(env.SchemaVersion, env.Payload)
		must(e)
		var current s.Batch
		must(current.ReadV2(upgraded))
		eq(t, current.Caption(), z.Caption())
		eq(t, current.Revision(), z.Revision())
		eq(t, bytes.Equal(original, env.Payload), true)
		expected, e := z.EncodeV2()
		must(e)
		eq(t, bytes.Equal(expected, upgraded), true)
		if env.SchemaVersion == 1 {
			eq(t, bytes.Contains(upgraded, []byte("\"revision\":0")), true)
		}
		t.Log("inbox upgraded", env.ID, len(original), len(upgraded))
		must(e)
		eq(t, z.Caption(), "Updated")
		eq(t, bytes.Contains(env.Payload, []byte("PRIVATE")), false)
		if env.ID == "catalog1" {
			eq(t, z.Revision(), 0)
			eq(t, bytes.Equal(a, env.Payload), true)
		} else {
			eq(t, env.ID, "catalog2")
			eq(t, z.Revision(), 7)
			eq(t, bytes.Equal(b, env.Payload), true)
		}
		return exec(c, fmt.Sprintf("INSERT INTO items(id) VALUES(%d)", env.SchemaVersion))
	}, 3, time.Second)
	must(e)
	for i := 0; i < 3; i++ {
		ok, e := iw.Process(ctx)
		must(e)
		eq(t, ok, i < 2)
	}
	eq(t, one(t, f, "SELECT count(*) FROM "+out+" WHERE state='sent'"), 2)
	eq(t, one(t, f, "SELECT count(*) FROM "+f.d.Table("pangolin_events", "inbox")+" WHERE state='processed' AND consumer_group='"+name+"'"), 2)
	eq(t, one(t, f, "SELECT count(*) FROM items WHERE id IN(1,2)"), 2)
	t.Log("VO -> v1 + v2 -> Outbox -> JetStream ACK -> Inbox (duplicate Receive) -> 2 processed; wrong schema rejected; rolled-back child absent")
}
