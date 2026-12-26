// Package database implements a cross-database persistent i18n.OverrideStore
// across PostgreSQL, MySQL 8.4, and SQLite (migration 4700001_i18n.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the i18n SQL migrations for engine.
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

// Store persists system/tenant localization overrides and tenant timezones with
// an atomic monotonic version for cross-node cache invalidation.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	Clock   clock.Clock
	// Cache optionally invalidates i18n version/timezone keys after committed writes.
	Cache kcache.Store
}

func (s *Store) invalidateCache(ctx context.Context, tenantTZ string) {
	if kcache.IsNilStore(s.Cache) || kcache.BackendOf(s.Cache) == "nop" {
		return
	}
	var keys []kcache.Key
	if vk, err := kcache.HostKey("i18n", "verepoch", "global"); err == nil {
		keys = append(keys, vk)
	}
	if tenantTZ != "" {
		if tk, err := kcache.NewKey("i18n", tenantTZ, "tzver", "iana"); err == nil {
			keys = append(keys, tk)
		}
	}
	_ = uow.CacheInvalidateAfterCommit(ctx, s.Cache, keys...)
}

// NewStore validates db and constructs a persistent i18n Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", i18n.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) now() time.Time {
	return clock.Effective(s.Clock).Now().UTC()
}

func (s *Store) metaTable() string { return s.Dialect.Effective().Table("pangolin_i18n", "meta") }
func (s *Store) overridesTable() string {
	return s.Dialect.Effective().Table("pangolin_i18n", "overrides")
}
func (s *Store) timezonesTable() string {
	return s.Dialect.Effective().Table("pangolin_i18n", "tenant_timezones")
}

func (s *Store) Version(ctx context.Context) (int64, error) {
	if ctx == nil {
		return 0, i18n.ErrInvalid
	}
	var v int64
	q := fmt.Sprintf("SELECT version FROM %s WHERE id = 1", s.metaTable())
	if err := s.DB.QueryRowContext(ctx, q).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

func (s *Store) bumpVersionTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	qUpd := fmt.Sprintf("UPDATE %s SET version = version + 1 WHERE id = 1", s.metaTable())
	if _, err := tx.ExecContext(ctx, qUpd); err != nil {
		return 0, err
	}
	var v int64
	qSel := fmt.Sprintf("SELECT version FROM %s WHERE id = 1", s.metaTable())
	if err := tx.QueryRowContext(ctx, qSel).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

func (s *Store) ListOverrides(ctx context.Context, tenantID string) ([]i18n.Override, error) {
	if ctx == nil {
		return nil, i18n.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, resource, locale, text_key, text_value, version FROM %s WHERE tenant_id = %s ORDER BY resource, locale, text_key",
		s.overridesTable(), d.Placeholder(1),
	)
	rows, err := s.DB.QueryContext(ctx, q, strings.TrimSpace(tenantID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []i18n.Override
	for rows.Next() {
		var o i18n.Override
		if err := rows.Scan(&o.TenantID, &o.Resource, &o.Locale, &o.Key, &o.Value, &o.Version); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) SetOverride(ctx context.Context, o i18n.Override) error {
	if ctx == nil || strings.TrimSpace(o.Resource) == "" || strings.TrimSpace(o.Locale) == "" || strings.TrimSpace(o.Key) == "" {
		return i18n.ErrInvalid
	}
	d := s.Dialect.Effective()
	tid := strings.TrimSpace(o.TenantID)
	loc := i18n.NormalizeLocale(o.Locale)
	ts := dbport.TimestampParam(d, s.now())

	//archguard:allow-raw-sql reason=infrastructure-i18n-override-version-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	ver, err := s.bumpVersionTx(ctx, tx)
	if err != nil {
		return err
	}

	var upsert string
	switch d.Engine {
	case dbport.EngineMySQL:
		upsert = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, resource, locale, text_key, text_value, version, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE text_value = VALUES(text_value), version = VALUES(version), updated_at = VALUES(updated_at)",
			s.overridesTable(), d.Placeholders(1, 7),
		)
	default:
		upsert = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, resource, locale, text_key, text_value, version, updated_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, resource, locale, text_key) DO UPDATE SET text_value = EXCLUDED.text_value, version = EXCLUDED.version, updated_at = EXCLUDED.updated_at",
			s.overridesTable(), d.Placeholders(1, 7),
		)
	}
	if _, err := tx.ExecContext(ctx, upsert, tid, strings.TrimSpace(o.Resource), loc, strings.TrimSpace(o.Key), o.Value, ver, ts); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateCache(ctx, "")
	return nil
}

func (s *Store) DeleteOverride(ctx context.Context, tenantID, resource, locale, key string) error {
	if ctx == nil || strings.TrimSpace(resource) == "" || strings.TrimSpace(locale) == "" || strings.TrimSpace(key) == "" {
		return i18n.ErrInvalid
	}
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure-i18n-override-version-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Acquire meta(id=1) row lock FIRST, matching SetOverride/SetTenantTimezone lock order.
	if _, err := s.bumpVersionTx(ctx, tx); err != nil {
		return err
	}
	qDel := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND resource = %s AND locale = %s AND text_key = %s",
		s.overridesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if _, err := tx.ExecContext(ctx, qDel, strings.TrimSpace(tenantID), strings.TrimSpace(resource), i18n.NormalizeLocale(locale), strings.TrimSpace(key)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateCache(ctx, "")
	return nil
}

func (s *Store) GetTenantTimezone(ctx context.Context, tenantID string) (string, bool, error) {
	if ctx == nil || strings.TrimSpace(tenantID) == "" {
		return "", false, i18n.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT timezone FROM %s WHERE tenant_id = %s", s.timezonesTable(), d.Placeholder(1))
	var tz string
	err := s.DB.QueryRowContext(ctx, q, strings.TrimSpace(tenantID)).Scan(&tz)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return tz, true, nil
}

func (s *Store) SetTenantTimezone(ctx context.Context, tenantID, timezone string) error {
	if ctx == nil || strings.TrimSpace(tenantID) == "" {
		return i18n.ErrInvalid
	}
	if _, err := i18n.ParseLocation(timezone); err != nil {
		return err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, s.now())
	//archguard:allow-raw-sql reason=infrastructure-i18n-override-version-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := s.bumpVersionTx(ctx, tx); err != nil {
		return err
	}
	var upsert string
	switch d.Engine {
	case dbport.EngineMySQL:
		upsert = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, timezone, updated_at) VALUES (%s) ON DUPLICATE KEY UPDATE timezone = VALUES(timezone), updated_at = VALUES(updated_at)",
			s.timezonesTable(), d.Placeholders(1, 3),
		)
	default:
		upsert = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, timezone, updated_at) VALUES (%s) ON CONFLICT (tenant_id) DO UPDATE SET timezone = EXCLUDED.timezone, updated_at = EXCLUDED.updated_at",
			s.timezonesTable(), d.Placeholders(1, 3),
		)
	}
	if _, err := tx.ExecContext(ctx, upsert, strings.TrimSpace(tenantID), strings.TrimSpace(timezone), ts); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateCache(ctx, strings.TrimSpace(tenantID))
	return nil
}

var _ i18n.OverrideStore = (*Store)(nil)
