package migration

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

func TestCollectIndependentPreflight(t *testing.T) {
	source := fstest.MapFS{
		"scope/10_scope.sql": {Data: []byte("-- +goose Up\nSELECT 1;")},
		"org/11_org.sql":     {Data: []byte("-- +goose Up\nSELECT 2;")},
	}
	mods := []ModuleMigrations{{Module: "scope", Directory: "scope"}, {Module: "org", Directory: "org", DependsOn: []string{"scope"}}}
	for _, target := range []string{"11", "12", "9", "invalid"} {
		source["org/9_prepare.sql"] = &fstest.MapFile{Data: []byte("-- pangolin:preflight-for " + target + "\r\n-- +goose Up\nSELECT 3;")}
		files, err := collect(source, mods)
		if target == "11" {
			if err != nil || len(files.files) != 3 {
				t.Fatalf("preflight missing: %v", err)
			}
		} else if err == nil {
			t.Fatalf("accepted invalid target %s", target)
		}
	}
}

func TestCollectAllowsForwardOnlyPatchOnBaseDependency(t *testing.T) {
	// Base module has initial 3100001 AND forward-only additive patch 4800016;
	// dependent module org starts at 3100002 (> 3100001). MUST be admitted!
	source := fstest.MapFS{
		"scope/3100001_scope_catalog.sql":      {Data: []byte("-- +goose Up\nSELECT 1;\n")},
		"scope/4800016_scope_catalog_v051.sql": {Data: []byte("-- +goose Up\nSELECT 2;\n")},
		"org/3100002_organization.sql":         {Data: []byte("-- +goose Up\nSELECT 3;\n")},
		"org/4800017_organization_v051.sql":    {Data: []byte("-- +goose Up\nSELECT 4;\n")},
	}
	plan, err := collect(source, []ModuleMigrations{
		{Module: "org", DependsOn: []string{"scope"}, Directory: "org"},
		{Module: "scope", Directory: "scope"},
	})
	if err != nil {
		t.Fatalf("collect rejected forward-only patch on base dependency: %v", err)
	}
	if len(plan.files) != 4 {
		t.Fatalf("expected 4 bundled files, got %d", len(plan.files))
	}

	// Initial-version inversion MUST still be rejected even if dependent also has a higher patch!
	inverted := fstest.MapFS{
		"scope/3100005_scope.sql":          {Data: []byte("-- +goose Up\nSELECT 1;\n")},
		"org/3100002_org_before_scope.sql": {Data: []byte("-- +goose Up\nSELECT 2;\n")},
		"org/4800017_org_v051.sql":         {Data: []byte("-- +goose Up\nSELECT 3;\n")},
	}
	if _, err := collect(inverted, []ModuleMigrations{
		{Module: "scope", Directory: "scope"},
		{Module: "org", DependsOn: []string{"scope"}, Directory: "org"},
	}); err == nil {
		t.Fatalf("collect accepted initial-version inversion")
	}
}

func TestMySQLLockNameIncludesDatabaseHashAndFitsLimit(t *testing.T) {
	n1 := mysqlLockName("db_alpha", LockKey)
	n2 := mysqlLockName("db_beta", LockKey)
	nNeg := mysqlLockName("db_alpha", -1)
	if n1 == n2 {
		t.Fatalf("lock names collided across databases: %q", n1)
	}
	for _, n := range []string{n1, n2, nNeg} {
		if len(n) > 64 {
			t.Fatalf("MySQL lock name %q exceeds 64-byte GET_LOCK limit (%d)", n, len(n))
		}
	}
	if n1 != mysqlLockName("db_alpha", LockKey) {
		t.Fatalf("mysqlLockName is not deterministic")
	}
}

// migFakeConfig controls a minimal in-memory database/sql driver used to test
// MySQLLocker, PostgresLocker, PostgresRunner, and SQLRunner lock/release/query
// semantics deterministically without double-close or live network dependencies.
type migFakeConfig struct {
	mu               sync.Mutex
	dbName           string
	dbNameErr        error
	getLockVal       any // int64(1), int64(0), nil
	getLockErr       error
	releaseLockVal   any // int64(1), int64(0), nil
	releaseLockErr   error
	pgLockErr        error
	pgUnlockErr      error
	createSchemaErr  error
	versionTableName any // string or nil (PG) / int64(1 or 0) (MySQL)
	tableCheckErr    error
	maxVersion       int64
	maxVersionErr    error
	lastLockName     string
	execQueries      []string
	checksumRows     [][]driver.Value
	appliedVersions  []int64
	connCloses       atomic.Int64
}

var (
	migFakeMu   sync.Mutex
	migFakeCfgs = map[string]*migFakeConfig{}
)

type migFakeDriver struct{}

func (migFakeDriver) Open(name string) (driver.Conn, error) {
	migFakeMu.Lock()
	cfg := migFakeCfgs[name]
	migFakeMu.Unlock()
	if cfg == nil {
		cfg = &migFakeConfig{}
	}
	return &migFakeConn{cfg: cfg}, nil
}

type migFakeConn struct {
	cfg    *migFakeConfig
	closed atomic.Bool
}

func (c *migFakeConn) Prepare(q string) (driver.Stmt, error) {
	return &migFakeStmt{cfg: c.cfg, q: q}, nil
}
func (c *migFakeConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		c.cfg.connCloses.Add(1)
	}
	return nil
}
func (c *migFakeConn) Begin() (driver.Tx, error) { return migFakeTx{}, nil }

type migFakeTx struct{}

func (migFakeTx) Commit() error   { return nil }
func (migFakeTx) Rollback() error { return nil }

type migFakeStmt struct {
	cfg *migFakeConfig
	q   string
}

func (s *migFakeStmt) Close() error  { return nil }
func (s *migFakeStmt) NumInput() int { return -1 }

func (s *migFakeStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.cfg.mu.Lock()
	s.cfg.execQueries = append(s.cfg.execQueries, s.q)
	s.cfg.mu.Unlock()
	if strings.Contains(s.q, "CREATE SCHEMA") && s.cfg.createSchemaErr != nil {
		return nil, s.cfg.createSchemaErr
	}
	if strings.Contains(s.q, "pg_advisory_lock") && s.cfg.pgLockErr != nil {
		return nil, s.cfg.pgLockErr
	}
	if strings.Contains(s.q, "pg_advisory_unlock") && s.cfg.pgUnlockErr != nil {
		return nil, s.cfg.pgUnlockErr
	}
	return driver.RowsAffected(1), nil
}

func (s *migFakeStmt) Query(args []driver.Value) (driver.Rows, error) {
	q := s.q
	switch {
	case strings.Contains(q, "COALESCE(DATABASE()"):
		if s.cfg.dbNameErr != nil {
			return nil, s.cfg.dbNameErr
		}
		return &migFakeRows{cols: []string{"db"}, rows: [][]driver.Value{{s.cfg.dbName}}}, nil
	case strings.Contains(q, "GET_LOCK"):
		if len(args) > 0 {
			if name, ok := args[0].(string); ok {
				s.cfg.mu.Lock()
				s.cfg.lastLockName = name
				s.cfg.mu.Unlock()
			}
		}
		if s.cfg.getLockErr != nil {
			return nil, s.cfg.getLockErr
		}
		return &migFakeRows{cols: []string{"acquired"}, rows: [][]driver.Value{{s.cfg.getLockVal}}}, nil
	case strings.Contains(q, "RELEASE_LOCK"):
		if s.cfg.releaseLockErr != nil {
			return nil, s.cfg.releaseLockErr
		}
		return &migFakeRows{cols: []string{"released"}, rows: [][]driver.Value{{s.cfg.releaseLockVal}}}, nil
	case strings.Contains(q, "pg_try_advisory_lock") || strings.Contains(q, "pg_advisory_lock"):
		if s.cfg.pgLockErr != nil {
			return nil, s.cfg.pgLockErr
		}
		return &migFakeRows{cols: []string{"ok"}, rows: [][]driver.Value{{true}}}, nil
	case strings.Contains(q, "pg_advisory_unlock"):
		if s.cfg.pgUnlockErr != nil {
			return nil, s.cfg.pgUnlockErr
		}
		return &migFakeRows{cols: []string{"ok"}, rows: [][]driver.Value{{true}}}, nil
	case strings.Contains(q, "to_regclass") || strings.Contains(q, "information_schema.tables"):
		if s.cfg.tableCheckErr != nil {
			return nil, s.cfg.tableCheckErr
		}
		return &migFakeRows{cols: []string{"exists"}, rows: [][]driver.Value{{s.cfg.versionTableName}}}, nil
	case strings.Contains(q, "max(version_id)") || strings.Contains(q, "MAX(version_id)"):
		if s.cfg.maxVersionErr != nil {
			return nil, s.cfg.maxVersionErr
		}
		return &migFakeRows{cols: []string{"v"}, rows: [][]driver.Value{{s.cfg.maxVersion}}}, nil
	case strings.Contains(q, "migration_checksums"):
		return &migFakeRows{cols: []string{"version_id", "sha256"}, rows: s.cfg.checksumRows}, nil
	case strings.Contains(q, "SELECT version_id FROM"):
		rows := make([][]driver.Value, 0, len(s.cfg.appliedVersions))
		for _, v := range s.cfg.appliedVersions {
			rows = append(rows, []driver.Value{v})
		}
		return &migFakeRows{cols: []string{"version_id"}, rows: rows}, nil
	case strings.Contains(q, "SELECT version_id, is_applied"):
		return &migFakeRows{cols: []string{"version_id", "is_applied"}, rows: [][]driver.Value{{int64(0), true}}}, nil
	case strings.Contains(q, "SELECT COUNT(*)"):
		return &migFakeRows{cols: []string{"c"}, rows: [][]driver.Value{{int64(1)}}}, nil
	default:
		return &migFakeRows{cols: []string{"v"}, rows: [][]driver.Value{{int64(1)}}}, nil
	}
}

type migFakeRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *migFakeRows) Columns() []string { return r.cols }
func (r *migFakeRows) Close() error      { return nil }
func (r *migFakeRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func init() { sql.Register("migration-fake", migFakeDriver{}) }

func openMigFakeDB(t *testing.T, name string, cfg *migFakeConfig) *sql.DB {
	t.Helper()
	migFakeMu.Lock()
	migFakeCfgs[name] = cfg
	migFakeMu.Unlock()
	db, err := sql.Open("migration-fake", name)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestMySQLLockerDatabaseScopedAndNoDoubleClose(t *testing.T) {
	ctx := context.Background()

	// 1. Happy path: acquires DB-scoped lock and releases cleanly once.
	cfgOK := &migFakeConfig{dbName: "tenant_db_1", getLockVal: int64(1), releaseLockVal: int64(1)}
	dbOK := openMigFakeDB(t, "mysql-lock-ok", cfgOK)
	lk, err := (MySQLLocker{DB: dbOK}).Acquire(ctx, LockKey)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	wantName := mysqlLockName("tenant_db_1", LockKey)
	if cfgOK.lastLockName != wantName {
		t.Fatalf("GET_LOCK name = %q, want %q", cfgOK.lastLockName, wantName)
	}
	if err := lk.Release(nil); err != nil {
		t.Fatalf("Release(nil): %v", err)
	}
	// Idempotent second Release returns same nil error.
	if err := lk.Release(ctx); err != nil {
		t.Fatalf("second Release: %v", err)
	}

	// 2. Acquire failure on SELECT DATABASE() discards conn without double-close.
	cfgDBErr := &migFakeConfig{dbNameErr: errors.New("db-name-err")}
	dbDBErr := openMigFakeDB(t, "mysql-lock-dberr", cfgDBErr)
	if _, err := (MySQLLocker{DB: dbDBErr}).Acquire(ctx, LockKey); err == nil {
		t.Fatalf("expected error on SELECT DATABASE() failure")
	}
	if dbDBErr.Stats().InUse != 0 {
		t.Fatalf("leaked conn on SELECT DATABASE() failure")
	}

	// 3. Acquire timeout (GET_LOCK returns 0) discards conn without double-close.
	cfgTimeout := &migFakeConfig{dbName: "db1", getLockVal: int64(0)}
	dbTimeout := openMigFakeDB(t, "mysql-lock-timeout", cfgTimeout)
	if _, err := (MySQLLocker{DB: dbTimeout}).Acquire(ctx, LockKey); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected lock timeout error, got %v", err)
	}
	if dbTimeout.Stats().InUse != 0 {
		t.Fatalf("leaked conn on lock timeout")
	}

	// 4. Release when RELEASE_LOCK returns 0 or NULL returns explicit error AND no sql.ErrConnDone double-close!
	for name, val := range map[string]any{"zero": int64(0), "null": nil} {
		t.Run("release-not-held-"+name, func(t *testing.T) {
			cfg := &migFakeConfig{dbName: "db1", getLockVal: int64(1), releaseLockVal: val}
			db := openMigFakeDB(t, "mysql-rel-"+name, cfg)
			lockObj, err := (MySQLLocker{DB: db}).Acquire(ctx, LockKey)
			if err != nil {
				t.Fatalf("Acquire: %v", err)
			}
			relErr := lockObj.Release(ctx)
			if relErr == nil {
				t.Fatalf("expected explicit error when RELEASE_LOCK=%v", val)
			}
			if errors.Is(relErr, sql.ErrConnDone) {
				t.Fatalf("double-close produced sql.ErrConnDone: %v", relErr)
			}
			if db.Stats().InUse != 0 {
				t.Fatalf("leaked conn after discard")
			}
		})
	}

	// 5. Release when RELEASE_LOCK errors returns that error without sql.ErrConnDone double-close.
	relSentinel := errors.New("release-wire-fail")
	cfgRelErr := &migFakeConfig{dbName: "db1", getLockVal: int64(1), releaseLockErr: relSentinel}
	dbRelErr := openMigFakeDB(t, "mysql-rel-err", cfgRelErr)
	lockObj, err := (MySQLLocker{DB: dbRelErr}).Acquire(ctx, LockKey)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	relErr := lockObj.Release(ctx)
	if !errors.Is(relErr, relSentinel) || errors.Is(relErr, sql.ErrConnDone) {
		t.Fatalf("Release err = %v, want relSentinel without sql.ErrConnDone", relErr)
	}
}

func TestPostgresLockerNoDoubleCloseAndRunnersCheckCompatibility(t *testing.T) {
	ctx := context.Background()

	// 1. PostgresLocker Acquire + Release success and unlock-failure (no double-close!).
	cfgPG := &migFakeConfig{versionTableName: "pangolin.goose_db_version", maxVersion: 4800016}
	dbPG := openMigFakeDB(t, "pg-lock-ok", cfgPG)
	lk, err := (PostgresLocker{DB: dbPG}).Acquire(ctx, LockKey)
	if err != nil {
		t.Fatalf("PostgresLocker.Acquire: %v", err)
	}
	if err := lk.Release(nil); err != nil {
		t.Fatalf("PostgresLocker.Release(nil): %v", err)
	}

	// Unlock failure discards connection once without sql.ErrConnDone.
	unlockSentinel := errors.New("pg-unlock-boom")
	cfgPGUnlockErr := &migFakeConfig{pgUnlockErr: unlockSentinel}
	dbPGUnlockErr := openMigFakeDB(t, "pg-unlock-err", cfgPGUnlockErr)
	lk2, err := (PostgresLocker{DB: dbPGUnlockErr}).Acquire(ctx, LockKey)
	if err != nil {
		t.Fatalf("Acquire for unlock err: %v", err)
	}
	relErr := lk2.Release(ctx)
	if relErr == nil || errors.Is(relErr, sql.ErrConnDone) {
		t.Fatalf("sessionLock.Release err = %v, want non-nil unlock error without sql.ErrConnDone", relErr)
	}
	if dbPGUnlockErr.Stats().InUse != 0 {
		t.Fatalf("leaked conn after PG discard")
	}

	// Lock failure discards connection cleanly.
	cfgPGLockErr := &migFakeConfig{pgLockErr: errors.New("pg-lock-denied")}
	dbPGLockErr := openMigFakeDB(t, "pg-lock-err", cfgPGLockErr)
	if _, err := (PostgresLocker{DB: dbPGLockErr}).Acquire(ctx, LockKey); err == nil {
		t.Fatalf("expected PG lock error")
	}

	// 2. PostgresRunner CheckCompatibility branches: valid, out of range, missing table, query errors.
	src := fstest.MapFS{"1_init.sql": {Data: []byte("-- +goose Up\nSELECT 1;\n")}}
	pgRunner, err := NewPostgres(dbPG, src, 1, 5000000)
	if err != nil {
		t.Fatalf("NewPostgres: %v", err)
	}
	if err := pgRunner.CheckCompatibility(ctx); err != nil {
		t.Fatalf("CheckCompatibility valid: %v", err)
	}
	pgOutOfRange, _ := NewPostgres(dbPG, src, 5000001, 6000000)
	if err := pgOutOfRange.CheckCompatibility(ctx); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("CheckCompatibility out of range: %v", err)
	}
	cfgPG.versionTableName = nil
	if err := pgRunner.CheckCompatibility(ctx); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("CheckCompatibility missing table: %v", err)
	}
	cfgPG.tableCheckErr = errors.New("regclass-err")
	if err := pgRunner.CheckCompatibility(ctx); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("CheckCompatibility table err: %v", err)
	}
	cfgPG.tableCheckErr = nil
	cfgPG.versionTableName = "pangolin.goose_db_version"
	cfgPG.maxVersionErr = errors.New("max-err")
	if err := pgRunner.CheckCompatibility(ctx); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("CheckCompatibility max err: %v", err)
	}

	// 3. PostgresRunner.Apply with MaxOpen=1 guard & create schema error & success path.
	dbPG.SetMaxOpenConns(1)
	if err := pgRunner.Apply(ctx, []ModuleMigrations{{Module: "core", Directory: "."}}); err == nil {
		t.Fatalf("expected MaxOpen==1 guard error")
	}
	dbPG.SetMaxOpenConns(4)
	cfgPG.maxVersionErr = nil
	cfgPG.createSchemaErr = errors.New("schema-denied")
	if err := pgRunner.Apply(ctx, []ModuleMigrations{{Module: "core", Directory: "."}}); err == nil {
		t.Fatalf("expected CREATE SCHEMA error")
	}
	cfgPG.createSchemaErr = nil
	if err := pgRunner.Apply(ctx, []ModuleMigrations{{Module: "core", Directory: "."}}); err != nil {
		t.Fatalf("PostgresRunner.Apply: %v", err)
	}

	// 4. SQLRunner Apply & CheckCompatibility for MySQL (including 4800016_scope_catalog_v051.sql parsing!).
	cfgMy := &migFakeConfig{
		dbName:           "pangolin_test",
		getLockVal:       int64(1),
		releaseLockVal:   int64(1),
		versionTableName: int64(1),
		maxVersion:       4800016,
	}
	dbMy := openMigFakeDB(t, "mysql-runner", cfgMy)
	scopeSrc := JoinFS(map[string]fs.FS{"scope": ScopeMigrationsFor(database.EngineMySQL)})
	myRunner, err := New(dbMy, database.MySQLDialect, scopeSrc, 3100001, 4800016)
	if err != nil {
		t.Fatalf("New MySQL SQLRunner: %v", err)
	}
	if err := myRunner.Apply(ctx, []ModuleMigrations{{Module: "scope", Directory: "scope"}}); err != nil {
		t.Fatalf("SQLRunner MySQL Apply (3100001 + 4800016): %v", err)
	}
	if err := myRunner.CheckCompatibility(ctx); err != nil {
		t.Fatalf("SQLRunner MySQL CheckCompatibility: %v", err)
	}
	// Verify Goose parsed all statements in 4800016_scope_catalog_v051.sql cleanly (DROP/CREATE PROC/CALL/DROP/ALTER).
	prov, err := goose.NewProvider(goose.DialectMySQL, dbMy, ScopeMigrationsFor(database.EngineMySQL), goose.WithTableName("pangolin_goose_db_version"))
	if err != nil {
		t.Fatalf("goose.NewProvider MySQL ScopeMigrations: %v", err)
	}
	if len(prov.ListSources()) != 2 {
		t.Fatalf("expected 2 MySQL scope migrations (3100001 + 4800016), got %d", len(prov.ListSources()))
	}
	var sawCreateProc, sawConvertBin bool
	for _, q := range cfgMy.execQueries {
		if strings.Contains(q, "CREATE PROCEDURE `pangolin_drop_scope_catalog_fks`") {
			sawCreateProc = true
		}
		if strings.Contains(q, "CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin") {
			sawConvertBin = true
		}
	}
	if !sawCreateProc || !sawConvertBin {
		t.Fatalf("4800016 statements not executed by Goose: proc=%v convert=%v queries=%v", sawCreateProc, sawConvertBin, cfgMy.execQueries)
	}

	// SQLRunner PG path (Apply + CheckCompatibility) and error branches.
	pgSQLRunner, err := New(dbPG, database.PostgresDialect, JoinFS(map[string]fs.FS{"scope": ScopeMigrationsFor(database.EnginePostgres)}), 3100001, 4800016)
	if err != nil {
		t.Fatalf("New PG SQLRunner: %v", err)
	}
	if err := pgSQLRunner.Apply(ctx, []ModuleMigrations{{Module: "scope", Directory: "scope"}}); err != nil {
		t.Fatalf("SQLRunner PG Apply: %v", err)
	}
	if err := pgSQLRunner.CheckCompatibility(ctx); err != nil {
		t.Fatalf("SQLRunner PG CheckCompatibility: %v", err)
	}

	// Concurrent SQLite migrations share the deployment lock.
	sqDB, err := sql.Open("sqlite", "file:mig_concurrent?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer sqDB.Close()
	sqSrc := JoinFS(map[string]fs.FS{"scope": ScopeMigrationsFor(database.EngineSQLite)})
	sqRunner, err := New(sqDB, database.SQLiteDialect, sqSrc, 3100001, 3100001)
	if err != nil {
		t.Fatalf("New SQLite SQLRunner: %v", err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := sqRunner.Apply(ctx, []ModuleMigrations{{Module: "scope", Directory: "scope"}}); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SQLite migration Apply failed: %v", err)
	}
}

func TestSQLiteDeploymentLockCancellationAndRelease(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, err := AcquireDeploymentLock(t.Context(), db, database.SQLiteDialect, LockKey)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { _, e := AcquireDeploymentLock(ctx, db, database.SQLiteDialect, LockKey); result <- e }()
	cancel()
	if err = <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = first.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	second, err := AcquireDeploymentLock(t.Context(), db, database.SQLiteDialect, LockKey)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release(t.Context())
	if err = first.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = AcquireDeploymentLock(nil, db, database.SQLiteDialect, LockKey); err == nil {
		t.Fatal("nil context accepted")
	}
}
