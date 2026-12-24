package migration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pressly/goose/v3"
)

// SQLRunner runs forward-only deployment migrations and read-only compatibility
// checks on PostgreSQL, MySQL, or SQLite selected through database.Dialect.
type SQLRunner struct {
	db               *sql.DB
	dialect          database.Dialect
	source           fs.FS
	minimum, maximum int64
	opts             runnerOptions
}

var sqliteDeployment = make(chan struct{}, 1)

type sqliteLock struct{ once sync.Once }

func (l *sqliteLock) Release(context.Context) error {
	l.once.Do(func() { <-sqliteDeployment })
	return nil
}

// AcquireDeploymentLock serializes offline data conversions with SQLRunner.Apply.
// Use the runner's lock key and release the lock with a bounded cleanup context.
// SQLite serialization is process-local. Run only one deployment process per file.
func AcquireDeploymentLock(ctx context.Context, db *sql.DB, dialect database.Dialect, key int64) (Lock, error) {
	if ctx == nil || db == nil {
		return nil, errors.New("migration lock requires database and context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	engine := dialect.Effective().Engine
	if engine == database.EngineSQLite {
		select {
		case sqliteDeployment <- struct{}{}:
			return &sqliteLock{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if db.Stats().MaxOpenConnections == 1 {
		return nil, errors.New("migration pool requires at least two connections")
	}
	switch engine {
	case database.EnginePostgres:
		return (PostgresLocker{DB: db}).Acquire(ctx, key)
	case database.EngineMySQL:
		return (MySQLLocker{DB: db}).Acquire(ctx, key)
	default:
		return nil, database.ErrUnsupportedEngine
	}
}

// New constructs a driver-neutral migration Runner for PostgreSQL, MySQL, or
// SQLite. Options default to out-of-order application of missing migrations,
// the shared framework version/checksum tables and LockKey.
func New(db *sql.DB, dialect database.Dialect, source fs.FS, minimum, maximum int64, opts ...Option) (*SQLRunner, error) {
	if db == nil || source == nil || minimum < 0 || maximum < minimum {
		return nil, errors.New("invalid migration configuration")
	}
	eff := dialect.Effective()
	switch eff.Engine {
	case database.EnginePostgres, database.EngineMySQL, database.EngineSQLite:
	default:
		return nil, fmt.Errorf("%w: %q", database.ErrUnsupportedEngine, eff.Engine)
	}
	o, err := resolveOptions(eff.Engine, opts)
	if err != nil {
		return nil, err
	}
	if o.required != nil {
		if _, err := collect(source, o.required); err != nil {
			return nil, fmt.Errorf("%w: required modules: %w", ErrInvalidOption, err)
		}
	}
	return &SQLRunner{db: db, dialect: eff, source: source, minimum: minimum, maximum: maximum, opts: o}, nil
}

func (r *SQLRunner) gooseDialect() goose.Dialect {
	switch r.dialect.Engine {
	case database.EngineMySQL:
		return goose.DialectMySQL
	case database.EngineSQLite:
		return goose.DialectSQLite3
	default:
		return goose.DialectPostgres
	}
}

func (r *SQLRunner) versionTableName() string { return r.opts.versionTable }

func (r *SQLRunner) Apply(ctx context.Context, modules []ModuleMigrations) (returned error) {
	if ctx == nil {
		return errors.New("migration context required")
	}
	files, err := collect(r.source, modules)
	if err != nil {
		return err
	}
	owned, err := AcquireDeploymentLock(ctx, r.db, r.dialect, r.opts.lockKey)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		returned = errors.Join(returned, owned.Release(cleanup))
	}()
	if r.dialect.Engine == database.EnginePostgres {
		for _, schema := range r.schemas() {
			if _, err = owned.(*sessionLock).conn.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+r.dialect.Identifier(schema)); err != nil {
				return err
			}
		}
	}

	// Always hash the unmodified embedded SQL so switching rls_mode or running
	// reconcile-rls later stays checksum-compatible.
	digests, err := checksumsForBundle(files)
	if err != nil {
		return err
	}
	checksumTable := r.opts.checksumTable
	if err := ensureChecksumTable(ctx, r.db, r.dialect, checksumTable); err != nil {
		return err
	}
	recorded, err := verifyRecordedChecksums(ctx, r.db, checksumTable, digests)
	if err != nil {
		return err
	}

	applyFiles := files
	if r.dialect.Engine == database.EnginePostgres && !r.opts.postgresRLS {
		applyFiles, err = filterBundleForAppOnly(files)
		if err != nil {
			return err
		}
	}

	provider, err := goose.NewProvider(r.gooseDialect(), r.db, applyFiles,
		goose.WithTableName(r.versionTableName()),
		goose.WithAllowOutofOrder(r.opts.allowOutOfOrder),
	)
	if err != nil {
		return err
	}
	_, upErr := provider.Up(ctx)
	recordErr := recordAppliedChecksums(ctx, r.db, r.dialect, r.versionTableName(), checksumTable, digests, recorded, r.opts.targetPosture())
	if upErr != nil {
		return upErr
	}
	return recordErr
}

// schemas lists the distinct PostgreSQL schemas of the configured tables.
func (r *SQLRunner) schemas() []string {
	var out []string
	for _, table := range []string{r.opts.versionTable, r.opts.checksumTable} {
		if s := schemaOf(table); s != "" && !containsString(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func containsString(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

// tableExists reports whether table exists without creating anything.
func (r *SQLRunner) tableExists(ctx context.Context, table string) (bool, error) {
	switch r.dialect.Engine {
	case database.EnginePostgres:
		var name sql.NullString
		if err := r.db.QueryRowContext(ctx, "SELECT to_regclass($1)::text", table).Scan(&name); err != nil {
			return false, err
		}
		return name.Valid, nil
	case database.EngineMySQL:
		var count int
		if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", table).Scan(&count); err != nil {
			return false, err
		}
		return count > 0, nil
	default:
		var count int
		if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&count); err != nil {
			return false, err
		}
		return count > 0, nil
	}
}

// CheckCompatibility only reads. It verifies the highest applied version lies
// within [minimum, maximum] and, when WithRequiredModules is configured, that
// every required migration is applied and unmodified.
func (r *SQLRunner) CheckCompatibility(ctx context.Context) error {
	if ctx == nil {
		return ErrIncompatible
	}
	exists, err := r.tableExists(ctx, r.versionTableName())
	if err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	if !exists {
		return ErrIncompatible
	}
	var current int64
	query := fmt.Sprintf("SELECT COALESCE(MAX(version_id), 0) FROM %s WHERE is_applied = 1", r.versionTableName())
	if r.dialect.Engine == database.EnginePostgres {
		query = fmt.Sprintf("SELECT COALESCE(max(version_id),0) FROM %s WHERE is_applied", r.versionTableName())
	}
	if err := r.db.QueryRowContext(ctx, query).Scan(&current); err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	if current < r.minimum || current > r.maximum {
		return fmt.Errorf("%w: version %d outside [%d,%d]", ErrIncompatible, current, r.minimum, r.maximum)
	}
	if err := r.checkPostgresRLSPosture(ctx); err != nil {
		return err
	}
	if r.opts.required != nil {
		return r.CheckModulesCompatibility(ctx, r.opts.required)
	}
	return nil
}

func (r *SQLRunner) checkPostgresRLSPosture(ctx context.Context) error {
	if r.dialect.Engine != database.EnginePostgres || !r.opts.postgresRLS {
		return nil
	}
	hasChecksums, err := r.tableExists(ctx, r.opts.checksumTable)
	if err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	if !hasChecksums {
		return nil
	}
	hasCol, err := hasRLSPostureColumn(ctx, r.db, r.dialect, r.opts.checksumTable)
	if err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	if !hasCol {
		return nil
	}
	if err := checkRLSPostureEnforced(ctx, r.db, r.opts.checksumTable); err != nil {
		if errors.Is(err, ErrIncompatible) {
			return err
		}
		return errors.Join(ErrIncompatible, err)
	}
	return nil
}

// CheckModulesCompatibility only reads. It fails with ErrIncompatible when any
// migration of modules is not applied (including gaps below the highest
// applied version) or when a recorded checksum differs from the source.
func (r *SQLRunner) CheckModulesCompatibility(ctx context.Context, modules []ModuleMigrations) error {
	if ctx == nil {
		return ErrIncompatible
	}
	files, err := collect(r.source, modules)
	if err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	digests, err := checksumsForBundle(files)
	if err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	exists, err := r.tableExists(ctx, r.versionTableName())
	if err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	if !exists {
		return ErrIncompatible
	}
	applied, err := appliedVersions(ctx, r.db, r.dialect, r.versionTableName())
	if err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	var missing []int64
	for version := range digests {
		if _, ok := applied[version]; !ok {
			missing = append(missing, version)
		}
	}
	if len(missing) > 0 {
		sort.Slice(missing, func(i, j int) bool { return missing[i] < missing[j] })
		return fmt.Errorf("%w: %d required migration(s) not applied: %s", ErrIncompatible, len(missing), formatVersions(missing, 10))
	}
	hasChecksums, err := r.tableExists(ctx, r.opts.checksumTable)
	if err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	if hasChecksums {
		if _, err := verifyRecordedChecksums(ctx, r.db, r.opts.checksumTable, digests); err != nil {
			if errors.Is(err, ErrIncompatible) {
				return err
			}
			return errors.Join(ErrIncompatible, err)
		}
	}
	return r.checkPostgresRLSPosture(ctx)
}

func formatVersions(versions []int64, limit int) string {
	parts := make([]string, 0, limit+1)
	for i, v := range versions {
		if i == limit {
			parts = append(parts, fmt.Sprintf("... (+%d)", len(versions)-limit))
			break
		}
		parts = append(parts, fmt.Sprint(v))
	}
	return strings.Join(parts, ",")
}

// MySQLLocker acquires a session-bound MySQL advisory lock via GET_LOCK / RELEASE_LOCK.
type MySQLLocker struct{ DB *sql.DB }

func mysqlLockName(dbName string, key int64) string {
	sum := sha256.Sum256([]byte(dbName))
	return fmt.Sprintf("pangolin_mig_%x_%x", sum[:8], uint64(key))
}

func (l MySQLLocker) Acquire(ctx context.Context, key int64) (Lock, error) {
	if ctx == nil || l.DB == nil {
		return nil, errors.New("migration lock requires database and context")
	}
	conn, err := l.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var dbName string
	if err := conn.QueryRowContext(ctx, "SELECT COALESCE(DATABASE(), '')").Scan(&dbName); err != nil {
		discard(conn)
		return nil, err
	}
	lockName := mysqlLockName(dbName, key)
	var acquired sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 60)", lockName).Scan(&acquired); err != nil || !acquired.Valid || acquired.Int64 != 1 {
		discard(conn)
		if err != nil {
			return nil, err
		}
		return nil, errors.New("mysql migration lock acquisition timed out")
	}
	return &mysqlLock{conn: conn, name: lockName}, nil
}

type mysqlLock struct {
	conn *sql.Conn
	name string
	once sync.Once
	err  error
}

func (l *mysqlLock) Release(ctx context.Context) error {
	l.once.Do(func() {
		if ctx == nil {
			ctx = context.Background()
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		var released sql.NullInt64
		err := l.conn.QueryRowContext(cleanup, "SELECT RELEASE_LOCK(?)", l.name).Scan(&released)
		if err != nil {
			discard(l.conn)
			l.err = err
			return
		}
		if !released.Valid || released.Int64 != 1 {
			discard(l.conn)
			l.err = fmt.Errorf("mysql migration lock %q was not released (result=%v)", l.name, released)
			return
		}
		l.err = l.conn.Close()
	})
	return l.err
}

var _ Runner = (*SQLRunner)(nil)
var _ Locker = MySQLLocker{}
