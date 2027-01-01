// Package database implements a cross-database persistent features.EditionStore
// across PostgreSQL, MySQL 8.4, and SQLite (migration 4700002_editions.sql).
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

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/features"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the editions SQL migrations for engine.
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

// Store persists SaaS editions, edition feature values, tenant-edition bindings,
// and per-tenant feature overrides across PostgreSQL, MySQL 8.4, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	Clock   clock.Clock
}

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", features.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) now() time.Time {
	return clock.Effective(s.Clock).Now().UTC()
}

func (s *Store) editionsTable() string {
	return s.Dialect.Effective().Table("pangolin_features", "editions")
}
func (s *Store) editionFeaturesTable() string {
	return s.Dialect.Effective().Table("pangolin_features", "edition_features")
}
func (s *Store) tenantEditionsTable() string {
	return s.Dialect.Effective().Table("pangolin_features", "tenant_editions")
}
func (s *Store) tenantOverridesTable() string {
	return s.Dialect.Effective().Table("pangolin_features", "tenant_overrides")
}

func (s *Store) UpsertEdition(ctx context.Context, ed features.Edition) error {
	ed.ID = strings.TrimSpace(ed.ID)
	ed.Code = strings.TrimSpace(ed.Code)
	if ctx == nil || ed.ID == "" || ed.Code == "" {
		return features.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, s.now())
	//archguard:allow-raw-sql reason=infrastructure-edition-upsert-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Explicit secondary unique `code` conflict check so MySQL never silently
	// overwrites a different edition row via ON DUPLICATE KEY UPDATE and PG
	// never poisons the transaction with 25P02.
	var conflictID string
	qConflict := fmt.Sprintf("SELECT id FROM %s WHERE code = %s AND id <> %s", s.editionsTable(), d.Placeholder(1), d.Placeholder(2))
	err = tx.QueryRowContext(ctx, qConflict, ed.Code, ed.ID).Scan(&conflictID)
	if err == nil {
		return fmt.Errorf("%w: duplicate edition code", features.ErrInvalid)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	switch d.Engine {
	case dbport.EngineMySQL:
		var exists int
		qExists := fmt.Sprintf("SELECT 1 FROM %s WHERE id = %s", s.editionsTable(), d.Placeholder(1))
		err = tx.QueryRowContext(ctx, qExists, ed.ID).Scan(&exists)
		switch {
		case err == nil:
			qUpd := fmt.Sprintf(
				"UPDATE %s SET code = %s, display_name = %s, description = %s, updated_at = %s WHERE id = %s",
				s.editionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
			)
			if _, err := tx.ExecContext(ctx, qUpd, ed.Code, ed.DisplayName, ed.Description, ts, ed.ID); err != nil {
				return err
			}
		case errors.Is(err, sql.ErrNoRows):
			qInsEd := fmt.Sprintf(
				"INSERT INTO %s (id, code, display_name, description, updated_at) VALUES (%s)",
				s.editionsTable(), d.Placeholders(1, 5),
			)
			if _, err := tx.ExecContext(ctx, qInsEd, ed.ID, ed.Code, ed.DisplayName, ed.Description, ts); err != nil {
				return err
			}
		default:
			return err
		}
	default:
		upsertEd := fmt.Sprintf(
			"INSERT INTO %s (id, code, display_name, description, updated_at) VALUES (%s) "+
				"ON CONFLICT (id) DO UPDATE SET code = EXCLUDED.code, display_name = EXCLUDED.display_name, description = EXCLUDED.description, updated_at = EXCLUDED.updated_at",
			s.editionsTable(), d.Placeholders(1, 5),
		)
		if _, err := tx.ExecContext(ctx, upsertEd, ed.ID, ed.Code, ed.DisplayName, ed.Description, ts); err != nil {
			return err
		}
	}

	qDel := fmt.Sprintf("DELETE FROM %s WHERE edition_id = %s", s.editionFeaturesTable(), d.Placeholder(1))
	if _, err := tx.ExecContext(ctx, qDel, ed.ID); err != nil {
		return err
	}
	qIns := fmt.Sprintf("INSERT INTO %s (edition_id, feature_name, feature_value) VALUES (%s)", s.editionFeaturesTable(), d.Placeholders(1, 3))
	for name, val := range ed.Features {
		if _, err := tx.ExecContext(ctx, qIns, ed.ID, name, val); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GetEdition(ctx context.Context, id string) (features.Edition, bool, error) {
	id = strings.TrimSpace(id)
	if ctx == nil || id == "" {
		return features.Edition{}, false, features.ErrInvalid
	}
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure-edition-read-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return features.Edition{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	q := fmt.Sprintf("SELECT id, code, display_name, description, updated_at FROM %s WHERE id = %s", s.editionsTable(), d.Placeholder(1))
	var ed features.Edition
	var rawAt any
	err = tx.QueryRowContext(ctx, q, id).Scan(&ed.ID, &ed.Code, &ed.DisplayName, &ed.Description, &rawAt)
	if errors.Is(err, sql.ErrNoRows) {
		return features.Edition{}, false, nil
	}
	if err != nil {
		return features.Edition{}, false, err
	}
	if parsed, err := dbport.ParseTimestamp(rawAt); err == nil {
		ed.UpdatedAt = parsed
	}
	ed.Features, err = s.loadEditionFeaturesTx(ctx, tx, ed.ID)
	if err != nil {
		return features.Edition{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return features.Edition{}, false, err
	}
	return ed, true, nil
}

func (s *Store) loadEditionFeaturesTx(ctx context.Context, tx *sql.Tx, editionID string) (map[string]string, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT feature_name, feature_value FROM %s WHERE edition_id = %s", s.editionFeaturesTable(), d.Placeholder(1))
	rows, err := tx.QueryContext(ctx, q, editionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) ListEditions(ctx context.Context) ([]features.Edition, error) {
	if ctx == nil {
		return nil, features.ErrInvalid
	}
	//archguard:allow-raw-sql reason=infrastructure-edition-list-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	q := fmt.Sprintf("SELECT id, code, display_name, description, updated_at FROM %s ORDER BY code", s.editionsTable())
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []features.Edition
	for rows.Next() {
		var ed features.Edition
		var rawAt any
		if err := rows.Scan(&ed.ID, &ed.Code, &ed.DisplayName, &ed.Description, &rawAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if parsed, err := dbport.ParseTimestamp(rawAt); err == nil {
			ed.UpdatedAt = parsed
		}
		out = append(out, ed)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Features, err = s.loadEditionFeaturesTx(ctx, tx, out[i].ID)
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListEditionsPage pages editions in SQL ordered by (code ASC, id ASC) and
// batch-loads feature overrides for the entire page in a single IN query.
func (s *Store) ListEditionsPage(ctx context.Context, q features.EditionPageQuery) ([]features.Edition, int64, error) {
	if ctx == nil || q.Limit <= 0 || q.Offset < 0 {
		return nil, 0, features.ErrInvalid
	}
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure-edition-list-page-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var total int64
	if err := tx.QueryRowContext(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s", s.editionsTable())).Scan(&total); err != nil {
		return nil, 0, err
	}
	wb := dbport.NewWhereBuilder(d, "")
	if q.After != nil {
		wb.KeysetAfter(
			dbport.KeysetBound{Field: "code", Desc: false, Value: q.After.Code},
			dbport.KeysetBound{Field: "id", Desc: false, Value: q.After.ID},
		)
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	query := fmt.Sprintf("SELECT id, code, display_name, description, updated_at FROM %s", s.editionsTable())
	if whereSQL != "" {
		query += " WHERE " + whereSQL
	}
	query += fmt.Sprintf(" ORDER BY code ASC, id ASC LIMIT %s", d.Placeholder(len(args)+1))
	args = append(args, q.Limit)
	if q.Offset > 0 {
		query += " OFFSET " + d.Placeholder(len(args)+1)
		args = append(args, q.Offset)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	out := make([]features.Edition, 0, q.Limit)
	idxByID := map[string]int{}
	for rows.Next() {
		var ed features.Edition
		var rawAt any
		if err := rows.Scan(&ed.ID, &ed.Code, &ed.DisplayName, &ed.Description, &rawAt); err != nil {
			_ = rows.Close()
			return nil, 0, err
		}
		if parsed, err := dbport.ParseTimestamp(rawAt); err == nil {
			ed.UpdatedAt = parsed
		}
		ed.Features = map[string]string{}
		idxByID[ed.ID] = len(out)
		out = append(out, ed)
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(out) > 0 {
		phs := make([]string, len(out))
		inArgs := make([]any, len(out))
		for i, ed := range out {
			phs[i] = d.Placeholder(i + 1)
			inArgs[i] = ed.ID
		}
		fq := fmt.Sprintf("SELECT edition_id, feature_name, feature_value FROM %s WHERE edition_id IN (%s)",
			s.editionFeaturesTable(), strings.Join(phs, ", "))
		frows, err := tx.QueryContext(ctx, fq, inArgs...)
		if err != nil {
			return nil, 0, err
		}
		for frows.Next() {
			var edID, k, v string
			if err := frows.Scan(&edID, &k, &v); err != nil {
				_ = frows.Close()
				return nil, 0, err
			}
			if idx, ok := idxByID[edID]; ok {
				out[idx].Features[k] = v
			}
		}
		if err := frows.Close(); err != nil {
			return nil, 0, err
		}
		if err := frows.Err(); err != nil {
			return nil, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

var _ features.PagedEditionStore = (*Store)(nil)

func (s *Store) DeleteEdition(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if ctx == nil || id == "" {
		return features.ErrInvalid
	}
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure-edition-delete-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, tbl := range []string{s.tenantEditionsTable(), s.editionFeaturesTable()} {
		q := fmt.Sprintf("DELETE FROM %s WHERE edition_id = %s", tbl, d.Placeholder(1))
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	q := fmt.Sprintf("DELETE FROM %s WHERE id = %s", s.editionsTable(), d.Placeholder(1))
	if _, err := tx.ExecContext(ctx, q, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) AssignTenantEdition(ctx context.Context, tenantID, editionID string) error {
	tenantID = strings.TrimSpace(tenantID)
	editionID = strings.TrimSpace(editionID)
	if ctx == nil || tenantID == "" || editionID == "" {
		return features.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, s.now())
	//archguard:allow-raw-sql reason=infrastructure-edition-assign-tx
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	qCheck := fmt.Sprintf("SELECT 1 FROM %s WHERE id = %s", s.editionsTable(), d.Placeholder(1))
	err = tx.QueryRowContext(ctx, qCheck, editionID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return features.ErrNotFound
	}
	if err != nil {
		return err
	}

	var q string
	switch d.Engine {
	case dbport.EngineMySQL:
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, edition_id, assigned_at) VALUES (%s) ON DUPLICATE KEY UPDATE edition_id = VALUES(edition_id), assigned_at = VALUES(assigned_at)",
			s.tenantEditionsTable(), d.Placeholders(1, 3),
		)
	default:
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, edition_id, assigned_at) VALUES (%s) ON CONFLICT (tenant_id) DO UPDATE SET edition_id = EXCLUDED.edition_id, assigned_at = EXCLUDED.assigned_at",
			s.tenantEditionsTable(), d.Placeholders(1, 3),
		)
	}
	if _, err := tx.ExecContext(ctx, q, tenantID, editionID, ts); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetTenantEdition(ctx context.Context, tenantID string) (string, bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	if ctx == nil || tenantID == "" {
		return "", false, features.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT edition_id FROM %s WHERE tenant_id = %s", s.tenantEditionsTable(), d.Placeholder(1))
	var edID string
	err := s.DB.QueryRowContext(ctx, q, tenantID).Scan(&edID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return edID, true, nil
}

func (s *Store) SetTenantOverride(ctx context.Context, tenantID, featureName, value string) error {
	tenantID = strings.TrimSpace(tenantID)
	featureName = strings.TrimSpace(featureName)
	if ctx == nil || tenantID == "" || featureName == "" {
		return features.ErrInvalid
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, s.now())
	var q string
	switch d.Engine {
	case dbport.EngineMySQL:
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, feature_name, feature_value, updated_at) VALUES (%s) ON DUPLICATE KEY UPDATE feature_value = VALUES(feature_value), updated_at = VALUES(updated_at)",
			s.tenantOverridesTable(), d.Placeholders(1, 4),
		)
	default:
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, feature_name, feature_value, updated_at) VALUES (%s) ON CONFLICT (tenant_id, feature_name) DO UPDATE SET feature_value = EXCLUDED.feature_value, updated_at = EXCLUDED.updated_at",
			s.tenantOverridesTable(), d.Placeholders(1, 4),
		)
	}
	_, err := s.DB.ExecContext(ctx, q, tenantID, featureName, value, ts)
	return err
}

func (s *Store) DeleteTenantOverride(ctx context.Context, tenantID, featureName string) error {
	tenantID = strings.TrimSpace(tenantID)
	featureName = strings.TrimSpace(featureName)
	if ctx == nil || tenantID == "" || featureName == "" {
		return features.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND feature_name = %s", s.tenantOverridesTable(), d.Placeholder(1), d.Placeholder(2))
	_, err := s.DB.ExecContext(ctx, q, tenantID, featureName)
	return err
}

func (s *Store) ListTenantOverrides(ctx context.Context, tenantID string) (map[string]string, error) {
	tenantID = strings.TrimSpace(tenantID)
	if ctx == nil || tenantID == "" {
		return nil, features.ErrInvalid
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT feature_name, feature_value FROM %s WHERE tenant_id = %s", s.tenantOverridesTable(), d.Placeholder(1))
	rows, err := s.DB.QueryContext(ctx, q, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

var _ features.EditionStore = (*Store)(nil)
