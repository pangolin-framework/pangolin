package nested

import (
	"bytes"
	"database/sql"
	"errors"
	driver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgxpool"
	db "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	td "github.com/pangolin-framework/pangolin/persistence/tenantdb"
	ts "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type cut struct {
	before   bool
	hit, got atomic.Int32
}
type wireConn struct {
	net.Conn
	f     *cut
	armed bool
}

func (d *cut) dial(c C, n, a string) (net.Conn, error) {
	x, e := new(net.Dialer).DialContext(c, n, a)
	if e != nil {
		return nil, e
	}
	return &wireConn{x, d, false}, nil
}
func (w *wireConn) Write(p []byte) (int, error) {
	if bytes.Contains(bytes.ToUpper(p), []byte("COMMIT")) && w.f.hit.CompareAndSwap(0, 1) {
		if w.f.before {
			w.Conn.Close()
			return 0, io.ErrClosedPipe
		}
		w.armed = true
	}
	return w.Conn.Write(p)
}
func (w *wireConn) Read(p []byte) (int, error) {
	n, e := w.Conn.Read(p)
	if n > 0 && w.armed {
		w.armed = false
		w.f.got.Store(int32(n))
		w.Conn.Close()
		return 0, io.ErrUnexpectedEOF
	}
	return n, e
}
func dsn(engine db.Engine, second bool) string {
	pw := os.Getenv("NESTED_SECRET")
	if engine == "postgres" {
		port, user := "5432", "pangolin_app"
		if second {
			port, user = "5433", "postgres"
		}
		return "postgres://" + user + ":" + pw + "@127.0.0.1:" + port + "/postgres?sslmode=disable"
	}
	port := "3306"
	if second {
		port = "3307"
	}
	return "root:" + pw + "@tcp(127.0.0.1:" + port + ")/probe?parseTime=true"
}
func target(ctx C, engine db.Engine, s string, d *cut) (db.Resource, func() error, error) {
	switch engine {
	case "postgres":
		cfg, e := pgxpool.ParseConfig(s)
		must(e)
		if d != nil {
			cfg.ConnConfig.DialFunc = d.dial
		}
		p, e := pgxpool.NewWithConfig(ctx, cfg)
		must(e)
		return &postgres.Resource{Pool: p}, func() error { p.Close(); return nil }, nil
	case "mysql":
		cfg, e := driver.ParseDSN(s)
		must(e)
		if d != nil {
			cfg.DialFunc = d.dial
		}
		p, e := mysql.Open(mysql.Config{DSNConfig: cfg})
		must(e)
		return p, p.Pool().Close, nil
	default:
		p, e := sqlite.Open(sqlite.Config{Path: s})
		must(e)
		return p, p.Pool().Close, nil
	}
}
func fault(t *testing.T, f *fixture, before bool) {
	d := &cut{before: before}
	r, close, e := target(f.ctx, f.d.Engine, dsn(f.d.Engine, false), d)
	must(e)
	defer close()
	f.manager(r)

	e = f.m.Within(f.ctx, rw, func(c C) error { f.add(c, 1); return f.nested(c, func(ch C) error { f.add(ch, 2); return nil }) })
	t.Log("before", before, "matched", d.hit.Load(), "discarded bytes", d.got.Load(), "error", e)
	eq(t, d.hit.Load(), 1)
	eq(t, d.got.Load() > 0, !before)
	var u uow.Error
	eq(t, errors.As(e, &u), true)
	eq(t, u.Outcome(), uow.Unknown)
	check(t, e, uow.ErrCommitUnknown)
	eq(t, problem(t, e).Outcome, "unknown")
	want := "1 2"
	if before {
		want = ""
	}
	f.verify(want, want, "1 2", "fail1:U fail2:U end1:U end2:U")
	must(f.m.Within(f.ctx, rw, func(c C) error { return exec(c, "INSERT INTO items(id)VALUES(9)") }))
	eq(t, one(t, f, "SELECT count(*) FROM items WHERE id=9"), 1)
}
func reroute(t *testing.T, f *fixture) {
	engine := f.d.Engine
	a, b := dsn(engine, false), dsn(engine, true)
	name := string(engine)
	if name == "postgres" {
		name = "pgx"
	}
	if engine == "sqlite" {
		a = filepath.Join(t.TempDir(), "a.db")
		b = filepath.Join(t.TempDir(), "b.db")
	}
	open := func(s string, create bool) *sql.DB {
		p, e := sql.Open(name, s)
		must(e)
		t.Cleanup(func() { p.Close() })
		if create {
			_, e = p.Exec("CREATE TABLE items(id INT PRIMARY KEY,val INT DEFAULT 0)")
			must(e)
		}
		return p
	}
	pa, pb := open(a, engine == "sqlite"), open(b, true)
	store, e := ts.NewStore(f.admin, f.d)
	must(e)
	ms, e := keyring.NewMemoryStore()
	must(e)
	ring, e := keyring.NewManager(ms)
	must(e)
	enc, e := keyring.NewAESGCMEncryptor(ring, true)
	must(e)
	var closed []bool
	cache, e := td.NewPoolCache(td.CacheConfig{Opener: func(ctx C, dr db.Engine, s string) (db.Resource, func() error, error) {
		eq(t, dr, engine)
		eq(t, s == a || s == b, true)
		r, release, e := target(ctx, dr, s, nil)
		return r, func() error { closed = append(closed, s == a); return release() }, e
	}})
	must(e)
	defer cache.Close()
	router, e := td.NewTenantResourceRouter(td.RouterConfig{RequireDedicated: true, Cache: cache, Store: store, Encryptor: enc})
	must(e)
	set := func(s string) { _, e := router.SetTenantDatabase(f.ctx, "t1", engine, s, td.StateActive); must(e) }
	set(a)
	m, e := uow.NewManager(router, opts())
	must(e)
	f.m = m
	write := func(id string) func(C) error {
		return func(c C) error { return exec(c, "INSERT INTO items(id) VALUES("+id+")") }
	}
	must(m.Within(f.ctx, rw, func(c C) error {
		must(write("1")(c))
		set(b)
		eq(t, len(closed), 0)
		must(f.nested(c, write("2")))
		check(t, f.nested(c, func(ch C) error { must(write("3")(ch)); return expired }), expired)
		eq(t, query(c, "SELECT count(*) FROM items"), 2)
		er := m.Within(c, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, write("4"))
		if engine == "sqlite" && errors.Is(er, uow.ErrSQLiteWriterConflict) {
			t.Log("SQLite second writer refused", er)
		} else {
			must(er)
		}
		eq(t, len(closed), 0)
		return nil
	}))
	eq(t, closed, []bool{true})
	must(m.Within(f.ctx, rw, write("5")))
	cache.EvictTenant("t1")
	eq(t, closed, []bool{true, false})
	rows := func(p *sql.DB) string {
		rs, e := p.Query("SELECT id FROM items ORDER BY id")
		must(e)
		defer rs.Close()
		var ids []string
		for rs.Next() {
			var id string
			must(rs.Scan(&id))
			ids = append(ids, id)
		}
		must(rs.Err())
		return strings.Join(ids, ",")
	}
	x, y := rows(pa), rows(pb)
	t.Log("physical A", x, "physical B", y)
	eq(t, x, "1,2")
	eq(t, y == "4,5", true)
}
func setupTenant(f *fixture) {
	files := ts.MigrationsFor(f.d.Engine)
	names, e := fs.Glob(files, "*.sql")
	must(e)
	for _, n := range names {
		data, e := fs.ReadFile(files, n)
		must(e)
		_, e = f.admin.Exec(strings.Split(string(data), "-- +goose Down")[0])
		must(e)
	}
}
func opts() uow.DefaultOptions {
	return uow.DefaultOptions{DefaultTimeout: 12 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: time.Second, MaxRequiresNewDepth: 3, DefaultIsolation: uow.Serializable}
}
