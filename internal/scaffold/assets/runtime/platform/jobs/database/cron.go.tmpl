package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/jobs"
)

//go:embed migrations_cron_postgres/*.sql
var migrationsCronPostgres embed.FS

//go:embed migrations_cron_mysql/*.sql
var migrationsCronMySQL embed.FS

//go:embed migrations_cron_sqlite/*.sql
var migrationsCronSQLite embed.FS

// CronMigrationsFor returns the optional v0.4.0 cron schedule state migration
// (4700005_jobs_cron.sql) for engine.
func CronMigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsCronMySQL, "migrations_cron_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsCronSQLite, "migrations_cron_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsCronPostgres, "migrations_cron_postgres")
		return sub
	}
}

// CronStore persists cron schedule watermarks and idempotent dispatch keys
// across PostgreSQL, MySQL 8.4, and SQLite.
type CronStore struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

func NewCronStore(db *sql.DB, dialect dbport.Dialect) (*CronStore, error) {
	if db == nil {
		return nil, jobs.ErrInvalid
	}
	return &CronStore{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *CronStore) statesTable() string {
	return s.Dialect.Effective().Table("pangolin_jobs", "cron_states")
}
func (s *CronStore) dispatchesTable() string {
	return s.Dialect.Effective().Table("pangolin_jobs", "cron_dispatches")
}

func (s *CronStore) GetLastFired(ctx context.Context, scheduleName, tenantID string) (time.Time, bool, error) {
	if ctx == nil || scheduleName == "" {
		return time.Time{}, false, jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT last_fired_at FROM %s WHERE schedule_name = %s AND tenant_id = %s",
		s.statesTable(), d.Placeholder(1), d.Placeholder(2))
	var raw any
	err := s.DB.QueryRowContext(ctx, q, scheduleName, tenantID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	t, err := dbport.ParseTimestamp(raw)
	if err != nil {
		return time.Time{}, false, err
	}
	return t.UTC(), true, nil
}

func (s *CronStore) MarkDispatched(ctx context.Context, scheduleName, tenantID string, fireAt time.Time, dispatchKey string) (bool, error) {
	if ctx == nil || scheduleName == "" || dispatchKey == "" {
		return false, jobs.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, fireAt.UTC())
	//archguard:allow-raw-sql reason=infrastructure-cron-dispatch-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	insDisp := d.InsertIgnoreSQL(s.dispatchesTable(), []string{"dispatch_key", "schedule_name", "tenant_id", "fired_at"})
	res, err := tx.ExecContext(ctx, insDisp, dispatchKey, scheduleName, tenantID, ts)
	if err != nil {
		return false, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if aff == 0 {
		return false, nil
	}

	var upsertState string
	switch d.Engine {
	case dbport.EngineMySQL:
		upsertState = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, tenant_id, last_fired_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE last_fired_at = CASE WHEN VALUES(last_fired_at) > last_fired_at THEN VALUES(last_fired_at) ELSE last_fired_at END",
			s.statesTable(), d.Placeholders(1, 3),
		)
	default:
		upsertState = fmt.Sprintf(
			"INSERT INTO %s (schedule_name, tenant_id, last_fired_at) VALUES (%s) "+
				"ON CONFLICT (schedule_name, tenant_id) DO UPDATE SET last_fired_at = CASE WHEN EXCLUDED.last_fired_at > %s.last_fired_at THEN EXCLUDED.last_fired_at ELSE %s.last_fired_at END",
			s.statesTable(), d.Placeholders(1, 3), s.statesTable(), s.statesTable(),
		)
	}
	if _, err := tx.ExecContext(ctx, upsertState, scheduleName, tenantID, ts); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

var _ jobs.CronStateStore = (*CronStore)(nil)
