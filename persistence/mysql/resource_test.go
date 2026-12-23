package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/pangolin-framework/pangolin/internal/savepoint"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestCapabilitiesAreTruthful(t *testing.T) {
	c := Capabilities()
	if c.Backend != "mysql" {
		t.Fatalf("backend wrong: %s", c.Backend)
	}
	// MySQL has no engine row-level security; the adapter must never
	// promise it and a caller requiring it must fail closed.
	if c.RowLevelSecurity {
		t.Fatal("mysql cannot promise row-level security")
	}
	if err := database.Admit(c, database.Requirements{RowLevelSecurity: true}); !errors.Is(err, database.ErrCapabilityRequired) {
		t.Fatalf("RLS requirement accepted: %v", err)
	}
	// MySQL does enforce read-only transactions and isolation levels.
	if !c.TransactionReadOnly {
		t.Fatal("mysql does enforce READ ONLY transactions")
	}
	for _, level := range []uow.Isolation{uow.ReadCommitted, uow.RepeatableRead, uow.Serializable} {
		if !c.Supports(level) {
			t.Fatalf("supported level missing: %d", level)
		}
	}
	// Snapshots are detached: mutating a returned slice must not rewrite
	// the admission contract of the next snapshot.
	c.Isolations[0] = uow.Isolation(99)
	if !Capabilities().Supports(uow.ReadCommitted) {
		t.Fatal("capability snapshot is not detached")
	}
}

func TestOpenValidation(t *testing.T) {
	if _, err := Open(Config{}); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("empty configuration accepted: %v", err)
	}
	// sql.Open is lazy: a syntactically valid DSN opens without connecting,
	// so configuration assembly can be verified without credentials.
	r, err := Open(Config{DSN: "user:pass@tcp(127.0.0.1:1)/db", MaxOpen: 4, Key: "mysql-contract"})
	if err != nil {
		t.Fatal(err)
	}
	if r.DatabaseKey() != "mysql-contract" {
		t.Fatalf("key wrong: %s", r.DatabaseKey())
	}
	if r.RequiresTransaction() {
		t.Fatal("mysql does not require transactions for reads")
	}
	if r.Dialect().Placeholder(2) != "?" {
		t.Fatal("dialect wrong")
	}
	_ = r.Pool().Close()

	// A parsed configuration is accepted through the connector path.
	cfg := mysql.NewConfig()
	cfg.User = "user"
	cfg.Passwd = "pass"
	cfg.Net = "tcp"
	cfg.Addr = "127.0.0.1:1"
	cfg.DBName = "db"
	r2, err := Open(Config{DSNConfig: cfg})
	if err != nil {
		t.Fatal(err)
	}
	rc, want := r2.Capabilities(), Capabilities()
	if rc.Backend != want.Backend || rc.RowLevelSecurity != want.RowLevelSecurity || rc.TransactionReadOnly != want.TransactionReadOnly || !rc.Supports(uow.RepeatableRead) {
		t.Fatalf("resource capabilities differ from the package contract: %+v", rc)
	}
	_ = r2.Pool().Close()

	// A syntactically invalid DSN fails configuration assembly before any
	// connection is attempted.
	if _, err := Open(Config{DSN: "://bad-dsn"}); err == nil {
		t.Fatal("invalid DSN accepted")
	}
}

func TestIsolationAndReadOnlyPolicies(t *testing.T) {
	for level, want := range map[uow.Isolation]sql.IsolationLevel{
		uow.IsolationDefault: sql.LevelDefault,
		uow.ReadCommitted:    sql.LevelReadCommitted,
		uow.RepeatableRead:   sql.LevelRepeatableRead,
		uow.Serializable:     sql.LevelSerializable,
	} {
		got, err := isolation(level)
		if err != nil || got != want {
			t.Fatalf("isolation mapping wrong: %d -> %d (%v), want %d", level, got, err, want)
		}
	}
	if _, err := isolation(uow.Isolation(99)); !errors.Is(err, database.ErrIsolationUnsupported) {
		t.Fatalf("unknown isolation admitted: %v", err)
	}
	if !readOnly(uow.ReadOnly) {
		t.Fatal("read-only mode must request READ ONLY")
	}
	if readOnly(uow.ReadWrite) {
		t.Fatal("read-write mode must not request READ ONLY")
	}
	if commitOutcome(errors.New("wire cut")) != uow.Unknown {
		t.Fatal("mysql commit failures must stay unknown")
	}
}

func TestWrapRequiresValidPool(t *testing.T) {
	if _, err := Wrap(nil, "key"); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("nil pool accepted: %v", err)
	}
	// Reuse the mysql driver name for an unconnected pool; no server is
	// contacted until a statement runs.
	db, err := sql.Open("mysql", "user:pass@tcp(127.0.0.1:1)/db")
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

func TestBeginRejectsMissingScope(t *testing.T) {
	r, err := Open(Config{DSN: "user:pass@tcp(127.0.0.1:1)/db", Key: "mysql-begin"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Pool().Close() }()
	// No trusted scope binding: Begin must refuse before touching the
	// network at all.
	if _, _, err := r.Begin(context.Background(), uow.EffectiveOptions{Transactional: true, DatabaseKey: r.DatabaseKey()}); !errors.Is(err, uow.ErrResourceMismatch) {
		t.Fatalf("missing scope accepted: %v", err)
	}
}

func TestNormalizeDSNConfigEnforcesSafetyFlagsWithoutMutatingCaller(t *testing.T) {
	// 1. Plain string DSN gets ClientFoundRows, ParseTime, and UTC enforced.
	cfg, err := normalizeDSNConfig(Config{DSN: "user:pass@tcp(127.0.0.1:3306)/app"})
	if err != nil {
		t.Fatalf("normalizeDSNConfig plain DSN: %v", err)
	}
	if !cfg.ClientFoundRows || !cfg.ParseTime || cfg.Loc != time.UTC {
		t.Fatalf("safety flags not enforced on plain DSN: foundRows=%v parseTime=%v loc=%v", cfg.ClientFoundRows, cfg.ParseTime, cfg.Loc)
	}

	// 2. Adversarial DSN attempting to disable ClientFoundRows, ParseTime, and UTC is overridden.
	adv, err := normalizeDSNConfig(Config{DSN: "user:pass@tcp(127.0.0.1:3306)/app?clientFoundRows=false&parseTime=false&loc=Local"})
	if err != nil {
		t.Fatalf("normalizeDSNConfig adversarial DSN: %v", err)
	}
	if !adv.ClientFoundRows || !adv.ParseTime || adv.Loc != time.UTC {
		t.Fatalf("adversarial DSN disabled safety flags: foundRows=%v parseTime=%v loc=%v", adv.ClientFoundRows, adv.ParseTime, adv.Loc)
	}

	// 3. DSNConfig is shallow-copied so caller's struct is never mutated.
	orig := mysql.NewConfig()
	orig.User = "u"
	orig.Passwd = "p"
	orig.Net = "tcp"
	orig.Addr = "127.0.0.1:3306"
	orig.DBName = "app"
	orig.ClientFoundRows = false
	orig.ParseTime = false
	orig.Loc = time.Local

	norm, err := normalizeDSNConfig(Config{DSNConfig: orig})
	if err != nil {
		t.Fatalf("normalizeDSNConfig DSNConfig: %v", err)
	}
	if !norm.ClientFoundRows || !norm.ParseTime || norm.Loc != time.UTC {
		t.Fatalf("DSNConfig safety flags not enforced: foundRows=%v parseTime=%v loc=%v", norm.ClientFoundRows, norm.ParseTime, norm.Loc)
	}
	if orig.ClientFoundRows || orig.ParseTime || orig.Loc != time.Local {
		t.Fatalf("caller DSNConfig was mutated: foundRows=%v parseTime=%v loc=%v", orig.ClientFoundRows, orig.ParseTime, orig.Loc)
	}

	// 4. Invalid TLSConfig fails closed via mysql.NewConnector.
	bad := mysql.NewConfig()
	bad.TLSConfig = "nonexistent-custom-tls-profile"
	if _, err := Open(Config{DSNConfig: bad}); err == nil {
		t.Fatalf("invalid TLSConfig accepted")
	}
}

type savepointStubDriver struct{}

func (savepointStubDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("unused")
}

type savepointStubConnector struct {
	mu      sync.Mutex
	queries []string
}

func (c *savepointStubConnector) Connect(context.Context) (driver.Conn, error) {
	return &savepointStubConn{parent: c}, nil
}

func (c *savepointStubConnector) Driver() driver.Driver { return savepointStubDriver{} }

func (c *savepointStubConnector) record(query string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queries = append(c.queries, query)
}

func (c *savepointStubConnector) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.queries...)
}

type savepointStubConn struct {
	parent *savepointStubConnector
}

func (c *savepointStubConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unused")
}
func (c *savepointStubConn) Close() error              { return nil }
func (c *savepointStubConn) Begin() (driver.Tx, error) { return &savepointStubTx{}, nil }
func (c *savepointStubConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &savepointStubTx{}, nil
}
func (c *savepointStubConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.parent.record(query)
	if strings.Contains(query, "dup_trigger") {
		return nil, &mysql.MySQLError{Number: 1062, Message: "Duplicate entry"}
	}
	return driver.RowsAffected(1), nil
}

type savepointStubTx struct{}

func (*savepointStubTx) Commit() error   { return nil }
func (*savepointStubTx) Rollback() error { return nil }

func TestBeginInstallsSavepointControl(t *testing.T) {
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "alice", Kind: "user"}, "tenant-a", true
	})
	bound, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"})
	if err != nil {
		t.Fatal(err)
	}
	connector := &savepointStubConnector{}
	db := sql.OpenDB(connector)
	defer db.Close()
	r, err := Wrap(db, "mysql-savepoint")
	if err != nil {
		t.Fatal(err)
	}
	m, err := uow.NewManager(r, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if err := m.Within(c, uow.Options{Propagation: uow.Nested}, func(child context.Context) error {
			ex, err := database.Current(child)
			if err != nil {
				return err
			}
			_, err = ex.Exec(child, "INSERT INTO items(id) VALUES(1)")
			return err
		}); err != nil {
			return err
		}
		err := m.Within(c, uow.Options{Propagation: uow.Nested}, func(child context.Context) error {
			ex, err := database.Current(child)
			if err != nil {
				return err
			}
			_, err = ex.Exec(child, "INSERT INTO dup_trigger(id) VALUES(1)")
			return err
		})
		if !errors.Is(err, uow.ErrNestedRolledBack) {
			t.Fatalf("nested duplicate error = %v, want ErrNestedRolledBack", err)
		}
		return uow.RollbackStatus(c)
	}); err != nil {
		t.Fatalf("root failed after rolled-back nested savepoint: %v", err)
	}
	recorded := strings.Join(connector.snapshot(), "\n")
	for _, want := range []string{"SAVEPOINT sp_1", "ROLLBACK TO SAVEPOINT sp_1", "RELEASE SAVEPOINT sp_1"} {
		if !strings.Contains(recorded, want) {
			t.Fatalf("recorded SQL missing %q:\n%s", want, recorded)
		}
	}

	txCtx, tx, err := r.Begin(bound, uow.EffectiveOptions{
		Transactional: true,
		Mode:          uow.ReadWrite,
		DatabaseKey:   r.DatabaseKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	ctrl := savepoint.From(txCtx)
	if err := ctrl.Execute(context.Background(), "SAVEPOINT sp_err"); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("savepoint Execute without UOW = %v, want ErrRequired", err)
	}
	if !ctrl.Duplicate(&mysql.MySQLError{Number: 1062}) {
		t.Fatal("expected MySQL error 1062 to be classified as duplicate")
	}
	if ctrl.Duplicate(&mysql.MySQLError{Number: 1205}) {
		t.Fatal("expected MySQL error 1205 not to be classified as duplicate")
	}
	if ctrl.Duplicate(errors.New("other")) {
		t.Fatal("expected generic error not to be classified as duplicate")
	}
}
