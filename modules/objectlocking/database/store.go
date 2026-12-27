// Package database implements dialect-neutral persistence for modules/objectlocking
// across PostgreSQL (FORCE RLS), MySQL 8.4 (utf8mb4_bin), and SQLite (4960005).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objectlocking"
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

// MigrationsFor returns the objectlocking SQL migrations for engine.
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

// Store implements objectlocking.Store across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ objectlocking.Store = (*Store)(nil)

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, objectlocking.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string { return s.Dialect.Effective().Table("pangolin_objectlocking", "locks") }

func (s *Store) Acquire(ctx context.Context, lock objectlocking.Lock, now time.Time) (bool, error) {
	if err := uow.Check(ctx, true); err != nil {
		return false, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return false, err
	}
	d := s.Dialect.Effective()
	nowP := dbport.TimestampParam(d, now.UTC())
	acqP := dbport.TimestampParam(d, lock.AcquiredAt.UTC())
	expP := dbport.TimestampParam(d, lock.ExpiresAt.UTC())
	tbl := s.table()

	// Single atomic upsert that takes over ONLY when no row exists or the existing lock expired.
	var q string
	switch d.Engine {
	case dbport.EngineMySQL:
		// MySQL evaluates assignments left to right. Update expires_at last
		// so every field tests the previous lease's expiry.
		q = fmt.Sprintf(
			"INSERT INTO %s (tenant_id, scope_kind, scope_id, object_type, object_id, token_hash, holder_principal_kind, holder_principal_id, acquired_at, expires_at, reason) VALUES (%s) "+
				"ON DUPLICATE KEY UPDATE "+
				"token_hash = IF(expires_at <= %s, VALUES(token_hash), token_hash), "+
				"holder_principal_kind = IF(expires_at <= %s, VALUES(holder_principal_kind), holder_principal_kind), "+
				"holder_principal_id = IF(expires_at <= %s, VALUES(holder_principal_id), holder_principal_id), "+
				"acquired_at = IF(expires_at <= %s, VALUES(acquired_at), acquired_at), "+
				"reason = IF(expires_at <= %s, VALUES(reason), reason), "+
				"expires_at = IF(expires_at <= %s, VALUES(expires_at), expires_at)",
			tbl, d.Placeholders(1, 11),
			d.Placeholder(12), d.Placeholder(13), d.Placeholder(14),
			d.Placeholder(15), d.Placeholder(16), d.Placeholder(17),
		)
		res, err := ex.Exec(ctx, q,
			lock.TenantID, lock.ScopeKind, lock.ScopeID, lock.ObjectType, lock.ObjectID,
			lock.TokenHash, lock.Holder.Kind, lock.Holder.ID, acqP, expP, lock.Reason,
			nowP, nowP, nowP, nowP, nowP, nowP,
		)
		if err != nil {
			return false, err
		}
		if res.RowsAffected == 0 {
			return false, nil
		}
		// Verify our token won (MySQL reports affected rows even on edge no-op updates).
		cur, found, err := s.Get(ctx, objectlocking.Target{ObjectType: lock.ObjectType, ObjectID: lock.ObjectID})
		return err == nil && found && cur.TokenHash == lock.TokenHash, err
	default:
		q = fmt.Sprintf(
			"INSERT INTO %s AS cur (tenant_id, scope_kind, scope_id, object_type, object_id, token_hash, holder_principal_kind, holder_principal_id, acquired_at, expires_at, reason) VALUES (%s) "+
				"ON CONFLICT (tenant_id, scope_kind, scope_id, object_type, object_id) DO UPDATE SET "+
				"token_hash = EXCLUDED.token_hash, holder_principal_kind = EXCLUDED.holder_principal_kind, "+
				"holder_principal_id = EXCLUDED.holder_principal_id, acquired_at = EXCLUDED.acquired_at, "+
				"expires_at = EXCLUDED.expires_at, reason = EXCLUDED.reason "+
				"WHERE cur.expires_at <= %s",
			tbl, d.Placeholders(1, 11), d.Placeholder(12),
		)
		res, err := ex.Exec(ctx, q,
			lock.TenantID, lock.ScopeKind, lock.ScopeID, lock.ObjectType, lock.ObjectID,
			lock.TokenHash, lock.Holder.Kind, lock.Holder.ID, acqP, expP, lock.Reason,
			nowP,
		)
		if err != nil {
			return false, err
		}
		return res.RowsAffected == 1, nil
	}
}

func (s *Store) Get(ctx context.Context, target objectlocking.Target) (objectlocking.Lock, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return objectlocking.Lock{}, false, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id, scope_kind, scope_id, object_type, object_id, token_hash, holder_principal_kind, holder_principal_id, acquired_at, expires_at, reason FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	args := []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, target.ObjectType, target.ObjectID}
	if ex, err := dbport.Current(ctx); err == nil {
		return scanLock(ex.QueryRow(ctx, q, args...))
	} else if !errors.Is(err, uow.ErrRequired) {
		return objectlocking.Lock{}, false, err
	}
	if d.Engine != dbport.EnginePostgres {
		return scanLock(s.DB.QueryRowContext(ctx, q, args...))
	}

	// FORCE RLS hides a live lock on an unscoped connection. Keep the
	// trusted binding and lookup on one connection and local to this read.
	//archguard:allow-raw-sql reason=infrastructure object lock standalone read transaction setting PostgreSQL FORCE RLS scope outside business UOW
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return objectlocking.Lock{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`SELECT set_config('app.tenant_id',$1,true), set_config('app.scope_kind',$2,true), set_config('app.scope_id',$3,true)`,
		b.Ref.TenantID, b.Ref.Kind, b.Ref.ID); err != nil {
		return objectlocking.Lock{}, false, err
	}
	lock, found, err := scanLock(tx.QueryRowContext(ctx, q, args...))
	if err != nil {
		return objectlocking.Lock{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return objectlocking.Lock{}, false, err
	}
	return lock, found, nil
}

func scanLock(row dbport.Row) (objectlocking.Lock, bool, error) {
	var l objectlocking.Lock
	var rawAcq, rawExp any
	if err := row.Scan(&l.TenantID, &l.ScopeKind, &l.ScopeID, &l.ObjectType, &l.ObjectID, &l.TokenHash, &l.Holder.Kind, &l.Holder.ID, &rawAcq, &rawExp, &l.Reason); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return objectlocking.Lock{}, false, nil
		}
		return objectlocking.Lock{}, false, err
	}
	var err error
	l.AcquiredAt, err = dbport.ParseTimestamp(rawAcq)
	if err != nil {
		return objectlocking.Lock{}, false, err
	}
	l.ExpiresAt, err = dbport.ParseTimestamp(rawExp)
	if err != nil {
		return objectlocking.Lock{}, false, err
	}
	return l, true, nil
}

func (s *Store) Refresh(ctx context.Context, target objectlocking.Target, tokenHash string, now, expiresAt time.Time) (objectlocking.Lock, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return objectlocking.Lock{}, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return objectlocking.Lock{}, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return objectlocking.Lock{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET expires_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s AND token_hash = %s AND expires_at > %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
	)
	res, err := ex.Exec(ctx, q, dbport.TimestampParam(d, expiresAt.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, target.ObjectType, target.ObjectID, tokenHash, dbport.TimestampParam(d, now.UTC()))
	if err != nil {
		return objectlocking.Lock{}, err
	}
	if res.RowsAffected == 0 {
		return objectlocking.Lock{}, objectlocking.ErrLocked
	}
	l, found, err := s.Get(ctx, target)
	if err != nil {
		return objectlocking.Lock{}, err
	}
	if !found {
		return objectlocking.Lock{}, objectlocking.ErrNotFound
	}
	return l, nil
}

func (s *Store) Release(ctx context.Context, target objectlocking.Target, tokenHash string) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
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
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s AND token_hash = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	_, err = ex.Exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, target.ObjectType, target.ObjectID, tokenHash)
	return err
}

func (s *Store) ForceBreak(ctx context.Context, target objectlocking.Target) (objectlocking.Lock, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return objectlocking.Lock{}, false, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return objectlocking.Lock{}, false, err
	}
	l, found, err := s.Get(ctx, target)
	if err != nil || !found {
		return objectlocking.Lock{}, found, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return objectlocking.Lock{}, false, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND object_type = %s AND object_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	res, err := ex.Exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, target.ObjectType, target.ObjectID)
	if err != nil {
		return objectlocking.Lock{}, false, err
	}
	return l, res.RowsAffected > 0, nil
}
