// Package database implements a driver-neutral persistent modules/pubkeyauth.Store
// across PostgreSQL, MySQL 8.4, and SQLite.
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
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

// MigrationsFor returns the pubkeyauth SQL migrations for engine.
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

// Store persists out-of-band enrollments, enrolled Ed25519 public keys, and
// single-use challenges across PostgreSQL, MySQL 8.4, and SQLite. When called
// inside an active persistence/uow scope, operations participate in the UOW
// transaction via database.Current(ctx); outside a UOW they use DB directly.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore validates db and constructs a persistent pubkeyauth Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", pubkeyauth.ErrInvalid)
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

func (s *Store) enrollTable() string {
	return s.Dialect.Effective().Table("pangolin_pubkeyauth", "enrollments")
}

func (s *Store) keysTable() string {
	return s.Dialect.Effective().Table("pangolin_pubkeyauth", "keys")
}

func (s *Store) challengesTable() string {
	return s.Dialect.Effective().Table("pangolin_pubkeyauth", "challenges")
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

func insertKeySQL(d dbport.Dialect, table string) string {
	return fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, scope_kind, scope_id, owner_kind, owner_id, hostname, label, public_key_b64, fingerprint, registered_from, registered_from_trusted, revoked, revoked_at, revoke_reason, last_used_at, created_at, updated_at) VALUES(%s)",
		table, d.Placeholders(1, 18),
	)
}

func insertKeyArgs(d dbport.Dialect, k pubkeyauth.Key) []any {
	var revokedAt, lastUsed any
	if k.RevokedAt != nil {
		revokedAt = dbport.TimestampParam(d, k.RevokedAt.UTC())
	}
	if k.LastUsedAt != nil {
		lastUsed = dbport.TimestampParam(d, k.LastUsedAt.UTC())
	}
	return []any{
		k.ID, k.Scope.TenantID, k.Scope.Kind, k.Scope.ID,
		k.Owner.Kind, k.Owner.ID, k.Hostname, k.Label,
		base64.RawStdEncoding.EncodeToString(k.PublicKey),
		k.Fingerprint, k.RegisteredFrom, boolParam(d, k.RegisteredFromTrusted),
		boolParam(d, k.Revoked), revokedAt, k.RevokeReason, lastUsed,
		dbport.TimestampParam(d, k.CreatedAt), dbport.TimestampParam(d, k.UpdatedAt),
	}
}

func (s *Store) CreateEnrollment(ctx context.Context, e pubkeyauth.Enrollment) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(handle, tenant_id, public_key_b64, fingerprint, hostname, label, registered_from, registered_from_trusted, login_url, status, confirm_code_hash, failed_attempts, approved_scope_kind, approved_scope_id, approved_owner_kind, approved_owner_id, approved_label, key_id, expires_at, created_at) VALUES(%s)",
		s.enrollTable(), d.Placeholders(1, 20),
	)
	var sk, sid, ok, oid string
	if e.ApprovedScope != nil {
		sk, sid = e.ApprovedScope.Kind, e.ApprovedScope.ID
	}
	if e.ApprovedOwner != nil {
		ok, oid = e.ApprovedOwner.Kind, e.ApprovedOwner.ID
	}
	_, err = exec.exec(ctx, q,
		e.Handle, e.TenantID,
		base64.RawStdEncoding.EncodeToString(e.PublicKey),
		e.Fingerprint, e.Hostname, e.Label, e.RegisteredFrom, boolParam(d, e.RegisteredFromTrusted),
		e.LoginURL, e.Status, e.ConfirmCodeHash, e.FailedAttempts,
		sk, sid, ok, oid, e.ApprovedLabel, e.KeyID,
		dbport.TimestampParam(d, e.ExpiresAt), dbport.TimestampParam(d, e.CreatedAt),
	)
	return err
}

func (s *Store) GetEnrollment(ctx context.Context, handle string) (pubkeyauth.Enrollment, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return pubkeyauth.Enrollment{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT handle, tenant_id, public_key_b64, fingerprint, hostname, label, registered_from, registered_from_trusted, login_url, status, confirm_code_hash, failed_attempts, approved_scope_kind, approved_scope_id, approved_owner_kind, approved_owner_id, approved_label, key_id, expires_at, created_at FROM %s WHERE handle = %s",
		s.enrollTable(), d.Placeholder(1),
	)
	var (
		e                  pubkeyauth.Enrollment
		pubB64             string
		trustedRaw         any
		sk, sid, ok, oid   string
		expRaw, createdRaw any
	)
	if err := exec.queryRow(ctx, q, handle).Scan(
		&e.Handle, &e.TenantID, &pubB64, &e.Fingerprint, &e.Hostname, &e.Label,
		&e.RegisteredFrom, &trustedRaw, &e.LoginURL, &e.Status, &e.ConfirmCodeHash,
		&e.FailedAttempts, &sk, &sid, &ok, &oid, &e.ApprovedLabel, &e.KeyID, &expRaw, &createdRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return pubkeyauth.Enrollment{}, pubkeyauth.ErrNotFound
		}
		return pubkeyauth.Enrollment{}, err
	}
	pub, err := base64.RawStdEncoding.DecodeString(pubB64)
	if err != nil {
		return pubkeyauth.Enrollment{}, err
	}
	trusted, err := dbport.ParseBool(trustedRaw)
	if err != nil {
		return pubkeyauth.Enrollment{}, err
	}
	exp, err := dbport.ParseTimestamp(expRaw)
	if err != nil {
		return pubkeyauth.Enrollment{}, err
	}
	created, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return pubkeyauth.Enrollment{}, err
	}
	e.PublicKey = pub
	e.RegisteredFromTrusted = trusted
	e.ExpiresAt = exp
	e.CreatedAt = created
	if sk != "" && sid != "" {
		e.ApprovedScope = &scope.ScopeRef{TenantID: e.TenantID, Kind: sk, ID: sid}
	}
	if ok != "" && oid != "" {
		e.ApprovedOwner = &scope.PrincipalRef{Kind: ok, ID: oid}
	}
	return e, nil
}

func (s *Store) ApproveEnrollmentImmediate(ctx context.Context, handle string, key pubkeyauth.Key) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.approveEnrollmentImmediateWith(ctx, exec, handle, key)
	}
	//archguard:allow-raw-sql reason=infrastructure pubkeyauth atomic immediate enrollment approval and key creation outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.approveEnrollmentImmediateWith(ctx, stdExec{db: tx}, handle, key); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) approveEnrollmentImmediateWith(ctx context.Context, exec queryExec, handle string, key pubkeyauth.Key) error {
	d := s.Dialect.Effective()
	upd := fmt.Sprintf(
		"UPDATE %s SET status = 'approved', key_id = %s, approved_scope_kind = %s, approved_scope_id = %s, approved_owner_kind = %s, approved_owner_id = %s, approved_label = %s WHERE handle = %s AND status = 'pending'",
		s.enrollTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	n, err := exec.exec(ctx, upd, key.ID, key.Scope.Kind, key.Scope.ID, key.Owner.Kind, key.Owner.ID, key.Label, handle)
	if err != nil {
		return err
	}
	if n != 1 {
		return pubkeyauth.ErrInvalid
	}
	_, err = exec.exec(ctx, insertKeySQL(d, s.keysTable()), insertKeyArgs(d, key)...)
	return err
}

func (s *Store) MarkEnrollmentAwaitingConfirmation(
	ctx context.Context,
	handle string,
	approvedScope scope.ScopeRef,
	approvedOwner scope.PrincipalRef,
	approvedLabel, confirmCodeHash string,
	expiresAt time.Time,
) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET status = 'awaiting_confirmation', confirm_code_hash = %s, approved_scope_kind = %s, approved_scope_id = %s, approved_owner_kind = %s, approved_owner_id = %s, approved_label = %s, expires_at = %s WHERE handle = %s AND status = 'pending'",
		s.enrollTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	n, err := exec.exec(ctx, q,
		confirmCodeHash, approvedScope.Kind, approvedScope.ID,
		approvedOwner.Kind, approvedOwner.ID, approvedLabel,
		dbport.TimestampParam(d, expiresAt), handle,
	)
	if err != nil {
		return err
	}
	if n != 1 {
		return pubkeyauth.ErrInvalid
	}
	return nil
}

func (s *Store) CompleteEnrollmentConfirmation(ctx context.Context, handle string, key pubkeyauth.Key) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return s.completeEnrollmentConfirmationWith(ctx, exec, handle, key)
	}
	//archguard:allow-raw-sql reason=infrastructure pubkeyauth atomic confirmation completion and key creation outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.completeEnrollmentConfirmationWith(ctx, stdExec{db: tx}, handle, key); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) completeEnrollmentConfirmationWith(ctx context.Context, exec queryExec, handle string, key pubkeyauth.Key) error {
	d := s.Dialect.Effective()
	upd := fmt.Sprintf(
		"UPDATE %s SET status = 'approved', key_id = %s WHERE handle = %s AND status = 'awaiting_confirmation'",
		s.enrollTable(), d.Placeholder(1), d.Placeholder(2),
	)
	n, err := exec.exec(ctx, upd, key.ID, handle)
	if err != nil {
		return err
	}
	if n != 1 {
		return pubkeyauth.ErrInvalid
	}
	_, err = exec.exec(ctx, insertKeySQL(d, s.keysTable()), insertKeyArgs(d, key)...)
	return err
}

// RecordFailedConfirmAttempt atomically increments failed_attempts, transitions
// to 'rejected' when maxAttempts is reached, and returns remaining attempts.
// NOTE: status is assigned BEFORE failed_attempts so MySQL's left-to-right SET
// evaluation matches PostgreSQL and SQLite semantics identically.
func (s *Store) RecordFailedConfirmAttempt(ctx context.Context, handle string, maxAttempts int) (int, error) {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return 0, err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return 0, err
		}
		return s.recordFailedConfirmAttemptWith(ctx, exec, handle, maxAttempts)
	}
	//archguard:allow-raw-sql reason=infrastructure pubkeyauth atomic failed confirmation attempt accounting outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	left, err := s.recordFailedConfirmAttemptWith(ctx, stdExec{db: tx}, handle, maxAttempts)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return left, nil
}

func (s *Store) recordFailedConfirmAttemptWith(ctx context.Context, exec queryExec, handle string, maxAttempts int) (int, error) {
	d := s.Dialect.Effective()
	upd := fmt.Sprintf(
		"UPDATE %s SET status = CASE WHEN failed_attempts + 1 >= %s THEN 'rejected' ELSE status END, failed_attempts = failed_attempts + 1 WHERE handle = %s AND status = 'awaiting_confirmation'",
		s.enrollTable(), d.Placeholder(1), d.Placeholder(2),
	)
	n, err := exec.exec(ctx, upd, maxAttempts, handle)
	if err != nil {
		return 0, err
	}
	if n != 1 {
		return 0, pubkeyauth.ErrInvalid
	}
	sel := fmt.Sprintf("SELECT failed_attempts FROM %s WHERE handle = %s", s.enrollTable(), d.Placeholder(1))
	var failed int
	if err := exec.queryRow(ctx, sel, handle).Scan(&failed); err != nil {
		return 0, err
	}
	left := maxAttempts - failed
	if left < 0 {
		left = 0
	}
	return left, nil
}

func (s *Store) RejectEnrollment(ctx context.Context, handle string) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET status = 'rejected' WHERE handle = %s AND status IN ('pending', 'awaiting_confirmation')",
		s.enrollTable(), d.Placeholder(1),
	)
	n, err := exec.exec(ctx, q, handle)
	if err != nil {
		return err
	}
	if n != 1 {
		return pubkeyauth.ErrInvalid
	}
	return nil
}

const keyCols = "id, tenant_id, scope_kind, scope_id, owner_kind, owner_id, hostname, label, public_key_b64, fingerprint, registered_from, registered_from_trusted, revoked, revoked_at, revoke_reason, last_used_at, created_at, updated_at"

func scanKey(scanner interface{ Scan(...any) error }) (pubkeyauth.Key, error) {
	var (
		k                      pubkeyauth.Key
		tid, sk, sid, ok, oid  string
		pubB64                 string
		trustedRaw, revRaw     any
		revokedAtRaw           any
		lastUsedRaw            any
		createdRaw, updatedRaw any
	)
	if err := scanner.Scan(
		&k.ID, &tid, &sk, &sid, &ok, &oid, &k.Hostname, &k.Label,
		&pubB64, &k.Fingerprint, &k.RegisteredFrom, &trustedRaw,
		&revRaw, &revokedAtRaw, &k.RevokeReason, &lastUsedRaw, &createdRaw, &updatedRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return pubkeyauth.Key{}, pubkeyauth.ErrNotFound
		}
		return pubkeyauth.Key{}, err
	}
	pub, err := base64.RawStdEncoding.DecodeString(pubB64)
	if err != nil {
		return pubkeyauth.Key{}, err
	}
	trusted, err := dbport.ParseBool(trustedRaw)
	if err != nil {
		return pubkeyauth.Key{}, err
	}
	rev, err := dbport.ParseBool(revRaw)
	if err != nil {
		return pubkeyauth.Key{}, err
	}
	if revokedAtRaw != nil {
		if s, isStr := revokedAtRaw.(string); !isStr || s != "" {
			rt, err := dbport.ParseTimestamp(revokedAtRaw)
			if err != nil {
				return pubkeyauth.Key{}, err
			}
			k.RevokedAt = &rt
		}
	}
	if lastUsedRaw != nil {
		if s, isStr := lastUsedRaw.(string); !isStr || s != "" {
			lu, err := dbport.ParseTimestamp(lastUsedRaw)
			if err != nil {
				return pubkeyauth.Key{}, err
			}
			k.LastUsedAt = &lu
		}
	}
	created, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return pubkeyauth.Key{}, err
	}
	updated, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return pubkeyauth.Key{}, err
	}
	k.Scope = scope.ScopeRef{TenantID: tid, Kind: sk, ID: sid}
	k.Owner = scope.PrincipalRef{Kind: ok, ID: oid}
	k.PublicKey = pub
	k.RegisteredFromTrusted = trusted
	k.Revoked = rev
	k.CreatedAt = created
	k.UpdatedAt = updated
	return k, nil
}

func (s *Store) CreateKey(ctx context.Context, key pubkeyauth.Key) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	_, err = exec.exec(ctx, insertKeySQL(d, s.keysTable()), insertKeyArgs(d, key)...)
	return err
}

func (s *Store) getKeyWith(ctx context.Context, exec queryExec, keyID string) (pubkeyauth.Key, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE id = %s", keyCols, s.keysTable(), d.Placeholder(1))
	return scanKey(exec.queryRow(ctx, q, keyID))
}

func (s *Store) GetKey(ctx context.Context, keyID string) (pubkeyauth.Key, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return pubkeyauth.Key{}, err
	}
	return s.getKeyWith(ctx, exec, keyID)
}

func (s *Store) withWriteTx(ctx context.Context, fn func(exec queryExec) error) error {
	exec, inUOW, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	if inUOW {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return fn(exec)
	}
	//archguard:allow-raw-sql reason=infrastructure pubkeyauth atomic key/challenge state transition outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(stdExec{db: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) deleteUnusedChallengesWith(ctx context.Context, exec queryExec, keyID string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE key_id = %s AND used = %s",
		s.challengesTable(), d.Placeholder(1), d.Placeholder(2),
	)
	_, err := exec.exec(ctx, q, keyID, boolParam(d, false))
	return err
}

func (s *Store) ListKeys(ctx context.Context, target scope.ScopeRef, owner scope.PrincipalRef) ([]pubkeyauth.Key, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND owner_kind = %s AND owner_id = %s ORDER BY created_at DESC",
		keyCols, s.keysTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := exec.query(ctx, q, target.TenantID, target.Kind, target.ID, owner.Kind, owner.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pubkeyauth.Key
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) RotateKey(ctx context.Context, keyID, expectedFingerprint string, newPub []byte, newFingerprint string, now time.Time) (pubkeyauth.Key, error) {
	var rotated pubkeyauth.Key
	err := s.withWriteTx(ctx, func(exec queryExec) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"UPDATE %s SET public_key_b64 = %s, fingerprint = %s, updated_at = %s WHERE id = %s AND fingerprint = %s AND revoked = %s",
			s.keysTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		n, err := exec.exec(ctx, q,
			base64.RawStdEncoding.EncodeToString(newPub), newFingerprint,
			dbport.TimestampParam(d, now), keyID, expectedFingerprint, boolParam(d, false),
		)
		if err != nil {
			return err
		}
		if n != 1 {
			cur, err := s.getKeyWith(ctx, exec, keyID)
			if err != nil {
				return err
			}
			if cur.Revoked {
				return pubkeyauth.ErrRevoked
			}
			return pubkeyauth.ErrConflict
		}
		if err := s.deleteUnusedChallengesWith(ctx, exec, keyID); err != nil {
			return err
		}
		rotated, err = s.getKeyWith(ctx, exec, keyID)
		return err
	})
	if err != nil {
		return pubkeyauth.Key{}, err
	}
	return rotated, nil
}

func (s *Store) RevokeKey(ctx context.Context, target scope.ScopeRef, keyID string, now time.Time) error {
	return s.RevokeKeyWithReason(ctx, target, keyID, "", now)
}

func (s *Store) RevokeKeyWithReason(ctx context.Context, target scope.ScopeRef, keyID, reason string, now time.Time) error {
	return s.withWriteTx(ctx, func(exec queryExec) error {
		d := s.Dialect.Effective()
		ts := dbport.TimestampParam(d, now)
		// Place revoke_reason before revoked so MySQL's left-to-right SET evaluation
		// reads the pre-update revoked flag identically to PostgreSQL and SQLite.
		q := fmt.Sprintf(
			"UPDATE %s SET revoke_reason = CASE WHEN revoked = %s THEN %s ELSE revoke_reason END, revoked_at = COALESCE(revoked_at, %s), revoked = %s, updated_at = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
			s.keysTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
		)
		n, err := exec.exec(ctx, q, boolParam(d, false), reason, ts, boolParam(d, true), ts, keyID, target.TenantID, target.Kind, target.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			k, err := s.getKeyWith(ctx, exec, keyID)
			if err != nil {
				return err
			}
			if k.Scope != target {
				return pubkeyauth.ErrNotFound
			}
		}
		return s.deleteUnusedChallengesWith(ctx, exec, keyID)
	})
}

func (s *Store) CreateChallenge(ctx context.Context, ch pubkeyauth.Challenge) error {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(key_id, nonce, expires_at, used) VALUES(%s)",
		s.challengesTable(), d.Placeholders(1, 4),
	)
	_, err = exec.exec(ctx, q, ch.KeyID, ch.Challenge, dbport.TimestampParam(d, ch.ExpiresAt), boolParam(d, false))
	return err
}

func (s *Store) ConsumeChallenge(ctx context.Context, keyID, challenge string, now time.Time) (pubkeyauth.Challenge, error) {
	return s.consumeChallengeChecked(ctx, keyID, "", challenge, now)
}

// ConsumeChallengeForFingerprint atomically verifies that keyID is still
// unrevoked and matches expectedFingerprint in the same transaction that
// consumes the single-use challenge, preventing revoke/rotate TOCTOU races.
func (s *Store) ConsumeChallengeForFingerprint(ctx context.Context, keyID, expectedFingerprint, challenge string, now time.Time) (pubkeyauth.Challenge, error) {
	return s.consumeChallengeChecked(ctx, keyID, expectedFingerprint, challenge, now)
}

func (s *Store) consumeChallengeChecked(ctx context.Context, keyID, expectedFingerprint, challenge string, now time.Time) (pubkeyauth.Challenge, error) {
	var ch pubkeyauth.Challenge
	err := s.withWriteTx(ctx, func(exec queryExec) error {
		var runErr error
		ch, runErr = s.consumeChallengeWith(ctx, exec, keyID, expectedFingerprint, challenge, now)
		return runErr
	})
	if err != nil {
		return pubkeyauth.Challenge{}, err
	}
	return ch, nil
}

func (s *Store) consumeChallengeWith(ctx context.Context, exec queryExec, keyID, expectedFingerprint, challenge string, now time.Time) (pubkeyauth.Challenge, error) {
	d := s.Dialect.Effective()
	// Lock and validate key state FIRST (strict keys -> challenges lock order
	// matching RotateKey/RevokeKeyWithReason) so concurrent revoke or rotation
	// linearizes cleanly before challenge consumption.
	var (
		updKey string
		args   []any
	)
	if expectedFingerprint != "" {
		updKey = fmt.Sprintf(
			"UPDATE %s SET last_used_at = %s WHERE id = %s AND revoked = %s AND fingerprint = %s",
			s.keysTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		args = []any{dbport.TimestampParam(d, now), keyID, boolParam(d, false), expectedFingerprint}
	} else {
		updKey = fmt.Sprintf(
			"UPDATE %s SET last_used_at = %s WHERE id = %s AND revoked = %s",
			s.keysTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		args = []any{dbport.TimestampParam(d, now), keyID, boolParam(d, false)}
	}
	keyUpdated, err := exec.exec(ctx, updKey, args...)
	if err != nil {
		return pubkeyauth.Challenge{}, err
	}
	if keyUpdated != 1 {
		cur, err := s.getKeyWith(ctx, exec, keyID)
		if err != nil {
			return pubkeyauth.Challenge{}, err
		}
		if cur.Revoked {
			return pubkeyauth.Challenge{}, pubkeyauth.ErrRevoked
		}
		if expectedFingerprint != "" && cur.Fingerprint != expectedFingerprint {
			return pubkeyauth.Challenge{}, pubkeyauth.ErrInvalidSig
		}
		// Under MySQL clientFoundRows=false, an UPDATE whose last_used_at matches
		// the stored value reports 0 affected rows while still holding the InnoDB
		// row lock; cur was verified active and fingerprint-matched above.
	}

	selSQL := fmt.Sprintf(
		"SELECT expires_at, used FROM %s WHERE key_id = %s AND nonce = %s",
		s.challengesTable(), d.Placeholder(1), d.Placeholder(2),
	)
	var (
		expRaw  any
		usedRaw any
	)
	if err := exec.queryRow(ctx, selSQL, keyID, challenge).Scan(&expRaw, &usedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return pubkeyauth.Challenge{}, pubkeyauth.ErrNotFound
		}
		return pubkeyauth.Challenge{}, err
	}
	exp, err := dbport.ParseTimestamp(expRaw)
	if err != nil {
		return pubkeyauth.Challenge{}, err
	}
	used, err := dbport.ParseBool(usedRaw)
	if err != nil {
		return pubkeyauth.Challenge{}, err
	}
	if used {
		return pubkeyauth.Challenge{}, pubkeyauth.ErrReplayDetected
	}
	if !exp.After(now) {
		return pubkeyauth.Challenge{}, pubkeyauth.ErrExpired
	}
	updSQL := fmt.Sprintf(
		"UPDATE %s SET used = %s WHERE key_id = %s AND nonce = %s AND used = %s",
		s.challengesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	n, err := exec.exec(ctx, updSQL, boolParam(d, true), keyID, challenge, boolParam(d, false))
	if err != nil {
		return pubkeyauth.Challenge{}, err
	}
	if n != 1 {
		return pubkeyauth.Challenge{}, pubkeyauth.ErrReplayDetected
	}
	return pubkeyauth.Challenge{
		KeyID:     keyID,
		Challenge: challenge,
		ExpiresAt: exp,
		Used:      true,
	}, nil
}

func (s *Store) RecordRotationProof(ctx context.Context, keyID, proofID string, expiresAt time.Time) (bool, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return false, err
	}
	d := s.Dialect.Effective()
	cols := []string{"key_id", "nonce", "expires_at", "used"}
	q := d.InsertIgnoreSQL(s.challengesTable(), cols)
	n, err := exec.exec(ctx, q, keyID, proofID, dbport.TimestampParam(d, expiresAt), boolParam(d, true))
	if err != nil {
		if dbport.IsUniqueViolation(err) {
			return false, nil
		}
		return false, err
	}
	return n == 1, nil
}

func (s *Store) PruneExpiredChallenges(ctx context.Context, now time.Time) (int64, error) {
	exec, _, err := s.resolveExec(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE expires_at <= %s", s.challengesTable(), d.Placeholder(1))
	return exec.exec(ctx, q, dbport.TimestampParam(d, now))
}

var (
	_ pubkeyauth.Store                 = (*Store)(nil)
	_ pubkeyauth.CheckedChallengeStore = (*Store)(nil)
)
