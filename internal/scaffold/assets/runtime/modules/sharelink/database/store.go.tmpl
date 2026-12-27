// Package database implements a cross-database persistent sharelink.Store
// across PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite (migrations 4700007 + 4800035).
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

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, sharelink.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string { return s.Dialect.Effective().Table("pangolin_sharelink", "links") }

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
	return res.RowsAffected()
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
	ex, err := dbport.Current(ctx)
	if err == nil && ex != nil {
		return uowRunner{e: ex}, nil
	}
	if err != nil && !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	return dbRunner{db: s.DB}, nil
}

func (s *Store) Insert(ctx context.Context, link sharelink.Link) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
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
	_, err = r.exec(ctx, q,
		link.ID, link.TenantID, link.ScopeKind, link.ScopeID, link.CreatedBy,
		link.ResourceType, link.ResourceID, string(actJSON), link.TokenHash,
		link.AllowAnonymous, link.MaxUses, link.UsedCount, expParam, revParam,
		dbport.TimestampParam(d, link.CreatedAt.UTC()),
	)
	return err
}

func (s *Store) GetByTokenHash(ctx context.Context, tokenHash string) (sharelink.Link, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return sharelink.Link{}, false, err
	}
	d := s.Dialect.Effective()
	var q string
	if d.Engine == dbport.EnginePostgres {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
				"FROM pangolin_sharelink.get_by_token_hash(%s)",
			d.Placeholder(1),
		)
	} else {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
				"FROM %s WHERE token_hash = %s",
			s.table(), d.Placeholder(1),
		)
	}
	link, err := scanLink(r.queryRow(ctx, q, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return sharelink.Link{}, false, nil
	}
	if err != nil {
		return sharelink.Link{}, false, err
	}
	return link, true, nil
}

func (s *Store) ConsumeUse(ctx context.Context, id string, now time.Time) (sharelink.Link, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return sharelink.Link{}, err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now.UTC())
	if d.Engine == dbport.EnginePostgres {
		q := fmt.Sprintf(
			"SELECT consumed, id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
				"FROM pangolin_sharelink.consume_use(%s, %s)",
			d.Placeholder(1), d.Placeholder(2),
		)
		consumed, link, err := scanConsumeLink(r.queryRow(ctx, q, id, ts))
		if errors.Is(err, sql.ErrNoRows) {
			return sharelink.Link{}, sharelink.ErrNotFound
		}
		if err != nil {
			return sharelink.Link{}, err
		}
		if !consumed {
			return sharelink.Link{}, classifyUnconsumed(link, now)
		}
		return link, nil
	}
	q := fmt.Sprintf(
		"UPDATE %s SET used_count = used_count + 1 WHERE id = %s AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > %s) AND (max_uses = 0 OR used_count < max_uses)",
		s.table(), d.Placeholder(1), d.Placeholder(2),
	)
	aff, err := r.exec(ctx, q, id, ts)
	if err != nil {
		return sharelink.Link{}, err
	}
	qSel := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
			"FROM %s WHERE id = %s",
		s.table(), d.Placeholder(1),
	)
	link, err := scanLink(r.queryRow(ctx, qSel, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sharelink.Link{}, sharelink.ErrNotFound
	}
	if err != nil {
		return sharelink.Link{}, err
	}
	if aff == 0 {
		return sharelink.Link{}, classifyUnconsumed(link, now)
	}
	return link, nil
}

func classifyUnconsumed(link sharelink.Link, now time.Time) error {
	if link.RevokedAt != nil {
		return sharelink.ErrRevoked
	}
	if link.ExpiresAt != nil && !now.Before(*link.ExpiresAt) {
		return sharelink.ErrExpired
	}
	return sharelink.ErrUsageExhausted
}

func (s *Store) Revoke(ctx context.Context, tenantID, scopeKind, scopeID, id string, revokedAt time.Time) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked_at = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND revoked_at IS NULL",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	aff, err := r.exec(ctx, q, dbport.TimestampParam(d, revokedAt.UTC()), id, tenantID, scopeKind, scopeID)
	if err != nil {
		return err
	}
	if aff == 0 {
		// Check whether link exists (idempotent revoke vs not found); never swallow real DB errors!
		qCheck := fmt.Sprintf("SELECT id FROM %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		var dummy string
		err := r.queryRow(ctx, qCheck, id, tenantID, scopeKind, scopeID).Scan(&dummy)
		if errors.Is(err, sql.ErrNoRows) {
			return sharelink.ErrNotFound
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListByOwner(ctx context.Context, tenantID, scopeKind, scopeID, resourceType, resourceID string) ([]sharelink.Link, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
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
	rows, err := r.query(ctx, q, args...)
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

func decodeLinkFields(link *sharelink.Link, actJSON string, rawAnon, rawExp, rawRev, rawCreated any) {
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
	decodeLinkFields(&link, actJSON, rawAnon, rawExp, rawRev, rawCreated)
	return link, nil
}

func scanConsumeLink(r dbport.Row) (bool, sharelink.Link, error) {
	var consumed bool
	var link sharelink.Link
	var actJSON string
	var rawAnon, rawExp, rawRev, rawCreated any
	if err := r.Scan(
		&consumed, &link.ID, &link.TenantID, &link.ScopeKind, &link.ScopeID, &link.CreatedBy,
		&link.ResourceType, &link.ResourceID, &actJSON, &link.TokenHash,
		&rawAnon, &link.MaxUses, &link.UsedCount, &rawExp, &rawRev, &rawCreated,
	); err != nil {
		return false, sharelink.Link{}, err
	}
	decodeLinkFields(&link, actJSON, rawAnon, rawExp, rawRev, rawCreated)
	return consumed, link, nil
}

var _ sharelink.Store = (*Store)(nil)
var _ sharelink.ShortCodeStore = (*Store)(nil)

// SetShortCodeHash sets or replaces the SHA-256 hash of a link's Crockford Base32 short code.
func (s *Store) SetShortCodeHash(ctx context.Context, tenantID, scopeKind, scopeID, id, shortCodeHash string) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET short_code_hash = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	aff, err := r.exec(ctx, q, shortCodeHash, id, tenantID, scopeKind, scopeID)
	if dbport.IsUniqueViolation(err) {
		return sharelink.ErrInvalid
	}
	if err != nil {
		return err
	}
	if aff == 0 {
		return sharelink.ErrNotFound
	}
	return nil
}

// GetByShortCodeHash resolves a share link by its normalized Crockford short-code hash.
func (s *Store) GetByShortCodeHash(ctx context.Context, shortCodeHash string) (sharelink.Link, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return sharelink.Link{}, false, err
	}
	d := s.Dialect.Effective()
	var q string
	if d.Engine == dbport.EnginePostgres {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
				"FROM pangolin_sharelink.get_by_short_code_hash(%s)",
			d.Placeholder(1),
		)
	} else {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, scope_kind, scope_id, created_by, resource_type, resource_id, allowed_actions_json, token_hash, allow_anonymous, max_uses, used_count, expires_at, revoked_at, created_at "+
				"FROM %s WHERE short_code_hash = %s",
			s.table(), d.Placeholder(1),
		)
	}
	link, err := scanLink(r.queryRow(ctx, q, shortCodeHash))
	if errors.Is(err, sql.ErrNoRows) {
		return sharelink.Link{}, false, nil
	}
	if err != nil {
		return sharelink.Link{}, false, err
	}
	return link, true, nil
}
