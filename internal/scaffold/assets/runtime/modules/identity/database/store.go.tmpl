// Package database implements a driver-neutral persistent modules/identity.Store
// across PostgreSQL, MySQL, and SQLite.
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

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the identity SQL migrations rooted at the SQL files
// for engine (PostgreSQL, MySQL, or SQLite).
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

// Store persists accounts, sessions, refresh token families, TOTP recovery
// codes, and security events in PostgreSQL, MySQL, or SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore validates db and constructs a persistent identity Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", modid.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) accountsTable() string {
	return s.Dialect.Effective().Table("pangolin_identity", "accounts")
}
func (s *Store) recoveryTable() string {
	return s.Dialect.Effective().Table("pangolin_identity", "totp_recovery_codes")
}
func (s *Store) sessionsTable() string {
	return s.Dialect.Effective().Table("pangolin_identity", "sessions")
}
func (s *Store) refreshTable() string {
	return s.Dialect.Effective().Table("pangolin_identity", "refresh_tokens")
}
func (s *Store) eventsTable() string {
	return s.Dialect.Effective().Table("pangolin_identity", "security_events")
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

const accountCols = "id, tenant_id, email, username, display_name, password_hash, state, revision, totp_enabled, totp_secret_enc, last_totp_step, created_at, updated_at"

func scanAccount(scanner interface{ Scan(...any) error }) (modid.Account, error) {
	var (
		acc                   modid.Account
		state                 string
		totpRaw               any
		createdRaw, updatedAt any
	)
	if err := scanner.Scan(
		&acc.ID, &acc.TenantID, &acc.Email, &acc.Username, &acc.DisplayName,
		&acc.PasswordHash, &state, &acc.Revision, &totpRaw, &acc.TOTPSecretEnc,
		&acc.LastTOTPStep, &createdRaw, &updatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return modid.Account{}, modid.ErrNotFound
		}
		return modid.Account{}, err
	}
	totpEnabled, err := dbport.ParseBool(totpRaw)
	if err != nil {
		return modid.Account{}, err
	}
	created, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return modid.Account{}, err
	}
	updated, err := dbport.ParseTimestamp(updatedAt)
	if err != nil {
		return modid.Account{}, err
	}
	acc.State = modid.AccountState(state)
	acc.TOTPEnabled = totpEnabled
	acc.CreatedAt = created
	acc.UpdatedAt = updated
	return acc, nil
}

func (s *Store) CreateAccount(ctx context.Context, acc modid.Account, uniqueScope string) error {
	d := s.Dialect.Effective()
	insSQL := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, unique_scope, username, username_norm, email, email_norm, display_name, state, password_hash, revision, totp_enabled, totp_secret_enc, last_totp_step, created_at, updated_at) VALUES(%s)",
		s.accountsTable(), d.Placeholders(1, 16),
	)
	_, err := s.DB.ExecContext(ctx, insSQL,
		acc.ID, acc.TenantID, uniqueScope,
		acc.Username, strings.ToLower(acc.Username),
		acc.Email, strings.ToLower(acc.Email),
		acc.DisplayName, string(acc.State), acc.PasswordHash,
		acc.Revision, boolParam(d, acc.TOTPEnabled), acc.TOTPSecretEnc, acc.LastTOTPStep,
		dbport.TimestampParam(d, acc.CreatedAt), dbport.TimestampParam(d, acc.UpdatedAt),
	)
	if err != nil {
		if dbport.IsUniqueViolation(err) {
			return fmt.Errorf("%w: %w", modid.ErrConflict, err)
		}
		return err
	}
	return nil
}

func (s *Store) GetAccount(ctx context.Context, tenantID, accountID string) (modid.Account, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND id = %s",
		accountCols, s.accountsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	return scanAccount(s.DB.QueryRowContext(ctx, q, tenantID, accountID))
}

func (s *Store) FindAccountByIdentifier(ctx context.Context, tenantID, identifier string) (modid.Account, error) {
	d := s.Dialect.Effective()
	norm := strings.ToLower(strings.TrimSpace(identifier))
	if tenantID == "" {
		q := fmt.Sprintf(
			"SELECT %s FROM %s WHERE email_norm = %s OR username_norm = %s",
			accountCols, s.accountsTable(), d.Placeholder(1), d.Placeholder(2),
		)
		return scanAccount(s.DB.QueryRowContext(ctx, q, norm, norm))
	}
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND (email_norm = %s OR username_norm = %s)",
		accountCols, s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	return scanAccount(s.DB.QueryRowContext(ctx, q, tenantID, norm, norm))
}

func (s *Store) ListAccounts(ctx context.Context, tenantID string, state modid.AccountState) ([]modid.Account, error) {
	d := s.Dialect.Effective()
	var (
		q    string
		args []any
	)
	if state != "" {
		q = fmt.Sprintf(
			"SELECT %s FROM %s WHERE tenant_id = %s AND state = %s ORDER BY created_at ASC, id ASC",
			accountCols, s.accountsTable(), d.Placeholder(1), d.Placeholder(2),
		)
		args = []any{tenantID, string(state)}
	} else {
		q = fmt.Sprintf(
			"SELECT %s FROM %s WHERE tenant_id = %s ORDER BY created_at ASC, id ASC",
			accountCols, s.accountsTable(), d.Placeholder(1),
		)
		args = []any{tenantID}
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modid.Account
	for rows.Next() {
		acc, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, acc)
	}
	return out, rows.Err()
}

func (s *Store) UpdateAccountState(ctx context.Context, tenantID, accountID string, state modid.AccountState, expectedRev int64, now time.Time) (modid.Account, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s, revision = revision + 1, updated_at = %s WHERE tenant_id = %s AND id = %s AND revision = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := s.DB.ExecContext(ctx, q, string(state), dbport.TimestampParam(d, now), tenantID, accountID, expectedRev)
	if err != nil {
		return modid.Account{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		if _, err := s.GetAccount(ctx, tenantID, accountID); err != nil {
			return modid.Account{}, err
		}
		return modid.Account{}, modid.ErrConflict
	}
	return s.GetAccount(ctx, tenantID, accountID)
}

func (s *Store) UpdateAccountPassword(ctx context.Context, tenantID, accountID, passwordHash string, expectedRev int64, now time.Time) (modid.Account, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET password_hash = %s, revision = revision + 1, updated_at = %s WHERE tenant_id = %s AND id = %s AND revision = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := s.DB.ExecContext(ctx, q, passwordHash, dbport.TimestampParam(d, now), tenantID, accountID, expectedRev)
	if err != nil {
		return modid.Account{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		if _, err := s.GetAccount(ctx, tenantID, accountID); err != nil {
			return modid.Account{}, err
		}
		return modid.Account{}, modid.ErrConflict
	}
	return s.GetAccount(ctx, tenantID, accountID)
}

func (s *Store) SetPendingTOTPSecret(ctx context.Context, tenantID, accountID, secretEnc string, now time.Time) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET totp_secret_enc = %s, updated_at = %s WHERE tenant_id = %s AND id = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	res, err := s.DB.ExecContext(ctx, q, secretEnc, dbport.TimestampParam(d, now), tenantID, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.GetAccount(ctx, tenantID, accountID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) EnableTOTP(ctx context.Context, tenantID, accountID string, step int64, recoveryHashes []string, now time.Time) error {
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic TOTP activation and recovery code insertion
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	updSQL := fmt.Sprintf(
		"UPDATE %s SET totp_enabled = %s, last_totp_step = %s, updated_at = %s WHERE tenant_id = %s AND id = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	if _, err := tx.ExecContext(ctx, updSQL, boolParam(d, true), step, dbport.TimestampParam(d, now), tenantID, accountID); err != nil {
		return err
	}
	delSQL := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND account_id = %s", s.recoveryTable(), d.Placeholder(1), d.Placeholder(2))
	if _, err := tx.ExecContext(ctx, delSQL, tenantID, accountID); err != nil {
		return err
	}
	insSQL := fmt.Sprintf("INSERT INTO %s(tenant_id, account_id, code_hash, used_at) VALUES(%s)", s.recoveryTable(), d.Placeholders(1, 4))
	for _, h := range recoveryHashes {
		if _, err := tx.ExecContext(ctx, insSQL, tenantID, accountID, h, nil); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DisableTOTP(ctx context.Context, tenantID, accountID string, now time.Time) error {
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic TOTP disable and recovery code cleanup
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	updSQL := fmt.Sprintf(
		"UPDATE %s SET totp_enabled = %s, totp_secret_enc = '', last_totp_step = 0, updated_at = %s WHERE tenant_id = %s AND id = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	if _, err := tx.ExecContext(ctx, updSQL, boolParam(d, false), dbport.TimestampParam(d, now), tenantID, accountID); err != nil {
		return err
	}
	delSQL := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND account_id = %s", s.recoveryTable(), d.Placeholder(1), d.Placeholder(2))
	if _, err := tx.ExecContext(ctx, delSQL, tenantID, accountID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateLastTOTPStep(ctx context.Context, tenantID, accountID string, step int64) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET last_totp_step = %s WHERE tenant_id = %s AND id = %s AND last_totp_step < %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err := s.DB.ExecContext(ctx, q, step, tenantID, accountID, step)
	return err
}

func (s *Store) ConsumeRecoveryCode(ctx context.Context, tenantID, accountID, codeHash string, now time.Time) (bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET used_at = %s WHERE tenant_id = %s AND account_id = %s AND code_hash = %s AND used_at IS NULL",
		s.recoveryTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	res, err := s.DB.ExecContext(ctx, q, dbport.TimestampParam(d, now), tenantID, accountID, codeHash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

const sessionCols = "id, account_id, tenant_id, token_hash, client_ip, user_agent, revoked, expires_at, created_at, last_seen_at"

func scanSession(scanner interface{ Scan(...any) error }) (modid.Session, error) {
	var (
		sess                        modid.Session
		revRaw                      any
		expRaw, createdRaw, seenRaw any
	)
	if err := scanner.Scan(
		&sess.ID, &sess.AccountID, &sess.TenantID, &sess.TokenHash,
		&sess.ClientIP, &sess.UserAgent, &revRaw, &expRaw, &createdRaw, &seenRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return modid.Session{}, modid.ErrNotFound
		}
		return modid.Session{}, err
	}
	rev, err := dbport.ParseBool(revRaw)
	if err != nil {
		return modid.Session{}, err
	}
	exp, err := dbport.ParseTimestamp(expRaw)
	if err != nil {
		return modid.Session{}, err
	}
	created, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return modid.Session{}, err
	}
	seen, err := dbport.ParseTimestamp(seenRaw)
	if err != nil {
		return modid.Session{}, err
	}
	sess.Revoked = rev
	sess.ExpiresAt = exp
	sess.CreatedAt = created
	sess.LastSeenAt = seen
	return sess, nil
}

func (s *Store) CreateSession(ctx context.Context, sess modid.Session) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, account_id, token_hash, client_ip, user_agent, revoked, expires_at, created_at, last_seen_at) VALUES(%s)",
		s.sessionsTable(), d.Placeholders(1, 10),
	)
	_, err := s.DB.ExecContext(ctx, q,
		sess.ID, sess.TenantID, sess.AccountID, sess.TokenHash,
		sess.ClientIP, sess.UserAgent, boolParam(d, sess.Revoked),
		dbport.TimestampParam(d, sess.ExpiresAt),
		dbport.TimestampParam(d, sess.CreatedAt),
		dbport.TimestampParam(d, sess.LastSeenAt),
	)
	return err
}

func (s *Store) GetSession(ctx context.Context, tenantID, sessionID string) (modid.Session, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND id = %s",
		sessionCols, s.sessionsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	return scanSession(s.DB.QueryRowContext(ctx, q, tenantID, sessionID))
}

func (s *Store) GetSessionByTokenHash(ctx context.Context, tokenHash string) (modid.Session, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE token_hash = %s",
		sessionCols, s.sessionsTable(), d.Placeholder(1),
	)
	return scanSession(s.DB.QueryRowContext(ctx, q, tokenHash))
}

func (s *Store) ListSessions(ctx context.Context, tenantID, accountID string) ([]modid.Session, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND account_id = %s ORDER BY created_at DESC, id ASC",
		sessionCols, s.sessionsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	rows, err := s.DB.QueryContext(ctx, q, tenantID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modid.Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *Store) RevokeSession(ctx context.Context, tenantID, sessionID string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND id = %s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err := s.DB.ExecContext(ctx, q, boolParam(d, true), tenantID, sessionID)
	return err
}

func (s *Store) RevokeOtherSessions(ctx context.Context, tenantID, accountID, keepSessionID string) error {
	d := s.Dialect.Effective()
	if keepSessionID == "" {
		return s.RevokeAllAccountSessions(ctx, tenantID, accountID)
	}
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND account_id = %s AND id <> %s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err := s.DB.ExecContext(ctx, q, boolParam(d, true), tenantID, accountID, keepSessionID)
	return err
}

func (s *Store) RevokeAllAccountSessions(ctx context.Context, tenantID, accountID string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND account_id = %s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err := s.DB.ExecContext(ctx, q, boolParam(d, true), tenantID, accountID)
	return err
}

func (s *Store) CreateRefreshToken(ctx context.Context, rt modid.RefreshToken) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(id, family_id, tenant_id, account_id, session_id, token_hash, used_at, revoked, expires_at, created_at) VALUES(%s)",
		s.refreshTable(), d.Placeholders(1, 10),
	)
	_, err := s.DB.ExecContext(ctx, q,
		rt.ID, rt.FamilyID, rt.TenantID, rt.AccountID, rt.SessionID, rt.TokenHash,
		nil, boolParam(d, rt.Revoked),
		dbport.TimestampParam(d, rt.ExpiresAt),
		dbport.TimestampParam(d, rt.CreatedAt),
	)
	return err
}

func (s *Store) GetRefreshTokenByHash(ctx context.Context, tokenHash string) (modid.RefreshToken, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, family_id, account_id, tenant_id, session_id, token_hash, used_at, revoked, expires_at, created_at FROM %s WHERE token_hash = %s",
		s.refreshTable(), d.Placeholder(1),
	)
	var (
		rt                 modid.RefreshToken
		usedRaw, revRaw    any
		expRaw, createdRaw any
	)
	if err := s.DB.QueryRowContext(ctx, q, tokenHash).Scan(
		&rt.ID, &rt.FamilyID, &rt.AccountID, &rt.TenantID, &rt.SessionID,
		&rt.TokenHash, &usedRaw, &revRaw, &expRaw, &createdRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return modid.RefreshToken{}, modid.ErrNotFound
		}
		return modid.RefreshToken{}, err
	}
	if usedRaw != nil {
		t, err := dbport.ParseTimestamp(usedRaw)
		if err != nil {
			return modid.RefreshToken{}, err
		}
		rt.UsedAt = &t
	}
	rev, err := dbport.ParseBool(revRaw)
	if err != nil {
		return modid.RefreshToken{}, err
	}
	exp, err := dbport.ParseTimestamp(expRaw)
	if err != nil {
		return modid.RefreshToken{}, err
	}
	created, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return modid.RefreshToken{}, err
	}
	rt.Revoked = rev
	rt.ExpiresAt = exp
	rt.CreatedAt = created
	return rt, nil
}

func (s *Store) MarkRefreshTokenUsedAndInsert(ctx context.Context, oldID string, usedAt time.Time, next modid.RefreshToken) (bool, error) {
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic refresh token rotation
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	updSQL := fmt.Sprintf(
		"UPDATE %s SET used_at = %s WHERE id = %s AND used_at IS NULL AND revoked = %s",
		s.refreshTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	res, err := tx.ExecContext(ctx, updSQL, dbport.TimestampParam(d, usedAt), oldID, boolParam(d, false))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, nil
	}
	insSQL := fmt.Sprintf(
		"INSERT INTO %s(id, family_id, tenant_id, account_id, session_id, token_hash, used_at, revoked, expires_at, created_at) VALUES(%s)",
		s.refreshTable(), d.Placeholders(1, 10),
	)
	if _, err := tx.ExecContext(ctx, insSQL,
		next.ID, next.FamilyID, next.TenantID, next.AccountID, next.SessionID, next.TokenHash,
		nil, boolParam(d, next.Revoked),
		dbport.TimestampParam(d, next.ExpiresAt),
		dbport.TimestampParam(d, next.CreatedAt),
	); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) RevokeRefreshFamily(ctx context.Context, familyID string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE family_id = %s",
		s.refreshTable(), d.Placeholder(1), d.Placeholder(2),
	)
	_, err := s.DB.ExecContext(ctx, q, boolParam(d, true), familyID)
	return err
}

func (s *Store) RevokeAccountRefreshTokens(ctx context.Context, tenantID, accountID, keepSessionID string) error {
	d := s.Dialect.Effective()
	if keepSessionID == "" {
		q := fmt.Sprintf(
			"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND account_id = %s",
			s.refreshTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		_, err := s.DB.ExecContext(ctx, q, boolParam(d, true), tenantID, accountID)
		return err
	}
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND account_id = %s AND session_id <> %s",
		s.refreshTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err := s.DB.ExecContext(ctx, q, boolParam(d, true), tenantID, accountID, keepSessionID)
	return err
}

func (s *Store) RecordSecurityEvent(ctx context.Context, evt modid.SecurityEvent) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, account_id, kind, client_ip, details, created_at) VALUES(%s)",
		s.eventsTable(), d.Placeholders(1, 7),
	)
	_, err := s.DB.ExecContext(ctx, q,
		evt.ID, evt.TenantID, evt.AccountID, evt.Kind, evt.ClientIP, evt.Details,
		dbport.TimestampParam(d, evt.CreatedAt),
	)
	return err
}

func (s *Store) ListSecurityEvents(ctx context.Context, tenantID, accountID string, limit int) ([]modid.SecurityEvent, error) {
	d := s.Dialect.Effective()
	if limit <= 0 {
		limit = 50
	}
	var (
		q    string
		args []any
	)
	if accountID != "" {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, account_id, kind, client_ip, details, created_at FROM %s WHERE tenant_id = %s AND account_id = %s ORDER BY created_at DESC, id DESC LIMIT %s",
			s.eventsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		args = []any{tenantID, accountID, limit}
	} else {
		q = fmt.Sprintf(
			"SELECT id, tenant_id, account_id, kind, client_ip, details, created_at FROM %s WHERE tenant_id = %s ORDER BY created_at DESC, id DESC LIMIT %s",
			s.eventsTable(), d.Placeholder(1), d.Placeholder(2),
		)
		args = []any{tenantID, limit}
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modid.SecurityEvent
	for rows.Next() {
		var evt modid.SecurityEvent
		var createdRaw any
		if err := rows.Scan(&evt.ID, &evt.TenantID, &evt.AccountID, &evt.Kind, &evt.ClientIP, &evt.Details, &createdRaw); err != nil {
			return nil, err
		}
		created, err := dbport.ParseTimestamp(createdRaw)
		if err != nil {
			return nil, err
		}
		evt.CreatedAt = created
		out = append(out, evt)
	}
	return out, rows.Err()
}

var _ modid.Store = (*Store)(nil)
