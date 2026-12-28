// Package database implements cross-database persistence for CEL ruleset
// versions and test-gate cases across PostgreSQL (FORCE RLS), MySQL 8.4, and
// SQLite (4970002).
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/cel"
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

// MigrationsFor returns the CEL ruleset SQL migrations for engine.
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

// Store implements cel.Store across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ cel.Store = (*Store)(nil)

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, cel.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) versionsTable() string {
	return s.Dialect.Effective().Table("pangolin_decisions_cel", "ruleset_versions")
}
func (s *Store) testsTable() string {
	return s.Dialect.Effective().Table("pangolin_decisions_cel", "test_cases")
}

func (s *Store) readExec(ctx context.Context) (func(string, ...any) dbport.Row, func(string, ...any) (dbport.Rows, error), error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return func(q string, args ...any) dbport.Row { return ex.QueryRow(ctx, q, args...) },
			func(q string, args ...any) (dbport.Rows, error) { return ex.Query(ctx, q, args...) }, nil
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, nil, err
	}
	return func(q string, args ...any) dbport.Row { return s.DB.QueryRowContext(ctx, q, args...) },
		func(q string, args ...any) (dbport.Rows, error) {
			rows, err := s.DB.QueryContext(ctx, q, args...)
			if err != nil {
				return nil, err
			}
			return stdRows{rows}, nil
		}, nil
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

func requireWriteScope(ctx context.Context, tenantID string) error {
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID == "" || b.Ref.TenantID != tenantID {
		return scope.ErrDenied
	}
	return nil
}

func requireReadScope(ctx context.Context, tenantID string) error {
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID == "" || (b.Ref.TenantID != tenantID && tenantID != decisions.HostTenantID) {
		return scope.ErrDenied
	}
	return nil
}

func (s *Store) InsertVersion(ctx context.Context, v cel.RulesetVersion) error {
	if err := requireWriteScope(ctx, v.TenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(v.Spec)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	var pubAt any
	if v.PublishedAt != nil {
		pubAt = dbport.TimestampParam(d, v.PublishedAt.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id, decision_name, version, sha256, spec_json, published, created_by, created_at, published_at) VALUES (%s)",
		s.versionsTable(), d.Placeholders(1, 9),
	)
	_, err = ex.Exec(ctx, q, v.TenantID, v.DecisionName, v.Version, v.SHA256, string(raw), v.Published, v.CreatedBy, dbport.TimestampParam(d, v.CreatedAt.UTC()), pubAt)
	if dbport.IsUniqueViolation(err) {
		return cel.ErrConflict
	}
	return err
}

func (s *Store) GetVersion(ctx context.Context, tenantID, decisionName string, version int64) (cel.RulesetVersion, bool, error) {
	if err := requireReadScope(ctx, tenantID); err != nil {
		return cel.RulesetVersion{}, false, err
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return cel.RulesetVersion{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, decision_name, version, sha256, spec_json, published, created_by, created_at, published_at FROM %s WHERE tenant_id = %s AND decision_name = %s AND version = %s",
		s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	return scanVersion(qr(q, tenantID, decisionName, version))
}

func (s *Store) GetPublishedVersion(ctx context.Context, tenantID, decisionName string) (cel.RulesetVersion, bool, error) {
	if err := requireReadScope(ctx, tenantID); err != nil {
		return cel.RulesetVersion{}, false, err
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return cel.RulesetVersion{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, decision_name, version, sha256, spec_json, published, created_by, created_at, published_at FROM %s WHERE tenant_id = %s AND decision_name = %s AND published = %s ORDER BY version DESC LIMIT 1",
		s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	return scanVersion(qr(q, tenantID, decisionName, true))
}

func (s *Store) MaxVersion(ctx context.Context, tenantID, decisionName string) (int64, error) {
	if err := requireReadScope(ctx, tenantID); err != nil {
		return 0, err
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT COALESCE(MAX(version), 0) FROM %s WHERE tenant_id = %s AND decision_name = %s",
		s.versionsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	var mx int64
	if err := qr(q, tenantID, decisionName).Scan(&mx); err != nil {
		return 0, err
	}
	return mx, nil
}

func (s *Store) SetPublished(ctx context.Context, tenantID, decisionName string, version int64, publishedAt time.Time) error {
	if err := requireWriteScope(ctx, tenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	clearQ := fmt.Sprintf(
		"UPDATE %s SET published = %s WHERE tenant_id = %s AND decision_name = %s AND published = %s",
		s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if _, err := ex.Exec(ctx, clearQ, false, tenantID, decisionName, true); err != nil {
		return err
	}
	setQ := fmt.Sprintf(
		"UPDATE %s SET published = %s, published_at = %s WHERE tenant_id = %s AND decision_name = %s AND version = %s",
		s.versionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := ex.Exec(ctx, setQ, true, dbport.TimestampParam(d, publishedAt.UTC()), tenantID, decisionName, version)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return cel.ErrNotFound
	}
	return nil
}

func (s *Store) UpsertTestCase(ctx context.Context, tc cel.TestCase) error {
	if err := requireWriteScope(ctx, tc.TenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, tc.UpdatedAt.UTC())
	var q string
	if d.Engine == dbport.EngineMySQL {
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, decision_name, case_id, name, input_json, expected_output_json, expect_undetermined_code, updated_at) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE name = VALUES(name), input_json = VALUES(input_json), expected_output_json = VALUES(expected_output_json), expect_undetermined_code = VALUES(expect_undetermined_code), updated_at = VALUES(updated_at)",
			s.testsTable(), d.Placeholders(1, 8),
		)
	} else {
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, decision_name, case_id, name, input_json, expected_output_json, expect_undetermined_code, updated_at) VALUES (%s) "+
				"ON CONFLICT (tenant_id, decision_name, case_id) DO UPDATE SET name = EXCLUDED.name, input_json = EXCLUDED.input_json, expected_output_json = EXCLUDED.expected_output_json, expect_undetermined_code = EXCLUDED.expect_undetermined_code, updated_at = EXCLUDED.updated_at",
			s.testsTable(), d.Placeholders(1, 8),
		)
	}
	_, err = ex.Exec(ctx, q, tc.TenantID, tc.DecisionName, tc.CaseID, tc.Name, string(tc.InputJSON), string(tc.ExpectedOutputJSON), tc.ExpectUndeterminedCode, ts)
	return err
}

func (s *Store) DeleteTestCase(ctx context.Context, tenantID, decisionName, caseID string) error {
	if err := requireWriteScope(ctx, tenantID); err != nil {
		return err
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
		"DELETE FROM %s WHERE tenant_id = %s AND decision_name = %s AND case_id = %s",
		s.testsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err = ex.Exec(ctx, q, tenantID, decisionName, caseID)
	return err
}

func (s *Store) ListTestCases(ctx context.Context, tenantID, decisionName string) ([]cel.TestCase, error) {
	if err := requireReadScope(ctx, tenantID); err != nil {
		return nil, err
	}
	_, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, decision_name, case_id, name, input_json, expected_output_json, expect_undetermined_code, updated_at FROM %s WHERE tenant_id = %s AND decision_name = %s ORDER BY case_id ASC",
		s.testsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	rows, err := qfn(q, tenantID, decisionName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cel.TestCase
	for rows.Next() {
		var tc cel.TestCase
		var inRaw, expRaw string
		var updRaw any
		if err := rows.Scan(&tc.TenantID, &tc.DecisionName, &tc.CaseID, &tc.Name, &inRaw, &expRaw, &tc.ExpectUndeterminedCode, &updRaw); err != nil {
			return nil, err
		}
		tc.InputJSON = json.RawMessage(inRaw)
		if expRaw != "" {
			tc.ExpectedOutputJSON = json.RawMessage(expRaw)
		}
		at, err := dbport.ParseTimestamp(updRaw)
		if err != nil {
			return nil, err
		}
		tc.UpdatedAt = at
		out = append(out, tc)
	}
	return out, rows.Err()
}

func scanVersion(r dbport.Row) (cel.RulesetVersion, bool, error) {
	var (
		rv      cel.RulesetVersion
		specRaw string
		crtRaw  any
		pubRaw  any
	)
	if err := r.Scan(&rv.TenantID, &rv.DecisionName, &rv.Version, &rv.SHA256, &specRaw, &rv.Published, &rv.CreatedBy, &crtRaw, &pubRaw); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return cel.RulesetVersion{}, false, nil
		}
		return cel.RulesetVersion{}, false, err
	}
	if err := json.Unmarshal([]byte(specRaw), &rv.Spec); err != nil {
		return cel.RulesetVersion{}, false, err
	}
	crt, err := dbport.ParseTimestamp(crtRaw)
	if err != nil {
		return cel.RulesetVersion{}, false, err
	}
	rv.CreatedAt = crt
	if pubRaw != nil {
		pub, err := dbport.ParseTimestamp(pubRaw)
		if err != nil {
			return cel.RulesetVersion{}, false, err
		}
		rv.PublishedAt = &pub
	}
	return rv, true, nil
}
