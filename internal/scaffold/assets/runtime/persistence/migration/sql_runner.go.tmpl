package migration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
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
}

var sqliteMigrationMu sync.Mutex

// New constructs a driver-neutral migration Runner for PostgreSQL, MySQL, or SQLite.
func New(db *sql.DB, dialect database.Dialect, source fs.FS, minimum, maximum int64) (*SQLRunner, error) {
	if db == nil || source == nil || minimum < 0 || maximum < minimum {
		return nil, errors.New("invalid migration configuration")
	}
	eff := dialect.Effective()
	switch eff.Engine {
	case database.EnginePostgres, database.EngineMySQL, database.EngineSQLite:
	default:
		return nil, fmt.Errorf("%w: %q", database.ErrUnsupportedEngine, eff.Engine)
	}
	return &SQLRunner{db: db, dialect: eff, source: source, minimum: minimum, maximum: maximum}, nil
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

func (r *SQLRunner) versionTableName() string {
	if r.dialect.Engine == database.EnginePostgres {
		return "pangolin.goose_db_version"
	}
	return "pangolin_goose_db_version"
}

func (r *SQLRunner) Apply(ctx context.Context, modules []ModuleMigrations) (returned error) {
	if ctx == nil {
		return errors.New("migration context required")
	}
	files, err := collect(r.source, modules)
	if err != nil {
		return err
	}
	switch r.dialect.Engine {
	case database.EnginePostgres:
		if r.db.Stats().MaxOpenConnections == 1 {
			return errors.New("migration pool requires at least two connections")
		}
		owned, err := (PostgresLocker{DB: r.db}).Acquire(ctx, LockKey)
		if err != nil {
			return err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			returned = errors.Join(returned, owned.Release(cleanup))
		}()
		if _, err = owned.(*sessionLock).conn.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS pangolin"); err != nil {
			return err
		}
	case database.EngineMySQL:
		if r.db.Stats().MaxOpenConnections == 1 {
			return errors.New("migration pool requires at least two connections")
		}
		owned, err := (MySQLLocker{DB: r.db}).Acquire(ctx, LockKey)
		if err != nil {
			return err
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			returned = errors.Join(returned, owned.Release(cleanup))
		}()
	case database.EngineSQLite:
		sqliteMigrationMu.Lock()
		defer sqliteMigrationMu.Unlock()
	}

	digests, err := checksumsForBundle(files)
	if err != nil {
		return err
	}
	checksumTable := checksumTableName(r.dialect.Engine)
	if err := ensureChecksumTable(ctx, r.db, checksumTable); err != nil {
		return err
	}
	recorded, err := verifyRecordedChecksums(ctx, r.db, checksumTable, digests)
	if err != nil {
		return err
	}

	provider, err := goose.NewProvider(r.gooseDialect(), r.db, files, goose.WithTableName(r.versionTableName()))
	if err != nil {
		return err
	}
	_, upErr := provider.Up(ctx)
	recordErr := recordAppliedChecksums(ctx, r.db, r.dialect, r.versionTableName(), checksumTable, digests, recorded)
	if upErr != nil {
		return upErr
	}
	return recordErr
}

func (r *SQLRunner) CheckCompatibility(ctx context.Context) error {
	if ctx == nil {
		return ErrIncompatible
	}
	var exists bool
	switch r.dialect.Engine {
	case database.EnginePostgres:
		var table sql.NullString
		if err := r.db.QueryRowContext(ctx, "SELECT to_regclass('pangolin.goose_db_version')::text").Scan(&table); err != nil {
			return errors.Join(ErrIncompatible, err)
		}
		exists = table.Valid
	case database.EngineMySQL:
		var count int
		if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", r.versionTableName()).Scan(&count); err != nil {
			return errors.Join(ErrIncompatible, err)
		}
		exists = count > 0
	case database.EngineSQLite:
		var count int
		if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", r.versionTableName()).Scan(&count); err != nil {
			return errors.Join(ErrIncompatible, err)
		}
		exists = count > 0
	}
	if !exists {
		return ErrIncompatible
	}
	var current int64
	query := fmt.Sprintf("SELECT COALESCE(MAX(version_id), 0) FROM %s WHERE is_applied = 1", r.versionTableName())
	if r.dialect.Engine == database.EnginePostgres {
		query = "SELECT COALESCE(max(version_id),0) FROM pangolin.goose_db_version WHERE is_applied"
	}
	if err := r.db.QueryRowContext(ctx, query).Scan(&current); err != nil {
		return errors.Join(ErrIncompatible, err)
	}
	if current < r.minimum || current > r.maximum {
		return fmt.Errorf("%w: version %d outside [%d,%d]", ErrIncompatible, current, r.minimum, r.maximum)
	}
	return nil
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
