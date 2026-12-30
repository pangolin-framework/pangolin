// Package database implements a driver-neutral persistent modules/apikey.Store
// across PostgreSQL, MySQL, and SQLite.
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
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

// MigrationsFor returns the API Key SQL migrations for engine.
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

// Store persists API keys in PostgreSQL, MySQL, or SQLite. When called inside
// an active persistence/uow scope, operations participate in the UOW
// transaction via database.Current(ctx); outside a UOW they use DB directly.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

type sqliteDBLock struct {
	mu   sync.Mutex
	refs int
}

var (
	sqliteWriteLocksMu sync.Mutex
	sqliteWriteLocks   = map[*sql.DB]*sqliteDBLock{}
)

func (s *Store) lockSQLiteWrite(d dbport.Dialect) func() {
	if s == nil || s.DB == nil || d.Effective().Engine != dbport.EngineSQLite {
		return func() {}
	}
	db := s.DB
	sqliteWriteLocksMu.Lock()
	entry := sqliteWriteLocks[db]
	if entry == nil {
		entry = &sqliteDBLock{}
		sqliteWriteLocks[db] = entry
	}
	entry.refs++
	sqliteWriteLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		sqliteWriteLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(sqliteWriteLocks, db)
		}
		sqliteWriteLocksMu.Unlock()
	}
}

// NewStore validates db and constructs a persistent API Key Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, apikey.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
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
	queryWrite(ctx context.Context, query string, args ...any) (sqlRows, error)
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

func (e uowExec) queryWrite(ctx context.Context, query string, args ...any) (sqlRows, error) {
	return e.ex.QueryWrite(ctx, query, args...)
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

func (e stdExec) queryWrite(ctx context.Context, query string, args ...any) (sqlRows, error) {
	return e.query(ctx, query, args...)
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

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_security", "api_keys")
}

func optTS(d dbport.Dialect, t *time.Time) any {
	if t == nil {
		return nil
	}
	return dbport.TimestampParam(d, *t)
}

func optStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

const apiKeyCols = "id, tenant_id, scope_kind, scope_id, name, prefix, secret_hash, prev_secret_hash, prev_expires_at, creator_kind, creator_id, authority_mode, permissions_json, expires_at, expiry_notified_at, revoked_at, revoke_reason, last_used_at, created_at, updated_at"

func scanAPIKey(scanner interface{ Scan(...any) error }) (apikey.APIKey, error) {
	var (
		k                                                                apikey.APIKey
		prevHash                                                         sql.NullString
		modeRaw                                                          string
		permsJSON                                                        string
		prevExpRaw, expRaw, notifiedRaw, revRaw, lastRaw, crtRaw, updRaw any
	)
	if err := scanner.Scan(
		&k.ID, &k.Scope.TenantID, &k.Scope.Kind, &k.Scope.ID,
		&k.Name, &k.Prefix, &k.SecretHash, &prevHash, &prevExpRaw,
		&k.Creator.Kind, &k.Creator.ID, &modeRaw, &permsJSON,
		&expRaw, &notifiedRaw, &revRaw, &k.RevokeReason, &lastRaw, &crtRaw, &updRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apikey.APIKey{}, apikey.ErrNotFound
		}
		return apikey.APIKey{}, err
	}
	k.AuthorityMode = apikey.AuthorityMode(modeRaw)
	if prevHash.Valid {
		k.PrevSecretHash = prevHash.String
	}
	if err := json.Unmarshal([]byte(permsJSON), &k.Permissions); err != nil {
		return apikey.APIKey{}, fmt.Errorf("apikey: corrupt permissions JSON for %q: %w", k.ID, err)
	}
	parseOpt := func(raw any) (*time.Time, error) {
		if raw == nil {
			return nil, nil
		}
		t, err := dbport.ParseTimestamp(raw)
		if err != nil {
			return nil, err
		}
		return &t, nil
	}
	var err error
	if k.PrevExpiresAt, err = parseOpt(prevExpRaw); err != nil {
		return apikey.APIKey{}, err
	}
	if k.ExpiresAt, err = parseOpt(expRaw); err != nil {
		return apikey.APIKey{}, err
	}
	if k.ExpiryNotifiedAt, err = parseOpt(notifiedRaw); err != nil {
		return apikey.APIKey{}, err
	}
	if k.RevokedAt, err = parseOpt(revRaw); err != nil {
		return apikey.APIKey{}, err
	}
	if k.LastUsedAt, err = parseOpt(lastRaw); err != nil {
		return apikey.APIKey{}, err
	}
	if k.CreatedAt, err = dbport.ParseTimestamp(crtRaw); err != nil {
		return apikey.APIKey{}, err
	}
	if k.UpdatedAt, err = dbport.ParseTimestamp(updRaw); err != nil {
		return apikey.APIKey{}, err
	}
	return k, nil
}

func (s *Store) Create(ctx context.Context, k apikey.APIKey) error {
	if !k.AuthorityMode.Valid() {
		return apikey.ErrInvalid
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	if !inUOW {
		defer s.lockSQLiteWrite(d)()
	}
	perms := k.Permissions
	if perms == nil {
		perms = []string{}
	}
	permsJSON, _ := json.Marshal(perms)
	q := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, scope_kind, scope_id, name, prefix, secret_hash, prev_secret_hash, prev_expires_at, creator_kind, creator_id, authority_mode, permissions_json, expires_at, expiry_notified_at, revoked_at, revoke_reason, last_used_at, created_at, updated_at) VALUES(%s)",
		s.table(), d.Placeholders(1, 20),
	)
	_, err = exec.exec(ctx, q,
		k.ID, k.Scope.TenantID, k.Scope.Kind, k.Scope.ID,
		k.Name, k.Prefix, k.SecretHash, optStr(k.PrevSecretHash), optTS(d, k.PrevExpiresAt),
		k.Creator.Kind, k.Creator.ID, string(k.AuthorityMode), string(permsJSON),
		optTS(d, k.ExpiresAt), optTS(d, k.ExpiryNotifiedAt), optTS(d, k.RevokedAt), k.RevokeReason, optTS(d, k.LastUsedAt),
		dbport.TimestampParam(d, k.CreatedAt), dbport.TimestampParam(d, k.UpdatedAt),
	)
	return err
}

func (s *Store) Get(ctx context.Context, target scope.ScopeRef, keyID string) (apikey.APIKey, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return apikey.APIKey{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		apiKeyCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	return scanAPIKey(exec.queryRow(ctx, q, target.TenantID, target.Kind, target.ID, keyID))
}

// GetForShare loads keyID inside an active ReadWrite UOW transaction while
// acquiring a shared row lock (FOR SHARE on PostgreSQL and MySQL 8.4; writer
// lock serialization on SQLite) so concurrent Revoke updates cannot race past
// a final sensitive write.
func (s *Store) GetForShare(ctx context.Context, target scope.ScopeRef, keyID string) (apikey.APIKey, error) {
	if s == nil {
		return apikey.APIKey{}, apikey.ErrInvalid
	}
	if err := uow.Check(ctx, true); err != nil {
		return apikey.APIKey{}, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return apikey.APIKey{}, err
	}
	d := s.Dialect.Effective()
	suffix := ""
	if d.Engine == dbport.EnginePostgres || d.Engine == dbport.EngineMySQL {
		suffix = " FOR SHARE"
	}
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s%s",
		apiKeyCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), suffix,
	)
	return scanAPIKey(ex.QueryRowWrite(ctx, q, target.TenantID, target.Kind, target.ID, keyID))
}

func (s *Store) FindBySecretHash(ctx context.Context, secretHash string) (apikey.APIKey, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return apikey.APIKey{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE secret_hash = %s OR prev_secret_hash = %s",
		apiKeyCols, s.table(), d.Placeholder(1), d.Placeholder(2),
	)
	return scanAPIKey(exec.queryRow(ctx, q, secretHash, secretHash))
}

func (s *Store) List(ctx context.Context, target scope.ScopeRef) ([]apikey.APIKey, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s ORDER BY created_at DESC, id ASC",
		apiKeyCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := exec.query(ctx, q, target.TenantID, target.Kind, target.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []apikey.APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) ListByCreator(ctx context.Context, target scope.ScopeRef, creator scope.PrincipalRef) ([]apikey.APIKey, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND creator_kind = %s AND creator_id = %s ORDER BY created_at DESC, id ASC",
		apiKeyCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := exec.query(ctx, q, target.TenantID, target.Kind, target.ID, creator.Kind, creator.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []apikey.APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) Rotate(ctx context.Context, target scope.ScopeRef, keyID, expectedSecretHash, newPrefix, newSecretHash, prevSecretHash string, prevExpiresAt *time.Time, now time.Time) (apikey.APIKey, error) {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return apikey.APIKey{}, err
	}
	d := s.Dialect.Effective()
	if !inUOW {
		defer s.lockSQLiteWrite(d)()
	}
	tsNow := dbport.TimestampParam(d, now)
	q := fmt.Sprintf(
		"UPDATE %s SET prefix = %s, secret_hash = %s, prev_secret_hash = %s, prev_expires_at = %s, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND secret_hash = %s AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > %s)",
		s.table(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10), d.Placeholder(11),
	)
	n, err := exec.exec(ctx, q,
		newPrefix, newSecretHash, optStr(prevSecretHash), optTS(d, prevExpiresAt), tsNow,
		target.TenantID, target.Kind, target.ID, keyID, expectedSecretHash, tsNow,
	)
	if err != nil {
		return apikey.APIKey{}, err
	}
	if n != 1 {
		cur, err := s.Get(ctx, target, keyID)
		if err != nil {
			return apikey.APIKey{}, err
		}
		if cur.RevokedAt != nil {
			return apikey.APIKey{}, apikey.ErrRevoked
		}
		if cur.ExpiresAt != nil && !cur.ExpiresAt.After(now) {
			return apikey.APIKey{}, apikey.ErrExpired
		}
		return apikey.APIKey{}, apikey.ErrConflict
	}
	return s.Get(ctx, target, keyID)
}

func (s *Store) Revoke(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error {
	return s.RevokeWithReason(ctx, target, keyID, "", at)
}

func (s *Store) RevokeWithReason(ctx context.Context, target scope.ScopeRef, keyID, reason string, at time.Time) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	if !inUOW {
		defer s.lockSQLiteWrite(d)()
	}
	q := fmt.Sprintf(
		"UPDATE %s SET revoked_at = %s, revoke_reason = %s, prev_secret_hash = NULL, prev_expires_at = NULL, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND revoked_at IS NULL",
		s.table(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	ts := dbport.TimestampParam(d, at)
	n, err := exec.exec(ctx, q, ts, reason, ts, target.TenantID, target.Kind, target.ID, keyID)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.Get(ctx, target, keyID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) TouchLastUsed(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error {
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
	if !inUOW {
		defer s.lockSQLiteWrite(d)()
	}
	q := fmt.Sprintf(
		"UPDATE %s SET last_used_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	_, err = exec.exec(ctx, q, dbport.TimestampParam(d, at), target.TenantID, target.Kind, target.ID, keyID)
	return err
}

func (s *Store) ListExpiringUnnotified(ctx context.Context, target scope.ScopeRef, now, cutoff time.Time) ([]apikey.APIKey, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND revoked_at IS NULL AND expiry_notified_at IS NULL AND expires_at IS NOT NULL AND expires_at > %s AND expires_at <= %s ORDER BY expires_at ASC",
		apiKeyCols, s.table(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := exec.query(ctx, q, target.TenantID, target.Kind, target.ID, dbport.TimestampParam(d, now), dbport.TimestampParam(d, cutoff))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []apikey.APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) MarkExpiryNotified(ctx context.Context, target scope.ScopeRef, keyID string, at time.Time) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	if !inUOW {
		defer s.lockSQLiteWrite(d)()
	}
	q := fmt.Sprintf(
		"UPDATE %s SET expiry_notified_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND expiry_notified_at IS NULL AND revoked_at IS NULL",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	n, err := exec.exec(ctx, q, dbport.TimestampParam(d, at), target.TenantID, target.Kind, target.ID, keyID)
	if err != nil {
		return err
	}
	if n != 1 {
		if _, err := s.Get(ctx, target, keyID); err != nil {
			return err
		}
		return apikey.ErrConflict
	}
	return nil
}

// ReleaseExpiryNotificationClaim clears expiry_notified_at when the caller's
// OnExpiring hook fails, matching claimedAt so another worker's claim is untouched.
func (s *Store) ReleaseExpiryNotificationClaim(ctx context.Context, target scope.ScopeRef, keyID string, claimedAt time.Time) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	if !inUOW {
		defer s.lockSQLiteWrite(d)()
	}
	q := fmt.Sprintf(
		"UPDATE %s SET expiry_notified_at = NULL WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND expiry_notified_at = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	_, err = exec.exec(ctx, q, target.TenantID, target.Kind, target.ID, keyID, dbport.TimestampParam(d, claimedAt))
	return err
}

// RevokeCreatorBoundByUser atomically revokes every active creator_bound key
// created by userID in tenantID inside the caller's writable UOW (or a short
// local transaction when called outside a UOW) and returns the exact keys
// revoked so cache invalidation and disconnect hooks cannot miss concurrent writes.
func (s *Store) RevokeCreatorBoundByUser(ctx context.Context, tenantID, userID, reason string, at time.Time) (affected []apikey.APIKey, err error) {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	lockClause, err := d.RowLockClause(dbport.RowLockUpdate)
	if err != nil {
		return nil, err
	}
	sel := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND creator_kind = 'user' AND creator_id = %s AND authority_mode = %s AND revoked_at IS NULL ORDER BY id ASC%s",
		apiKeyCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), lockClause,
	)
	upd := fmt.Sprintf(
		"UPDATE %s SET revoked_at = %s, revoke_reason = %s, prev_secret_hash = NULL, prev_expires_at = NULL, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND secret_hash = %s AND revoked_at IS NULL",
		s.table(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		d.Placeholder(7), d.Placeholder(8),
	)
	ts := dbport.TimestampParam(d, at)

	if inUOW {
		if err = uow.Check(ctx, true); err != nil {
			return nil, err
		}
		out, rerr := s.revokeCreatorBoundWith(ctx, exec, sel, upd, tenantID, userID, reason, ts)
		if rerr != nil {
			return nil, uow.Fail(ctx, rerr)
		}
		return out, nil
	}
	defer s.lockSQLiteWrite(d)()
	//archguard:allow-raw-sql reason=infrastructure apikey store atomic creator-bound revocation outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
			err = errors.Join(err, rollback)
		}
	}()
	if d.Engine == dbport.EngineSQLite {
		// Acquire the writer reservation with a parameterized zero-row UPDATE
		// before the first SELECT so SQLite honors busy_timeout instead of
		// failing with SQLITE_BUSY_SNAPSHOT when upgrading a WAL read snapshot.
		reserve := fmt.Sprintf("UPDATE %s SET updated_at = updated_at WHERE tenant_id = %s AND id = %s", s.table(), d.Placeholder(1), d.Placeholder(2))
		if _, err = tx.ExecContext(ctx, reserve, tenantID, ""); err != nil {
			return nil, err
		}
	}
	affected, err = s.revokeCreatorBoundWith(ctx, stdExec{db: tx}, sel, upd, tenantID, userID, reason, ts)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return affected, nil
}

func (s *Store) revokeCreatorBoundWith(ctx context.Context, exec queryExec, sel, upd, tenantID, userID, reason string, ts any) ([]apikey.APIKey, error) {
	var (
		out          []apikey.APIKey
		prevPairs    []string
		zeroProgress int
	)
	for {
		rows, err := exec.queryWrite(ctx, sel, tenantID, userID, string(apikey.AuthorityModeCreatorBound))
		if err != nil {
			return nil, err
		}
		var batch []apikey.APIKey
		for rows.Next() {
			k, serr := scanAPIKey(rows)
			if serr != nil {
				rows.Close()
				return nil, serr
			}
			batch = append(batch, k)
		}
		rerr := rows.Err()
		rows.Close()
		if rerr != nil {
			return nil, rerr
		}
		if len(batch) == 0 {
			return out, nil
		}
		curPairs := make([]string, len(batch))
		batchRevoked := 0
		for i, k := range batch {
			curPairs[i] = k.ID + ":" + k.SecretHash
			n, uerr := exec.exec(ctx, upd, ts, reason, ts, k.Scope.TenantID, k.Scope.Kind, k.Scope.ID, k.ID, k.SecretHash)
			if uerr != nil {
				return nil, uerr
			}
			if n == 1 {
				out = append(out, k)
				batchRevoked++
			}
		}
		if batchRevoked == 0 {
			zeroProgress++
			if slices.Equal(curPairs, prevPairs) || zeroProgress >= 4 {
				return nil, fmt.Errorf("%w: creator-bound revocation made no progress", apikey.ErrConflict)
			}
			prevPairs = curPairs
		} else {
			zeroProgress = 0
			prevPairs = nil
		}
	}
}

var (
	_ apikey.Store          = (*Store)(nil)
	_ apikey.CreatorRevoker = (*Store)(nil)
)

// KeySnapshotCurrent checks the live secret generation and revocation state
// without loading the entire key or its permission set.
func (s *Store) KeySnapshotCurrent(ctx context.Context, target scope.ScopeRef, id, hash string) (bool, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return false, err
	}
	p := s.Dialect.Effective().Placeholder
	q := fmt.Sprintf("SELECT 1 FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND secret_hash = %s AND revoked_at IS NULL", s.table(), p(1), p(2), p(3), p(4), p(5))
	var one int
	err = exec.queryRow(ctx, q, target.TenantID, target.Kind, target.ID, id, hash).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
