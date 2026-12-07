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
// single-use challenges across PostgreSQL, MySQL 8.4, and SQLite.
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
		"INSERT INTO %s(id, tenant_id, scope_kind, scope_id, owner_kind, owner_id, hostname, label, public_key_b64, fingerprint, registered_from, registered_from_trusted, revoked, last_used_at, created_at, updated_at) VALUES(%s)",
		table, d.Placeholders(1, 16),
	)
}

func insertKeyArgs(d dbport.Dialect, k pubkeyauth.Key) []any {
	var lastUsed any
	if k.LastUsedAt != nil {
		lastUsed = dbport.TimestampParam(d, k.LastUsedAt.UTC())
	}
	return []any{
		k.ID, k.Scope.TenantID, k.Scope.Kind, k.Scope.ID,
		k.Owner.Kind, k.Owner.ID, k.Hostname, k.Label,
		base64.RawStdEncoding.EncodeToString(k.PublicKey),
		k.Fingerprint, k.RegisteredFrom, boolParam(d, k.RegisteredFromTrusted),
		boolParam(d, k.Revoked), lastUsed,
		dbport.TimestampParam(d, k.CreatedAt), dbport.TimestampParam(d, k.UpdatedAt),
	}
}

func (s *Store) CreateEnrollment(ctx context.Context, e pubkeyauth.Enrollment) error {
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
	_, err := s.DB.ExecContext(ctx, q,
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
	if err := s.DB.QueryRowContext(ctx, q, handle).Scan(
		&e.Handle, &e.TenantID, &pubB64, &e.Fingerprint, &e.Hostname, &e.Label,
		&e.RegisteredFrom, &trustedRaw, &e.LoginURL, &e.Status,
		&e.ConfirmCodeHash, &e.FailedAttempts,
		&sk, &sid, &ok, &oid, &e.ApprovedLabel, &e.KeyID, &expRaw, &createdRaw,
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
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure pubkeyauth atomic immediate enrollment approval and key creation
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	upd := fmt.Sprintf(
		"UPDATE %s SET status = 'approved', key_id = %s, approved_scope_kind = %s, approved_scope_id = %s, approved_owner_kind = %s, approved_owner_id = %s, approved_label = %s WHERE handle = %s AND status = 'pending'",
		s.enrollTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	res, err := tx.ExecContext(ctx, upd, key.ID, key.Scope.Kind, key.Scope.ID, key.Owner.Kind, key.Owner.ID, key.Label, handle)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return pubkeyauth.ErrInvalid
	}
	if _, err := tx.ExecContext(ctx, insertKeySQL(d, s.keysTable()), insertKeyArgs(d, key)...); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MarkEnrollmentAwaitingConfirmation(
	ctx context.Context,
	handle string,
	approvedScope scope.ScopeRef,
	approvedOwner scope.PrincipalRef,
	approvedLabel, confirmCodeHash string,
	expiresAt time.Time,
) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET status = 'awaiting_confirmation', confirm_code_hash = %s, approved_scope_kind = %s, approved_scope_id = %s, approved_owner_kind = %s, approved_owner_id = %s, approved_label = %s, expires_at = %s WHERE handle = %s AND status = 'pending'",
		s.enrollTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	res, err := s.DB.ExecContext(ctx, q,
		confirmCodeHash, approvedScope.Kind, approvedScope.ID,
		approvedOwner.Kind, approvedOwner.ID, approvedLabel,
		dbport.TimestampParam(d, expiresAt), handle,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return pubkeyauth.ErrInvalid
	}
	return nil
}

func (s *Store) CompleteEnrollmentConfirmation(ctx context.Context, handle string, key pubkeyauth.Key) error {
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure pubkeyauth atomic confirmation completion and key creation
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	upd := fmt.Sprintf(
		"UPDATE %s SET status = 'approved', key_id = %s WHERE handle = %s AND status = 'awaiting_confirmation'",
		s.enrollTable(), d.Placeholder(1), d.Placeholder(2),
	)
	res, err := tx.ExecContext(ctx, upd, key.ID, handle)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return pubkeyauth.ErrInvalid
	}
	if _, err := tx.ExecContext(ctx, insertKeySQL(d, s.keysTable()), insertKeyArgs(d, key)...); err != nil {
		return err
	}
	return tx.Commit()
}

// RecordFailedConfirmAttempt atomically increments failed_attempts, transitions
// to 'rejected' when maxAttempts is reached, and returns remaining attempts.
// NOTE: status is assigned BEFORE failed_attempts so MySQL's left-to-right SET
// evaluation matches PostgreSQL and SQLite semantics identically.
func (s *Store) RecordFailedConfirmAttempt(ctx context.Context, handle string, maxAttempts int) (int, error) {
	d := s.Dialect.Effective()
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	//archguard:allow-raw-sql reason=infrastructure pubkeyauth atomic failed confirmation attempt accounting
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	upd := fmt.Sprintf(
		"UPDATE %s SET status = CASE WHEN failed_attempts + 1 >= %s THEN 'rejected' ELSE status END, failed_attempts = failed_attempts + 1 WHERE handle = %s AND status = 'awaiting_confirmation'",
		s.enrollTable(), d.Placeholder(1), d.Placeholder(2),
	)
	res, err := tx.ExecContext(ctx, upd, maxAttempts, handle)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, pubkeyauth.ErrInvalid
	}
	sel := fmt.Sprintf("SELECT failed_attempts FROM %s WHERE handle = %s", s.enrollTable(), d.Placeholder(1))
	var failed int
	if err := tx.QueryRowContext(ctx, sel, handle).Scan(&failed); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	left := maxAttempts - failed
	if left < 0 {
		left = 0
	}
	return left, nil
}

func (s *Store) RejectEnrollment(ctx context.Context, handle string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET status = 'rejected' WHERE handle = %s AND status IN ('pending', 'awaiting_confirmation')",
		s.enrollTable(), d.Placeholder(1),
	)
	res, err := s.DB.ExecContext(ctx, q, handle)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return pubkeyauth.ErrInvalid
	}
	return nil
}

const keyCols = "id, tenant_id, scope_kind, scope_id, owner_kind, owner_id, hostname, label, public_key_b64, fingerprint, registered_from, registered_from_trusted, revoked, last_used_at, created_at, updated_at"

func scanKey(scanner interface{ Scan(...any) error }) (pubkeyauth.Key, error) {
	var (
		k                      pubkeyauth.Key
		tid, sk, sid, ok, oid  string
		pubB64                 string
		trustedRaw, revRaw     any
		lastUsedRaw            any
		createdRaw, updatedRaw any
	)
	if err := scanner.Scan(
		&k.ID, &tid, &sk, &sid, &ok, &oid, &k.Hostname, &k.Label,
		&pubB64, &k.Fingerprint, &k.RegisteredFrom, &trustedRaw,
		&revRaw, &lastUsedRaw, &createdRaw, &updatedRaw,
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
	d := s.Dialect.Effective()
	_, err := s.DB.ExecContext(ctx, insertKeySQL(d, s.keysTable()), insertKeyArgs(d, key)...)
	return err
}

func (s *Store) GetKey(ctx context.Context, keyID string) (pubkeyauth.Key, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE id = %s", keyCols, s.keysTable(), d.Placeholder(1))
	return scanKey(s.DB.QueryRowContext(ctx, q, keyID))
}

func (s *Store) ListKeys(ctx context.Context, target scope.ScopeRef, owner scope.PrincipalRef) ([]pubkeyauth.Key, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND owner_kind = %s AND owner_id = %s ORDER BY created_at DESC",
		keyCols, s.keysTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := s.DB.QueryContext(ctx, q, target.TenantID, target.Kind, target.ID, owner.Kind, owner.ID)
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
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET public_key_b64 = %s, fingerprint = %s, updated_at = %s WHERE id = %s AND fingerprint = %s AND revoked = %s",
		s.keysTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := s.DB.ExecContext(ctx, q,
		base64.RawStdEncoding.EncodeToString(newPub), newFingerprint,
		dbport.TimestampParam(d, now), keyID, expectedFingerprint, boolParam(d, false),
	)
	if err != nil {
		return pubkeyauth.Key{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		cur, err := s.GetKey(ctx, keyID)
		if err != nil {
			return pubkeyauth.Key{}, err
		}
		if cur.Revoked {
			return pubkeyauth.Key{}, pubkeyauth.ErrRevoked
		}
		return pubkeyauth.Key{}, pubkeyauth.ErrConflict
	}
	return s.GetKey(ctx, keyID)
}

func (s *Store) RevokeKey(ctx context.Context, target scope.ScopeRef, keyID string, now time.Time) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s, updated_at = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.keysTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := s.DB.ExecContext(ctx, q, boolParam(d, true), dbport.TimestampParam(d, now), keyID, target.TenantID, target.Kind, target.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		k, err := s.GetKey(ctx, keyID)
		if err != nil {
			return err
		}
		if k.Scope != target {
			return pubkeyauth.ErrNotFound
		}
	}
	return nil
}

func (s *Store) CreateChallenge(ctx context.Context, ch pubkeyauth.Challenge) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(key_id, nonce, expires_at, used) VALUES(%s)",
		s.challengesTable(), d.Placeholders(1, 4),
	)
	_, err := s.DB.ExecContext(ctx, q, ch.KeyID, ch.Challenge, dbport.TimestampParam(d, ch.ExpiresAt), boolParam(d, false))
	return err
}

func (s *Store) ConsumeChallenge(ctx context.Context, keyID, challenge string, now time.Time) (pubkeyauth.Challenge, error) {
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure pubkeyauth atomic single-use challenge consumption
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return pubkeyauth.Challenge{}, err
	}
	defer func() { _ = tx.Rollback() }()

	selSQL := fmt.Sprintf(
		"SELECT expires_at, used FROM %s WHERE key_id = %s AND nonce = %s",
		s.challengesTable(), d.Placeholder(1), d.Placeholder(2),
	)
	var (
		expRaw  any
		usedRaw any
	)
	if err := tx.QueryRowContext(ctx, selSQL, keyID, challenge).Scan(&expRaw, &usedRaw); err != nil {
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
	res, err := tx.ExecContext(ctx, updSQL, boolParam(d, true), keyID, challenge, boolParam(d, false))
	if err != nil {
		return pubkeyauth.Challenge{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return pubkeyauth.Challenge{}, pubkeyauth.ErrReplayDetected
	}
	updKey := fmt.Sprintf(
		"UPDATE %s SET last_used_at = %s WHERE id = %s",
		s.keysTable(), d.Placeholder(1), d.Placeholder(2),
	)
	if _, err := tx.ExecContext(ctx, updKey, dbport.TimestampParam(d, now), keyID); err != nil {
		return pubkeyauth.Challenge{}, err
	}
	if err := tx.Commit(); err != nil {
		return pubkeyauth.Challenge{}, err
	}
	return pubkeyauth.Challenge{
		KeyID:     keyID,
		Challenge: challenge,
		ExpiresAt: exp,
		Used:      true,
	}, nil
}

func (s *Store) RecordRotationProof(ctx context.Context, keyID, proofID string, expiresAt time.Time) (bool, error) {
	d := s.Dialect.Effective()
	cols := []string{"key_id", "nonce", "expires_at", "used"}
	q := d.InsertIgnoreSQL(s.challengesTable(), cols)
	res, err := s.DB.ExecContext(ctx, q, keyID, proofID, dbport.TimestampParam(d, expiresAt), boolParam(d, true))
	if err != nil {
		if dbport.IsUniqueViolation(err) {
			return false, nil
		}
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *Store) PruneExpiredChallenges(ctx context.Context, now time.Time) (int64, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE expires_at <= %s", s.challengesTable(), d.Placeholder(1))
	res, err := s.DB.ExecContext(ctx, q, dbport.TimestampParam(d, now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

var _ pubkeyauth.Store = (*Store)(nil)
