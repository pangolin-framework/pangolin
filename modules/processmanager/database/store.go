// Package database implements dialect-neutral persistence for
// modules/processmanager across PostgreSQL (with FORCE RLS), MySQL 8.4, and
// SQLite (migration 4800006_processmanager.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/processmanager"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the processmanager SQL migrations for engine.
func MigrationsFor(engine dbport.Engine) fs.FS {
	switch engine {
	case dbport.EngineMySQL:
		sub, _ := fs.Sub(migrationsMySQL, "migrations_mysql")
		return sub
	case dbport.EngineSQLite:
		sub, _ := fs.Sub(migrationsSQLite, "migrations_sqlite")
		return sub
	default:
		sub, _ := fs.Sub(migrationsPostgres, "migrations_postgres")
		return sub
	}
}

// Store implements processmanager.Store across PostgreSQL, MySQL, and SQLite.
// Participates in the active UOW database.Executor when present on ctx.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore creates a dialect-neutral processmanager Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, processmanager.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_processmanager", "instances")
}

type sqlRunner interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (dbport.Rows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowRunner struct{ e dbport.Executor }

func (r uowRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.e.Exec(ctx, q, args...)
	return res.RowsAffected, err
}
func (r uowRunner) query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	return r.e.Query(ctx, q, args...)
}
func (r uowRunner) queryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return r.e.QueryRow(ctx, q, args...)
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type dbRunner struct{ db *sql.DB }

func (r dbRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return aff, nil
}
func (r dbRunner) query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{rows}, nil
}
func (r dbRunner) queryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return r.db.QueryRowContext(ctx, q, args...)
}

func (s *Store) runner(ctx context.Context) (sqlRunner, error) {
	exec, err := dbport.Current(ctx)
	if err == nil && exec != nil {
		return uowRunner{e: exec}, nil
	}
	if errors.Is(err, uow.ErrRequired) {
		return dbRunner{db: s.DB}, nil
	}
	return nil, err
}

const (
	pmCols           = "id, tenant_id, scope_kind, scope_id, process_type, correlation_id, state, version, timeout_token, data_json, completed, failed, created_at, updated_at"
	defaultListLimit = 200
)

func scanInstance(r dbport.Row) (processmanager.Instance, error) {
	var inst processmanager.Instance
	var dataStr string
	var rawCompleted, rawFailed, rawCreated, rawUpdated any
	if err := r.Scan(
		&inst.ID, &inst.TenantID, &inst.ScopeKind, &inst.ScopeID,
		&inst.ProcessType, &inst.CorrelationID, &inst.State, &inst.Version,
		&inst.TimeoutToken, &dataStr, &rawCompleted, &rawFailed, &rawCreated, &rawUpdated,
	); err != nil {
		return processmanager.Instance{}, err
	}
	if dataStr != "" {
		inst.Data = json.RawMessage(dataStr)
	}
	completed, err := dbport.ParseBool(rawCompleted)
	if err != nil {
		return processmanager.Instance{}, err
	}
	inst.Completed = completed
	failed, err := dbport.ParseBool(rawFailed)
	if err != nil {
		return processmanager.Instance{}, err
	}
	inst.Failed = failed
	createdAt, err := dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return processmanager.Instance{}, err
	}
	inst.CreatedAt = createdAt
	updatedAt, err := dbport.ParseTimestamp(rawUpdated)
	if err != nil {
		return processmanager.Instance{}, err
	}
	inst.UpdatedAt = updatedAt
	return inst, nil
}

func (s *Store) Insert(ctx context.Context, inst processmanager.Instance) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	if b, ok := scope.Current(ctx); ok {
		if b.Ref.TenantID != inst.TenantID || b.Ref.Kind != inst.ScopeKind || b.Ref.ID != inst.ScopeID {
			return scope.ErrDenied
		}
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", s.table(), pmCols, d.Placeholders(1, 14))
	_, err = r.exec(ctx, q,
		inst.ID, inst.TenantID, inst.ScopeKind, inst.ScopeID,
		inst.ProcessType, inst.CorrelationID, inst.State, inst.Version,
		inst.TimeoutToken, string(inst.Data), inst.Completed, inst.Failed,
		dbport.TimestampParam(d, inst.CreatedAt.UTC()), dbport.TimestampParam(d, inst.UpdatedAt.UTC()),
	)
	if dbport.IsUniqueViolation(err) {
		return processmanager.ErrConflict
	}
	return err
}

func (s *Store) GetByCorrelation(ctx context.Context, tenantID, processType, correlationID string) (processmanager.Instance, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return processmanager.Instance{}, false, err
	}
	d := s.Dialect.Effective()
	var row dbport.Row
	if b, ok := scope.Current(ctx); ok {
		if b.Ref.TenantID != tenantID {
			return processmanager.Instance{}, false, scope.ErrDenied
		}
		q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND process_type = %s AND correlation_id = %s",
			pmCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5))
		row = r.queryRow(ctx, q, tenantID, b.Ref.Kind, b.Ref.ID, processType, correlationID)
	} else {
		q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND process_type = %s AND correlation_id = %s",
			pmCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
		row = r.queryRow(ctx, q, tenantID, processType, correlationID)
	}
	inst, err := scanInstance(row)
	if errors.Is(err, sql.ErrNoRows) {
		return processmanager.Instance{}, false, nil
	}
	if err != nil {
		return processmanager.Instance{}, false, err
	}
	return inst, true, nil
}

func (s *Store) Update(ctx context.Context, inst processmanager.Instance, expectedVersion int64) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	if b, ok := scope.Current(ctx); ok {
		if b.Ref.TenantID != inst.TenantID || b.Ref.Kind != inst.ScopeKind || b.Ref.ID != inst.ScopeID {
			return scope.ErrDenied
		}
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s, version = %s, timeout_token = %s, data_json = %s, completed = %s, failed = %s, updated_at = %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND version = %s",
		s.table(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
		d.Placeholder(8), d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12),
	)
	aff, err := r.exec(ctx, q,
		inst.State, inst.Version, inst.TimeoutToken, string(inst.Data),
		inst.Completed, inst.Failed, dbport.TimestampParam(d, inst.UpdatedAt.UTC()),
		inst.TenantID, inst.ScopeKind, inst.ScopeID, inst.ID, expectedVersion,
	)
	if err != nil {
		return err
	}
	if aff == 0 {
		return processmanager.ErrConflict
	}
	return nil
}

func (s *Store) List(ctx context.Context, tenantID, processType, state string) ([]processmanager.Instance, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	where := []string{fmt.Sprintf("tenant_id = %s", d.Placeholder(1))}
	args := []any{tenantID}
	idx := 2
	if b, ok := scope.Current(ctx); ok {
		if b.Ref.TenantID != tenantID {
			return nil, scope.ErrDenied
		}
		where = append(where, fmt.Sprintf("scope_kind = %s", d.Placeholder(idx)))
		args = append(args, b.Ref.Kind)
		idx++
		where = append(where, fmt.Sprintf("scope_id = %s", d.Placeholder(idx)))
		args = append(args, b.Ref.ID)
		idx++
	}
	if strings.TrimSpace(processType) != "" {
		where = append(where, fmt.Sprintf("process_type = %s", d.Placeholder(idx)))
		args = append(args, strings.TrimSpace(processType))
		idx++
	}
	if strings.TrimSpace(state) != "" {
		where = append(where, fmt.Sprintf("state = %s", d.Placeholder(idx)))
		args = append(args, strings.TrimSpace(state))
		idx++
	}
	args = append(args, defaultListLimit)
	q := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY updated_at DESC LIMIT %s",
		pmCols, s.table(), strings.Join(where, " AND "), d.Placeholder(idx))
	rows, err := r.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]processmanager.Instance, 0)
	for rows.Next() {
		inst, err := scanInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

var _ processmanager.Store = (*Store)(nil)
