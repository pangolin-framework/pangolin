// Package database implements a cross-database persistent blob.MetadataStore
// across PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite (migration 4700003_blob.sql).
package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"strings"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/security/scope"
)

//go:embed migrations_postgres/*.sql
var migrationsPostgres embed.FS

//go:embed migrations_mysql/*.sql
var migrationsMySQL embed.FS

//go:embed migrations_sqlite/*.sql
var migrationsSQLite embed.FS

// MigrationsFor returns the blob SQL migrations for engine.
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

// Store persists blob metadata and usage statistics across PostgreSQL, MySQL 8.4,
// and SQLite. When called inside an active UOW, operations automatically
// participate in the UOW transaction via database.Current(ctx), falling back to
// DB only when no UOW is active (uow.ErrRequired).
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	RLSMode dbport.RLSMode
}

func (s *Store) effectiveRLSMode() dbport.RLSMode {
	if s.RLSMode != "" {
		return s.RLSMode.Effective()
	}
	return s.Dialect.EffectiveRLSMode()
}

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", blob.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) table() string       { return s.Dialect.Effective().Table("pangolin_blob", "objects") }
func (s *Store) quotasTable() string { return s.Dialect.Effective().Table("pangolin_blob", "quotas") }

// tsParam normalizes timestamps to the target SQL column precision so equality
// guards (such as FinalizeOrphan's observedFence check) always match persisted
// values on PostgreSQL timestamptz and MySQL DATETIME(6).
func tsParam(d dbport.Dialect, t time.Time) any {
	eff := d.Effective()
	if eff.Engine == dbport.EnginePostgres || eff.Engine == dbport.EngineMySQL {
		return dbport.TimestampParam(eff, t.UTC().Truncate(time.Microsecond))
	}
	return dbport.TimestampParam(eff, t.UTC())
}

type sqlRunner interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (dbport.Rows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowRunner struct{ e dbport.Executor }

func (r uowRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.e.Exec(ctx, q, args...)
	return res.RowsAffected, err
}
func (r uowRunner) query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	return r.e.Query(ctx, q, args...)
}
func (r uowRunner) queryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return r.e.QueryRow(ctx, q, args...)
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type sqlDBLike interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type dbRunner struct{ db sqlDBLike }

func (r dbRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
func (r dbRunner) query(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{rows}, nil
}
func (r dbRunner) queryRow(ctx context.Context, q string, args ...any) dbport.Row {
	return r.db.QueryRowContext(ctx, q, args...)
}

func (s *Store) runner(ctx context.Context) (sqlRunner, error) {
	ex, err := dbport.Current(ctx)
	if err == nil && ex != nil {
		return uowRunner{e: ex}, nil
	}
	if err != nil && !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	return dbRunner{db: s.DB}, nil
}

func applyPostgresRLSScope(ctx context.Context, tx *sql.Tx) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil
	}
	_, err := tx.ExecContext(
		ctx,
		`SELECT set_config('pangolin.tenant_id',$1,true),set_config('app.tenant_id',$1,true),set_config('app.scope_kind',$2,true),set_config('app.scope_id',$3,true)`,
		b.Ref.TenantID, b.Ref.Kind, b.Ref.ID,
	)
	return err
}

func (s *Store) withReadTx(ctx context.Context, fn func(r sqlRunner) error) error {
	ex, err := dbport.Current(ctx)
	if err == nil && ex != nil {
		return fn(uowRunner{e: ex})
	}
	if err != nil && !errors.Is(err, uow.ErrRequired) {
		return err
	}
	if s.Dialect.Effective().Engine == dbport.EnginePostgres && s.effectiveRLSMode() == dbport.RLSEnforced {
		if _, ok := scope.Current(ctx); ok {
			//archguard:allow-raw-sql reason=infrastructure blob store standalone read transaction setting PostgreSQL FORCE RLS scope outside business UOW
			tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			if err := applyPostgresRLSScope(ctx, tx); err != nil {
				return err
			}
			if err := fn(dbRunner{db: tx}); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	return fn(dbRunner{db: s.DB})
}

func (s *Store) withWriteTx(ctx context.Context, fn func(r sqlRunner) error) error {
	ex, err := dbport.Current(ctx)
	if err == nil && ex != nil {
		if err := uow.Check(ctx, true); err != nil {
			return err
		}
		return fn(uowRunner{e: ex})
	}
	if err != nil && !errors.Is(err, uow.ErrRequired) {
		return err
	}
	if s.Dialect.Effective().Engine == dbport.EngineSQLite {
		conn, err := s.DB.Conn(ctx)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
			_ = conn.Close()
			return err
		}
		committed := false
		defer func() {
			if committed {
				return
			}
			if _, rbErr := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); rbErr != nil {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				return
			}
			_ = conn.Close()
		}()
		if err := fn(dbRunner{db: conn}); err != nil {
			return err
		}
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), "COMMIT"); err != nil {
			return err
		}
		committed = true
		return conn.Close()
	}
	//archguard:allow-raw-sql reason=infrastructure blob store atomic quota reservation and state transition outside business UOW
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if s.Dialect.Effective().Engine == dbport.EnginePostgres && s.effectiveRLSMode() == dbport.RLSEnforced {
		if err := applyPostgresRLSScope(ctx, tx); err != nil {
			return err
		}
	}
	if err := fn(dbRunner{db: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) lockQuotaRowWith(ctx context.Context, r sqlRunner, container, tenantID string) error {
	d := s.Dialect.Effective()
	// SQLite serializes write transactions at the database level and does not
	// support SELECT ... FOR UPDATE syntax. On PostgreSQL and MySQL, acquire the
	// quotas row lock BEFORE touching objects so every mutation follows a strict
	// quotas -> objects lock order without AB-BA deadlocks.
	if d.Engine == dbport.EngineSQLite {
		return nil
	}
	q := fmt.Sprintf(
		"SELECT reserved_bytes FROM %s WHERE container = %s AND tenant_id = %s FOR UPDATE",
		s.quotasTable(), d.Placeholder(1), d.Placeholder(2),
	)
	var reserved int64
	if err := r.queryRow(ctx, q, container, tenantID).Scan(&reserved); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

func (s *Store) reserveQuotaWith(ctx context.Context, r sqlRunner, container, tenantID string, sizeBytes, limitBytes int64) error {
	if sizeBytes < 0 {
		return blob.ErrInvalid
	}
	if limitBytes >= 0 && sizeBytes > limitBytes {
		return fmt.Errorf("%w: quota limit %d exceeded", blob.ErrQuotaExceeded, limitBytes)
	}
	d := s.Dialect.Effective()
	if sizeBytes == 0 {
		if limitBytes < 0 {
			return nil
		}
		q := fmt.Sprintf(
			"SELECT reserved_bytes FROM %s WHERE container = %s AND tenant_id = %s",
			s.quotasTable(), d.Placeholder(1), d.Placeholder(2),
		)
		if d.Engine != dbport.EngineSQLite {
			q += " FOR UPDATE"
		}
		var reserved int64
		if err := r.queryRow(ctx, q, container, tenantID).Scan(&reserved); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				reserved = 0
			} else {
				return err
			}
		}
		if reserved > limitBytes {
			return fmt.Errorf("%w: quota limit %d exceeded", blob.ErrQuotaExceeded, limitBytes)
		}
		return nil
	}
	initSQL := d.InsertIgnoreSQL(s.quotasTable(), []string{"container", "tenant_id", "reserved_bytes"})
	if _, err := r.exec(ctx, initSQL, container, tenantID, int64(0)); err != nil {
		return err
	}
	maxBefore := math.MaxInt64 - sizeBytes
	if limitBytes >= 0 {
		maxBefore = limitBytes - sizeBytes
	}
	updSQL := fmt.Sprintf(
		"UPDATE %s SET reserved_bytes = reserved_bytes + %s WHERE container = %s AND tenant_id = %s AND reserved_bytes <= %s",
		s.quotasTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	aff, err := r.exec(ctx, updSQL, sizeBytes, container, tenantID, maxBefore)
	if err != nil {
		return err
	}
	if aff == 0 {
		if limitBytes >= 0 {
			return fmt.Errorf("%w: quota limit %d exceeded", blob.ErrQuotaExceeded, limitBytes)
		}
		return blob.ErrQuotaExceeded
	}
	return nil
}

func (s *Store) releaseQuotaWith(ctx context.Context, r sqlRunner, container, tenantID string, sizeBytes int64) error {
	if sizeBytes <= 0 {
		return nil
	}
	d := s.Dialect.Effective()
	updSQL := fmt.Sprintf(
		"UPDATE %s SET reserved_bytes = CASE WHEN reserved_bytes >= %s THEN reserved_bytes - %s ELSE 0 END WHERE container = %s AND tenant_id = %s",
		s.quotasTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	_, err := r.exec(ctx, updSQL, sizeBytes, sizeBytes, container, tenantID)
	return err
}

func (s *Store) ReserveAndInsertUploading(ctx context.Context, obj blob.Object, limitBytes int64) error {
	if ctx == nil || obj.ID == "" || obj.Container == "" || obj.SizeBytes < 0 {
		return blob.ErrInvalid
	}
	return s.withWriteTx(ctx, func(r sqlRunner) error {
		if obj.State == blob.StateUploading || obj.State == blob.StateStaged || obj.State == blob.StateCommitted {
			if err := s.reserveQuotaWith(ctx, r, obj.Container, obj.TenantID, obj.SizeBytes, limitBytes); err != nil {
				return err
			}
		}
		d := s.Dialect.Effective()
		var expParam, leaseParam any
		if obj.ExpiresAt != nil {
			expParam = tsParam(d, obj.ExpiresAt.UTC())
		}
		if obj.UploadLeaseUntil != nil {
			leaseParam = tsParam(d, obj.UploadLeaseUntil.UTC())
		}
		q := fmt.Sprintf(
			"INSERT INTO %s (id, container, tenant_id, scope_kind, scope_id, logical_name, storage_key, content_type, size_bytes, sha256, state, upload_token, upload_lease_until, expires_at, created_at) VALUES (%s)",
			s.table(), d.Placeholders(1, 15),
		)
		_, err := r.exec(ctx, q,
			obj.ID, obj.Container, obj.TenantID, obj.ScopeKind, obj.ScopeID,
			obj.LogicalName, obj.StorageKey, obj.ContentType, obj.SizeBytes, obj.SHA256,
			string(obj.State), obj.UploadToken, leaseParam, expParam, tsParam(d, obj.CreatedAt.UTC()),
		)
		return err
	})
}

func (s *Store) RenewUploadLease(ctx context.Context, id, uploadToken string, now, leaseUntil time.Time) error {
	if ctx == nil || strings.TrimSpace(id) == "" || strings.TrimSpace(uploadToken) == "" || !leaseUntil.After(now) {
		return blob.ErrInvalid
	}
	return s.withWriteTx(ctx, func(r sqlRunner) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"UPDATE %s SET upload_lease_until = %s WHERE id = %s AND state = %s AND upload_token = %s AND upload_lease_until IS NOT NULL AND upload_lease_until > %s",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		aff, err := r.exec(ctx, q,
			tsParam(d, leaseUntil.UTC()), id, string(blob.StateUploading), uploadToken, tsParam(d, now.UTC()),
		)
		if err != nil {
			return err
		}
		if aff == 0 {
			// Under MySQL clientFoundRows=false, renewing to the same timestamp reports 0 affected rows.
			// Use a locking current read (FOR UPDATE) on PostgreSQL/MySQL so REPEATABLE READ
			// never inspects a stale MVCC snapshot after concurrent expiry/takeover.
			qSel := fmt.Sprintf("SELECT state, upload_token, upload_lease_until FROM %s WHERE id = %s", s.table(), d.Placeholder(1))
			if d.Engine != dbport.EngineSQLite {
				qSel += " FOR UPDATE"
			}
			var state, curTok string
			var curLeaseRaw any
			if err := r.queryRow(ctx, qSel, id).Scan(&state, &curTok, &curLeaseRaw); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return blob.ErrStateConflict
				}
				return err
			}
			if blob.State(state) != blob.StateUploading || curTok != uploadToken || curLeaseRaw == nil {
				return blob.ErrStateConflict
			}
			curLease, err := dbport.ParseTimestamp(curLeaseRaw)
			if err != nil {
				return err
			}
			if !curLease.After(now.UTC()) {
				return blob.ErrStateConflict
			}
		}
		return nil
	})
}

// CompleteUpload enforces the hard upload lease: the row is promoted only while
// upload_lease_until > now, the exact complement of ClaimExpiredOrphan.
// upload_token is retained while StateStaged (cleared on Commit/Replace) so an
// uploader recovering from an ambiguous CompleteUpload outcome can still verify
// ownership via AbandonUpload without touching rows already promoted to committed.
func (s *Store) CompleteUpload(ctx context.Context, id, uploadToken string, now, stagedExpiresAt time.Time) error {
	if ctx == nil || strings.TrimSpace(id) == "" || strings.TrimSpace(uploadToken) == "" || !stagedExpiresAt.After(now) {
		return blob.ErrInvalid
	}
	return s.withWriteTx(ctx, func(r sqlRunner) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"UPDATE %s SET state = %s, upload_lease_until = NULL, expires_at = %s WHERE id = %s AND state = %s AND upload_token = %s AND upload_lease_until IS NOT NULL AND upload_lease_until > %s",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		aff, err := r.exec(ctx, q,
			string(blob.StateStaged), tsParam(d, stagedExpiresAt.UTC()), id, string(blob.StateUploading), uploadToken, tsParam(d, now.UTC()),
		)
		if err != nil {
			return err
		}
		if aff == 0 {
			return blob.ErrStateConflict
		}
		return nil
	})
}

// AbandonUpload turns the caller's upload (or unreturned staged upload after an
// ambiguous CompleteUpload outcome) row into a StateDeleting tombstone with a
// late-write fence, or extends the fence of an existing tombstone.
func (s *Store) AbandonUpload(ctx context.Context, id, uploadToken string, now, lateWriteFenceUntil time.Time) error {
	if ctx == nil || strings.TrimSpace(id) == "" || strings.TrimSpace(uploadToken) == "" || lateWriteFenceUntil.Before(now) {
		return blob.ErrInvalid
	}
	return s.withWriteTx(ctx, func(r sqlRunner) error {
		d := s.Dialect.Effective()
		// Immutable owner fields first, so quotas are locked before objects.
		var container, tenantID, state string
		var sizeBytes int64
		qInfo := fmt.Sprintf("SELECT container, tenant_id, size_bytes, state FROM %s WHERE id = %s", s.table(), d.Placeholder(1))
		if err := r.queryRow(ctx, qInfo, id).Scan(&container, &tenantID, &sizeBytes, &state); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return blob.ErrNotFound
			}
			return err
		}
		if err := s.lockQuotaRowWith(ctx, r, container, tenantID); err != nil {
			return err
		}
		fence := tsParam(d, lateWriteFenceUntil.UTC())
		q := fmt.Sprintf(
			"UPDATE %s SET state = %s, upload_token = '', upload_lease_until = %s WHERE id = %s AND state IN (%s, %s) AND upload_token = %s",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		aff, err := r.exec(ctx, q, string(blob.StateDeleting), fence, id, string(blob.StateUploading), string(blob.StateStaged), uploadToken)
		if err != nil {
			return err
		}
		if aff == 1 {
			return s.releaseQuotaWith(ctx, r, container, tenantID, sizeBytes)
		}
		q = fmt.Sprintf(
			"UPDATE %s SET upload_lease_until = %s WHERE id = %s AND state = %s AND (upload_lease_until IS NULL OR upload_lease_until < %s)",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		)
		if _, err := r.exec(ctx, q, fence, id, string(blob.StateDeleting), fence); err != nil {
			return err
		}
		// Locking current read: REPEATABLE READ must not judge a stale snapshot.
		qState := fmt.Sprintf("SELECT state FROM %s WHERE id = %s", s.table(), d.Placeholder(1))
		if d.Engine != dbport.EngineSQLite {
			qState += " FOR UPDATE"
		}
		if err := r.queryRow(ctx, qState, id).Scan(&state); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return blob.ErrNotFound
			}
			return err
		}
		if blob.State(state) != blob.StateDeleting {
			return blob.ErrStateConflict
		}
		return nil
	})
}

func (s *Store) Commit(ctx context.Context, id, container, tenantID, scopeKind, scopeID string, committedAt time.Time) (blob.Object, error) {
	var out blob.Object
	err := s.withWriteTx(ctx, func(r sqlRunner) error {
		d := s.Dialect.Effective()
		ts := tsParam(d, committedAt.UTC())
		q := fmt.Sprintf(
			"UPDATE %s SET state = %s, upload_token = '', expires_at = NULL, committed_at = %s WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state = %s AND (expires_at IS NULL OR expires_at > %s)",
			s.table(),
			d.Placeholder(1), d.Placeholder(2),
			d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
			d.Placeholder(8), d.Placeholder(9),
		)
		aff, err := r.exec(ctx, q, string(blob.StateCommitted), ts, id, container, tenantID, scopeKind, scopeID, string(blob.StateStaged), ts)
		if err != nil {
			return err
		}
		obj, found, err := s.getWith(ctx, r, id, container, tenantID, scopeKind, scopeID)
		if err != nil {
			return err
		}
		if !found {
			return blob.ErrNotFound
		}
		if aff == 0 {
			return blob.ErrStateConflict
		}
		out = obj
		return nil
	})
	return out, err
}

// Replace changes both records and quota in one transaction, including when
// called outside a business UOW. No failed replacement can hide the original.
func (s *Store) Replace(ctx context.Context, old, staged blob.Object, preserve bool, now time.Time) (blob.Object, error) {
	var out blob.Object
	err := s.withWriteTx(ctx, func(r sqlRunner) error {
		if old.ID == staged.ID || old.Container != staged.Container || old.TenantID != staged.TenantID || old.ScopeKind != staged.ScopeKind || old.ScopeID != staged.ScopeID {
			return blob.ErrStateConflict
		}
		if err := s.lockQuotaRowWith(ctx, r, old.Container, old.TenantID); err != nil {
			return err
		}
		d := s.Dialect.Effective()
		q := fmt.Sprintf("UPDATE %s SET state=%s, upload_token='', expires_at=NULL, committed_at=%s WHERE id=%s AND container=%s AND tenant_id=%s AND scope_kind=%s AND scope_id=%s AND state=%s AND (expires_at IS NULL OR expires_at>%s)", s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9))
		ts := tsParam(d, now.UTC())
		n, err := r.exec(ctx, q, string(blob.StateCommitted), ts, staged.ID, old.Container, old.TenantID, old.ScopeKind, old.ScopeID, string(blob.StateStaged), ts)
		if err != nil {
			return err
		}
		if n != 1 {
			return blob.ErrStateConflict
		}
		q = fmt.Sprintf("SELECT state, size_bytes FROM %s WHERE id=%s AND container=%s AND tenant_id=%s AND scope_kind=%s AND scope_id=%s", s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5))
		if d.Engine != dbport.EngineSQLite {
			q += " FOR UPDATE"
		}
		var state string
		var oldSize int64
		if err := r.queryRow(ctx, q, old.ID, old.Container, old.TenantID, old.ScopeKind, old.ScopeID).Scan(&state, &oldSize); err != nil {
			return err
		}
		if state != string(blob.StateCommitted) {
			return blob.ErrStateConflict
		}
		if !preserve {
			q = fmt.Sprintf("UPDATE %s SET state=%s WHERE id=%s", s.table(), d.Placeholder(1), d.Placeholder(2))
			if _, err := r.exec(ctx, q, string(blob.StateDeleting), old.ID); err != nil {
				return err
			}
			if err := s.releaseQuotaWith(ctx, r, old.Container, old.TenantID, oldSize); err != nil {
				return err
			}
		}
		var found bool
		out, found, err = s.getWith(ctx, r, staged.ID, old.Container, old.TenantID, old.ScopeKind, old.ScopeID)
		if err == nil && !found {
			return blob.ErrNotFound
		}
		return err
	})
	if err != nil {
		uow.Fail(ctx, err)
	}
	return out, err
}

func (s *Store) getWithLock(ctx context.Context, r sqlRunner, id, container, tenantID, scopeKind, scopeID string, forUpdate bool) (blob.Object, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, container, tenant_id, scope_kind, scope_id, logical_name, storage_key, content_type, size_bytes, sha256, state, upload_token, upload_lease_until, expires_at, created_at, committed_at FROM %s "+
			"WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	if forUpdate && d.Engine != dbport.EngineSQLite {
		q += " FOR UPDATE"
	}
	row := r.queryRow(ctx, q, id, container, tenantID, scopeKind, scopeID)
	obj, err := scanObject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return blob.Object{}, false, nil
	}
	if err != nil {
		return blob.Object{}, false, err
	}
	return obj, true, nil
}

func (s *Store) getWith(ctx context.Context, r sqlRunner, id, container, tenantID, scopeKind, scopeID string) (blob.Object, bool, error) {
	return s.getWithLock(ctx, r, id, container, tenantID, scopeKind, scopeID, false)
}

func (s *Store) Get(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (blob.Object, bool, error) {
	var (
		out   blob.Object
		found bool
	)
	err := s.withReadTx(ctx, func(r sqlRunner) error {
		var err error
		out, found, err = s.getWith(ctx, r, id, container, tenantID, scopeKind, scopeID)
		return err
	})
	return out, found, err
}

func (s *Store) MarkDeleting(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (blob.Object, error) {
	var out blob.Object
	err := s.withWriteTx(ctx, func(r sqlRunner) error {
		if err := s.lockQuotaRowWith(ctx, r, container, tenantID); err != nil {
			return err
		}
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"UPDATE %s SET state = %s, upload_token = '', upload_lease_until = NULL WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state IN (%s, %s)",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
		)
		aff, err := r.exec(ctx, q, string(blob.StateDeleting), id, container, tenantID, scopeKind, scopeID, string(blob.StateStaged), string(blob.StateCommitted))
		if err != nil {
			return err
		}
		obj, found, err := s.getWithLock(ctx, r, id, container, tenantID, scopeKind, scopeID, aff == 0)
		if err != nil {
			return err
		}
		if !found {
			return blob.ErrNotFound
		}
		if aff == 0 && obj.State != blob.StateDeleting {
			return blob.ErrStateConflict
		}
		if aff > 0 {
			if err := s.releaseQuotaWith(ctx, r, obj.Container, obj.TenantID, obj.SizeBytes); err != nil {
				return err
			}
		}
		out = obj
		return nil
	})
	return out, err
}

// MarkDeletingIfCommitted atomically transitions a blob from StateCommitted to
// StateDeleting, returning ErrStateConflict if the row is no longer committed.
func (s *Store) MarkDeletingIfCommitted(ctx context.Context, id, container, tenantID, scopeKind, scopeID string) (blob.Object, error) {
	var out blob.Object
	err := s.withWriteTx(ctx, func(r sqlRunner) error {
		if err := s.lockQuotaRowWith(ctx, r, container, tenantID); err != nil {
			return err
		}
		d := s.Dialect.Effective()
		q := fmt.Sprintf(
			"UPDATE %s SET state = %s WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state = %s",
			s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
		)
		aff, err := r.exec(ctx, q, string(blob.StateDeleting), id, container, tenantID, scopeKind, scopeID, string(blob.StateCommitted))
		if err != nil {
			return err
		}
		obj, found, err := s.getWith(ctx, r, id, container, tenantID, scopeKind, scopeID)
		if err != nil {
			return err
		}
		if !found {
			return blob.ErrNotFound
		}
		if aff == 0 {
			return blob.ErrStateConflict
		}
		if err := s.releaseQuotaWith(ctx, r, obj.Container, obj.TenantID, obj.SizeBytes); err != nil {
			return err
		}
		out = obj
		return nil
	})
	return out, err
}

// ClaimExpiredOrphan atomically transitions an expired staged or uploading row
// to StateDeleting and releases its reserved quota before orphan GC deletes
// physical bytes. A reclaimed upload keeps lateWriteFenceUntil as its fence.
func (s *Store) ClaimExpiredOrphan(ctx context.Context, id string, now, lateWriteFenceUntil time.Time) (bool, error) {
	if lateWriteFenceUntil.Before(now) {
		return false, blob.ErrInvalid
	}
	var claimed bool
	err := s.withWriteTx(ctx, func(r sqlRunner) error {
		d := s.Dialect.Effective()
		// Non-locking read of immutable owner/size fields first so we can lock
		// quotas BEFORE locking the objects row (strict quotas -> objects order).
		var container, tenantID, state string
		var sizeBytes int64
		qInfo := fmt.Sprintf("SELECT container, tenant_id, size_bytes, state FROM %s WHERE id = %s", s.table(), d.Placeholder(1))
		if err := r.queryRow(ctx, qInfo, id).Scan(&container, &tenantID, &sizeBytes, &state); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if blob.State(state) != blob.StateStaged && blob.State(state) != blob.StateUploading {
			return nil
		}
		if err := s.lockQuotaRowWith(ctx, r, container, tenantID); err != nil {
			return err
		}
		ts := tsParam(d, now.UTC())
		// Staged rows were fully written; only a reclaimed upload keeps a fence.
		// The state predicate re-checks the unlocked read above.
		var (
			q    string
			args []any
		)
		if blob.State(state) == blob.StateUploading {
			q = fmt.Sprintf(
				"UPDATE %s SET state = %s, upload_token = '', upload_lease_until = %s WHERE id = %s AND state = %s AND upload_lease_until IS NOT NULL AND upload_lease_until <= %s",
				s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
			)
			args = []any{string(blob.StateDeleting), tsParam(d, lateWriteFenceUntil.UTC()), id, string(blob.StateUploading), ts}
		} else {
			q = fmt.Sprintf(
				"UPDATE %s SET state = %s, upload_token = '', upload_lease_until = NULL WHERE id = %s AND state = %s AND expires_at IS NOT NULL AND expires_at <= %s",
				s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			)
			args = []any{string(blob.StateDeleting), id, string(blob.StateStaged), ts}
		}
		aff, err := r.exec(ctx, q, args...)
		if err != nil {
			return err
		}
		if aff == 0 {
			return nil
		}
		if err := s.releaseQuotaWith(ctx, r, container, tenantID, sizeBytes); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimed, err
}

func (s *Store) FinalizeOrphan(ctx context.Context, id string, observedFence *time.Time, now time.Time) (bool, error) {
	if ctx == nil || strings.TrimSpace(id) == "" {
		return false, blob.ErrInvalid
	}
	var deleted bool
	err := s.withWriteTx(ctx, func(r sqlRunner) error {
		d := s.Dialect.Effective()
		var (
			q    string
			args []any
		)
		if observedFence == nil {
			q = fmt.Sprintf(
				"DELETE FROM %s WHERE id = %s AND state = %s AND upload_lease_until IS NULL",
				s.table(), d.Placeholder(1), d.Placeholder(2),
			)
			args = []any{id, string(blob.StateDeleting)}
		} else {
			q = fmt.Sprintf(
				"DELETE FROM %s WHERE id = %s AND state = %s AND upload_lease_until IS NOT NULL AND upload_lease_until <= %s AND upload_lease_until = %s",
				s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
			)
			args = []any{id, string(blob.StateDeleting), tsParam(d, now.UTC()), tsParam(d, observedFence.UTC())}
		}
		aff, err := r.exec(ctx, q, args...)
		if err != nil {
			return err
		}
		deleted = aff > 0
		return nil
	})
	return deleted, err
}

func (s *Store) DeleteRecord(ctx context.Context, id string) error {
	return s.withWriteTx(ctx, func(r sqlRunner) error {
		d := s.Dialect.Effective()
		q := fmt.Sprintf("DELETE FROM %s WHERE id = %s AND state = %s AND upload_lease_until IS NULL", s.table(), d.Placeholder(1), d.Placeholder(2))
		_, err := r.exec(ctx, q, id, string(blob.StateDeleting))
		return err
	})
}

func (s *Store) ListOrphans(ctx context.Context, now time.Time, limit int) ([]blob.Object, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	ts := tsParam(d, now.UTC())
	q := fmt.Sprintf(
		"SELECT id, container, tenant_id, scope_kind, scope_id, logical_name, storage_key, content_type, size_bytes, sha256, state, upload_token, upload_lease_until, expires_at, created_at, committed_at FROM %s "+
			"WHERE (state = %s AND (upload_lease_until IS NULL OR upload_lease_until <= %s)) OR (state = %s AND expires_at IS NOT NULL AND expires_at <= %s) OR (state = %s AND upload_lease_until IS NOT NULL AND upload_lease_until <= %s) ORDER BY created_at ASC LIMIT %s",
		s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	rows, err := r.query(ctx, q, string(blob.StateDeleting), ts, string(blob.StateStaged), ts, string(blob.StateUploading), ts, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []blob.Object
	for rows.Next() {
		obj, err := scanObject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, obj)
	}
	return out, rows.Err()
}

func (s *Store) Usage(ctx context.Context, container, tenantID string) (blob.UsageSummary, error) {
	var u blob.UsageSummary
	err := s.withReadTx(ctx, func(r sqlRunner) error {
		d := s.Dialect.Effective()
		var (
			rows dbport.Rows
			err  error
		)
		if d.Engine == dbport.EnginePostgres {
			q := fmt.Sprintf(
				"SELECT state, total_bytes, object_count FROM pangolin_blob.tenant_usage(%s, %s)",
				d.Placeholder(1), d.Placeholder(2),
			)
			rows, err = r.query(ctx, q, container, tenantID)
		} else {
			q := fmt.Sprintf(
				"SELECT state, COALESCE(SUM(size_bytes), 0), COUNT(*) FROM %s WHERE container = %s AND tenant_id = %s AND state IN (%s, %s, %s) GROUP BY state",
				s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
			)
			rows, err = r.query(ctx, q, container, tenantID, string(blob.StateCommitted), string(blob.StateStaged), string(blob.StateUploading))
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var state string
			var totalBytes, cnt int64
			if err := rows.Scan(&state, &totalBytes, &cnt); err != nil {
				return err
			}
			switch blob.State(state) {
			case blob.StateCommitted:
				u.CommittedBytes = totalBytes
				u.ObjectCount = cnt
			case blob.StateStaged, blob.StateUploading:
				u.StagedBytes += totalBytes
			}
		}
		return rows.Err()
	})
	return u, err
}

func scanObject(r dbport.Row) (blob.Object, error) {
	var obj blob.Object
	var state string
	var rawLease, rawExp, rawCreated, rawCommitted any
	if err := r.Scan(
		&obj.ID, &obj.Container, &obj.TenantID, &obj.ScopeKind, &obj.ScopeID,
		&obj.LogicalName, &obj.StorageKey, &obj.ContentType, &obj.SizeBytes, &obj.SHA256,
		&state, &obj.UploadToken, &rawLease, &rawExp, &rawCreated, &rawCommitted,
	); err != nil {
		return blob.Object{}, err
	}
	obj.State = blob.State(state)
	if rawLease != nil {
		t, err := dbport.ParseTimestamp(rawLease)
		if err != nil {
			return blob.Object{}, err
		}
		obj.UploadLeaseUntil = &t
	}
	if rawExp != nil {
		t, err := dbport.ParseTimestamp(rawExp)
		if err != nil {
			return blob.Object{}, err
		}
		obj.ExpiresAt = &t
	}
	created, err := dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return blob.Object{}, err
	}
	obj.CreatedAt = created
	if rawCommitted != nil {
		t, err := dbport.ParseTimestamp(rawCommitted)
		if err != nil {
			return blob.Object{}, err
		}
		obj.CommittedAt = &t
	}
	return obj, nil
}

var _ blob.MetadataStore = (*Store)(nil)
