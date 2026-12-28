// Package database implements cross-database persistence for WebAuthn / Passkey
// credentials across PostgreSQL (FORCE RLS), MySQL 8.4, and SQLite (4970004).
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

	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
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

// MigrationsFor returns the WebAuthn SQL migrations for engine.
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

// Store implements webauthn.Store across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ webauthn.Store = (*Store)(nil)

// NewStore creates a Store bound to db and dialect.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, webauthn.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_identity", "webauthn_credentials")
}

func requireTenantScope(ctx context.Context, tenantID string) error {
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID == "" || b.Ref.TenantID != tenantID {
		return scope.ErrDenied
	}
	return nil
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

const selectCols = "tenant_id, id, account_id, credential_id, public_key_cose, algorithm, aaguid, name, sign_count, backup_eligible, backup_state, frozen, frozen_reason, transports_json, created_at, last_used_at, updated_at"

func (s *Store) InsertCredential(ctx context.Context, c webauthn.Credential) error {
	if err := requireTenantScope(ctx, c.TenantID); err != nil {
		return err
	}
	if err := uow.Check(ctx, true); err != nil {
		return err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	trans := c.Transports
	if trans == nil {
		trans = []string{}
	}
	transRaw, err := json.Marshal(trans)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	var lastUsed any
	if c.LastUsedAt != nil {
		lastUsed = dbport.TimestampParam(d, c.LastUsedAt.UTC())
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s)",
		s.table(), selectCols, d.Placeholders(1, 17),
	)
	_, err = ex.Exec(ctx, q,
		c.TenantID, c.ID, c.AccountID, c.CredentialID, c.PublicKeyCOSE, c.Algorithm,
		c.AAGUID, c.Name, int64(c.SignCount), c.BackupEligible, c.BackupState,
		c.Frozen, c.FrozenReason, string(transRaw),
		dbport.TimestampParam(d, c.CreatedAt.UTC()), lastUsed, dbport.TimestampParam(d, c.UpdatedAt.UTC()),
	)
	if dbport.IsUniqueViolation(err) {
		return webauthn.ErrConflict
	}
	return err
}

func (s *Store) GetCredentialByID(ctx context.Context, tenantID, id string) (webauthn.Credential, bool, error) {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return webauthn.Credential{}, false, err
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return webauthn.Credential{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND id = %s", selectCols, s.table(), d.Placeholder(1), d.Placeholder(2))
	return scanCred(qr(q, tenantID, id))
}

func (s *Store) GetCredentialByCredentialID(ctx context.Context, tenantID, credentialID string) (webauthn.Credential, bool, error) {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return webauthn.Credential{}, false, err
	}
	qr, _, err := s.readExec(ctx)
	if err != nil {
		return webauthn.Credential{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND credential_id = %s", selectCols, s.table(), d.Placeholder(1), d.Placeholder(2))
	return scanCred(qr(q, tenantID, credentialID))
}

func (s *Store) ListAccountCredentials(ctx context.Context, tenantID, accountID string) ([]webauthn.Credential, error) {
	if err := requireTenantScope(ctx, tenantID); err != nil {
		return nil, err
	}
	_, qfn, err := s.readExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND account_id = %s ORDER BY created_at ASC", selectCols, s.table(), d.Placeholder(1), d.Placeholder(2))
	rows, err := qfn(q, tenantID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []webauthn.Credential
	for rows.Next() {
		c, err := scanCredRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) UpdateCredentialUsage(ctx context.Context, tenantID, id string, expectedSignCount, newSignCount uint32, backupState bool, usedAt time.Time) error {
	if err := requireTenantScope(ctx, tenantID); err != nil {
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
	ts := dbport.TimestampParam(d, usedAt.UTC())
	q := fmt.Sprintf(
		"UPDATE %s SET sign_count = %s, backup_state = %s, last_used_at = %s, updated_at = %s WHERE tenant_id = %s AND id = %s AND frozen = %s AND sign_count = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	res, err := ex.Exec(ctx, q, int64(newSignCount), backupState, ts, ts, tenantID, id, false, int64(expectedSignCount))
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return webauthn.ErrConflict
	}
	return nil
}

func (s *Store) FreezeCredential(ctx context.Context, tenantID, id, reason string, at time.Time) error {
	if err := requireTenantScope(ctx, tenantID); err != nil {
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
		"UPDATE %s SET frozen = %s, frozen_reason = %s, updated_at = %s WHERE tenant_id = %s AND id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := ex.Exec(ctx, q, true, reason, dbport.TimestampParam(d, at.UTC()), tenantID, id)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return webauthn.ErrNotFound
	}
	return nil
}

func (s *Store) RenameCredential(ctx context.Context, tenantID, accountID, id, name string, at time.Time) error {
	if err := requireTenantScope(ctx, tenantID); err != nil {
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
		"UPDATE %s SET name = %s, updated_at = %s WHERE tenant_id = %s AND account_id = %s AND id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := ex.Exec(ctx, q, name, dbport.TimestampParam(d, at.UTC()), tenantID, accountID, id)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return webauthn.ErrNotFound
	}
	return nil
}

func (s *Store) UnfreezeCredential(ctx context.Context, tenantID, id string, at time.Time) error {
	if err := requireTenantScope(ctx, tenantID); err != nil {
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
		"UPDATE %s SET frozen = %s, frozen_reason = %s, updated_at = %s WHERE tenant_id = %s AND id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := ex.Exec(ctx, q, false, "", dbport.TimestampParam(d, at.UTC()), tenantID, id)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return webauthn.ErrNotFound
	}
	return nil
}

func (s *Store) DeleteCredential(ctx context.Context, tenantID, accountID, id string) error {
	if err := requireTenantScope(ctx, tenantID); err != nil {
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
		"DELETE FROM %s WHERE tenant_id = %s AND account_id = %s AND id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	res, err := ex.Exec(ctx, q, tenantID, accountID, id)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return webauthn.ErrNotFound
	}
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scanCredRow(s scanner) (webauthn.Credential, error) {
	var (
		c        webauthn.Credential
		sc       int64
		transRaw string
		crtRaw   any
		lastRaw  any
		updRaw   any
	)
	if err := s.Scan(
		&c.TenantID, &c.ID, &c.AccountID, &c.CredentialID, &c.PublicKeyCOSE, &c.Algorithm,
		&c.AAGUID, &c.Name, &sc, &c.BackupEligible, &c.BackupState,
		&c.Frozen, &c.FrozenReason, &transRaw, &crtRaw, &lastRaw, &updRaw,
	); err != nil {
		return webauthn.Credential{}, err
	}
	c.SignCount = uint32(sc)
	if transRaw != "" {
		_ = json.Unmarshal([]byte(transRaw), &c.Transports)
	}
	crt, err := dbport.ParseTimestamp(crtRaw)
	if err != nil {
		return webauthn.Credential{}, err
	}
	c.CreatedAt = crt
	if lastRaw != nil {
		lt, err := dbport.ParseTimestamp(lastRaw)
		if err != nil {
			return webauthn.Credential{}, err
		}
		c.LastUsedAt = &lt
	}
	upd, err := dbport.ParseTimestamp(updRaw)
	if err != nil {
		return webauthn.Credential{}, err
	}
	c.UpdatedAt = upd
	return c, nil
}

func scanCred(r dbport.Row) (webauthn.Credential, bool, error) {
	c, err := scanCredRow(r)
	if err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return webauthn.Credential{}, false, nil
		}
		return webauthn.Credential{}, false, err
	}
	return c, true, nil
}
