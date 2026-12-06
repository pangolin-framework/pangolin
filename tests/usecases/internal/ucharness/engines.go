package ucharness

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Engine constants matching persistence/database.
const (
	SQLite   = database.EngineSQLite
	Postgres = database.EnginePostgres
	MySQL    = database.EngineMySQL
)

// AllEngines lists all three supported SQL engines in deterministic order.
var AllEngines = []database.Engine{SQLite, Postgres, MySQL}

// Env encapsulates an isolated per-subtest database environment.
type Env struct {
	Name       string
	Engine     database.Engine
	DB         *sql.DB
	Pool       *pgxpool.Pool
	Dialect    database.Dialect
	Resource   database.Resource
	Observer   *Observer
	AdminDSN   string
	TargetDSN  string
	SchemaName string
}

// NewUOW creates a UnitOfWorkManager bound to Env.Resource with sensible test defaults.
func (e *Env) NewUOW(defaults ...uow.DefaultOptions) uow.UnitOfWorkManager {
	opts := uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.ReadCommitted,
	}
	if e.Engine == SQLite {
		opts.DefaultIsolation = uow.Serializable
	}
	if len(defaults) > 0 {
		opts = defaults[0]
		if opts.DefaultTimeout == 0 {
			opts.DefaultTimeout = 5 * time.Second
		}
		if opts.CleanupTimeout == 0 {
			opts.CleanupTimeout = 2 * time.Second
		}
		if opts.HookTimeout == 0 {
			opts.HookTimeout = 2 * time.Second
		}
		if opts.MaxRequiresNewDepth == 0 {
			opts.MaxRequiresNewDepth = 4
		}
		if e.Engine == SQLite && opts.DefaultIsolation == uow.IsolationDefault {
			opts.DefaultIsolation = uow.Serializable
		}
	}
	mgr, err := uow.NewManager(e.Resource, opts)
	if err != nil {
		panic(fmt.Sprintf("ucharness.Env.NewUOW: %v", err))
	}
	return mgr
}

// ForEachEngine runs fn on SQLite, PostgreSQL, and MySQL subtests.
func ForEachEngine(t *testing.T, fn func(t *testing.T, env *Env)) {
	t.Helper()
	ForEngines(t, AllEngines, fn)
}

// ForEngines runs fn only on the specified engines.
func ForEngines(t *testing.T, engines []database.Engine, fn func(t *testing.T, env *Env)) {
	t.Helper()
	for _, eng := range engines {
		eng := eng
		t.Run(string(eng), func(t *testing.T) {
			env := openEngine(t, eng)
			fn(t, env)
		})
	}
}

func requireAllEngines() bool {
	return os.Getenv("PANGOLIN_UC_REQUIRE_ALL_ENGINES") == "1"
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func openEngine(t *testing.T, eng database.Engine) *Env {
	t.Helper()
	switch eng {
	case SQLite:
		return openSQLite(t)
	case Postgres:
		return openPostgres(t)
	case MySQL:
		return openMySQL(t)
	default:
		t.Fatalf("ucharness: unsupported engine %q", eng)
		return nil
	}
}

func openSQLite(t *testing.T) *Env {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "uc.db")
	res, err := sqlite.Open(sqlite.Config{
		Path:    dbPath,
		MaxOpen: 8,
		Key:     "uc-sqlite-" + randomHex(4),
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = res.Pool().Close()
	})
	env := &Env{
		Name:      "sqlite",
		Engine:    SQLite,
		DB:        res.Pool(),
		Dialect:   res.Dialect(),
		Resource:  res,
		TargetDSN: dbPath,
	}
	env.Observer = NewObserver(env.DB, env.Dialect)
	return env
}

func openPostgres(t *testing.T) *Env {
	t.Helper()
	adminDSN := firstNonEmpty(
		os.Getenv("PANGOLIN_TEST_POSTGRES_DSN"),
		os.Getenv("PANGOLIN_TEST_PG_DSN"),
		os.Getenv("PANGOLIN_M1_ADMIN_DSN"),
	)
	if adminDSN == "" {
		if requireAllEngines() {
			t.Fatalf("PANGOLIN_UC_REQUIRE_ALL_ENGINES=1: postgres DSN not configured (set PANGOLIN_TEST_POSTGRES_DSN)")
		}
		t.Skip("UC-ENV: postgres DSN not configured")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bootstrapPool, err := pgxpool.New(ctx, adminDSN)
	if err != nil {
		if requireAllEngines() {
			t.Fatalf("postgres connect failed: %v", err)
		}
		t.Skipf("UC-ENV: postgres connect failed: %v", err)
	}
	if err := bootstrapPool.Ping(ctx); err != nil {
		bootstrapPool.Close()
		if requireAllEngines() {
			t.Fatalf("postgres unreachable: %v", err)
		}
		t.Skipf("UC-ENV: postgres unreachable: %v", err)
	}

	// Ensure standard panGOlin roles exist once.
	_, _ = bootstrapPool.Exec(ctx, `
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_owner') THEN
    CREATE ROLE pangolin_owner NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_app') THEN
    CREATE ROLE pangolin_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_worker') THEN
    CREATE ROLE pangolin_worker NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
END $$;`)

	dbName := "uc_" + randomHex(8)
	if _, err := bootstrapPool.Exec(ctx, fmt.Sprintf(`CREATE DATABASE %q`, dbName)); err != nil {
		bootstrapPool.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}

	targetDSN, err := replacePGDatabase(adminDSN, dbName)
	if err != nil {
		_, _ = bootstrapPool.Exec(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, dbName))
		bootstrapPool.Close()
		t.Fatalf("replacePGDatabase: %v", err)
	}

	pool, err := pgxpool.New(ctx, targetDSN)
	if err != nil {
		_, _ = bootstrapPool.Exec(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, dbName))
		bootstrapPool.Close()
		t.Fatalf("pgxpool.New(%s): %v", dbName, err)
	}
	adminDB := stdlib.OpenDBFromPool(pool)

	// Bootstrap pangolin schema owned by pangolin_owner.
	_, _ = adminDB.ExecContext(ctx, `
CREATE SCHEMA IF NOT EXISTS pangolin AUTHORIZATION pangolin_owner;
GRANT USAGE ON SCHEMA pangolin TO pangolin_app, pangolin_worker;
`)

	t.Cleanup(func() {
		_ = adminDB.Close()
		pool.Close()
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dropCancel()
		_, _ = bootstrapPool.Exec(dropCtx, fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, dbName))
		bootstrapPool.Close()
	})

	res := &postgres.Resource{Pool: pool, Key: "uc-postgres-" + dbName}
	env := &Env{
		Name:      "postgres",
		Engine:    Postgres,
		DB:        adminDB,
		Pool:      pool,
		Dialect:   res.Dialect(),
		Resource:  res,
		AdminDSN:  adminDSN,
		TargetDSN: targetDSN,
	}
	env.Observer = NewObserver(env.DB, env.Dialect)
	return env
}

var mysqlSharedMu sync.Mutex

func openMySQL(t *testing.T) *Env {
	t.Helper()
	baseDSN := firstNonEmpty(
		os.Getenv("PANGOLIN_TEST_MYSQL_DSN"),
		os.Getenv("PANGOLIN_DATABASE_MYSQL_DSN"),
	)
	if baseDSN == "" {
		if requireAllEngines() {
			t.Fatalf("PANGOLIN_UC_REQUIRE_ALL_ENGINES=1: mysql DSN not configured (set PANGOLIN_TEST_MYSQL_DSN)")
		}
		t.Skip("UC-ENV: mysql DSN not configured")
	}
	baseDSN = ensureMySQLParams(baseDSN)

	adminRes, err := mysql.Open(mysql.Config{DSN: baseDSN, MaxOpen: 4, Key: "uc-mysql-admin"})
	if err != nil {
		if requireAllEngines() {
			t.Fatalf("mysql.Open failed: %v", err)
		}
		t.Skipf("UC-ENV: mysql.Open failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := adminRes.Pool().PingContext(ctx); err != nil {
		_ = adminRes.Pool().Close()
		if requireAllEngines() {
			t.Fatalf("mysql unreachable: %v", err)
		}
		t.Skipf("UC-ENV: mysql unreachable: %v", err)
	}

	dbName := "uc_" + randomHex(8)
	if _, createErr := adminRes.Pool().ExecContext(ctx, fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", dbName)); createErr == nil {
		targetDSN := replaceMySQLDatabase(baseDSN, dbName)
		res, openErr := mysql.Open(mysql.Config{DSN: targetDSN, MaxOpen: 8, Key: "uc-mysql-" + dbName})
		if openErr != nil {
			_, _ = adminRes.Pool().ExecContext(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", dbName))
			_ = adminRes.Pool().Close()
			t.Fatalf("mysql.Open(%s): %v", dbName, openErr)
		}
		t.Cleanup(func() {
			_ = res.Pool().Close()
			dropCtx, dropCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer dropCancel()
			_, _ = adminRes.Pool().ExecContext(dropCtx, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", dbName))
			_ = adminRes.Pool().Close()
		})
		env := &Env{
			Name:      "mysql",
			Engine:    MySQL,
			DB:        res.Pool(),
			Dialect:   res.Dialect(),
			Resource:  res,
			AdminDSN:  baseDSN,
			TargetDSN: targetDSN,
		}
		env.Observer = NewObserver(env.DB, env.Dialect)
		return env
	}

	// Fallback: user has privileges only on the configured single database.
	// Serialize access and drop all tables before and after.
	mysqlSharedMu.Lock()
	cleanMySQLDatabase(ctx, adminRes.Pool())
	t.Cleanup(func() {
		cleanMySQLDatabase(context.Background(), adminRes.Pool())
		_ = adminRes.Pool().Close()
		mysqlSharedMu.Unlock()
	})

	env := &Env{
		Name:      "mysql",
		Engine:    MySQL,
		DB:        adminRes.Pool(),
		Dialect:   adminRes.Dialect(),
		Resource:  adminRes,
		AdminDSN:  baseDSN,
		TargetDSN: baseDSN,
	}
	env.Observer = NewObserver(env.DB, env.Dialect)
	return env
}

func cleanMySQLDatabase(ctx context.Context, db *sql.DB) {
	rows, err := db.QueryContext(ctx, "SHOW TABLES")
	if err != nil {
		return
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil {
			tables = append(tables, name)
		}
	}
	_ = rows.Close()
	if len(tables) == 0 {
		return
	}
	_, _ = db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 0")
	for _, tbl := range tables {
		_, _ = db.ExecContext(ctx, "DROP TABLE IF EXISTS `"+strings.ReplaceAll(tbl, "`", "``")+"`")
	}
	_, _ = db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 1")
}

func replacePGDatabase(rawDSN, dbName string) (string, error) {
	u, err := url.Parse(rawDSN)
	if err != nil {
		return "", err
	}
	u.Path = "/" + dbName
	return u.String(), nil
}

func replaceMySQLDatabase(dsn, dbName string) string {
	slash := strings.IndexByte(dsn, '/')
	if slash < 0 {
		return dsn
	}
	q := strings.IndexByte(dsn[slash:], '?')
	if q < 0 {
		return dsn[:slash+1] + dbName
	}
	return dsn[:slash+1] + dbName + dsn[slash+q:]
}

func ensureMySQLParams(dsn string) string {
	if !strings.Contains(dsn, "parseTime=") {
		if strings.Contains(dsn, "?") {
			dsn += "&parseTime=true"
		} else {
			dsn += "?parseTime=true"
		}
	}
	return dsn
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// OpenSQLiteMemory opens an isolated in-memory SQLite resource for quick tests.
func OpenSQLiteMemory(t *testing.T, name string) *Env {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{
		Path:    name + "_" + randomHex(4),
		Memory:  true,
		MaxOpen: 8,
		Key:     "uc-sqlite-mem-" + randomHex(4),
	})
	if err != nil {
		t.Fatalf("sqlite.Open(memory): %v", err)
	}
	t.Cleanup(func() {
		_ = res.Pool().Close()
	})
	env := &Env{
		Name:     "sqlite",
		Engine:   SQLite,
		DB:       res.Pool(),
		Dialect:  res.Dialect(),
		Resource: res,
	}
	env.Observer = NewObserver(env.DB, env.Dialect)
	return env
}

// WrapErr checks errors.Is cleanly.
var _ = errors.Is
