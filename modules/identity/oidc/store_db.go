package oidc

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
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
// PostgreSQL, MySQL, and SQLite.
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
			"INSERT INTO %s(tenant_id, provider_id, name, issuer_url, client_id, client_secret_enc, redirect_url, scopes_json, group_claim, group_role_map_json, enabled, created_at, updated_at) VALUES(%s) "+
				"ON DUPLICATE KEY UPDATE name = VALUES(name), issuer_url = VALUES(issuer_url), client_id = VALUES(client_id), client_secret_enc = VALUES(client_secret_enc), redirect_url = VALUES(redirect_url), scopes_json = VALUES(scopes_json), group_claim = VALUES(group_claim), group_role_map_json = VALUES(group_role_map_json), enabled = VALUES(enabled), updated_at = VALUES(updated_at)",
			s.providersTable(), d.Placeholders(1, 13),
		)
	}
	return fmt.Sprintf(
		"INSERT INTO %s(tenant_id, provider_id, name, issuer_url, client_id, client_secret_enc, redirect_url, scopes_json, group_claim, group_role_map_json, enabled, created_at, updated_at) VALUES(%s) "+
			"ON CONFLICT (tenant_id, provider_id) DO UPDATE SET name = EXCLUDED.name, issuer_url = EXCLUDED.issuer_url, client_id = EXCLUDED.client_id, client_secret_enc = EXCLUDED.client_secret_enc, redirect_url = EXCLUDED.redirect_url, scopes_json = EXCLUDED.scopes_json, group_claim = EXCLUDED.group_claim, group_role_map_json = EXCLUDED.group_role_map_json, enabled = EXCLUDED.enabled, updated_at = EXCLUDED.updated_at",
		s.providersTable(), d.Placeholders(1, 13),
	)
}

func (s *DBStore) UpsertProvider(ctx context.Context, p ProviderConfig) error {
	d := s.Dialect.Effective()
	scopesJSON, _ := json.Marshal(p.Scopes)
	mapJSON, _ := json.Marshal(p.GroupRoleMap)
	updTS := dbport.TimestampParam(d, p.UpdatedAt)
	crtTS := dbport.TimestampParam(d, p.CreatedAt)

	_, err := s.DB.ExecContext(ctx, s.upsertProviderSQL(d),
		p.TenantID, p.ID, p.Name, p.IssuerURL, p.ClientID, p.ClientSecretEnc, p.RedirectURL,
		string(scopesJSON), p.GroupClaim, string(mapJSON), boolParam(d, p.Enabled), crtTS, updTS,
	)
	return err
}

func scanProvider(scanner interface{ Scan(...any) error }) (ProviderConfig, error) {
	var (
		p                      ProviderConfig
		scopesJSON, mapJSON    string
		enabledRaw             any
		createdRaw, updatedRaw any
	)
	if err := scanner.Scan(
		&p.TenantID, &p.ID, &p.Name, &p.IssuerURL, &p.ClientID, &p.ClientSecretEnc,
		&p.RedirectURL, &scopesJSON, &p.GroupClaim, &mapJSON, &enabledRaw, &createdRaw, &updatedRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ProviderConfig{}, ErrProviderNotFound
		}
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
	p.Enabled = enabled
	p.CreatedAt = created
	p.UpdatedAt = updated
	return p, nil
}

const providerCols = "tenant_id, provider_id, name, issuer_url, client_id, client_secret_enc, redirect_url, scopes_json, group_claim, group_role_map_json, enabled, created_at, updated_at"

func (s *DBStore) GetProvider(ctx context.Context, tenantID, providerID string) (ProviderConfig, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND provider_id = %s",
		providerCols, s.providersTable(), d.Placeholder(1), d.Placeholder(2),
	)
	return scanProvider(s.DB.QueryRowContext(ctx, q, tenantID, providerID))
}

func (s *DBStore) ListProviders(ctx context.Context, tenantID string) ([]ProviderConfig, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s ORDER BY provider_id ASC",
		providerCols, s.providersTable(), d.Placeholder(1),
	)
	rows, err := s.DB.QueryContext(ctx, q, tenantID)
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
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND provider_id = %s",
		s.providersTable(), d.Placeholder(1), d.Placeholder(2),
	)
	_, err := s.DB.ExecContext(ctx, q, tenantID, providerID)
	return err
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

func (s *DBStore) GetLink(ctx context.Context, tenantID, providerID, subject string) (ExternalLink, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, provider_id, external_subject, account_id, email, synced_roles_json, linked_at FROM %s WHERE tenant_id = %s AND provider_id = %s AND external_subject = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	var l ExternalLink
	var syncedJSON string
	var tsRaw any
	if err := s.DB.QueryRowContext(ctx, q, tenantID, providerID, subject).Scan(
		&l.TenantID, &l.ProviderID, &l.ExternalSubject, &l.AccountID, &l.Email, &syncedJSON, &tsRaw,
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
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(tenant_id, provider_id, external_subject, account_id, email, synced_roles_json, linked_at) VALUES(%s)",
		s.linksTable(), d.Placeholders(1, 7),
	)
	if _, err := s.DB.ExecContext(ctx, q,
		link.TenantID, link.ProviderID, link.ExternalSubject, link.AccountID, link.Email,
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

func (s *DBStore) UpdateLinkSyncedRoles(ctx context.Context, tenantID, providerID, subject string, roles []string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET synced_roles_json = %s WHERE tenant_id = %s AND provider_id = %s AND external_subject = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	res, err := s.DB.ExecContext(ctx, q, marshalSyncedRoles(roles), tenantID, providerID, subject)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.GetLink(ctx, tenantID, providerID, subject); err != nil {
			return err
		}
	}
	return nil
}

func (s *DBStore) ListAccountLinks(ctx context.Context, tenantID, accountID string) ([]ExternalLink, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, provider_id, external_subject, account_id, email, synced_roles_json, linked_at FROM %s WHERE tenant_id = %s AND account_id = %s ORDER BY linked_at ASC",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2),
	)
	rows, err := s.DB.QueryContext(ctx, q, tenantID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExternalLink
	for rows.Next() {
		var l ExternalLink
		var syncedJSON string
		var tsRaw any
		if err := rows.Scan(&l.TenantID, &l.ProviderID, &l.ExternalSubject, &l.AccountID, &l.Email, &syncedJSON, &tsRaw); err != nil {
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

func (s *DBStore) DeleteLink(ctx context.Context, tenantID, providerID, subject string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND provider_id = %s AND external_subject = %s",
		s.linksTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err := s.DB.ExecContext(ctx, q, tenantID, providerID, subject)
	return err
}

var _ Store = (*DBStore)(nil)
