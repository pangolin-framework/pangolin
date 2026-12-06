package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestCapabilitiesAreTruthful(t *testing.T) {
	c := Capabilities()
	if c.Backend != "sqlite" {
		t.Fatalf("backend wrong: %s", c.Backend)
	}
	if c.RowLevelSecurity {
		t.Fatal("sqlite cannot promise row-level security")
	}
	if c.TransactionReadOnly {
		t.Fatal("sqlite cannot promise engine read-only transactions per operation")
	}
	for _, level := range []uow.Isolation{uow.IsolationDefault, uow.Serializable} {
		if !c.Supports(level) {
			t.Fatalf("supported level missing: %d", level)
		}
	}
	if c.Supports(uow.ReadCommitted) || c.Supports(uow.RepeatableRead) {
		t.Fatal("sqlite must not claim the levels it cannot enforce")
	}
	// Snapshots are detached: mutating a returned slice must not rewrite
	// the admission contract of the next snapshot.
	c.Isolations[0] = uow.Isolation(99)
	if !Capabilities().Supports(uow.Serializable) {
		t.Fatal("capability snapshot is not detached")
	}
	// A caller requiring RLS fails closed on this adapter.
	if err := database.Admit(c, database.Requirements{RowLevelSecurity: true}); !errors.Is(err, database.ErrCapabilityRequired) {
		t.Fatalf("RLS requirement accepted: %v", err)
	}
}

func TestOpenValidation(t *testing.T) {
	if _, err := Open(Config{}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("empty path accepted: %v", err)
	}
	// A shared-cache memory database admits a bounded pool of any size:
	// concurrent RequiresNew transactions each hold their own connection.
	r, err := Open(Config{Path: "memory-db", Memory: true, MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	if r.Pool().Stats().MaxOpenConnections != 2 {
		t.Fatal("memory pool not bounded to the configured size")
	}
	_ = r.Pool().Close()
	// Without an explicit bound the caller owns the pool size.
	unbounded, err := Open(Config{Path: "memory-db-2", Memory: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = unbounded.Pool().Close()
}

func TestIsolationAndReadOnlyPolicies(t *testing.T) {
	for _, level := range []uow.Isolation{uow.IsolationDefault, uow.Serializable} {
		if _, err := isolation(level); err != nil {
			t.Fatalf("admitted level rejected: %d", level)
		}
	}
	for _, level := range []uow.Isolation{uow.ReadCommitted, uow.RepeatableRead, uow.Isolation(99)} {
		if _, err := isolation(level); !errors.Is(err, database.ErrIsolationUnsupported) {
			t.Fatalf("unsupported level admitted: %d", level)
		}
	}
	for _, mode := range []uow.AccessMode{uow.ReadOnly, uow.ReadWrite} {
		if readOnly(mode) {
			t.Fatalf("sqlite must not request engine read-only transactions: %d", mode)
		}
	}
	if commitOutcome(errors.New("anything")) != uow.Unknown {
		t.Fatal("sqlite commit failures must stay unknown")
	}
}

func TestRealSQLiteAdapterSmoke(t *testing.T) {
	r, err := Open(Config{Path: t.TempDir() + "\\adapter.db", MaxOpen: 2, Key: "sqlite-contract"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Pool().Close() }()
	if r.DatabaseKey() != "sqlite-contract" {
		t.Fatalf("key wrong: %s", r.DatabaseKey())
	}
	if r.RequiresTransaction() {
		t.Fatal("sqlite does not require transactions for reads")
	}
	if r.Dialect().Placeholder(1) != "?" {
		t.Fatal("dialect wrong")
	}
	// The resource reports the same truthful capabilities as the package.
	rc, want := r.Capabilities(), Capabilities()
	if rc.Backend != want.Backend || rc.RowLevelSecurity != want.RowLevelSecurity || rc.TransactionReadOnly != want.TransactionReadOnly || !rc.Supports(uow.Serializable) {
		t.Fatalf("resource capabilities differ from the package contract: %+v", rc)
	}
	if _, err := r.Pool().Exec("CREATE TABLE smoke(id TEXT PRIMARY KEY, value INTEGER NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	m, err := uow.NewManager(r, uow.DefaultOptions{DefaultTimeout: 3 * time.Second, CleanupTimeout: time.Second, HookTimeout: 50 * time.Millisecond, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	if err != nil {
		t.Fatal(err)
	}
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "alice", Kind: "user"}, "tenant-a", true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"})
	if err != nil {
		t.Fatal(err)
	}
	err = m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		ex, err := database.Current(c)
		if err != nil {
			return err
		}
		res, err := ex.Exec(c, "INSERT INTO smoke(id,value) VALUES(?,?)", "a", 1)
		if err != nil {
			return err
		}
		if res.RowsAffected != 1 {
			t.Fatalf("rows affected wrong: %d", res.RowsAffected)
		}
		var v int
		if err := ex.QueryRow(c, "SELECT value FROM smoke WHERE id = ?", "a").Scan(&v); err != nil || v != 1 {
			return errors.Join(err, errors.New("value wrong"))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// An explicit unsupported isolation must not be silently downgraded.
	err = m.Within(ctx, uow.Options{Mode: uow.ReadWrite, Isolation: uow.ReadCommitted}, func(context.Context) error { return nil })
	if err == nil {
		t.Fatal("unsupported isolation silently accepted")
	}
}

func TestWrapRequiresValidPool(t *testing.T) {
	if _, err := Wrap(nil, "key"); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("nil pool accepted: %v", err)
	}
	db, err := sql.Open("sqlite", t.TempDir()+"\\wrap.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err := Wrap(db, "wrapped")
	if err != nil {
		t.Fatal(err)
	}
	if r.DatabaseKey() != "wrapped" {
		t.Fatalf("wrapped key wrong: %s", r.DatabaseKey())
	}
}

// TestForeignKeysOnEveryPooledConnection proves the adapter enables the
// foreign_keys PRAGMA on every connection the pool opens, not only the
// first, and that a composite-owner foreign key really rejects rows whose
// owner parts do not match a parent row.
func TestForeignKeysOnEveryPooledConnection(t *testing.T) {
	r, err := Open(Config{Path: t.TempDir() + "\\fk.db", MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Pool().Close() }()
	ctx := context.Background()
	if _, err := r.Pool().ExecContext(ctx, "CREATE TABLE owner_parent(tenant_id TEXT NOT NULL, scope_kind TEXT NOT NULL, scope_id TEXT NOT NULL, id TEXT NOT NULL, PRIMARY KEY(tenant_id, scope_kind, scope_id, id))"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Pool().ExecContext(ctx, "CREATE TABLE owner_child(tenant_id TEXT NOT NULL, scope_kind TEXT NOT NULL, scope_id TEXT NOT NULL, id TEXT NOT NULL, value INTEGER NOT NULL, PRIMARY KEY(tenant_id, scope_kind, scope_id, id), FOREIGN KEY(tenant_id, scope_kind, scope_id, id) REFERENCES owner_parent(tenant_id, scope_kind, scope_id, id))"); err != nil {
		t.Fatal(err)
	}
	// One parent row per pooled connection so each can commit its own
	// valid child row without colliding on the composite primary key.
	parent, err := r.Pool().PrepareContext(ctx, "INSERT INTO owner_parent VALUES('tenant-a','tenant','tenant-a',?)")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	for i := range 2 {
		if _, err := parent.ExecContext(ctx, "parent-"+fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	// Hold two connections of the bounded pool simultaneously; each must
	// enforce the composite-owner foreign key. A row for another owner
	// with no matching parent must be rejected on every connection.
	conns := make([]*sql.Conn, 2)
	for i := range conns {
		c, err := r.Pool().Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conns[i] = c
	}
	for i, c := range conns {
		tx, err := c.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO owner_child VALUES('tenant-other','tenant','tenant-other','parent-1',1)")
		_ = tx.Rollback()
		if err == nil {
			t.Fatalf("connection %d accepted a composite-owner foreign key violation", i)
		}
		// A matching owner is accepted on the same connection.
		tx2, err := c.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx2.ExecContext(ctx, "INSERT INTO owner_child VALUES('tenant-a','tenant','tenant-a',?,?)", "parent-"+fmt.Sprint(i), i)
		if cerr := tx2.Commit(); cerr != nil {
			t.Fatal(cerr)
		}
		if err != nil {
			t.Fatalf("connection %d rejected a valid owner row: %v", i, err)
		}
	}
}

// TestConcurrentFileWritesRespectDefaultBusyTimeout verifies that a default
// file-backed SQLite resource enables WAL and busy_timeout on every pooled
// connection so concurrent multi-connection writers serialize cleanly instead
// of immediately failing with SQLITE_BUSY.
func TestConcurrentFileWritesRespectDefaultBusyTimeout(t *testing.T) {
	r, err := Open(Config{Path: filepath.Join(t.TempDir(), "concurrent.db"), MaxOpen: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Pool().Close() }()
	ctx := context.Background()
	if _, err := r.Pool().ExecContext(ctx, "CREATE TABLE kv(k TEXT PRIMARY KEY, v INTEGER NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	m, err := uow.NewManager(r, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         50 * time.Millisecond,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "alice", Kind: "user"}, "tenant-a", true
	})
	boundCtx, err := resolver.Bind(ctx, scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	const workers, perWorker = 8, 10
	errs := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			for i := 0; i < perWorker; i++ {
				err := m.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
					ex, err := database.Current(c)
					if err != nil {
						return err
					}
					_, err = ex.Exec(c, "INSERT OR REPLACE INTO kv(k,v) VALUES(?,?)", fmt.Sprintf("k-%d-%d", w, i), i)
					return err
				})
				if err != nil {
					errs <- err
				}
			}
		}(w)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent file-backed SQLite write failed: %v", err)
	}
	var count int
	if err := r.Pool().QueryRowContext(ctx, "SELECT COUNT(*) FROM kv").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != workers*perWorker {
		t.Fatalf("committed rows = %d, want %d", count, workers*perWorker)
	}
}

func TestWithDefaultPragmasStripsForeignKeyBypassesAndIgnoresPathSubstrings(t *testing.T) {
	// 1. Malformed query fails closed.
	if _, err := Open(Config{Path: filepath.Join(t.TempDir(), "bad.db") + "?%zz"}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("malformed query accepted: %v", err)
	}

	// 2. Adversarial DSNs attempting to disable foreign_keys via _fk, _foreign_keys,
	// or _pragma MUST all still enforce PRAGMA foreign_keys = 1 on real SQLite.
	adversarialQueries := []string{
		"?_fk=0",
		"?_foreign_keys=0",
		"?_FK=off&_FOREIGN_KEYS=false",
		"?_pragma=foreign_keys(0)",
		"?_pragma=foreign_keys=off",
		"?_pragma=FOREIGN_KEYS(OFF)",
		"?_pragma=main.foreign_keys=0",
		"?_fk=0&_foreign_keys=0&_pragma=foreign_keys(0)&_pragma=foreign_keys=off&_pragma=temp_store(memory)",
	}
	for i, qs := range adversarialQueries {
		t.Run(fmt.Sprintf("adv-%d", i), func(t *testing.T) {
			r, err := Open(Config{Path: filepath.Join(t.TempDir(), "adv.db") + qs, MaxOpen: 2})
			if err != nil {
				t.Fatalf("Open(%s): %v", qs, err)
			}
			defer func() { _ = r.Pool().Close() }()
			var fk int
			if err := r.Pool().QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
				t.Fatalf("foreign_keys bypassed by %s: fk=%d err=%v", qs, fk, err)
			}
			if _, err := r.Pool().Exec("CREATE TABLE p(id TEXT PRIMARY KEY); CREATE TABLE c(pid TEXT REFERENCES p(id));"); err != nil {
				t.Fatalf("schema: %v", err)
			}
			if _, err := r.Pool().Exec("INSERT INTO c(pid) VALUES('missing-parent')"); err == nil {
				t.Fatalf("foreign key violation accepted under %s", qs)
			}
		})
	}

	// 3. Path containing "busy_timeout" and "journal_mode" must NOT prevent query defaults.
	trickyDir := filepath.Join(t.TempDir(), "busy_timeout_journal_mode")
	if err := os.MkdirAll(trickyDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	rPath, err := Open(Config{Path: filepath.Join(trickyDir, "app.db")})
	if err != nil {
		t.Fatalf("Open tricky path: %v", err)
	}
	defer func() { _ = rPath.Pool().Close() }()
	if rPath.Pool().Stats().MaxOpenConnections != defaultFileMaxOpen {
		t.Fatalf("default file MaxOpen = %d, want %d", rPath.Pool().Stats().MaxOpenConnections, defaultFileMaxOpen)
	}
	var timeout int
	if err := rPath.Pool().QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
		t.Fatalf("busy_timeout not defaulted for tricky path: got %d err=%v", timeout, err)
	}
	var jmode string
	if err := rPath.Pool().QueryRow("PRAGMA journal_mode").Scan(&jmode); err != nil || !strings.EqualFold(jmode, "wal") {
		t.Fatalf("journal_mode not defaulted to WAL for tricky path: got %q err=%v", jmode, err)
	}

	// 4. Caller-supplied query pragmas for busy_timeout and journal_mode are respected.
	rCustom, err := Open(Config{Path: filepath.Join(t.TempDir(), "custom.db") + "?_pragma=busy_timeout(1234)&_pragma=main.journal_mode(DELETE)"})
	if err != nil {
		t.Fatalf("Open custom pragmas: %v", err)
	}
	defer func() { _ = rCustom.Pool().Close() }()
	if err := rCustom.Pool().QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 1234 {
		t.Fatalf("custom busy_timeout = %d, want 1234 (err=%v)", timeout, err)
	}
	if err := rCustom.Pool().QueryRow("PRAGMA journal_mode").Scan(&jmode); err != nil || !strings.EqualFold(jmode, "delete") {
		t.Fatalf("custom journal_mode = %q, want delete (err=%v)", jmode, err)
	}

	// 5. Shorthand _busy_timeout and _journal_mode query params are also respected.
	rShort, err := Open(Config{Path: filepath.Join(t.TempDir(), "short.db") + "?_busy_timeout=2345&_journal_mode=TRUNCATE"})
	if err != nil {
		t.Fatalf("Open shorthand pragmas: %v", err)
	}
	defer func() { _ = rShort.Pool().Close() }()
	if err := rShort.Pool().QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 2345 {
		t.Fatalf("shorthand busy_timeout = %d, want 2345 (err=%v)", timeout, err)
	}
	if err := rShort.Pool().QueryRow("PRAGMA journal_mode").Scan(&jmode); err != nil || !strings.EqualFold(jmode, "truncate") {
		t.Fatalf("shorthand journal_mode = %q, want truncate (err=%v)", jmode, err)
	}
}

func TestConcurrentReadThenWriteAndNestedRequiresNewOnFileSQLite(t *testing.T) {
	r, err := Open(Config{Path: filepath.Join(t.TempDir(), "rw_nested.db"), MaxOpen: 6})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = r.Pool().Close() }()

	ctx := context.Background()
	if _, err := r.Pool().ExecContext(ctx, "CREATE TABLE counter(id INTEGER PRIMARY KEY, v INTEGER NOT NULL); INSERT INTO counter VALUES(1, 0);"); err != nil {
		t.Fatalf("schema: %v", err)
	}

	m, err := uow.NewManager(r, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         50 * time.Millisecond,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "alice", Kind: "user"}, "tenant-a", true
	})
	boundCtx, err := resolver.Bind(ctx, scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}

	// 1. Concurrent read-then-write UOWs serialize cleanly with zero SQLITE_BUSY upgrades.
	const workers, iters = 8, 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, workers*iters)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < iters; i++ {
				err := m.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
					ex, err := database.Current(c)
					if err != nil {
						return err
					}
					var cur int
					if err := ex.QueryRow(c, "SELECT v FROM counter WHERE id = 1").Scan(&cur); err != nil {
						return err
					}
					_, err = ex.Exec(c, "UPDATE counter SET v = ? WHERE id = 1", cur+1)
					return err
				})
				if err != nil {
					errs <- err
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read-then-write failed: %v", err)
	}
	var total int
	if err := r.Pool().QueryRowContext(ctx, "SELECT v FROM counter WHERE id = 1").Scan(&total); err != nil {
		t.Fatalf("query total: %v", err)
	}
	if total != workers*iters {
		t.Fatalf("counter = %d, want %d", total, workers*iters)
	}

	// 2. Nested RequiresNew ReadWrite inside parent ReadWrite commits independently of parent rollback.
	sentinel := errors.New("rollback-parent")
	err = m.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if err := m.Within(c, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(child context.Context) error {
			ex, err := database.Current(child)
			if err != nil {
				return err
			}
			_, err = ex.Exec(child, "UPDATE counter SET v = v + 10 WHERE id = 1")
			return err
		}); err != nil {
			return err
		}
		ex, err := database.Current(c)
		if err != nil {
			return err
		}
		if _, err := ex.Exec(c, "UPDATE counter SET v = v + 100 WHERE id = 1"); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected parent rollback sentinel, got %v", err)
	}
	if err := r.Pool().QueryRowContext(ctx, "SELECT v FROM counter WHERE id = 1").Scan(&total); err != nil {
		t.Fatalf("query total after nested RequiresNew: %v", err)
	}
	if total != workers*iters+10 {
		t.Fatalf("counter after nested RequiresNew = %d, want %d", total, workers*iters+10)
	}

	// 3. Blocked ReadWrite waiter respects context cancellation without leaking write semaphore.
	holding := make(chan struct{})
	release := make(chan struct{})
	doneHolder := make(chan error, 1)
	go func() {
		doneHolder <- m.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding
	shortCtx, cancel := context.WithTimeout(boundCtx, 30*time.Millisecond)
	defer cancel()
	if err := m.Within(shortCtx, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded while writer holds lock, got %v", err)
	}
	close(release)
	if err := <-doneHolder; err != nil {
		t.Fatalf("holder failed: %v", err)
	}

	// 4. Begin error releases writeSem cleanly; writeLockTx delegates Release & CommitFailureOutcome.
	if _, _, err := r.Begin(context.Background(), uow.EffectiveOptions{Mode: uow.ReadWrite, Transactional: true, DatabaseKey: r.DatabaseKey()}); !errors.Is(err, uow.ErrResourceMismatch) {
		t.Fatalf("expected ErrResourceMismatch on missing scope, got %v", err)
	}
	// Verify writeLockTx fallback methods when inner tx is minimal.
	sem := make(chan struct{}, 1)
	sem <- struct{}{}
	wt := &writeLockTx{inner: stubMinimalTx{}, sem: sem}
	if err := wt.Prepare(ctx); err != nil {
		t.Fatalf("minimal Prepare: %v", err)
	}
	if wt.CommitFailureOutcome(errors.New("x")) != uow.Unknown {
		t.Fatalf("minimal CommitFailureOutcome not Unknown")
	}
	if err := wt.Release(ctx); err != nil {
		t.Fatalf("minimal Release: %v", err)
	}
	select {
	case sem <- struct{}{}:
		<-sem
	default:
		t.Fatalf("writeLockTx.Release did not release semaphore")
	}
}

type stubMinimalTx struct{}

func (stubMinimalTx) Commit(context.Context) error   { return nil }
func (stubMinimalTx) Rollback(context.Context) error { return nil }
