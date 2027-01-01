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
	"sync"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	names "github.com/pangolin-framework/pangolin/modules/identity/internal/username"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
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
// codes, and security events in PostgreSQL, MySQL, or SQLite. When called
// inside an active persistence/uow scope, operations participate in the UOW
// transaction via database.Current(ctx); outside a UOW they use DB directly.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	writeMu sync.Mutex
	policy  UsernamePolicy
}

func (s *Store) lockSQLiteWrite(d dbport.Dialect) func() {
	if d.Effective().Engine != dbport.EngineSQLite {
		return func() {}
	}
	s.writeMu.Lock()
	return s.writeMu.Unlock
}

// NewStore opens a migrated store in the default case-insensitive mode.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	return NewStoreWithUsernameCase(context.Background(), db, dialect, false)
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

func (s *Store) resolveExec(ctx context.Context) (queryExec, bool, error) {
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

const accountCols = "id, tenant_id, email, username, display_name, password_hash, state, revision, totp_enabled, totp_secret_enc, pending_totp_secret_enc, last_totp_step, created_at, updated_at"

func forUpdateSuffix(d dbport.Dialect) string {
	if d.Effective().Engine == dbport.EngineSQLite {
		return ""
	}
	return " FOR UPDATE"
}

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
		&acc.PendingTOTPSecretEnc, &acc.LastTOTPStep, &createdRaw, &updatedAt,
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

func nullableEmailNorm(email string) any {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" {
		return nil
	}
	return norm
}

func (s *Store) CreateAccount(ctx context.Context, acc modid.Account, uniqueScope string) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	if s.policy.Generation == 0 {
		return modid.ErrUsernamePolicyInvalid
	}
	acc.Username = strings.TrimSpace(acc.Username)
	if !names.Valid(acc.Username) {
		return modid.ErrInvalid
	}
	insSQL := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, unique_scope, username, username_norm, email, email_norm, display_name, state, password_hash, revision, totp_enabled, totp_secret_enc, pending_totp_secret_enc, last_totp_step, created_at, updated_at) VALUES(%s)",
		s.accountsTable(), d.Placeholders(1, 17),
	)
	_, err = exec.exec(ctx, insSQL,
		acc.ID, acc.TenantID, uniqueScope,
		acc.Username, names.Key(acc.Username, s.policy.CaseSensitiveUsername),
		acc.Email, nullableEmailNorm(acc.Email),
		acc.DisplayName, string(acc.State), acc.PasswordHash,
		acc.Revision, boolParam(d, acc.TOTPEnabled), acc.TOTPSecretEnc, acc.PendingTOTPSecretEnc, acc.LastTOTPStep,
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
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return modid.Account{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND id = %s",
		accountCols, s.accountsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	return scanAccount(exec.queryRow(ctx, q, tenantID, accountID))
}

func (s *Store) FindAccountByIdentifier(ctx context.Context, tenantID, identifier string) (modid.Account, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return modid.Account{}, err
	}
	d := s.Dialect.Effective()
	if s.policy.Generation == 0 {
		return modid.Account{}, modid.ErrUsernamePolicyInvalid
	}
	norm := names.Key(identifier, s.policy.CaseSensitiveUsername)
	if norm == "" {
		return modid.Account{}, modid.ErrNotFound
	}
	col := "username_norm"
	if strings.Contains(norm, "@") {
		col = "email_norm"
	}
	if tenantID == "" {
		q := fmt.Sprintf(
			"SELECT %s FROM %s WHERE %s = %s",
			accountCols, s.accountsTable(), col, d.Placeholder(1),
		)
		return scanAccount(exec.queryRow(ctx, q, norm))
	}
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND %s = %s",
		accountCols, s.accountsTable(), d.Placeholder(1), col, d.Placeholder(2),
	)
	return scanAccount(exec.queryRow(ctx, q, tenantID, norm))
}

func (s *Store) ListAccounts(ctx context.Context, tenantID string, state modid.AccountState) ([]modid.Account, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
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
	rows, err := exec.query(ctx, q, args...)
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

// ListAccountsPage pages accounts in SQL ordered by created_at ASC, id ASC.
func (s *Store) ListAccountsPage(ctx context.Context, q modid.AccountPageQuery) ([]modid.Account, int64, error) {
	if q.Limit <= 0 || q.Offset < 0 || strings.TrimSpace(q.TenantID) == "" {
		return nil, 0, modid.ErrInvalid
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, 0, err
	}
	d := s.Dialect.Effective()
	wb := dbport.NewWhereBuilder(d, "")
	wb.Eq("tenant_id", q.TenantID)
	if q.State != "" {
		wb.Eq("state", string(q.State))
	}
	countWhere, countArgs, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := exec.queryRow(ctx, fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.accountsTable(), countWhere), countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if q.After != nil {
		wb.KeysetAfter(
			dbport.KeysetBound{Field: "created_at", Desc: false, Value: q.After.CreatedAt},
			dbport.KeysetBound{Field: "id", Desc: false, Value: q.After.ID},
		)
	}
	whereSQL, args, err := wb.Build()
	if err != nil {
		return nil, 0, err
	}
	query := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY created_at ASC, id ASC LIMIT %s",
		accountCols, s.accountsTable(), whereSQL, d.Placeholder(len(args)+1))
	args = append(args, q.Limit)
	if q.Offset > 0 {
		query += " OFFSET " + d.Placeholder(len(args)+1)
		args = append(args, q.Offset)
	}
	rows, err := exec.query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]modid.Account, 0, q.Limit)
	for rows.Next() {
		acc, err := scanAccount(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, acc)
	}
	return out, total, rows.Err()
}

var _ modid.AccountPageStore = (*Store)(nil)

func (s *Store) UpdateAccountState(ctx context.Context, tenantID, accountID string, state modid.AccountState, expectedRev int64, now time.Time) (modid.Account, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return modid.Account{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s, revision = revision + 1, updated_at = %s WHERE tenant_id = %s AND id = %s AND revision = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	n, err := exec.exec(ctx, q, string(state), dbport.TimestampParam(d, now), tenantID, accountID, expectedRev)
	if err != nil {
		return modid.Account{}, err
	}
	if n != 1 {
		if _, err := s.GetAccount(ctx, tenantID, accountID); err != nil {
			return modid.Account{}, err
		}
		return modid.Account{}, modid.ErrConflict
	}
	return s.GetAccount(ctx, tenantID, accountID)
}

func (s *Store) UpdateAccountPassword(ctx context.Context, tenantID, accountID, passwordHash string, expectedRev int64, now time.Time) (modid.Account, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return modid.Account{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET password_hash = %s, revision = revision + 1, updated_at = %s WHERE tenant_id = %s AND id = %s AND revision = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	n, err := exec.exec(ctx, q, passwordHash, dbport.TimestampParam(d, now), tenantID, accountID, expectedRev)
	if err != nil {
		return modid.Account{}, err
	}
	if n != 1 {
		if _, err := s.GetAccount(ctx, tenantID, accountID); err != nil {
			return modid.Account{}, err
		}
		return modid.Account{}, modid.ErrConflict
	}
	return s.GetAccount(ctx, tenantID, accountID)
}

func (s *Store) UpdateAccountProfile(ctx context.Context, tenantID, accountID, displayName string, email *string, _ string, expectedRev int64, now time.Time) (modid.Account, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return modid.Account{}, err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, now)
	var (
		q    string
		args []any
	)
	if email != nil {
		norm := strings.ToLower(strings.TrimSpace(*email))
		if expectedRev > 0 {
			q = fmt.Sprintf(
				"UPDATE %s SET display_name = %s, email = %s, email_norm = %s, updated_at = %s WHERE tenant_id = %s AND id = %s AND revision = %s",
				s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
			)
			args = []any{displayName, norm, nullableEmailNorm(norm), ts, tenantID, accountID, expectedRev}
		} else {
			q = fmt.Sprintf(
				"UPDATE %s SET display_name = %s, email = %s, email_norm = %s, updated_at = %s WHERE tenant_id = %s AND id = %s",
				s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
			)
			args = []any{displayName, norm, nullableEmailNorm(norm), ts, tenantID, accountID}
		}
	} else {
		if expectedRev > 0 {
			q = fmt.Sprintf(
				"UPDATE %s SET display_name = %s, updated_at = %s WHERE tenant_id = %s AND id = %s AND revision = %s",
				s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
			)
			args = []any{displayName, ts, tenantID, accountID, expectedRev}
		} else {
			q = fmt.Sprintf(
				"UPDATE %s SET display_name = %s, updated_at = %s WHERE tenant_id = %s AND id = %s",
				s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			)
			args = []any{displayName, ts, tenantID, accountID}
		}
	}
	n, err := exec.exec(ctx, q, args...)
	if err != nil {
		if dbport.IsUniqueViolation(err) {
			return modid.Account{}, fmt.Errorf("%w: %w", modid.ErrConflict, err)
		}
		return modid.Account{}, err
	}
	if n != 1 {
		if _, err := s.GetAccount(ctx, tenantID, accountID); err != nil {
			return modid.Account{}, err
		}
		if expectedRev > 0 {
			return modid.Account{}, modid.ErrConflict
		}
	}
	return s.GetAccount(ctx, tenantID, accountID)
}

func (s *Store) DeleteAccount(ctx context.Context, tenantID, accountID string) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND id = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	n, err := exec.exec(ctx, q, tenantID, accountID)
	if err != nil {
		return err
	}
	if n == 0 {
		return modid.ErrNotFound
	}
	return nil
}

func (s *Store) SetPendingTOTPSecret(ctx context.Context, tenantID, accountID, secretEnc string, now time.Time) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET pending_totp_secret_enc = %s, updated_at = %s WHERE tenant_id = %s AND id = %s AND totp_enabled = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	n, err := exec.exec(ctx, q, secretEnc, dbport.TimestampParam(d, now), tenantID, accountID, boolParam(d, false))
	if err != nil {
		return err
	}
	if n == 0 {
		acc, err := s.GetAccount(ctx, tenantID, accountID)
		if err != nil {
			return err
		}
		if acc.TOTPEnabled {
			return modid.ErrConflict
		}
	}
	return nil
}

func (s *Store) EnableTOTP(ctx context.Context, tenantID, accountID string, step int64, recoveryHashes []string, now time.Time) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.enableTOTPWith(ctx, exec, tenantID, accountID, step, recoveryHashes, now)
	}
	d := s.Dialect.Effective()
	defer s.lockSQLiteWrite(d)()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic TOTP activation and recovery code insertion outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.enableTOTPWith(ctx, stdExec{db: tx}, tenantID, accountID, step, recoveryHashes, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) enableTOTPWith(ctx context.Context, exec queryExec, tenantID, accountID string, step int64, recoveryHashes []string, now time.Time) error {
	d := s.Dialect.Effective()
	updSQL := fmt.Sprintf(
		"UPDATE %s SET totp_secret_enc = pending_totp_secret_enc, pending_totp_secret_enc = '', totp_enabled = %s, last_totp_step = %s, updated_at = %s WHERE tenant_id = %s AND id = %s AND totp_enabled = %s AND pending_totp_secret_enc <> ''",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	n, err := exec.exec(ctx, updSQL, boolParam(d, true), step, dbport.TimestampParam(d, now), tenantID, accountID, boolParam(d, false))
	if err != nil {
		return err
	}
	if n != 1 {
		chkSQL := fmt.Sprintf("SELECT totp_enabled FROM %s WHERE tenant_id = %s AND id = %s", s.accountsTable(), d.Placeholder(1), d.Placeholder(2))
		var totpRaw any
		if err := exec.queryRow(ctx, chkSQL, tenantID, accountID).Scan(&totpRaw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return modid.ErrNotFound
			}
			return err
		}
		if enabled, parseErr := dbport.ParseBool(totpRaw); parseErr == nil && enabled {
			return modid.ErrConflict
		}
		return modid.ErrInvalidTOTP
	}
	delSQL := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND account_id = %s", s.recoveryTable(), d.Placeholder(1), d.Placeholder(2))
	if _, err := exec.exec(ctx, delSQL, tenantID, accountID); err != nil {
		return err
	}
	insSQL := fmt.Sprintf("INSERT INTO %s(tenant_id, account_id, code_hash, used_at) VALUES(%s)", s.recoveryTable(), d.Placeholders(1, 4))
	for _, h := range recoveryHashes {
		if _, err := exec.exec(ctx, insSQL, tenantID, accountID, h, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DisableTOTP(ctx context.Context, tenantID, accountID string, now time.Time) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.disableTOTPWith(ctx, exec, tenantID, accountID, now)
	}
	d := s.Dialect.Effective()
	defer s.lockSQLiteWrite(d)()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic TOTP disable and recovery code cleanup outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.disableTOTPWith(ctx, stdExec{db: tx}, tenantID, accountID, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) disableTOTPWith(ctx context.Context, exec queryExec, tenantID, accountID string, now time.Time) error {
	d := s.Dialect.Effective()
	updSQL := fmt.Sprintf(
		"UPDATE %s SET totp_enabled = %s, totp_secret_enc = '', pending_totp_secret_enc = '', last_totp_step = 0, updated_at = %s WHERE tenant_id = %s AND id = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	n, err := exec.exec(ctx, updSQL, boolParam(d, false), dbport.TimestampParam(d, now), tenantID, accountID)
	if err != nil {
		return err
	}
	if n == 0 {
		chkSQL := fmt.Sprintf("SELECT id FROM %s WHERE tenant_id = %s AND id = %s", s.accountsTable(), d.Placeholder(1), d.Placeholder(2))
		var id string
		if err := exec.queryRow(ctx, chkSQL, tenantID, accountID).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return modid.ErrNotFound
			}
			return err
		}
	}
	delSQL := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND account_id = %s", s.recoveryTable(), d.Placeholder(1), d.Placeholder(2))
	_, err = exec.exec(ctx, delSQL, tenantID, accountID)
	return err
}

func (s *Store) UpdateLastTOTPStep(ctx context.Context, tenantID, accountID string, step int64) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET last_totp_step = %s WHERE tenant_id = %s AND id = %s AND totp_enabled = %s AND last_totp_step < %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	n, err := exec.exec(ctx, q, step, tenantID, accountID, boolParam(d, true), step)
	if err != nil {
		return err
	}
	if n != 1 {
		if _, err := s.GetAccount(ctx, tenantID, accountID); err != nil {
			return err
		}
		return modid.ErrInvalidTOTP
	}
	return nil
}

func (s *Store) ConsumeRecoveryCode(ctx context.Context, tenantID, accountID, codeHash string, now time.Time) (bool, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET used_at = %s WHERE tenant_id = %s AND account_id = %s AND code_hash = %s AND used_at IS NULL",
		s.recoveryTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	n, err := exec.exec(ctx, q, dbport.TimestampParam(d, now), tenantID, accountID, codeHash)
	return n == 1, err
}

const sessionCols = "id, account_id, tenant_id, account_revision, token_hash, client_ip, user_agent, revoked, mfa_verified, expires_at, created_at, last_seen_at"

func scanSession(scanner interface{ Scan(...any) error }) (modid.Session, error) {
	var (
		sess                        modid.Session
		revRaw, mfaRaw              any
		expRaw, createdRaw, seenRaw any
	)
	if err := scanner.Scan(
		&sess.ID, &sess.AccountID, &sess.TenantID, &sess.AccountRevision, &sess.TokenHash,
		&sess.ClientIP, &sess.UserAgent, &revRaw, &mfaRaw, &expRaw, &createdRaw, &seenRaw,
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
	mfa, err := dbport.ParseBool(mfaRaw)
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
	sess.MFAVerified = mfa
	sess.ExpiresAt = exp
	sess.CreatedAt = created
	sess.LastSeenAt = seen
	return sess, nil
}

// CreateSessionWithRefreshToken persists the initial login credentials as
// one unit. Never retry against the pool after an ambient executor fails.
func (s *Store) CreateSessionWithRefreshToken(ctx context.Context, sess modid.Session, rt modid.RefreshToken) (err error) {
	return s.createLogin(ctx, sess, rt, "")
}

func (s *Store) CreateAuthenticatedSession(ctx context.Context, sess modid.Session, rt modid.RefreshToken, method string) error {
	if method == "" {
		return modid.ErrInvalid
	}
	return s.createLogin(ctx, sess, rt, method)
}

func (s *Store) HasSessionAuthentication(ctx context.Context, tenantID, sessionID, method string) (bool, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE tenant_id = %s AND session_id = %s AND method = %s", d.Table("pangolin_identity", "session_authentications"), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
	var count int
	err = exec.queryRow(ctx, q, tenantID, sessionID, method).Scan(&count)
	return count == 1, err
}

func (s *Store) createLogin(ctx context.Context, sess modid.Session, rt modid.RefreshToken, method string) (err error) {
	if err = sess.ValidateInitialRefreshToken(rt); err != nil {
		return err
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	insert := func(exec queryExec) error {
		if e := s.insertSession(ctx, exec, sess); e != nil {
			return e
		}
		if e := s.insertRefreshToken(ctx, exec, rt); e != nil || method == "" {
			return e
		}
		d := s.Dialect.Effective()
		q := fmt.Sprintf("INSERT INTO %s (tenant_id,session_id,method,verified_at) VALUES (%s)", d.Table("pangolin_identity", "session_authentications"), d.Placeholders(1, 4))
		n, e := exec.exec(ctx, q, sess.TenantID, sess.ID, method, dbport.TimestampParam(d, sess.CreatedAt))
		if e == nil && n != 1 {
			return modid.ErrConflict
		}
		return e
	}
	if inUOW {
		if err = uow.Check(ctx, true); err != nil {
			return err
		}
		// A driver may also report zero affected rows without a SQL error.
		return uow.Fail(ctx, insert(exec))
	}
	defer s.lockSQLiteWrite(s.Dialect)()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic login issuance outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
			err = errors.Join(err, rollback)
		}
	}()
	if err = insert(stdExec{db: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateSession(ctx context.Context, sess modid.Session) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	return s.insertSession(ctx, exec, sess)
}

func (s *Store) insertSession(ctx context.Context, exec queryExec, sess modid.Session) error {
	d := s.Dialect.Effective()
	accRev := sess.AccountRevision
	if accRev <= 0 {
		accRev = 1
	}
	q := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, account_id, account_revision, token_hash, client_ip, user_agent, revoked, mfa_verified, expires_at, created_at, last_seen_at) VALUES(%s)",
		s.sessionsTable(), d.Placeholders(1, 12),
	)
	n, err := exec.exec(ctx, q,
		sess.ID, sess.TenantID, sess.AccountID, accRev, sess.TokenHash,
		sess.ClientIP, sess.UserAgent, boolParam(d, sess.Revoked), boolParam(d, sess.MFAVerified),
		dbport.TimestampParam(d, sess.ExpiresAt),
		dbport.TimestampParam(d, sess.CreatedAt),
		dbport.TimestampParam(d, sess.LastSeenAt),
	)
	if err == nil && n != 1 {
		return modid.ErrConflict
	}
	return err
}

func (s *Store) GetSession(ctx context.Context, tenantID, sessionID string) (modid.Session, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return modid.Session{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND id = %s",
		sessionCols, s.sessionsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	return scanSession(exec.queryRow(ctx, q, tenantID, sessionID))
}

func (s *Store) GetSessionByTokenHash(ctx context.Context, tokenHash string) (modid.Session, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return modid.Session{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE token_hash = %s",
		sessionCols, s.sessionsTable(), d.Placeholder(1),
	)
	return scanSession(exec.queryRow(ctx, q, tokenHash))
}

func (s *Store) ListSessions(ctx context.Context, tenantID, accountID string) ([]modid.Session, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND account_id = %s ORDER BY created_at DESC, id ASC",
		sessionCols, s.sessionsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	rows, err := exec.query(ctx, q, tenantID, accountID)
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

func (s *Store) TouchSession(ctx context.Context, tenantID, sessionID string, lastSeenAt time.Time) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	// Best-effort touch must not fail or poison a read-only UOW.
	if inUOW {
		if sc, ok := uow.Current(ctx); ok && sc.Options().Mode != uow.ReadWrite {
			return nil
		}
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET last_seen_at = %s WHERE tenant_id = %s AND id = %s AND revoked = %s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err = exec.exec(ctx, q, dbport.TimestampParam(d, lastSeenAt), tenantID, sessionID, boolParam(d, false))
	return err
}

func (s *Store) RevokeSession(ctx context.Context, tenantID, sessionID string) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.revokeSessionWith(ctx, exec, tenantID, sessionID)
	}
	d := s.Dialect.Effective()
	defer s.lockSQLiteWrite(d)()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic session and refresh token revocation outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.revokeSessionWith(ctx, stdExec{db: tx}, tenantID, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) revokeSessionWith(ctx context.Context, exec queryExec, tenantID, sessionID string) error {
	d := s.Dialect.Effective()
	updSess := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND id = %s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	n, err := exec.exec(ctx, updSess, boolParam(d, true), tenantID, sessionID)
	if err != nil {
		return err
	}
	if n == 0 {
		chkSQL := fmt.Sprintf("SELECT id FROM %s WHERE tenant_id = %s AND id = %s", s.sessionsTable(), d.Placeholder(1), d.Placeholder(2))
		var id string
		if err := exec.queryRow(ctx, chkSQL, tenantID, sessionID).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return modid.ErrNotFound
			}
			return err
		}
	}
	updRT := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND session_id = %s",
		s.refreshTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err = exec.exec(ctx, updRT, boolParam(d, true), tenantID, sessionID)
	return err
}

func (s *Store) RevokeOtherSessions(ctx context.Context, tenantID, accountID, keepSessionID string) error {
	if keepSessionID == "" {
		return s.RevokeAllAccountSessions(ctx, tenantID, accountID)
	}
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND account_id = %s AND id <> %s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err = exec.exec(ctx, q, boolParam(d, true), tenantID, accountID, keepSessionID)
	return err
}

func (s *Store) RevokeAllAccountSessions(ctx context.Context, tenantID, accountID string) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND account_id = %s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	_, err = exec.exec(ctx, q, boolParam(d, true), tenantID, accountID)
	return err
}

func (s *Store) CreateRefreshToken(ctx context.Context, rt modid.RefreshToken) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	return s.insertRefreshToken(ctx, exec, rt)
}

func (s *Store) insertRefreshToken(ctx context.Context, exec queryExec, rt modid.RefreshToken) error {
	d := s.Dialect.Effective()
	accRev := rt.AccountRevision
	if accRev <= 0 {
		accRev = 1
	}
	q := fmt.Sprintf(
		"INSERT INTO %s(id, family_id, tenant_id, account_id, session_id, account_revision, token_hash, used_at, revoked, expires_at, created_at) VALUES(%s)",
		s.refreshTable(), d.Placeholders(1, 11),
	)
	n, err := exec.exec(ctx, q,
		rt.ID, rt.FamilyID, rt.TenantID, rt.AccountID, rt.SessionID, accRev, rt.TokenHash,
		nil, boolParam(d, rt.Revoked),
		dbport.TimestampParam(d, rt.ExpiresAt),
		dbport.TimestampParam(d, rt.CreatedAt),
	)
	if err == nil && n != 1 {
		return modid.ErrConflict
	}
	return err
}

func (s *Store) GetRefreshTokenByHash(ctx context.Context, tokenHash string) (modid.RefreshToken, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return modid.RefreshToken{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, family_id, account_id, tenant_id, session_id, account_revision, token_hash, used_at, revoked, expires_at, created_at FROM %s WHERE token_hash = %s",
		s.refreshTable(), d.Placeholder(1),
	)
	var (
		rt                 modid.RefreshToken
		usedRaw, revRaw    any
		expRaw, createdRaw any
	)
	if err := exec.queryRow(ctx, q, tokenHash).Scan(
		&rt.ID, &rt.FamilyID, &rt.AccountID, &rt.TenantID, &rt.SessionID, &rt.AccountRevision,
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
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return false, err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return false, err
		}
		return s.markRefreshTokenUsedAndInsertWith(ctx, exec, oldID, usedAt, next)
	}
	d := s.Dialect.Effective()
	defer s.lockSQLiteWrite(d)()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic refresh token rotation with session lock outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	rotated, err := s.markRefreshTokenUsedAndInsertWith(ctx, stdExec{db: tx}, oldID, usedAt, next)
	if err != nil || !rotated {
		return rotated, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) markRefreshTokenUsedAndInsertWith(ctx context.Context, exec queryExec, oldID string, usedAt time.Time, next modid.RefreshToken) (bool, error) {
	d := s.Dialect.Effective()
	selOld := fmt.Sprintf(
		"SELECT tenant_id, account_id, session_id, account_revision, used_at, revoked, expires_at FROM %s WHERE id = %s%s",
		s.refreshTable(), d.Placeholder(1), forUpdateSuffix(d),
	)
	var (
		tenantID, accountID, sessionID string
		oldAccRev                      int64
		oldUsedRaw, oldRevRaw          any
		oldExpRaw                      any
	)
	if err := exec.queryRow(ctx, selOld, oldID).Scan(
		&tenantID, &accountID, &sessionID, &oldAccRev, &oldUsedRaw, &oldRevRaw, &oldExpRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if oldUsedRaw != nil {
		return false, nil
	}
	oldRevoked, err := dbport.ParseBool(oldRevRaw)
	if err != nil {
		return false, err
	}
	oldExp, err := dbport.ParseTimestamp(oldExpRaw)
	if err != nil {
		return false, err
	}

	selSess := fmt.Sprintf(
		"SELECT revoked, expires_at, account_revision FROM %s WHERE tenant_id = %s AND id = %s%s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), forUpdateSuffix(d),
	)
	var (
		sessRevRaw any
		sessExpRaw any
		sessAccRev int64
	)
	if err := exec.queryRow(ctx, selSess, tenantID, sessionID).Scan(&sessRevRaw, &sessExpRaw, &sessAccRev); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, modid.ErrSessionRevoked
		}
		return false, err
	}
	sessRevoked, err := dbport.ParseBool(sessRevRaw)
	if err != nil {
		return false, err
	}
	sessExp, err := dbport.ParseTimestamp(sessExpRaw)
	if err != nil {
		return false, err
	}
	if sessRevoked || !sessExp.After(usedAt) {
		return false, modid.ErrSessionRevoked
	}

	selAcc := fmt.Sprintf(
		"SELECT state, revision FROM %s WHERE tenant_id = %s AND id = %s",
		s.accountsTable(), d.Placeholder(1), d.Placeholder(2),
	)
	var (
		accState string
		accRev   int64
	)
	if err := exec.queryRow(ctx, selAcc, tenantID, accountID).Scan(&accState, &accRev); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, modid.ErrAccountSuspended
		}
		return false, err
	}
	if modid.AccountState(accState) != modid.StateActive {
		return false, modid.ErrAccountSuspended
	}
	if sessAccRev != accRev || oldAccRev != accRev || oldRevoked || !oldExp.After(usedAt) {
		return false, modid.ErrSessionRevoked
	}

	updSQL := fmt.Sprintf(
		"UPDATE %s SET used_at = %s WHERE id = %s AND used_at IS NULL AND revoked = %s",
		s.refreshTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	n, err := exec.exec(ctx, updSQL, dbport.TimestampParam(d, usedAt), oldID, boolParam(d, false))
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, nil
	}
	nextAccRev := next.AccountRevision
	if nextAccRev <= 0 {
		nextAccRev = accRev
	}
	insSQL := fmt.Sprintf(
		"INSERT INTO %s(id, family_id, tenant_id, account_id, session_id, account_revision, token_hash, used_at, revoked, expires_at, created_at) VALUES(%s)",
		s.refreshTable(), d.Placeholders(1, 11),
	)
	if _, err := exec.exec(ctx, insSQL,
		next.ID, next.FamilyID, next.TenantID, next.AccountID, next.SessionID, nextAccRev, next.TokenHash,
		nil, boolParam(d, next.Revoked),
		dbport.TimestampParam(d, next.ExpiresAt),
		dbport.TimestampParam(d, next.CreatedAt),
	); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) RevokeRefreshFamily(ctx context.Context, familyID string) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.revokeRefreshFamilyWith(ctx, exec, familyID)
	}
	d := s.Dialect.Effective()
	defer s.lockSQLiteWrite(d)()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic refresh family and session revocation outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.revokeRefreshFamilyWith(ctx, stdExec{db: tx}, familyID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) revokeRefreshFamilyWith(ctx context.Context, exec queryExec, familyID string) error {
	d := s.Dialect.Effective()
	selSess := fmt.Sprintf(
		"SELECT DISTINCT tenant_id, session_id FROM %s WHERE family_id = %s",
		s.refreshTable(), d.Placeholder(1),
	)
	rows, err := exec.query(ctx, selSess, familyID)
	if err != nil {
		return err
	}
	type sessRef struct{ tenantID, sessionID string }
	var refs []sessRef
	for rows.Next() {
		var r sessRef
		if err := rows.Scan(&r.tenantID, &r.sessionID); err != nil {
			rows.Close()
			return err
		}
		refs = append(refs, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, r := range refs {
		if d.Engine != dbport.EngineSQLite {
			lockSQL := fmt.Sprintf(
				"SELECT id FROM %s WHERE tenant_id = %s AND id = %s FOR UPDATE",
				s.sessionsTable(), d.Placeholder(1), d.Placeholder(2),
			)
			var lockedID string
			if err := exec.queryRow(ctx, lockSQL, r.tenantID, r.sessionID).Scan(&lockedID); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		updSess := fmt.Sprintf(
			"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND id = %s",
			s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		if _, err := exec.exec(ctx, updSess, boolParam(d, true), r.tenantID, r.sessionID); err != nil {
			return err
		}
	}
	updFam := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE family_id = %s",
		s.refreshTable(), d.Placeholder(1), d.Placeholder(2),
	)
	_, err = exec.exec(ctx, updFam, boolParam(d, true), familyID)
	return err
}

// AdvanceSessionRevision updates an active kept session (and its unrevoked refresh
// tokens) from expectedRev to newRev after an authenticated password change.
func (s *Store) AdvanceSessionRevision(ctx context.Context, tenantID, accountID, sessionID string, expectedRev, newRev int64) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.advanceSessionRevisionWith(ctx, exec, tenantID, accountID, sessionID, expectedRev, newRev)
	}
	d := s.Dialect.Effective()
	defer s.lockSQLiteWrite(d)()
	//archguard:allow-raw-sql reason=infrastructure identity store atomic kept session revision advance outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.advanceSessionRevisionWith(ctx, stdExec{db: tx}, tenantID, accountID, sessionID, expectedRev, newRev); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) advanceSessionRevisionWith(ctx context.Context, exec queryExec, tenantID, accountID, sessionID string, expectedRev, newRev int64) error {
	d := s.Dialect.Effective()
	updSess := fmt.Sprintf(
		"UPDATE %s SET account_revision = %s WHERE tenant_id = %s AND account_id = %s AND id = %s AND revoked = %s AND account_revision = %s",
		s.sessionsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	if _, err := exec.exec(ctx, updSess, newRev, tenantID, accountID, sessionID, boolParam(d, false), expectedRev); err != nil {
		return err
	}
	updRT := fmt.Sprintf(
		"UPDATE %s SET account_revision = %s WHERE tenant_id = %s AND account_id = %s AND session_id = %s AND revoked = %s AND account_revision = %s",
		s.refreshTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	_, err := exec.exec(ctx, updRT, newRev, tenantID, accountID, sessionID, boolParam(d, false), expectedRev)
	return err
}

func (s *Store) RevokeAccountRefreshTokens(ctx context.Context, tenantID, accountID, keepSessionID string) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	if keepSessionID == "" {
		q := fmt.Sprintf(
			"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND account_id = %s",
			s.refreshTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		_, err = exec.exec(ctx, q, boolParam(d, true), tenantID, accountID)
		return err
	}
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s WHERE tenant_id = %s AND account_id = %s AND session_id <> %s",
		s.refreshTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err = exec.exec(ctx, q, boolParam(d, true), tenantID, accountID, keepSessionID)
	return err
}

func (s *Store) RecordSecurityEvent(ctx context.Context, evt modid.SecurityEvent) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, account_id, kind, client_ip, details, created_at) VALUES(%s)",
		s.eventsTable(), d.Placeholders(1, 7),
	)
	_, err = exec.exec(ctx, q,
		evt.ID, evt.TenantID, evt.AccountID, evt.Kind, evt.ClientIP, evt.Details,
		dbport.TimestampParam(d, evt.CreatedAt),
	)
	return err
}

func (s *Store) ListSecurityEvents(ctx context.Context, tenantID, accountID string, limit int) ([]modid.SecurityEvent, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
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
	rows, err := exec.query(ctx, q, args...)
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

// ValidateAuthSnapshot checks account revision and optional session liveness
// in one statement on the same executor as other authentication reads.
func (s *Store) ValidateAuthSnapshot(ctx context.Context, tenantID, accountID, sessionID string, revision int64) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	p := s.Dialect.Effective().Placeholder
	q := fmt.Sprintf("SELECT 1 FROM %s a WHERE a.tenant_id = %s AND a.id = %s AND a.state = %s AND a.revision = %s", s.accountsTable(), p(1), p(2), p(3), p(4))
	args := []any{tenantID, accountID, string(modid.StateActive), revision}
	if sessionID != "" {
		q += fmt.Sprintf(" AND EXISTS (SELECT 1 FROM %s s WHERE s.tenant_id = a.tenant_id AND s.account_id = a.id AND s.id = %s AND s.revoked = %s)", s.sessionsTable(), p(5), p(6))
		args = append(args, sessionID, boolParam(s.Dialect, false))
	}
	var one int
	err = exec.queryRow(ctx, q, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return modid.ErrSessionRevoked
	}
	return err
}
