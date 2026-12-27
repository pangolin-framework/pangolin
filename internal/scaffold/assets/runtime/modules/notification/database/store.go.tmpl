// Package database implements dialect-neutral storage for modules/notification
// across PostgreSQL (FORCE RLS), MySQL 8.4 (utf8mb4_bin), and SQLite (4960007).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/modules/notification"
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

var _ notification.Store = (*Store)(nil)

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, notification.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) messagesTable() string {
	return s.Dialect.Effective().Table("pangolin_notification", "messages")
}
func (s *Store) prefsTable() string {
	return s.Dialect.Effective().Table("pangolin_notification", "preferences")
}

func (s *Store) InsertMessage(ctx context.Context, msg notification.Message) error {
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, recipient_kind, recipient_id, category, severity, title, summary, action_url, created_at) VALUES (%s)",
		s.messagesTable(), d.Placeholders(1, 12),
	)
	_, err = ex.Exec(ctx, q, msg.ID, msg.TenantID, msg.ScopeKind, msg.ScopeID, msg.Recipient.Kind, msg.Recipient.ID, msg.Category, msg.Severity, msg.Title, msg.Summary, msg.ActionURL, dbport.TimestampParam(d, msg.CreatedAt.UTC()))
	return err
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

func (s *Store) readRow(ctx context.Context, q string, args ...any) (dbport.Row, error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return ex.QueryRow(ctx, q, args...), nil
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	return s.DB.QueryRowContext(ctx, q, args...), nil
}

func (s *Store) readRows(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return ex.Query(ctx, q, args...)
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{rows}, nil
}

func (s *Store) ListInbox(ctx context.Context, recipient scope.PrincipalRef, unreadOnly bool, limit, offset int) ([]notification.Message, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	d := s.Dialect.Effective()
	extra := ""
	if unreadOnly {
		extra = " AND read_at IS NULL"
	}
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, recipient_kind, recipient_id, category, severity, title, summary, action_url, read_at, created_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND recipient_kind = %s AND recipient_id = %s%s ORDER BY created_at DESC LIMIT %s OFFSET %s",
		s.messagesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), extra, d.Placeholder(6), d.Placeholder(7),
	)
	rows, err := s.readRows(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, recipient.Kind, recipient.ID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []notification.Message
	for rows.Next() {
		var m notification.Message
		var rawRead, rawCreated any
		if err := rows.Scan(&m.ID, &m.TenantID, &m.ScopeKind, &m.ScopeID, &m.Recipient.Kind, &m.Recipient.ID, &m.Category, &m.Severity, &m.Title, &m.Summary, &m.ActionURL, &rawRead, &rawCreated); err != nil {
			return nil, err
		}
		if rawRead != nil {
			if t, err := dbport.ParseTimestamp(rawRead); err == nil {
				m.ReadAt = &t
			}
		}
		if t, err := dbport.ParseTimestamp(rawCreated); err == nil {
			m.CreatedAt = t
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) UnreadCount(ctx context.Context, recipient scope.PrincipalRef) (int64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT COUNT(*) FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND recipient_kind = %s AND recipient_id = %s AND read_at IS NULL",
		s.messagesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	row, err := s.readRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, recipient.Kind, recipient.ID)
	if err != nil {
		return 0, err
	}
	var count int64
	if err := row.Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Store) MarkRead(ctx context.Context, recipient scope.PrincipalRef, id string, readAt time.Time) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET read_at = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND recipient_kind = %s AND recipient_id = %s AND read_at IS NULL",
		s.messagesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	_, err = ex.Exec(ctx, q, dbport.TimestampParam(d, readAt.UTC()), id, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, recipient.Kind, recipient.ID)
	return err
}

func (s *Store) MarkAllRead(ctx context.Context, recipient scope.PrincipalRef, readAt time.Time) (int64, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET read_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND recipient_kind = %s AND recipient_id = %s AND read_at IS NULL",
		s.messagesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := ex.Exec(ctx, q, dbport.TimestampParam(d, readAt.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, recipient.Kind, recipient.ID)
	return res.RowsAffected, err
}

func (s *Store) SetPreference(ctx context.Context, principal scope.PrincipalRef, category, channel string, enabled bool, updatedAt time.Time) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, updatedAt.UTC())
	var q string
	if d.Engine == dbport.EngineMySQL {
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, principal_kind, principal_id, category, channel, enabled, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE enabled = VALUES(enabled), updated_at = VALUES(updated_at)",
			s.prefsTable(), d.Placeholders(1, 9),
		)
	} else {
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, principal_kind, principal_id, category, channel, enabled, updated_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, scope_kind, scope_id, principal_kind, principal_id, category, channel) DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = EXCLUDED.updated_at",
			s.prefsTable(), d.Placeholders(1, 9),
		)
	}
	_, err = ex.Exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, principal.Kind, principal.ID, category, channel, enabled, ts)
	return err
}

func (s *Store) GetPreference(ctx context.Context, principal scope.PrincipalRef, category, channel string) (bool, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return false, false, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT enabled FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND principal_kind = %s AND principal_id = %s AND category = %s AND channel = %s",
		s.prefsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	row, err := s.readRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, principal.Kind, principal.ID, category, channel)
	if err != nil {
		return false, false, err
	}
	var raw any
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return false, false, nil
		}
		return false, false, err
	}
	en, err := dbport.ParseBool(raw)
	if err != nil {
		return false, false, err
	}
	return en, true, nil
}
