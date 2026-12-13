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

// PostgresRolePoolMaxConns is the deterministic test-only capacity of each
// PostgreSQL role pool. It covers one root UOW plus eight parallel RequiresNew
// children, and one root plus the default MaxRequiresNewDepth (4) nested
// children. Product pool defaults are never changed to satisfy tests.
const PostgresRolePoolMaxConns int32 = 12

// AllEngines lists all three supported SQL engines in deterministic order.
var AllEngines = []database.Engine{SQLite, Postgres, MySQL}

// Env encapsulates an isolated per-subtest database environment.
//
// Handle roles on PostgreSQL: AdminDB (== DB) only bootstraps, migrates and
// seeds; AppDB runs standalone application stores as the non-privileged app
// role (the same pool as the business UOW Resource); WorkerDB runs the
// dedicated worker role; Observer reads independently. SQLite and the MySQL
// fixture have no role separation, so AppDB and WorkerDB alias DB there.
type Env struct {
	Name       string
	Engine     database.Engine
	DB         *sql.DB // privileged infrastructure fixture handle; never a stand-in for the app role
	AppDB      *sql.DB // application role handle for standalone (outside-UOW) stores
	WorkerDB   *sql.DB
	AdminDB    *sql.DB
	AppPool    *pgxpool.Pool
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

// WorkerResource keeps queue processing on its dedicated PostgreSQL role.
// It must never be substituted for the application resource in API/RLS tests.
func (e *Env) WorkerResource() database.Resource {
	if e.Engine == Postgres {
		return &postgres.Resource{Pool: e.Pool, Key: "uc-worker-" + e.Resource.DatabaseKey()}
	}
	return e.Resource
}

func (e *Env) NewWorkerUOW() uow.UnitOfWorkManager {
	copy := *e
	copy.Resource = e.WorkerResource()
	return copy.NewUOW()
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

// OpenEngine allocates another owned disposable database (for dedicated routing).
func OpenEngine(t *testing.T, engine database.Engine) *Env { t.Helper(); return openEngine(t, engine) }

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
		AppDB:     res.Pool(),
		WorkerDB:  res.Pool(),
		Dialect:   res.Dialect(),
		Resource:  res,
		TargetDSN: dbPath,
	}
	env.Observer = independentObserver(t, env)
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
	t.Cleanup(func() {
		_ = adminDB.Close()
		pool.Close()
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dropCancel()
		if _, err := bootstrapPool.Exec(dropCtx, fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, dbName)); err != nil {
			t.Errorf("drop disposable DB: %v", err)
		}
		bootstrapPool.Close()
	})

	if _, err := adminDB.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS pangolin AUTHORIZATION pangolin_owner; GRANT USAGE ON SCHEMA pangolin TO pangolin_app, pangolin_worker`); err != nil {
		t.Fatalf("bootstrap schema: %v", err)
	}
	rolePool := func(role, password, envKey string) *pgxpool.Pool {
		cfg, err := pgxpool.ParseConfig(targetDSN)
		if err != nil {
			t.Fatal(err)
		}
		// pgxpool defaults MaxConns to max(4, runtime.NumCPU()); a 4-vCPU CI
		// runner then exhausts the pool before UOW limits are reached. Fix the
		// test-only capacity so results never depend on the runner CPU count.
		cfg.MaxConns = PostgresRolePoolMaxConns
		if raw := os.Getenv(envKey); raw != "" {
			credentials, err := pgxpool.ParseConfig(raw)
			if err != nil {
				t.Fatal(err)
			}
			cfg.ConnConfig.User, cfg.ConnConfig.Password = credentials.ConnConfig.User, credentials.ConnConfig.Password
		} else {
			cfg.ConnConfig.User, cfg.ConnConfig.Password = role, password
		}
		result, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(result.Close)
		if err := result.Ping(ctx); err != nil {
			t.Fatalf("%s connection: %v", role, err)
		}
		return result
	}
	appPool := rolePool("pangolin_app", "local-app-only", "PANGOLIN_M1_APP_DSN")
	workerPool := rolePool("pangolin_worker", "local-worker-only", "PANGOLIN_M1_WORKER_DSN")
	workerDB := stdlib.OpenDBFromPool(workerPool)
	t.Cleanup(func() { _ = workerDB.Close() })
	appDB := stdlib.OpenDBFromPool(appPool)
	t.Cleanup(func() { _ = appDB.Close() })
	res := &postgres.Resource{Pool: appPool, Key: "uc-postgres-" + dbName}
	if err := res.ValidateAppRole(ctx); err != nil {
		t.Fatalf("unsafe business role: %v", err)
	}
	// Observer owns a fourth pool: no transaction/session state is shared.
	observerPool, err := pgxpool.New(ctx, targetDSN)
	if err != nil {
		t.Fatal(err)
	}
	observerDB := stdlib.OpenDBFromPool(observerPool)
	t.Cleanup(func() { _ = observerDB.Close(); observerPool.Close() })
	env := &Env{Name: "postgres", Engine: Postgres, DB: adminDB, AdminDB: adminDB, AppDB: appDB, WorkerDB: workerDB,
		Pool: workerPool, AppPool: appPool, Dialect: res.Dialect(), Resource: res,
		AdminDSN: adminDSN}
	// pgx Config.ConnString retains the original parsed credentials after field
	// mutation. Serialize the actual app credentials for dedicated pool routing.
	appURL, err := url.Parse(targetDSN)
	if err != nil {
		t.Fatal(err)
	}
	appConfig := appPool.Config().ConnConfig
	appURL.User = url.UserPassword(appConfig.User, appConfig.Password)
	env.TargetDSN = appURL.String()
	env.Observer = NewObserver(observerDB, env.Dialect)
	return env
}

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
			AppDB:     res.Pool(),
			WorkerDB:  res.Pool(),
			Dialect:   res.Dialect(),
			Resource:  res,
			AdminDSN:  baseDSN,
			TargetDSN: targetDSN,
		}
		env.Observer = independentObserver(t, env)
		return env
	}

	_ = adminRes.Pool().Close()
	t.Fatal("UC-BLOCKED: cannot create disposable MySQL database; configured database is never cleared")
	return nil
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

// OpenSQLiteMemory retains the legacy helper name, but uses an isolated WAL
// file so the independent observer can read a committed snapshot during writes.
func OpenSQLiteMemory(t *testing.T, name string) *Env {
	t.Helper()
	memoryName := filepath.Join(t.TempDir(), name+"_"+randomHex(4)+".db")
	res, err := sqlite.Open(sqlite.Config{
		Path:    memoryName,
		Memory:  false,
		MaxOpen: 8,
		Key:     "uc-sqlite-mem-" + randomHex(4),
	})
	if err != nil {
		t.Fatalf("sqlite.Open(test WAL database): %v", err)
	}
	t.Cleanup(func() {
		_ = res.Pool().Close()
	})
	env := &Env{
		Name:      "sqlite",
		TargetDSN: "",
		Engine:    SQLite,
		DB:        res.Pool(),
		AppDB:     res.Pool(),
		WorkerDB:  res.Pool(),
		Dialect:   res.Dialect(),
		Resource:  res,
	}
	observerEnv := *env
	observerEnv.TargetDSN = memoryName
	env.Observer = independentObserver(t, &observerEnv)
	return env
}

// WrapErr checks errors.Is cleanly.
var _ = errors.Is

// MigrationDB is exclusively for DDL and privileged test fixture setup.
func (e *Env) MigrationDB() *sql.DB {
	if e.AdminDB != nil {
		return e.AdminDB
	}
	return e.DB
}

func independentObserver(t *testing.T, env *Env) *Observer {
	t.Helper()
	var db *sql.DB
	if env.Engine == SQLite {
		memory := !strings.Contains(env.TargetDSN, string(os.PathSeparator))
		res, err := sqlite.Open(sqlite.Config{Path: env.TargetDSN, Memory: memory, MaxOpen: 2})
		if err != nil {
			t.Fatal(err)
		}
		db = res.Pool()
	} else {
		res, err := mysql.Open(mysql.Config{DSN: env.TargetDSN, MaxOpen: 2})
		if err != nil {
			t.Fatal(err)
		}
		db = res.Pool()
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewObserver(db, env.Dialect)
}
