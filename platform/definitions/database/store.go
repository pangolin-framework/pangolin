// Package database implements dialect-neutral persistence for
// platform/definitions across PostgreSQL, MySQL 8.4, and SQLite
// (migration 4800007_dynamic_definitions.sql).
package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/definitions"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the dynamic definitions SQL migrations for engine.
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

// Store implements definitions.Store across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore creates a dialect-neutral definitions Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, definitions.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_definitions", "entries")
}

func (s *Store) ListNamespace(ctx context.Context, serviceNamespace string) ([]definitions.Entry, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT service_namespace, kind, name, content_hash, payload_json, updated_at FROM %s "+
			"WHERE service_namespace = %s ORDER BY kind ASC, name ASC",
		s.table(), d.Placeholder(1),
	)
	rows, err := s.DB.QueryContext(ctx, q, serviceNamespace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEntries(rows)
}

func (s *Store) ListAll(ctx context.Context) ([]definitions.Entry, error) {
	q := fmt.Sprintf(
		"SELECT service_namespace, kind, name, content_hash, payload_json, updated_at FROM %s "+
			"ORDER BY service_namespace ASC, kind ASC, name ASC",
		s.table(),
	)
	rows, err := s.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEntries(rows)
}

func scanEntries(rows *sql.Rows) ([]definitions.Entry, error) {
	out := make([]definitions.Entry, 0)
	for rows.Next() {
		var e definitions.Entry
		var kindStr string
		var rawUpdated any
		if err := rows.Scan(&e.ServiceNamespace, &kindStr, &e.Name, &e.ContentHash, &e.PayloadJSON, &rawUpdated); err != nil {
			return nil, err
		}
		e.Kind = definitions.Kind(kindStr)
		if ts, err := dbport.ParseTimestamp(rawUpdated); err == nil {
			e.UpdatedAt = ts
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) upsertSQL(d dbport.Dialect) string {
	if d.Engine == dbport.EngineMySQL {
		return fmt.Sprintf(
			"INSERT INTO %s (service_namespace, kind, name, content_hash, payload_json, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE content_hash = VALUES(content_hash), payload_json = VALUES(payload_json), updated_at = VALUES(updated_at)",
			s.table(), d.Placeholders(1, 6),
		)
	}
	return fmt.Sprintf(
		"INSERT INTO %s (service_namespace, kind, name, content_hash, payload_json, updated_at) VALUES (%s) "+
			"ON CONFLICT (service_namespace, kind, name) DO UPDATE SET content_hash = EXCLUDED.content_hash, payload_json = EXCLUDED.payload_json, updated_at = EXCLUDED.updated_at",
		s.table(), d.Placeholders(1, 6),
	)
}

func (s *Store) ApplyNamespaceChanges(ctx context.Context, serviceNamespace string, upserts []definitions.Entry, deleteKeys []definitions.EntryKey) error {
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=startup dynamic definition namespace publish outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	conflictSQL := fmt.Sprintf(
		"SELECT service_namespace FROM %s WHERE kind = %s AND name = %s AND service_namespace <> %s LIMIT 1",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	upsertSQL := s.upsertSQL(d)
	for _, e := range upserts {
		var otherNS string
		if err := tx.QueryRowContext(ctx, conflictSQL, string(e.Kind), e.Name, serviceNamespace).Scan(&otherNS); err == nil {
			return fmt.Errorf("%w: %s definition %q already owned by service_namespace %q", definitions.ErrInvalid, e.Kind, e.Name, otherNS)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		ts := dbport.TimestampParam(d, e.UpdatedAt.UTC())
		if _, err := tx.ExecContext(ctx, upsertSQL, serviceNamespace, string(e.Kind), e.Name, e.ContentHash, e.PayloadJSON, ts); err != nil {
			return err
		}
	}

	delSQL := fmt.Sprintf(
		"DELETE FROM %s WHERE service_namespace = %s AND kind = %s AND name = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	for _, k := range deleteKeys {
		if _, err := tx.ExecContext(ctx, delSQL, serviceNamespace, string(k.Kind), k.Name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Fingerprint(ctx context.Context) (string, error) {
	q := fmt.Sprintf(
		"SELECT service_namespace, kind, name, content_hash FROM %s ORDER BY service_namespace ASC, kind ASC, name ASC",
		s.table(),
	)
	rows, err := s.DB.QueryContext(ctx, q)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var ns, kind, name, ch string
		if err := rows.Scan(&ns, &kind, &name, &ch); err != nil {
			return "", err
		}
		h.Write([]byte(ns + "\x00" + kind + "\x00" + name + "\x00" + ch + "\n"))
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var _ definitions.Store = (*Store)(nil)
