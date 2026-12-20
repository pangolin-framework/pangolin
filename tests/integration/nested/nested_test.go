package nested

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	store "github.com/pangolin-framework/pangolin/tools/vogen/fixture"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	ev "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/events/outbox"
	db "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	web "github.com/pangolin-framework/pangolin/transport/http"
)

type C = context.Context

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func eq(t *testing.T, a, b any) {
	t.Helper()
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("got %v want %v", a, b)
	}
}
func check(t *testing.T, e, target error) {
	t.Helper()
	if !errors.Is(e, target) {
		t.Fatalf("%+v does not contain %v", e, target)
	}
}
func exec(c C, q string) error {
	x, e := db.Current(c)
	if e != nil {
		return e
	}
	_, e = x.Exec(c, q)
	return e
}
func query(c C, q string) int {
	x, e := db.Current(c)
	must(e)
	var n int
	must(x.QueryRow(c, q).Scan(&n))
	return n
}

var rw = uow.Options{Mode: uow.ReadWrite}
var expired = web.NewProblemError(409, "COUPON_EXPIRED", errors.New("private_sql_marker"))

func problem(t *testing.T, e error) web.Problem {
	r := httptest.NewRecorder()
	web.WriteError(r, httptest.NewRequest("POST", "/order", nil), e)
	var p web.Problem
	must(json.Unmarshal(r.Body.Bytes(), &p))
	eq(t, strings.Contains(r.Body.String(), "private_sql_marker"), false)
	eq(t, p.OperationID != "", true)
	t.Log("Problem", r.Body.String())
	return p
}

type trackedStore struct {
	outbox.Store
	f *fixture
}

func (s trackedStore) Append(c C, e distributed.Envelope, raw []byte) error {
	s.f.appended = append(s.f.appended, e.ID)
	return s.Store.Append(c, e, raw)
}

type fixture struct {
	appended      []string
	validate      func(json.RawMessage) error
	ptr           string
	t             *testing.T
	ctx           C
	admin         *sql.DB
	res           db.Resource
	d             db.Dialect
	m             uow.UnitOfWorkManager
	bus           *local.Bus
	pub           *outbox.Publisher
	events, hooks []string
	onEvent       func(C, string) error
}

func open(t *testing.T, name string) *fixture {
	ctx := context.Background()
	f := &fixture{t: t}
	var e error
	password := os.Getenv("NESTED_SECRET")
	if name != "sqlite" {
		eq(t, len(password), 32)
		eq(t, strings.Trim(password, "0123456789abcdef"), "")
	}
	switch name {
	case "postgres":
		dsn := "@127.0.0.1:" + os.Getenv("NESTED_PG") + "/postgres?sslmode=disable"
		f.admin, e = sql.Open("pgx", "postgres://postgres:"+password+dsn)
		must(e)
		_, e = f.admin.Exec("CREATE ROLE pangolin_app LOGIN PASSWORD '" + password + "'; CREATE ROLE pangolin_worker;")
		must(e)
		pool, e := pgxpool.New(ctx, "postgres://pangolin_app:"+password+dsn)
		must(e)
		t.Cleanup(pool.Close)
		f.res = &postgres.Resource{Pool: pool}
	case "mysql":
		dsn := "root:" + password + "@tcp(127.0.0.1:" + os.Getenv("NESTED_MY") + ")/probe?parseTime=true"
		f.admin, e = sql.Open("mysql", dsn+"&multiStatements=true")
		must(e)
		r, e := mysql.Open(mysql.Config{DSN: dsn})
		must(e)
		t.Cleanup(func() { r.Pool().Close() })
		f.res = r
	case "sqlite":
		path := filepath.Join(t.TempDir(), "check.db")
		r, e := sqlite.Open(sqlite.Config{Path: path})
		must(e)
		f.res = r
		t.Cleanup(func() { r.Pool().Close() })
		f.admin, e = sql.Open("sqlite", path)
		must(e)
	}
	t.Cleanup(func() { f.admin.Close() })
	version := "SELECT VERSION()"
	if name == "sqlite" {
		version = "SELECT sqlite_version()"
	}
	var v string
	must(f.admin.QueryRow(version).Scan(&v))
	t.Log(v)
	f.d = f.res.Dialect()
	files := ev.MigrationsFor(f.d.Engine)
	paths, e := fs.Glob(files, "*.sql")
	must(e)
	for _, p := range paths {
		b, e := fs.ReadFile(files, p)
		must(e)
		_, e = f.admin.Exec(strings.Split(string(b), "-- +goose Down")[0])
		must(e)
	}
	_, e = f.admin.Exec("CREATE TABLE items(id INT PRIMARY KEY, val INT DEFAULT 0)")
	must(e)
	if name == "postgres" {
		_, e = f.admin.Exec("GRANT SELECT,INSERT,UPDATE ON items TO pangolin_app")
		must(e)
	}
	reg, e := distributed.NewRegistry(distributed.Schema{Type: "test.event", Version: 1, Validate: func(p json.RawMessage) error {
		if f.validate != nil {
			return f.validate(p)
		}
		return nil
	}})
	must(e)
	store, e := ev.NewStore(f.admin, f.d, outbox.Policy{Lease: time.Minute, SendTimeout: time.Second, RetryInitial: time.Second, RetryMax: time.Minute, MaxAttempts: 3})
	must(e)
	f.pub, e = outbox.NewPublisher(reg, trackedStore{store, f})
	must(e)
	f.bus, e = local.NewBus(local.Limits{MaxEventsPerUOW: 4, MaxDispatchDepth: 4}, local.Handler{Event: (*string)(nil), Handle: func(c C, a any) error { f.ptr = *a.(*string); return nil }}, local.Handler{Event: "", Handle: func(c C, a any) error {
		k := a.(string)
		f.events = append(f.events, k)
		if f.onEvent != nil {
			return f.onEvent(c, k)
		}
		return nil
	}})
	must(e)
	resolver := scope.NewTenantResolver(func(C) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "tester", Kind: "user"}, "t1", true
	})
	f.ctx, e = resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	must(e)
	f.manager(f.res)

	return f
}
func (f *fixture) manager(base uow.Resource) {
	var e error
	f.m, e = uow.NewManager(&ev.Resource{Base: base, Local: f.bus, Publisher: f.pub}, uow.DefaultOptions{DefaultTimeout: 15 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 3, DefaultIsolation: uow.Serializable})
	must(e)
}
func (f *fixture) reset(t *testing.T) {
	f.t = t
	f.appended = nil
	f.events = nil
	f.hooks = nil
	f.onEvent = nil
	f.manager(f.res)
	for _, q := range []string{"DELETE FROM items", "DELETE FROM " + f.d.Table("pangolin_events", "outbox"), "UPDATE " + f.d.Table("pangolin_events", "queue_counters") + " SET used_count=0"} {
		_, e := f.admin.Exec(q)
		must(e)
	}
}
func (f *fixture) add(c C, id int) {
	k := fmt.Sprint(id)
	must(exec(c, "INSERT INTO items(id) VALUES("+k+")"))
	must(f.bus.Enqueue(c, k))
	env, e := distributed.NewEnvelope(c, "probe", "test.event", 1, map[string]int{"id": id}, distributed.WithEventID(k))
	must(e)
	must(f.pub.Publish(c, env))
	s, ok := f.m.Current(c)
	eq(f.t, ok, true)
	hook := func(tag string) func(C, uow.Completion) error {
		return func(h C, r uow.Completion) error {
			_, active := uow.Current(h)
			eq(f.t, active, false)
			_, bounded := h.Deadline()
			eq(f.t, bounded, true)
			if r.Outcome == uow.Committed {
				eq(f.t, r.Err, nil)
			} else {
				eq(f.t, r.Err != nil, true)
			}
			eq(f.t, r.OperationID != "", true)
			f.hooks = append(f.hooks, tag+k+":"+[]string{"N", "C", "NT", "R", "U"}[r.Outcome])
			return nil
		}
	}
	must(s.OnCompleted(hook("ok")))
	must(s.OnFailed(hook("fail")))
	must(s.OnDisposed(hook("end")))
}
func (f *fixture) verify(items, out, events, hooks string) {
	f.t.Helper()
	read := func(q string) string {
		rows, e := f.admin.Query(q)
		must(e)
		defer rows.Close()
		var ss []string
		for rows.Next() {
			var s string
			must(rows.Scan(&s))
			ss = append(ss, s)
		}
		must(rows.Err())
		return strings.Join(ss, " ")
	}
	got := []string{read("SELECT id FROM items ORDER BY id"), read("SELECT event_id FROM " + f.d.Table("pangolin_events", "outbox") + " ORDER BY event_id"), strings.Join(f.events, " "), strings.Join(f.hooks, " ")}
	f.t.Logf("rows=%q outbox=%q local=%q callbacks=%q", got[0], got[1], got[2], got[3])
	if out != "" && out == items {
		eq(f.t, strings.Join(f.appended, " "), events)
	}
	eq(f.t, strings.Join(got, "|"), strings.Join([]string{items, out, events, hooks}, "|"))
	eq(f.t, read("SELECT used_count FROM "+f.d.Table("pangolin_events", "queue_counters")+" WHERE queue='outbox'"), len(strings.Fields(out)))
}
func TestNested(t *testing.T) {
	engines := os.Getenv("NESTED_ENGINES")
	if engines == "" {
		engines = "sqlite"
	}
	for _, name := range strings.Split(engines, ",") {
		t.Run(name, func(t *testing.T) {
			f := open(t, name)
			run := func(n string, fn func(*testing.T)) { t.Run(n, func(t *testing.T) { f.reset(t); fn(t) }) }
			run("route", func(t *testing.T) { setupTenant(f); reroute(t, f) })
			if name != "sqlite" {
				for _, before := range []bool{true, false} {
					run(fmt.Sprintf("commit_loss_before_%t", before), func(t *testing.T) { fault(t, f, before) })
				}
			}
			fixed(f, run)
			review(f, run)
			reviewMore(f, run)
			eventCases(f, run)
			controlCases(f, run)
			historyCases(f, run)
			run("audit_idempotency", func(t *testing.T) { account(t, f) })
			deep(f, run)
			phase(f, run)
			limits(f, run)
			publicTests(f, run)
			boundaryTests(f, run)
			edges(f, run)
			if os.Getenv("NESTED_JS") == "1" {
				run("deep_cross", func(t *testing.T) { crossFlow(t, f) })
				for _, extra := range []int{-1, 0, 1} {
					run(fmt.Sprintf("broker_%d", extra), func(t *testing.T) { budget(t, f, extra) })
				}
			}
			run("wire_roundtrip", func(t *testing.T) {
				offer := store.Sample("Updated")
				_, bad := distributed.NewEnvelope(f.ctx, "store", "test.event", 1, offer)
				check(t, bad, distributed.ErrSchemaUnsupported)
				payload, e := offer.EncodeV2()
				must(e)
				must(f.m.Within(f.ctx, rw, func(c C) error {
					return f.nested(c, func(x C) error {
						env, e := distributed.NewEnvelope(x, "store", "test.event", 1, json.RawMessage(payload), distributed.WithEventID("offer"))
						if e != nil {
							return e
						}
						return f.pub.Publish(x, env)
					})
				}))
				var raw []byte
				must(f.admin.QueryRow("SELECT envelope FROM " + f.d.Table("pangolin_events", "outbox") + " WHERE event_id='offer'").Scan(&raw))
				env, e := distributed.Decode(raw)
				must(e)
				var saved store.Offer
				must(saved.ReadV2(env.Payload))
				got, e := saved.EncodeV2()
				must(e)
				eq(t, bytes.Equal(got, payload), true)
				eq(t, saved.Caption(), "Updated")
				eq(t, saved.Revision(), 7)
				eq(t, bytes.Contains(raw, []byte("PRIVATE_KEYWORD")), false)
			})
			run("isolation", func(t *testing.T) {
				must(f.m.Within(f.ctx, rw, func(c C) error {
					f.add(c, 1)
					err := f.nested(c, func(x C) error { f.add(x, 2); return expired })
					check(t, err, uow.ErrNestedRolledBack)
					check(t, err, expired)
					must(uow.RollbackStatus(c))
					return f.nested(c, func(x C) error { f.add(x, 3); return nil })
				}))
				f.verify("1 3", "1 3", "1 3", "ok1:C ok3:C end1:C fail2:R end2:R end3:C")
			})
			run("duplicate", func(t *testing.T) {
				must(f.m.Within(f.ctx, rw, func(c C) error {
					must(exec(c, "INSERT INTO items(id) VALUES(1)"))
					err := f.nested(c, func(x C) error { return exec(x, "INSERT INTO items(id) VALUES(1)") })
					check(t, err, uow.ErrNestedRolledBack)
					return exec(c, "INSERT INTO items(id) VALUES(2)")
				}))
				eq(t, one(t, f, "SELECT count(*) FROM items"), 2)
			})
			run("force", func(t *testing.T) {
				err := f.m.Within(f.ctx, rw, func(c C) error {
					e := f.nested(c, func(x C) error { f.add(x, 2); return uow.ForceRootRollback(x, expired) })
					blocked(t, c, e, expired)
					return nil
				})
				check(t, err, uow.ErrRollbackOnly)
				f.verify("", "", "", "fail2:R end2:R")
			})
		})
	}
}
func one(t *testing.T, f *fixture, q string) int {
	t.Helper()
	var n int
	must(f.admin.QueryRow(q).Scan(&n))
	return n
}
func (f *fixture) nested(c C, fn func(C) error) error {
	return f.m.Within(c, uow.Options{Propagation: uow.Nested}, fn)
}
func blocked(t *testing.T, c C, e, cause error) {
	t.Helper()
	var stop *uow.RootRollbackOnlyError
	eq(t, errors.As(e, &stop), true)
	check(t, e, uow.ErrRollbackOnly)
	check(t, e, cause)
	s, _ := uow.Current(c)
	eq(t, stop.OperationID, s.ID())
	check(t, uow.RollbackStatus(c), cause)
	check(t, exec(c, "INSERT INTO items(id) VALUES(99)"), uow.ErrRollbackOnly)
	t.Log("immediately at nested boundary", stop, "cause", cause)
}

type broken struct {
	uow.Resource
	mode string
}

func (b broken) DatabaseKey() string {
	return b.Resource.(interface{ DatabaseKey() string }).DatabaseKey()
}

type badTx struct {
	uow.Transaction
	mode string
}

var lost = errors.New("simulated acknowledgement lost")

func (b broken) Begin(c C, o uow.EffectiveOptions) (C, uow.Transaction, error) {
	c, tx, e := b.Resource.Begin(c, o)
	if e != nil {
		return c, tx, e
	}
	return c, badTx{tx, b.mode}, nil
}
func (b badTx) Rollback(c C) error {
	e := b.Transaction.Rollback(c)
	if b.mode == "cleanup" {
		return errors.Join(e, lost)
	}
	return e
}
func (b badTx) Commit(c C) error {
	e := b.Transaction.Commit(c)
	if b.mode == "commit" {
		return errors.Join(e, lost)
	}
	return e
}
func (b badTx) Release(c C) error {
	if v, ok := b.Transaction.(interface{ Release(C) error }); ok {
		return v.Release(c)
	}
	return nil
}
