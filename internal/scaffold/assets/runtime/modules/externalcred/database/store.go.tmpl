package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/externalcred"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Store persists tenant-isolated connections and principal-bound encrypted
// tokens across PostgreSQL, MySQL, and SQLite. It participates in an active
// UOW executor when present and uses a scoped standalone transaction otherwise.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	Clock   clock.Clock
}

// NewStore creates a Store backed by db and dialect.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", externalcred.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) now() time.Time { return clock.Effective(s.Clock).Now().UTC() }

func (s *Store) connsTable() string {
	return s.Dialect.Effective().Table("pangolin_externalcred", "connections")
}

func (s *Store) tokensTable() string {
	return s.Dialect.Effective().Table("pangolin_externalcred", "principal_tokens")
}

type execAdapter interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	queryRow(ctx context.Context, query string, args ...any) interface{ Scan(...any) error }
	query(ctx context.Context, query string, args ...any) (*sqlRowsWrap, error)
}

type sqlRowsWrap struct {
	next  func() bool
	scan  func(...any) error
	close func()
	err   func() error
}

func (r *sqlRowsWrap) Next() bool             { return r.next() }
func (r *sqlRowsWrap) Scan(dest ...any) error { return r.scan(dest...) }
func (r *sqlRowsWrap) Close()                 { r.close() }
func (r *sqlRowsWrap) Err() error             { return r.err() }

type uowExec struct{ ex dbport.Executor }

func (u uowExec) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := u.ex.Exec(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}
func (u uowExec) queryRow(ctx context.Context, q string, args ...any) interface{ Scan(...any) error } {
	return u.ex.QueryRow(ctx, q, args...)
}
func (u uowExec) query(ctx context.Context, q string, args ...any) (*sqlRowsWrap, error) {
	rows, err := u.ex.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return &sqlRowsWrap{next: rows.Next, scan: rows.Scan, close: rows.Close, err: rows.Err}, nil
}

type rawExec struct {
	tx *sql.Tx
	db *sql.DB
}

func (r rawExec) exec(ctx context.Context, q string, args ...any) (int64, error) {
	var (
		res sql.Result
		err error
	)
	if r.tx != nil {
		res, err = r.tx.ExecContext(ctx, q, args...)
	} else {
		res, err = r.db.ExecContext(ctx, q, args...)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
func (r rawExec) queryRow(ctx context.Context, q string, args ...any) interface{ Scan(...any) error } {
	if r.tx != nil {
		return r.tx.QueryRowContext(ctx, q, args...)
	}
	return r.db.QueryRowContext(ctx, q, args...)
}
func (r rawExec) query(ctx context.Context, q string, args ...any) (*sqlRowsWrap, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if r.tx != nil {
		rows, err = r.tx.QueryContext(ctx, q, args...)
	} else {
		rows, err = r.db.QueryContext(ctx, q, args...)
	}
	if err != nil {
		return nil, err
	}
	return &sqlRowsWrap{next: rows.Next, scan: rows.Scan, close: func() { _ = rows.Close() }, err: rows.Err}, nil
}

func (s *Store) withExec(ctx context.Context, tenantID string, write bool, fn func(execAdapter) error) error {
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != tenantID {
		return scope.ErrDenied
	}
	if ex, err := dbport.Current(ctx); err == nil {
		return fn(uowExec{ex: ex})
	} else if !errors.Is(err, uow.ErrRequired) {
		return err
	}
	d := s.Dialect.Effective()
	if write || (d.Engine == dbport.EnginePostgres && d.EffectiveRLSMode() == dbport.RLSEnforced) {
		//archguard:allow-raw-sql reason=standalone externalcred store transaction for background OAuth2 refresh outside UOW
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if d.Engine == dbport.EnginePostgres && tenantID != "" {
			if _, err := tx.ExecContext(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := fn(rawExec{tx: tx}); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	return fn(rawExec{db: s.DB})
}

func boolParam(d dbport.Dialect, b bool) any {
	if d.Engine == dbport.EnginePostgres {
		return b
	}
	if b {
		return 1
	}
	return 0
}

func scanConnection(row interface{ Scan(...any) error }) (externalcred.Connection, error) {
	var (
		c          externalcred.Connection
		authType   string
		rawPriv    any
		rawEnabled any
		createdRaw any
		updatedRaw any
	)
	if err := row.Scan(
		&c.TenantID, &c.ConnectionID, &c.Name, &authType,
		&c.AuthorizeURL, &c.TokenURL, &c.APIBaseURL, &c.ClientID, &c.ClientSecretEnc,
		&c.RedirectURL, &c.DefaultScopes, &rawPriv, &c.CAPEM, &rawEnabled,
		&c.Version, &createdRaw, &updatedRaw,
	); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return externalcred.Connection{}, externalcred.ErrNotFound
		}
		return externalcred.Connection{}, err
	}
	c.AuthType = externalcred.AuthType(authType)
	priv, err := dbport.ParseBool(rawPriv)
	if err != nil {
		return externalcred.Connection{}, err
	}
	en, err := dbport.ParseBool(rawEnabled)
	if err != nil {
		return externalcred.Connection{}, err
	}
	createdAt, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return externalcred.Connection{}, err
	}
	updatedAt, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return externalcred.Connection{}, err
	}
	c.AllowPrivateNet = priv
	c.Enabled = en
	c.CreatedAt = createdAt
	c.UpdatedAt = updatedAt
	return c, nil
}

func scanToken(row interface{ Scan(...any) error }) (externalcred.PrincipalToken, error) {
	var (
		t          externalcred.PrincipalToken
		pkind, pid string
		state      string
		expRaw     any
		createdRaw any
		updatedRaw any
	)
	if err := row.Scan(
		&t.TenantID, &t.ConnectionID, &pkind, &pid, &t.ExternalAccountID,
		&t.AccessTokenEnc, &t.RefreshTokenEnc, &t.TokenType, &t.Scopes,
		&expRaw, &state, &t.Version, &createdRaw, &updatedRaw,
	); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return externalcred.PrincipalToken{}, externalcred.ErrNotFound
		}
		return externalcred.PrincipalToken{}, err
	}
	t.Principal = scope.PrincipalRef{Kind: pkind, ID: pid}
	t.State = externalcred.TokenState(state)
	if expRaw != nil {
		if s, ok := expRaw.(string); !ok || s != "" {
			et, err := dbport.ParseTimestamp(expRaw)
			if err != nil {
				return externalcred.PrincipalToken{}, err
			}
			t.ExpiresAt = &et
		}
	}
	createdAt, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return externalcred.PrincipalToken{}, err
	}
	updatedAt, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return externalcred.PrincipalToken{}, err
	}
	t.CreatedAt = createdAt
	t.UpdatedAt = updatedAt
	return t, nil
}

func (s *Store) CreateConnection(ctx context.Context, conn externalcred.Connection) (externalcred.Connection, error) {
	if s == nil || s.DB == nil || ctx == nil {
		return externalcred.Connection{}, externalcred.ErrInvalid
	}
	if err := externalcred.ValidateConnection(conn); err != nil {
		return externalcred.Connection{}, err
	}
	now := s.now()
	conn.Version = 1
	conn.CreatedAt = now
	conn.UpdatedAt = now
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now)
	q := fmt.Sprintf(
		"INSERT INTO %s(tenant_id, connection_id, name, auth_type, authorize_url, token_url, api_base_url, client_id, client_secret_enc, redirect_url, default_scopes, allow_private_net, ca_pem, enabled, version, created_at, updated_at) VALUES(%s)",
		s.connsTable(), d.Placeholders(1, 17),
	)
	if err := s.withExec(ctx, conn.TenantID, true, func(ex execAdapter) error {
		_, err := ex.exec(ctx, q,
			conn.TenantID, conn.ConnectionID, conn.Name, string(conn.AuthType),
			conn.AuthorizeURL, conn.TokenURL, conn.APIBaseURL, conn.ClientID, conn.ClientSecretEnc,
			conn.RedirectURL, conn.DefaultScopes, boolParam(d, conn.AllowPrivateNet), conn.CAPEM,
			boolParam(d, conn.Enabled), conn.Version, ts, ts,
		)
		return err
	}); err != nil {
		if dbport.IsUniqueViolation(err) {
			return externalcred.Connection{}, fmt.Errorf("%w: %w", externalcred.ErrConflict, err)
		}
		return externalcred.Connection{}, err
	}
	return conn, nil
}

func (s *Store) UpdateConnection(ctx context.Context, conn externalcred.Connection, expectedVersion int64) (externalcred.Connection, error) {
	if s == nil || s.DB == nil || ctx == nil || expectedVersion <= 0 {
		return externalcred.Connection{}, externalcred.ErrInvalid
	}
	if err := externalcred.ValidateConnection(conn); err != nil {
		return externalcred.Connection{}, err
	}
	var out externalcred.Connection
	err := s.withExec(ctx, conn.TenantID, true, func(ex execAdapter) error {
		d := s.Dialect.Effective()
		selQ := fmt.Sprintf(
			"SELECT tenant_id, connection_id, name, auth_type, authorize_url, token_url, api_base_url, client_id, client_secret_enc, redirect_url, default_scopes, allow_private_net, ca_pem, enabled, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND connection_id = %s",
			s.connsTable(), d.Placeholder(1), d.Placeholder(2),
		)
		cur, gerr := scanConnection(ex.queryRow(ctx, selQ, conn.TenantID, conn.ConnectionID))
		if gerr != nil {
			return gerr
		}
		if cur.Version != expectedVersion {
			return externalcred.ErrConflict
		}
		now := s.now()
		updQ := fmt.Sprintf(
			"UPDATE %s SET name=%s, auth_type=%s, authorize_url=%s, token_url=%s, api_base_url=%s, client_id=%s, client_secret_enc=%s, redirect_url=%s, default_scopes=%s, allow_private_net=%s, ca_pem=%s, enabled=%s, version=version+1, updated_at=%s WHERE tenant_id=%s AND connection_id=%s AND version=%s",
			s.connsTable(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
			d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12),
			d.Placeholder(13), d.Placeholder(14), d.Placeholder(15), d.Placeholder(16),
		)
		aff, uerr := ex.exec(ctx, updQ,
			conn.Name, string(conn.AuthType), conn.AuthorizeURL, conn.TokenURL,
			conn.APIBaseURL, conn.ClientID, conn.ClientSecretEnc, conn.RedirectURL,
			conn.DefaultScopes, boolParam(d, conn.AllowPrivateNet), conn.CAPEM,
			boolParam(d, conn.Enabled), dbport.TimestampParam(d, now),
			conn.TenantID, conn.ConnectionID, expectedVersion,
		)
		if uerr != nil {
			return uerr
		}
		if aff == 0 {
			return externalcred.ErrConflict
		}
		conn.Version = expectedVersion + 1
		conn.CreatedAt = cur.CreatedAt
		conn.UpdatedAt = now
		out = conn
		return nil
	})
	return out, err
}

func (s *Store) GetConnection(ctx context.Context, tenantID, connectionID string) (externalcred.Connection, error) {
	if s == nil || s.DB == nil || ctx == nil || tenantID == "" || connectionID == "" {
		return externalcred.Connection{}, externalcred.ErrInvalid
	}
	var out externalcred.Connection
	err := s.withExec(ctx, tenantID, false, func(ex execAdapter) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"SELECT tenant_id, connection_id, name, auth_type, authorize_url, token_url, api_base_url, client_id, client_secret_enc, redirect_url, default_scopes, allow_private_net, ca_pem, enabled, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND connection_id = %s",
			s.connsTable(), d.Placeholder(1), d.Placeholder(2),
		)
		var gerr error
		out, gerr = scanConnection(ex.queryRow(ctx, q, tenantID, connectionID))
		return gerr
	})
	return out, err
}

func (s *Store) ListConnections(ctx context.Context, tenantID string) ([]externalcred.Connection, error) {
	if s == nil || s.DB == nil || ctx == nil || tenantID == "" {
		return nil, externalcred.ErrInvalid
	}
	var out []externalcred.Connection
	err := s.withExec(ctx, tenantID, false, func(ex execAdapter) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"SELECT tenant_id, connection_id, name, auth_type, authorize_url, token_url, api_base_url, client_id, client_secret_enc, redirect_url, default_scopes, allow_private_net, ca_pem, enabled, version, created_at, updated_at FROM %s WHERE tenant_id = %s ORDER BY connection_id ASC",
			s.connsTable(), d.Placeholder(1),
		)
		rows, qerr := ex.query(ctx, q, tenantID)
		if qerr != nil {
			return qerr
		}
		defer rows.Close()
		for rows.Next() {
			c, serr := scanConnection(rows)
			if serr != nil {
				return serr
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// changeGeneration serializes completion with revocation even when no token
// exists yet. A zero increment takes the same row lock without revoking.
func (s *Store) changeGeneration(ctx context.Context, ex execAdapter, tenant, kind, id string, delta int64) error {
	d := s.Dialect.Effective()
	table := d.Table("pangolin_externalcred", "oauth_generations")
	q := fmt.Sprintf("INSERT INTO %s(tenant_id,subject_kind,subject_id,generation) VALUES(%s)", table, d.Placeholders(1, 4))
	if d.Engine == dbport.EngineMySQL {
		q += " ON DUPLICATE KEY UPDATE generation=generation+" + d.Placeholder(5)
	} else {
		q += " ON CONFLICT(tenant_id,subject_kind,subject_id) DO UPDATE SET generation=" + table + ".generation+" + d.Placeholder(5)
	}
	_, err := ex.exec(ctx, q, tenant, kind, id, delta, delta)
	return err
}

func (s *Store) OAuthRevision(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) (externalcred.OAuthRevision, error) {
	var rev externalcred.OAuthRevision
	if s == nil || s.DB == nil || ctx == nil || tenantID == "" || connectionID == "" || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return rev, externalcred.ErrInvalid
	}
	err := s.withExec(ctx, tenantID, false, func(ex execAdapter) error {
		var err error
		rev, err = s.oauthRevision(ctx, ex, tenantID, connectionID, principal, false)
		return err
	})
	return rev, err
}

func (s *Store) oauthRevision(ctx context.Context, ex execAdapter, tenant, id string, principal scope.PrincipalRef, lock bool) (externalcred.OAuthRevision, error) {
	var rev externalcred.OAuthRevision
	d := s.Dialect.Effective()
	table := d.Table("pangolin_externalcred", "oauth_generations")
	clause := ""
	if lock {
		// The caller already holds the principal lock (and SQLite writer lock).
		var err error
		clause, err = d.RowLockClause(dbport.RowLockUpdate)
		if err != nil {
			return rev, err
		}
	}
	q := fmt.Sprintf(`SELECT c.version,
 COALESCE((SELECT generation FROM %s WHERE tenant_id=c.tenant_id AND subject_kind='connection' AND subject_id=c.connection_id),0),
 COALESCE((SELECT generation FROM %s WHERE tenant_id=c.tenant_id AND subject_kind=%s AND subject_id=%s),0)
 FROM %s c WHERE c.tenant_id=%s AND c.connection_id=%s%s`,
		table, table, d.Placeholder(1), d.Placeholder(2), s.connsTable(), d.Placeholder(3), d.Placeholder(4), clause)
	err := ex.queryRow(ctx, q, principal.Kind, principal.ID, tenant, id).Scan(&rev.ConnectionVersion, &rev.ConnectionGeneration, &rev.PrincipalGeneration)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return rev, externalcred.ErrNotFound
	}
	return rev, err
}

func (s *Store) DeleteConnection(ctx context.Context, tenantID, connectionID string) error {
	if s == nil || s.DB == nil || ctx == nil || tenantID == "" || connectionID == "" {
		return externalcred.ErrInvalid
	}
	return s.withExec(ctx, tenantID, true, func(ex execAdapter) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND connection_id = %s", s.connsTable(), d.Placeholder(1), d.Placeholder(2))
		aff, err := ex.exec(ctx, q, tenantID, connectionID)
		if err != nil {
			return fmt.Errorf("%w: %w", externalcred.ErrConflict, err)
		}
		if aff == 0 {
			return externalcred.ErrNotFound
		}
		return s.changeGeneration(ctx, ex, tenantID, "connection", connectionID, 1)
	})
}

func nullableTS(d dbport.Dialect, t *time.Time) any {
	if t == nil {
		return nil
	}
	return dbport.TimestampParam(d, t.UTC())
}

func (s *Store) GetPrincipalToken(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) (externalcred.PrincipalToken, error) {
	if s == nil || s.DB == nil || ctx == nil || tenantID == "" || connectionID == "" || principal.ID == "" {
		return externalcred.PrincipalToken{}, externalcred.ErrInvalid
	}
	var out externalcred.PrincipalToken
	err := s.withExec(ctx, tenantID, false, func(ex execAdapter) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"SELECT tenant_id, connection_id, principal_kind, principal_id, external_account_id, access_token_enc, refresh_token_enc, token_type, scopes, expires_at, state, version, created_at, updated_at FROM %s WHERE tenant_id=%s AND connection_id=%s AND principal_kind=%s AND principal_id=%s",
			s.tokensTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		var gerr error
		out, gerr = scanToken(ex.queryRow(ctx, q, tenantID, connectionID, principal.Kind, principal.ID))
		return gerr
	})
	return out, err
}

func (s *Store) UpsertPrincipalToken(ctx context.Context, tok externalcred.PrincipalToken) (externalcred.PrincipalToken, error) {
	return s.upsertPrincipalToken(ctx, tok, nil)
}

func (s *Store) BindOAuthToken(ctx context.Context, tok externalcred.PrincipalToken, expected externalcred.OAuthRevision) (externalcred.PrincipalToken, error) {
	if ctx == nil || !errors.Is(uow.Check(ctx, false), uow.ErrRequired) {
		return externalcred.PrincipalToken{}, externalcred.ErrInvalid
	}
	return s.upsertPrincipalToken(ctx, tok, &expected)
}

func (s *Store) upsertPrincipalToken(ctx context.Context, tok externalcred.PrincipalToken, expected *externalcred.OAuthRevision) (externalcred.PrincipalToken, error) {
	if s == nil || s.DB == nil || ctx == nil {
		return externalcred.PrincipalToken{}, externalcred.ErrInvalid
	}
	if tok.State == "" {
		tok.State = externalcred.TokenStateActive
	}
	if tok.TokenType == "" {
		tok.TokenType = "Bearer"
	}
	if err := externalcred.ValidatePrincipalToken(tok); err != nil {
		return externalcred.PrincipalToken{}, err
	}
	var out externalcred.PrincipalToken
	err := s.withExec(ctx, tok.TenantID, true, func(ex execAdapter) error {
		if expected != nil {
			if err := s.changeGeneration(ctx, ex, tok.TenantID, tok.Principal.Kind, tok.Principal.ID, 0); err != nil {
				return err
			}
			current, err := s.oauthRevision(ctx, ex, tok.TenantID, tok.ConnectionID, tok.Principal, true)
			if err != nil {
				return err
			}
			if current != *expected {
				return externalcred.ErrOAuthState
			}
		}
		d := s.Dialect.Effective()
		now := s.now()
		ts := dbport.TimestampParam(d, now)
		expVal := nullableTS(d, tok.ExpiresAt)
		var upsertQ string
		if d.Engine == dbport.EngineMySQL {
			upsertQ = fmt.Sprintf(
				"INSERT INTO %s(tenant_id, connection_id, principal_kind, principal_id, external_account_id, access_token_enc, refresh_token_enc, token_type, scopes, expires_at, state, version, created_at, updated_at) VALUES(%s) ON DUPLICATE KEY UPDATE external_account_id=VALUES(external_account_id), access_token_enc=VALUES(access_token_enc), refresh_token_enc=VALUES(refresh_token_enc), token_type=VALUES(token_type), scopes=VALUES(scopes), expires_at=VALUES(expires_at), state=VALUES(state), version=version+1, updated_at=VALUES(updated_at)",
				s.tokensTable(), d.Placeholders(1, 14),
			)
		} else {
			upsertQ = fmt.Sprintf(
				"INSERT INTO %s(tenant_id, connection_id, principal_kind, principal_id, external_account_id, access_token_enc, refresh_token_enc, token_type, scopes, expires_at, state, version, created_at, updated_at) VALUES(%s) ON CONFLICT (tenant_id, connection_id, principal_kind, principal_id) DO UPDATE SET external_account_id=EXCLUDED.external_account_id, access_token_enc=EXCLUDED.access_token_enc, refresh_token_enc=EXCLUDED.refresh_token_enc, token_type=EXCLUDED.token_type, scopes=EXCLUDED.scopes, expires_at=EXCLUDED.expires_at, state=EXCLUDED.state, version=%s.version+1, updated_at=EXCLUDED.updated_at",
				s.tokensTable(), d.Placeholders(1, 14), s.tokensTable(),
			)
		}
		if _, err := ex.exec(ctx, upsertQ,
			tok.TenantID, tok.ConnectionID, tok.Principal.Kind, tok.Principal.ID, tok.ExternalAccountID,
			tok.AccessTokenEnc, tok.RefreshTokenEnc, tok.TokenType, tok.Scopes,
			expVal, string(tok.State), int64(1), ts, ts,
		); err != nil {
			return err
		}
		selQ := fmt.Sprintf(
			"SELECT tenant_id, connection_id, principal_kind, principal_id, external_account_id, access_token_enc, refresh_token_enc, token_type, scopes, expires_at, state, version, created_at, updated_at FROM %s WHERE tenant_id=%s AND connection_id=%s AND principal_kind=%s AND principal_id=%s",
			s.tokensTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		var gerr error
		out, gerr = scanToken(ex.queryRow(ctx, selQ, tok.TenantID, tok.ConnectionID, tok.Principal.Kind, tok.Principal.ID))
		return gerr
	})
	return out, err
}

func (s *Store) UpdatePrincipalTokenCAS(ctx context.Context, tok externalcred.PrincipalToken, expectedVersion int64) (externalcred.PrincipalToken, error) {
	if s == nil || s.DB == nil || ctx == nil || expectedVersion <= 0 {
		return externalcred.PrincipalToken{}, externalcred.ErrInvalid
	}
	if tok.State == "" {
		tok.State = externalcred.TokenStateActive
	}
	if tok.TokenType == "" {
		tok.TokenType = "Bearer"
	}
	if err := externalcred.ValidatePrincipalToken(tok); err != nil {
		return externalcred.PrincipalToken{}, err
	}
	var out externalcred.PrincipalToken
	err := s.withExec(ctx, tok.TenantID, true, func(ex execAdapter) error {
		d := s.Dialect.Effective()
		now := s.now()
		updQ := fmt.Sprintf(
			"UPDATE %s SET external_account_id=%s, access_token_enc=%s, refresh_token_enc=%s, token_type=%s, scopes=%s, expires_at=%s, state=%s, version=version+1, updated_at=%s WHERE tenant_id=%s AND connection_id=%s AND principal_kind=%s AND principal_id=%s AND version=%s",
			s.tokensTable(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
			d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12), d.Placeholder(13),
		)
		aff, uerr := ex.exec(ctx, updQ,
			tok.ExternalAccountID, tok.AccessTokenEnc, tok.RefreshTokenEnc, tok.TokenType,
			tok.Scopes, nullableTS(d, tok.ExpiresAt), string(tok.State), dbport.TimestampParam(d, now),
			tok.TenantID, tok.ConnectionID, tok.Principal.Kind, tok.Principal.ID, expectedVersion,
		)
		if uerr != nil {
			return uerr
		}
		if aff == 0 {
			return externalcred.ErrConflict
		}
		tok.Version = expectedVersion + 1
		tok.UpdatedAt = now
		out = tok
		return nil
	})
	return out, err
}

func (s *Store) RevokePrincipalToken(ctx context.Context, tenantID, connectionID string, principal scope.PrincipalRef) error {
	if s == nil || s.DB == nil || ctx == nil || tenantID == "" || connectionID == "" || principal.ID == "" {
		return externalcred.ErrInvalid
	}
	return s.withExec(ctx, tenantID, true, func(ex execAdapter) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"UPDATE %s SET state=%s, access_token_enc='[REVOKED]', refresh_token_enc='', version=version+1, updated_at=%s WHERE tenant_id=%s AND connection_id=%s AND principal_kind=%s AND principal_id=%s",
			s.tokensTable(), d.Placeholder(1), d.Placeholder(2),
			d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		aff, err := ex.exec(ctx, q, string(externalcred.TokenStateRevoked), dbport.TimestampParam(d, s.now()), tenantID, connectionID, principal.Kind, principal.ID)
		if err != nil {
			return err
		}
		if aff == 0 {
			return externalcred.ErrNotFound
		}
		return nil
	})
}

func (s *Store) RevokeAllPrincipalTokens(ctx context.Context, tenantID string, principal scope.PrincipalRef) error {
	if s == nil || s.DB == nil || ctx == nil || tenantID == "" || principal.ID == "" {
		return externalcred.ErrInvalid
	}
	return s.withExec(ctx, tenantID, true, func(ex execAdapter) error {
		if principal.Kind != "user" && principal.Kind != "service" {
			return externalcred.ErrInvalid
		}
		if err := s.changeGeneration(ctx, ex, tenantID, principal.Kind, principal.ID, 1); err != nil {
			return err
		}
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"UPDATE %s SET state=%s, access_token_enc='[REVOKED]', refresh_token_enc='', version=version+1, updated_at=%s WHERE tenant_id=%s AND principal_kind=%s AND principal_id=%s",
			s.tokensTable(), d.Placeholder(1), d.Placeholder(2),
			d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		_, err := ex.exec(ctx, q, string(externalcred.TokenStateRevoked), dbport.TimestampParam(d, s.now()), tenantID, principal.Kind, principal.ID)
		return err
	})
}

var _ externalcred.Store = (*Store)(nil)
