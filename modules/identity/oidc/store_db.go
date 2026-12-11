package oidc

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the OIDC SQL migrations (`4400002_identity_oidc.sql`)
// for PostgreSQL, MySQL, or SQLite.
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

// DBStore persists dynamic OIDC providers and account external links across
// PostgreSQL, MySQL, and SQLite. When called inside an active persistence/uow
// scope, all operations participate in the active UOW transaction via
// database.Current(ctx); outside a UOW they execute directly against DB.
type DBStore struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewDBStore validates db and constructs a cross-3-DB OIDC Store.
func NewDBStore(db *sql.DB, dialect dbport.Dialect) (*DBStore, error) {
	if db == nil {
		return nil, ErrInvalid
	}
	return &DBStore{DB: db, Dialect: dialect.Effective()}, nil
}

type sqlRows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type sqlDBLike interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type queryExec interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (sqlRows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowExec struct{ ex dbport.Executor }

func (e uowExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.ex.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}

func (e uowExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	return e.ex.Query(ctx, query, args...)
}

func (e uowExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.ex.QueryRow(ctx, query, args...)
}

type stdExec struct{ db sqlDBLike }

func (e stdExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (e stdExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{Rows: rows}, nil
}

func (e stdExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.db.QueryRowContext(ctx, query, args...)
}

func (s *DBStore) resolveExec(ctx context.Context) (queryExec, bool, error) {
	ex, err := dbport.Current(ctx)
	if err == nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, false, cerr
		}
		return uowExec{ex: ex}, true, nil
	}
	if !errors.Is(err, uow.ErrRequired) {
		return nil, false, err
	}
	if cerr := ctx.Err(); cerr != nil {
		return nil, false, cerr
	}
	return stdExec{db: s.DB}, false, nil
}

func (s *DBStore) providersTable() string {
	return s.Dialect.Effective().Table("pangolin_identity", "oidc_providers")
}

func (s *DBStore) linksTable() string {
	return s.Dialect.Effective().Table("pangolin_identity", "oidc_links")
}

func boolParam(d dbport.Dialect, b bool) any {
	if d.Effective().Engine == dbport.EnginePostgres {
		return b
	}
	if b {
		return 1
	}
	return 0
}

func (s *DBStore) upsertProviderSQL(d dbport.Dialect) string {
	if d.Engine == dbport.EngineMySQL {
		return fmt.Sprintf(
			"INSERT INTO %s(tenant_id, provider_id, name, issuer_url, client_id, client_secret_enc, redirect_url, scopes_json, group_claim, group_role_map_json, ca_pem, insecure_skip_verify, allowed_groups_json, registration_mode, generation, enabled, created_at, updated_at) VALUES(%s) "+
				"ON DUPLICATE KEY UPDATE name = VALUES(name), issuer_url = VALUES(issuer_url), client_id = VALUES(client_id), client_secret_enc = VALUES(client_secret_enc), redirect_url = VALUES(redirect_url), scopes_json = VALUES(scopes_json), group_claim = VALUES(group_claim), group_role_map_json = VALUES(group_role_map_json), ca_pem = VALUES(ca_pem), insecure_skip_verify = VALUES(insecure_skip_verify), allowed_groups_json = VALUES(allowed_groups_json), registration_mode = VALUES(registration_mode), generation = VALUES(generation), enabled = VALUES(enabled), updated_at = VALUES(updated_at)",
			s.providersTable(), d.Placeholders(1, 18),
		)
	}
	return fmt.Sprintf(
		"INSERT INTO %s(tenant_id, provider_id, name, issuer_url, client_id, client_secret_enc, redirect_url, scopes_json, group_claim, group_role_map_json, ca_pem, insecure_skip_verify, allowed_groups_json, registration_mode, generation, enabled, created_at, updated_at) VALUES(%s) "+
			"ON CONFLICT (tenant_id, provider_id) DO UPDATE SET name = EXCLUDED.name, issuer_url = EXCLUDED.issuer_url, client_id = EXCLUDED.client_id, client_secret_enc = EXCLUDED.client_secret_enc, redirect_url = EXCLUDED.redirect_url, scopes_json = EXCLUDED.scopes_json, group_claim = EXCLUDED.group_claim, group_role_map_json = EXCLUDED.group_role_map_json, ca_pem = EXCLUDED.ca_pem, insecure_skip_verify = EXCLUDED.insecure_skip_verify, allowed_groups_json = EXCLUDED.allowed_groups_json, registration_mode = EXCLUDED.registration_mode, generation = EXCLUDED.generation, enabled = EXCLUDED.enabled, updated_at = EXCLUDED.updated_at",
		s.providersTable(), d.Placeholders(1, 18),
	)
}

func (s *DBStore) UpsertProvider(ctx context.Context, p ProviderConfig) error {
	current, err := s.GetProvider(ctx, p.TenantID, p.ID)
	if errors.Is(err, ErrProviderNotFound) {
		if p.Generation <= 0 {
			p.Generation = 1
		}
		return s.CompareAndSwapProvider(ctx, p, 0)
	}
	if err != nil {
		return err
	}
	if p.Generation <= 0 {
		p.Generation = current.Generation
	}
	if p.Generation < current.Generation {
		return ErrConflict
	}
	if (p.IssuerURL != current.IssuerURL || p.ClientID != current.ClientID) && p.Generation-current.Generation != 1 {
		return ErrConflict
	}
	return s.CompareAndSwapProvider(ctx, p, current.Generation)
}

// CompareAndSwapProvider prevents stale writers from reusing or decreasing a
// trust generation. A concurrent change is reported, never silently overwritten.
func (s *DBStore) CompareAndSwapProvider(ctx context.Context, p ProviderConfig, expectedGeneration int64) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	scopesJSON, err := json.Marshal(p.Scopes)
	if err != nil {
		return err
	}
	mapJSON, err := json.Marshal(p.GroupRoleMap)
	if err != nil {
		return err
	}
	args := []any{p.TenantID, p.ID, p.Name, p.IssuerURL, p.ClientID, p.ClientSecretEnc, p.RedirectURL, string(scopesJSON), p.GroupClaim, string(mapJSON), p.CAPEM, boolParam(d, p.InsecureSkipVerify), marshalSyncedRoles(p.AllowedGroups), p.RegistrationMode, p.Generation, boolParam(d, p.Enabled), dbport.TimestampParam(d, p.CreatedAt), dbport.TimestampParam(d, p.UpdatedAt)}
	if expectedGeneration == 0 {
		q := s.upsertProviderSQL(d)
		if i := strings.Index(q, " ON "); i >= 0 {
			q = q[:i]
		}
		_, err = exec.exec(ctx, q, args...)
		if dbport.IsUniqueViolation(err) {
			return ErrConflict
		}
		return err
	}
	if p.Generation < expectedGeneration || p.Generation-expectedGeneration > 1 {
		return ErrConflict
	}
	columns := strings.Split(providerCols, ", ")
	sets := make([]string, 0, len(columns)-2)
	values := append([]any(nil), args[2:]...)
	for i, column := range columns[2:] {
		sets = append(sets, column+"="+d.Placeholder(i+1))
	}
	values = append(values, p.TenantID, p.ID, expectedGeneration)
	q := fmt.Sprintf("UPDATE %s SET %s WHERE tenant_id=%s AND provider_id=%s AND generation=%s", s.providersTable(), strings.Join(sets, ","), d.Placeholder(17), d.Placeholder(18), d.Placeholder(19))
	n, err := exec.exec(ctx, q, values...)
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func scanProvider(scanner interface{ Scan(...any) error }) (ProviderConfig, error) {
	var (
		p                              ProviderConfig
		scopesJSON, mapJSON, allowJSON string
		insecureRaw, enabledRaw        any
		createdRaw, updatedRaw         any
	)
	if err := scanner.Scan(
		&p.TenantID, &p.ID, &p.Name, &p.IssuerURL, &p.ClientID, &p.ClientSecretEnc,
		&p.RedirectURL, &scopesJSON, &p.GroupClaim, &mapJSON,
		&p.CAPEM, &insecureRaw, &allowJSON, &p.RegistrationMode, &p.Generation,
		&enabledRaw, &createdRaw, &updatedRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ProviderConfig{}, ErrProviderNotFound
		}
		return ProviderConfig{}, err
	}
	insecureSkip, err := dbport.ParseBool(insecureRaw)
	if err != nil {
		return ProviderConfig{}, err
	}
	enabled, err := dbport.ParseBool(enabledRaw)
	if err != nil {
		return ProviderConfig{}, err
	}
	created, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return ProviderConfig{}, err
	}
	updated, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return ProviderConfig{}, err
	}
	_ = json.Unmarshal([]byte(scopesJSON), &p.Scopes)
	_ = json.Unmarshal([]byte(mapJSON), &p.GroupRoleMap)
	if allowJSON != "" {
		_ = json.Unmarshal([]byte(allowJSON), &p.AllowedGroups)
	}
	if p.Generation <= 0 {
		p.Generation = 1
	}
	p.InsecureSkipVerify = insecureSkip
	p.Enabled = enabled
	p.CreatedAt = created
	p.UpdatedAt = updated
	return p, nil
}

const providerCols = "tenant_id, provider_id, name, issuer_url, client_id, client_secret_enc, redirect_url, scopes_json, group_claim, group_role_map_json, ca_pem, insecure_skip_verify, allowed_groups_json, registration_mode, generation, enabled, created_at, updated_at"

func (s *DBStore) GetProvider(ctx context.Context, tenantID, providerID string) (ProviderConfig, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return ProviderConfig{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND provider_id = %s",
		providerCols, s.providersTable(), d.Placeholder(1), d.Placeholder(2),
	)
	return scanProvider(exec.queryRow(ctx, q, tenantID, providerID))
}

func (s *DBStore) ListProviders(ctx context.Context, tenantID string) ([]ProviderConfig, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s ORDER BY provider_id ASC",
		providerCols, s.providersTable(), d.Placeholder(1),
	)
	rows, err := exec.query(ctx, q, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProviderConfig
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *DBStore) DeleteProvider(ctx context.Context, tenantID, providerID string) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND provider_id = %s AND NOT EXISTS (SELECT 1 FROM %s WHERE tenant_id = %s AND provider_id = %s)",
		s.providersTable(), d.Placeholder(1), d.Placeholder(2), s.linksTable(), d.Placeholder(3), d.Placeholder(4),
	)
	n, err := exec.exec(ctx, q, tenantID, providerID, tenantID, providerID)
	if err != nil {
		return err
	}
	if n == 0 {
		if count, err := s.CountProviderLinks(ctx, tenantID, providerID); err != nil {
			return err
		} else if count > 0 {
			return ErrConflict
		}
	}
	return nil
}

func marshalSyncedRoles(roles []string) string {
	if len(roles) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(roles)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func (s *DBStore) CountProviderLinks(ctx context.Context, tenantID, providerID string) (int64, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT COUNT(*) FROM %s WHERE tenant_id = %s AND provider_id = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2),
	)
	var cnt int64
	if err := exec.queryRow(ctx, q, tenantID, providerID).Scan(&cnt); err != nil {
		return 0, err
	}
	return cnt, nil
}

func (s *DBStore) GetLink(ctx context.Context, tenantID, providerID string, generation int64, subject string) (ExternalLink, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return ExternalLink{}, err
	}
	if generation <= 0 {
		generation = 1
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, provider_id, provider_generation, issuer_url, external_subject, account_id, email, synced_roles_json, linked_at FROM %s WHERE tenant_id = %s AND provider_id = %s AND provider_generation = %s AND external_subject = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var l ExternalLink
	var syncedJSON string
	var tsRaw any
	if err := exec.queryRow(ctx, q, tenantID, providerID, generation, subject).Scan(
		&l.TenantID, &l.ProviderID, &l.ProviderGeneration, &l.IssuerURL, &l.ExternalSubject, &l.AccountID, &l.Email, &syncedJSON, &tsRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExternalLink{}, ErrLinkNotFound
		}
		return ExternalLink{}, err
	}
	ts, err := dbport.ParseTimestamp(tsRaw)
	if err != nil {
		return ExternalLink{}, err
	}
	if syncedJSON != "" {
		_ = json.Unmarshal([]byte(syncedJSON), &l.SyncedRoles)
	}
	l.LinkedAt = ts
	return l, nil
}

func (s *DBStore) CreateLink(ctx context.Context, link ExternalLink) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	gen := link.ProviderGeneration
	if gen <= 0 {
		gen = 1
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(tenant_id, provider_id, provider_generation, issuer_url, external_subject, account_id, email, synced_roles_json, linked_at) VALUES(%s)",
		s.linksTable(), d.Placeholders(1, 9),
	)
	if _, err := exec.exec(ctx, q,
		link.TenantID, link.ProviderID, gen, link.IssuerURL, link.ExternalSubject, link.AccountID, link.Email,
		marshalSyncedRoles(link.SyncedRoles),
		dbport.TimestampParam(d, link.LinkedAt),
	); err != nil {
		if dbport.IsUniqueViolation(err) {
			return fmt.Errorf("%w: %w", ErrConflict, err)
		}
		return err
	}
	return nil
}

func (s *DBStore) UpdateLinkSyncedRoles(ctx context.Context, tenantID, providerID string, generation int64, subject string, roles []string) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if generation <= 0 {
		generation = 1
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET synced_roles_json = %s WHERE tenant_id = %s AND provider_id = %s AND provider_generation = %s AND external_subject = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	n, err := exec.exec(ctx, q, marshalSyncedRoles(roles), tenantID, providerID, generation, subject)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.GetLink(ctx, tenantID, providerID, generation, subject); err != nil {
			return err
		}
	}
	return nil
}

func (s *DBStore) ListAccountLinks(ctx context.Context, tenantID, accountID string) ([]ExternalLink, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, provider_id, provider_generation, issuer_url, external_subject, account_id, email, synced_roles_json, linked_at FROM %s WHERE tenant_id = %s AND account_id = %s ORDER BY linked_at ASC",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2),
	)
	rows, err := exec.query(ctx, q, tenantID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExternalLink
	for rows.Next() {
		var l ExternalLink
		var syncedJSON string
		var tsRaw any
		if err := rows.Scan(&l.TenantID, &l.ProviderID, &l.ProviderGeneration, &l.IssuerURL, &l.ExternalSubject, &l.AccountID, &l.Email, &syncedJSON, &tsRaw); err != nil {
			return nil, err
		}
		ts, err := dbport.ParseTimestamp(tsRaw)
		if err != nil {
			return nil, err
		}
		if syncedJSON != "" {
			_ = json.Unmarshal([]byte(syncedJSON), &l.SyncedRoles)
		}
		l.LinkedAt = ts
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *DBStore) DeleteLink(ctx context.Context, tenantID, providerID string, generation int64, subject string) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if generation <= 0 {
		generation = 1
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND provider_id = %s AND provider_generation = %s AND external_subject = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err = exec.exec(ctx, q, tenantID, providerID, generation, subject)
	return err
}

var _ Store = (*DBStore)(nil)
