// Package database implements a legacy persistent modules/deviceauth.Store
// across PostgreSQL, MySQL, and SQLite.
//
// Deprecated: As of v0.6.0, modules/deviceauth/database is deprecated and
// scheduled for removal in v1.0.0. Use
// github.com/pangolin-framework/pangolin/modules/pubkeyauth/database instead.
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

	"github.com/pangolin-framework/pangolin/modules/deviceauth"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the deviceauth SQL migrations for engine.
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

// Store persists legacy device registrations, devices, challenges, and request nonces.
//
// Deprecated: Use github.com/pangolin-framework/pangolin/modules/pubkeyauth/database.Store instead.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore validates db and constructs a legacy persistent deviceauth Store.
//
// Deprecated: Use github.com/pangolin-framework/pangolin/modules/pubkeyauth/database.NewStore instead.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", deviceauth.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) regTable() string {
	return s.Dialect.Effective().Table("pangolin_deviceauth", "registrations")
}
func (s *Store) devTable() string {
	return s.Dialect.Effective().Table("pangolin_deviceauth", "devices")
}
func (s *Store) chTable() string {
	return s.Dialect.Effective().Table("pangolin_deviceauth", "challenges")
}
func (s *Store) nonceTable() string {
	return s.Dialect.Effective().Table("pangolin_deviceauth", "request_nonces")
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

func (s *Store) CreateRegistration(ctx context.Context, reg deviceauth.Registration) error {
	d := s.Dialect.Effective()
	codeHash := reg.ConfirmCodeHash
	if codeHash == "" && reg.ConfirmCode != "" {
		codeHash = deviceauth.HashConfirmCode(reg.ConfirmCode)
	}
	q := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, device_name, public_key_b64, fingerprint, confirm_code, confirm_code_hash, failed_attempts, approval_url, status, device_id, expires_at, created_at) VALUES(%s)",
		s.regTable(), d.Placeholders(1, 13),
	)
	_, err := s.DB.ExecContext(ctx, q,
		reg.ID, reg.TenantID, reg.DeviceName,
		base64.RawStdEncoding.EncodeToString(reg.PublicKey),
		reg.Fingerprint, "", codeHash, reg.FailedAttempts, reg.ApprovalURL, reg.Status, reg.DeviceID,
		dbport.TimestampParam(d, reg.ExpiresAt), dbport.TimestampParam(d, reg.CreatedAt),
	)
	return err
}

func (s *Store) GetRegistration(ctx context.Context, id string) (deviceauth.Registration, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, device_name, public_key_b64, fingerprint, confirm_code, confirm_code_hash, failed_attempts, approval_url, status, device_id, expires_at, created_at FROM %s WHERE id = %s",
		s.regTable(), d.Placeholder(1),
	)
	var (
		reg                deviceauth.Registration
		pubB64             string
		legacyCode         string
		expRaw, createdRaw any
	)
	if err := s.DB.QueryRowContext(ctx, q, id).Scan(
		&reg.ID, &reg.TenantID, &reg.DeviceName, &pubB64, &reg.Fingerprint,
		&legacyCode, &reg.ConfirmCodeHash, &reg.FailedAttempts, &reg.ApprovalURL, &reg.Status, &reg.DeviceID, &expRaw, &createdRaw,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return deviceauth.Registration{}, deviceauth.ErrNotFound
		}
		return deviceauth.Registration{}, err
	}
	if reg.ConfirmCodeHash == "" && legacyCode != "" {
		reg.ConfirmCodeHash = deviceauth.HashConfirmCode(legacyCode)
	}
	reg.ConfirmCode = ""
	pub, err := base64.RawStdEncoding.DecodeString(pubB64)
	if err != nil {
		return deviceauth.Registration{}, err
	}
	exp, err := dbport.ParseTimestamp(expRaw)
	if err != nil {
		return deviceauth.Registration{}, err
	}
	created, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return deviceauth.Registration{}, err
	}
	reg.PublicKey = pub
	reg.ExpiresAt = exp
	reg.CreatedAt = created
	return reg, nil
}

func (s *Store) ApproveRegistration(ctx context.Context, regID string, dev deviceauth.Device) error {
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure deviceauth atomic registration approval and device creation
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	updReg := fmt.Sprintf(
		"UPDATE %s SET status = 'approved', device_id = %s WHERE id = %s AND status = 'pending'",
		s.regTable(), d.Placeholder(1), d.Placeholder(2),
	)
	res, err := tx.ExecContext(ctx, updReg, dev.ID, regID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return deviceauth.ErrInvalid
	}
	insDev := fmt.Sprintf(
		"INSERT INTO %s(id, tenant_id, scope_kind, scope_id, owner_kind, owner_id, name, public_key_b64, fingerprint, revoked, created_at, updated_at) VALUES(%s)",
		s.devTable(), d.Placeholders(1, 12),
	)
	if _, err := tx.ExecContext(ctx, insDev,
		dev.ID, dev.Scope.TenantID, dev.Scope.Kind, dev.Scope.ID,
		dev.Owner.Kind, dev.Owner.ID, dev.Name,
		base64.RawStdEncoding.EncodeToString(dev.PublicKey),
		dev.Fingerprint, boolParam(d, dev.Revoked),
		dbport.TimestampParam(d, dev.CreatedAt), dbport.TimestampParam(d, dev.UpdatedAt),
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) RejectRegistration(ctx context.Context, regID string) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("UPDATE %s SET status = 'rejected' WHERE id = %s AND status = 'pending'", s.regTable(), d.Placeholder(1))
	_, err := s.DB.ExecContext(ctx, q, regID)
	return err
}

// RecordFailedConfirmAttempt atomically increments failed_attempts and auto-rejects
// the pending registration once failed_attempts reaches maxAttempts.
// NOTE: status is assigned BEFORE failed_attempts so MySQL's left-to-right SET
// evaluation matches PostgreSQL and SQLite semantics identically.
func (s *Store) RecordFailedConfirmAttempt(ctx context.Context, regID string, maxAttempts int) error {
	d := s.Dialect.Effective()
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	q := fmt.Sprintf(
		"UPDATE %s SET status = CASE WHEN failed_attempts + 1 >= %s THEN 'rejected' ELSE status END, failed_attempts = failed_attempts + 1 WHERE id = %s AND status = 'pending'",
		s.regTable(), d.Placeholder(1), d.Placeholder(2),
	)
	_, err := s.DB.ExecContext(ctx, q, maxAttempts, regID)
	return err
}

const devCols = "id, tenant_id, scope_kind, scope_id, owner_kind, owner_id, name, public_key_b64, fingerprint, revoked, created_at, updated_at"

func scanDevice(scanner interface{ Scan(...any) error }) (deviceauth.Device, error) {
	var (
		dev                    deviceauth.Device
		tid, sk, sid, ok, oid  string
		pubB64                 string
		revRaw                 any
		createdRaw, updatedRaw any
	)
	if err := scanner.Scan(&dev.ID, &tid, &sk, &sid, &ok, &oid, &dev.Name, &pubB64, &dev.Fingerprint, &revRaw, &createdRaw, &updatedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return deviceauth.Device{}, deviceauth.ErrNotFound
		}
		return deviceauth.Device{}, err
	}
	pub, err := base64.RawStdEncoding.DecodeString(pubB64)
	if err != nil {
		return deviceauth.Device{}, err
	}
	rev, err := dbport.ParseBool(revRaw)
	if err != nil {
		return deviceauth.Device{}, err
	}
	created, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return deviceauth.Device{}, err
	}
	updated, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return deviceauth.Device{}, err
	}
	dev.Scope = scope.ScopeRef{TenantID: tid, Kind: sk, ID: sid}
	dev.Owner = scope.PrincipalRef{Kind: ok, ID: oid}
	dev.PublicKey = pub
	dev.Revoked = rev
	dev.CreatedAt = created
	dev.UpdatedAt = updated
	return dev, nil
}

func (s *Store) GetDevice(ctx context.Context, deviceID string) (deviceauth.Device, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE id = %s", devCols, s.devTable(), d.Placeholder(1))
	return scanDevice(s.DB.QueryRowContext(ctx, q, deviceID))
}

func (s *Store) ListDevices(ctx context.Context, target scope.ScopeRef, owner scope.PrincipalRef) ([]deviceauth.Device, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND owner_kind = %s AND owner_id = %s ORDER BY created_at DESC",
		devCols, s.devTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := s.DB.QueryContext(ctx, q, target.TenantID, target.Kind, target.ID, owner.Kind, owner.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []deviceauth.Device
	for rows.Next() {
		dev, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, dev)
	}
	return out, rows.Err()
}

func (s *Store) RotateDeviceKey(ctx context.Context, deviceID, expectedFingerprint string, newPub []byte, newFingerprint string, now time.Time) (deviceauth.Device, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET public_key_b64 = %s, fingerprint = %s, updated_at = %s WHERE id = %s AND fingerprint = %s AND revoked = %s",
		s.devTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := s.DB.ExecContext(ctx, q, base64.RawStdEncoding.EncodeToString(newPub), newFingerprint, dbport.TimestampParam(d, now), deviceID, expectedFingerprint, boolParam(d, false))
	if err != nil {
		return deviceauth.Device{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		cur, err := s.GetDevice(ctx, deviceID)
		if err != nil {
			return deviceauth.Device{}, err
		}
		if cur.Revoked {
			return deviceauth.Device{}, deviceauth.ErrRevoked
		}
		return deviceauth.Device{}, deviceauth.ErrConflict
	}
	return s.GetDevice(ctx, deviceID)
}

func (s *Store) RevokeDevice(ctx context.Context, target scope.ScopeRef, deviceID string, now time.Time) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET revoked = %s, updated_at = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.devTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	res, err := s.DB.ExecContext(ctx, q, boolParam(d, true), dbport.TimestampParam(d, now), deviceID, target.TenantID, target.Kind, target.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		dev, err := s.GetDevice(ctx, deviceID)
		if err != nil {
			return err
		}
		if dev.Scope != target {
			return deviceauth.ErrNotFound
		}
	}
	return nil
}

func (s *Store) CreateChallenge(ctx context.Context, ch deviceauth.Challenge) error {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s(id, device_id, nonce, expires_at, used) VALUES(%s)",
		s.chTable(), d.Placeholders(1, 5),
	)
	_, err := s.DB.ExecContext(ctx, q, ch.ID, ch.DeviceID, ch.Nonce, dbport.TimestampParam(d, ch.ExpiresAt), boolParam(d, false))
	return err
}

func (s *Store) ConsumeChallenge(ctx context.Context, challengeID string, now time.Time) (deviceauth.Challenge, error) {
	d := s.Dialect.Effective()
	//archguard:allow-raw-sql reason=infrastructure deviceauth atomic single-use challenge consumption
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return deviceauth.Challenge{}, err
	}
	defer func() { _ = tx.Rollback() }()

	selSQL := fmt.Sprintf("SELECT id, device_id, nonce, expires_at, used FROM %s WHERE id = %s", s.chTable(), d.Placeholder(1))
	var (
		ch      deviceauth.Challenge
		expRaw  any
		usedRaw any
	)
	if err := tx.QueryRowContext(ctx, selSQL, challengeID).Scan(&ch.ID, &ch.DeviceID, &ch.Nonce, &expRaw, &usedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return deviceauth.Challenge{}, deviceauth.ErrNotFound
		}
		return deviceauth.Challenge{}, err
	}
	exp, err := dbport.ParseTimestamp(expRaw)
	if err != nil {
		return deviceauth.Challenge{}, err
	}
	used, err := dbport.ParseBool(usedRaw)
	if err != nil {
		return deviceauth.Challenge{}, err
	}
	if used {
		return deviceauth.Challenge{}, deviceauth.ErrReplayDetected
	}
	if !exp.After(now) {
		return deviceauth.Challenge{}, deviceauth.ErrExpired
	}
	updSQL := fmt.Sprintf("UPDATE %s SET used = %s WHERE id = %s AND used = %s", s.chTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
	res, err := tx.ExecContext(ctx, updSQL, boolParam(d, true), challengeID, boolParam(d, false))
	if err != nil {
		return deviceauth.Challenge{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return deviceauth.Challenge{}, deviceauth.ErrReplayDetected
	}
	if err := tx.Commit(); err != nil {
		return deviceauth.Challenge{}, err
	}
	ch.ExpiresAt = exp
	ch.Used = true
	return ch, nil
}

func (s *Store) RecordRequestNonce(ctx context.Context, deviceID, nonce string, expiresAt time.Time) (bool, error) {
	d := s.Dialect.Effective()
	cols := []string{"device_id", "nonce", "expires_at"}
	q := d.InsertIgnoreSQL(s.nonceTable(), cols)
	res, err := s.DB.ExecContext(ctx, q, deviceID, nonce, dbport.TimestampParam(d, expiresAt))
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

func (s *Store) PruneExpiredNonces(ctx context.Context, now time.Time) (int64, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("DELETE FROM %s WHERE expires_at <= %s", s.nonceTable(), d.Placeholder(1))
	res, err := s.DB.ExecContext(ctx, q, dbport.TimestampParam(d, now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

var _ deviceauth.Store = (*Store)(nil)
