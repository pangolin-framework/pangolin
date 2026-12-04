// Package database implements a cross-database persistent sharelink.Store
// across PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite (migration 4700007_sharelink.sql).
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
	"time"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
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

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, sharelink.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string { return s.Dialect.Effective().Table("pangolin_sharelink", "links") }

func (s *Store) Insert(ctx context.Context, link sharelink.Link) error {
	d := s.Dialect.Effective()
	actJSON, err := json.Marshal(link.AllowedActions)
	if err != nil {
		return err
	}
	var expParam, revParam any
	if link.ExpiresAt != nil {
		expParam = dbport.TimestampParam(d, link.ExpiresAt.UTC())
	}
	if link.RevokedAt != nil {
		revParam = dbport.TimestampParam(d, link.RevokedAt.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at) VALUES (%s)",
		s.table(), d.Placeholders(1, 15),
	)
	_, err = s.DB.ExecContext(ctx, q,
		link.ID, link.TenantID, link.ScopeKind, link.ScopeID, link.CreatedBy,
		link.ResourceType, link.ResourceID, string(actJSON), link.TokenHash,
		link.AllowAnonymous, link.MaxUses, link.UsedCount, expParam, revParam,
		dbport.TimestampParam(d, link.CreatedAt.UTC()),
	)
	return err
}

func (s *Store) GetByTokenHash(ctx context.Context, tokenHash string) (sharelink.Link, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
			"FROM %s WHERE token_hash = %s",
		s.table(), d.Placeholder(1),
	)
	link, err := scanLink(s.DB.QueryRowContext(ctx, q, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return sharelink.Link{}, false, nil
	}
	if err != nil {
		return sharelink.Link{}, false, err
	}
	return link, true, nil
}

func (s *Store) ConsumeUse(ctx context.Context, id string, now time.Time) (sharelink.Link, error) {
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now.UTC())
	q := fmt.Sprintf(
		"UPDATE %s SET used_count = used_count + 1 WHERE id = %s AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > %s) AND (max_uses = 0 OR used_count < max_uses)",
		s.table(), d.Placeholder(1), d.Placeholder(2),
	)
	res, err := s.DB.ExecContext(ctx, q, id, ts)
	if err != nil {
		return sharelink.Link{}, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return sharelink.Link{}, err
	}
	qSel := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
			"FROM %s WHERE id = %s",
		s.table(), d.Placeholder(1),
	)
	link, err := scanLink(s.DB.QueryRowContext(ctx, qSel, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sharelink.Link{}, sharelink.ErrNotFound
	}
	if err != nil {
		return sharelink.Link{}, err
	}
	if aff == 0 {
		if link.RevokedAt != nil {
			return sharelink.Link{}, sharelink.ErrRevoked
		}
		if link.ExpiresAt != nil && !now.Before(*link.ExpiresAt) {
			return sharelink.Link{}, sharelink.ErrExpired
		}
		return sharelink.Link{}, sharelink.ErrUsageExhausted
	}
	return link, nil
}

func (s *Store) Revoke(ctx context.Context, tenantID, scopeKind, scopeID, id string, revokedAt time.Time) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked_at = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND revoked_at IS NULL",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := s.DB.ExecContext(ctx, q, dbport.TimestampParam(d, revokedAt.UTC()), id, tenantID, scopeKind, scopeID)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		// Check whether link exists (idempotent revoke vs not found).
		qCheck := fmt.Sprintf("SELECT id FROM %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		var dummy string
		if err := s.DB.QueryRowContext(ctx, qCheck, id, tenantID, scopeKind, scopeID).Scan(&dummy); errors.Is(err, sql.ErrNoRows) {
			return sharelink.ErrNotFound
		}
	}
	return nil
}

func (s *Store) ListByOwner(ctx context.Context, tenantID, scopeKind, scopeID, resourceType, resourceID string) ([]sharelink.Link, error) {
	d := s.Dialect.Effective()
	where := []string{
		fmt.Sprintf("tenant_id = %s", d.Placeholder(1)),
		fmt.Sprintf("scope_kind = %s", d.Placeholder(2)),
		fmt.Sprintf("scope_id = %s", d.Placeholder(3)),
	}
	args := []any{tenantID, scopeKind, scopeID}
	idx := 4
	if strings.TrimSpace(resourceType) != "" {
		where = append(where, fmt.Sprintf("resource_type = %s", d.Placeholder(idx)))
		args = append(args, resourceType)
		idx++
	}
	if strings.TrimSpace(resourceID) != "" {
		where = append(where, fmt.Sprintf("resource_id = %s", d.Placeholder(idx)))
		args = append(args, resourceID)
	}
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
			"FROM %s WHERE %s ORDER BY created_at DESC",
		s.table(), strings.Join(where, " AND "),
	)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sharelink.Link
	for rows.Next() {
		link, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, link)
	}
	return out, rows.Err()
}

func scanLink(r dbport.Row) (sharelink.Link, error) {
	var link sharelink.Link
	var actJSON string
	var rawAnon, rawExp, rawRev, rawCreated any
	if err := r.Scan(
		&link.ID, &link.TenantID, &link.ScopeKind, &link.ScopeID, &link.CreatedBy,
		&link.ResourceType, &link.ResourceID, &actJSON, &link.TokenHash,
		&rawAnon, &link.MaxUses, &link.UsedCount, &rawExp, &rawRev, &rawCreated,
	); err != nil {
		return sharelink.Link{}, err
	}
	_ = json.Unmarshal([]byte(actJSON), &link.AllowedActions)
	if b, err := dbport.ParseBool(rawAnon); err == nil {
		link.AllowAnonymous = b
	}
	if rawExp != nil {
		if t, err := dbport.ParseTimestamp(rawExp); err == nil {
			link.ExpiresAt = &t
		}
	}
	if rawRev != nil {
		if t, err := dbport.ParseTimestamp(rawRev); err == nil {
			link.RevokedAt = &t
		}
	}
	if t, err := dbport.ParseTimestamp(rawCreated); err == nil {
		link.CreatedAt = t
	}
	return link, nil
}

var _ sharelink.Store = (*Store)(nil)
