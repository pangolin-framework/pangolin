// Package database implements dialect-neutral persistence for
// persistence/tenantdb across PostgreSQL, MySQL 8.4, and SQLite
// (migration 4800008_tenant_databases.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the tenantdb SQL migrations for engine.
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

// Store implements tenantdb.Store across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore creates a dialect-neutral tenantdb Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, tenantdb.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_tenantdb", "databases")
}

func (s *Store) Upsert(ctx context.Context, rec tenantdb.Record) error {
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, rec.UpdatedAt.UTC())
	upd := fmt.Sprintf(
		"UPDATE %s SET driver = %s, encrypted_dsn = %s, state = %s, updated_at = %s WHERE tenant_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := s.DB.ExecContext(ctx, upd, string(rec.Driver), rec.EncryptedDSN, string(rec.State), ts, rec.TenantID)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff > 0 {
		return nil
	}
	ins := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, driver, encrypted_dsn, state, updated_at) VALUES (%s)",
		s.table(), d.Placeholders(1, 5),
	)
	_, err = s.DB.ExecContext(ctx, ins, rec.TenantID, string(rec.Driver), rec.EncryptedDSN, string(rec.State), ts)
	if dbport.IsUniqueViolation(err) {
		_, err = s.DB.ExecContext(ctx, upd, string(rec.Driver), rec.EncryptedDSN, string(rec.State), ts, rec.TenantID)
	}
	return err
}

func (s *Store) Get(ctx context.Context, tenantID string) (tenantdb.Record, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT tenant_id, driver, encrypted_dsn, state, updated_at FROM %s WHERE tenant_id = %s",
		s.table(), d.Placeholder(1))
	var rec tenantdb.Record
	var drv, st string
	var rawUpdated any
	err := s.DB.QueryRowContext(ctx, q, tenantID).Scan(&rec.TenantID, &drv, &rec.EncryptedDSN, &st, &rawUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return tenantdb.Record{}, false, nil
	}
	if err != nil {
		return tenantdb.Record{}, false, err
	}
	rec.Driver = dbport.Engine(drv)
	rec.State = tenantdb.State(st)
	if ts, err := dbport.ParseTimestamp(rawUpdated); err == nil {
		rec.UpdatedAt = ts
	}
	return rec, true, nil
}

func (s *Store) Delete(ctx context.Context, tenantID string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s", s.table(), d.Placeholder(1))
	res, err := s.DB.ExecContext(ctx, q, tenantID)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return tenantdb.ErrNotFound
	}
	return nil
}

func (s *Store) List(ctx context.Context) ([]tenantdb.Record, error) {
	q := fmt.Sprintf("SELECT tenant_id, driver, encrypted_dsn, state, updated_at FROM %s ORDER BY tenant_id ASC", s.table())
	rows, err := s.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]tenantdb.Record, 0)
	for rows.Next() {
		var rec tenantdb.Record
		var drv, st string
		var rawUpdated any
		if err := rows.Scan(&rec.TenantID, &drv, &rec.EncryptedDSN, &st, &rawUpdated); err != nil {
			return nil, err
		}
		rec.Driver = dbport.Engine(drv)
		rec.State = tenantdb.State(st)
		if ts, err := dbport.ParseTimestamp(rawUpdated); err == nil {
			rec.UpdatedAt = ts
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

var _ tenantdb.Store = (*Store)(nil)
