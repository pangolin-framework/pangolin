// Package database implements dialect-neutral Host storage for
// modules/tenantmanagement across PostgreSQL, MySQL 8.4, and SQLite (4960011).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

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

type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ tm.Store = (*Store)(nil)

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, tm.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) tbl() string { return s.Dialect.Effective().Table("pangolin_tenantmanagement", "tenants") }

func (s *Store) readRow(ctx context.Context, q string, args ...any) (dbport.Row, error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return ex.QueryRow(ctx, q, args...), nil
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	return s.DB.QueryRowContext(ctx, q, args...), nil
}

func (s *Store) Insert(ctx context.Context, t tm.Tenant) error {
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	extraJSON := "{}"
	if len(t.Extra.Keys()) > 0 {
		if b, mErr := t.Extra.MarshalJSON(); mErr == nil {
			extraJSON = string(b)
		}
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, t.CreatedAt.UTC())
	q := fmt.Sprintf(
		"INSERT INTO %s (id, name, normalized_name, state, dsn_ciphertext, dsn_version, extra_properties, version, created_at, updated_at) VALUES (%s)",
		s.tbl(), d.Placeholders(1, 10),
	)
	_, err = ex.Exec(ctx, q, t.ID, t.Name, t.NormalizedName, t.State, t.DSNCiphertext, t.DSNVersion, extraJSON, t.Version, ts, ts)
	if dbport.IsUniqueViolation(err) {
		return tm.ErrConflict
	}
	return err
}

func (s *Store) getByWhere(ctx context.Context, col, val string) (tm.Tenant, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, name, normalized_name, state, dsn_ciphertext, dsn_version, extra_properties, version, deleted_at, created_at, updated_at FROM %s WHERE %s = %s",
		s.tbl(), col, d.Placeholder(1),
	)
	row, err := s.readRow(ctx, q, val)
	if err != nil {
		return tm.Tenant{}, false, err
	}
	var t tm.Tenant
	var extraRaw string
	var rawDel, rawC, rawU any
	if err := row.Scan(&t.ID, &t.Name, &t.NormalizedName, &t.State, &t.DSNCiphertext, &t.DSNVersion, &extraRaw, &t.Version, &rawDel, &rawC, &rawU); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return tm.Tenant{}, false, nil
		}
		return tm.Tenant{}, false, err
	}
	if extraRaw != "" && extraRaw != "{}" {
		_ = t.Extra.UnmarshalJSON([]byte(extraRaw))
	}
	if rawDel != nil {
		if ts, err := dbport.ParseTimestamp(rawDel); err == nil {
			t.DeletedAt = &ts
		}
	}
	t.CreatedAt, _ = dbport.ParseTimestamp(rawC)
	t.UpdatedAt, _ = dbport.ParseTimestamp(rawU)
	return t, true, nil
}

func (s *Store) GetByID(ctx context.Context, id string) (tm.Tenant, bool, error) {
	return s.getByWhere(ctx, "id", id)
}

func (s *Store) GetByNormalizedName(ctx context.Context, norm string) (tm.Tenant, bool, error) {
	return s.getByWhere(ctx, "normalized_name", norm)
}

func (s *Store) UpdateName(ctx context.Context, id, newName, normName string, expectedVersion int64, updatedAt time.Time) error {
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET name = %s, normalized_name = %s, version = version + 1, updated_at = %s WHERE id = %s AND version = %s",
		s.tbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := ex.Exec(ctx, q, newName, normName, dbport.TimestampParam(d, updatedAt.UTC()), id, expectedVersion)
	if dbport.IsUniqueViolation(err) {
		return tm.ErrConflict
	}
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return tm.ErrConflict
	}
	return nil
}

func (s *Store) UpdateState(ctx context.Context, id, state string, deletedAt *time.Time, expectedVersion int64, updatedAt time.Time) error {
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	var delParam any
	if deletedAt != nil {
		delParam = dbport.TimestampParam(d, deletedAt.UTC())
	}
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s, deleted_at = %s, version = version + 1, updated_at = %s WHERE id = %s AND version = %s",
		s.tbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := ex.Exec(ctx, q, state, delParam, dbport.TimestampParam(d, updatedAt.UTC()), id, expectedVersion)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return tm.ErrConflict
	}
	return nil
}

func (s *Store) UpdateDSN(ctx context.Context, id, dsnCiphertext string, expectedVersion int64, updatedAt time.Time) (int64, error) {
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET dsn_ciphertext = %s, dsn_version = dsn_version + 1, version = version + 1, updated_at = %s WHERE id = %s AND version = %s",
		s.tbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	res, err := ex.Exec(ctx, q, dsnCiphertext, dbport.TimestampParam(d, updatedAt.UTC()), id, expectedVersion)
	if err != nil {
		return 0, err
	}
	if res.RowsAffected == 0 {
		return 0, tm.ErrConflict
	}
	var ver int64
	if err := ex.QueryRow(ctx, fmt.Sprintf("SELECT dsn_version FROM %s WHERE id = %s", s.tbl(), d.Placeholder(1)), id).Scan(&ver); err != nil {
		return 0, err
	}
	return ver, nil
}
