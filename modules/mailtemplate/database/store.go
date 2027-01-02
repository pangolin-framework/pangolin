package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Store persists scoped mail template and layout overrides across PostgreSQL,
// MySQL, and SQLite. It participates in an active UOW executor when present and
// opens a scoped standalone transaction otherwise.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	Clock   clock.Clock
}

// NewStore creates a Store backed by db and dialect.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", mmt.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) now() time.Time { return clock.Effective(s.Clock).Now().UTC() }

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_mailtemplate", "overrides")
}

type execAdapter interface {
	exec(ctx context.Context, q string, args ...any) (int64, error)
	queryRow(ctx context.Context, q string, args ...any) interface{ Scan(...any) error }
	query(ctx context.Context, q string, args ...any) (*rowsWrap, error)
}

type rowsWrap struct {
	next  func() bool
	scan  func(...any) error
	close func()
	err   func() error
}

func (r *rowsWrap) Next() bool             { return r.next() }
func (r *rowsWrap) Scan(dest ...any) error { return r.scan(dest...) }
func (r *rowsWrap) Close()                 { r.close() }
func (r *rowsWrap) Err() error             { return r.err() }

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
func (u uowExec) query(ctx context.Context, q string, args ...any) (*rowsWrap, error) {
	rows, err := u.ex.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return &rowsWrap{next: rows.Next, scan: rows.Scan, close: rows.Close, err: rows.Err}, nil
}

type sqlRunner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type rawExec struct{ db sqlRunner }

func (r rawExec) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
func (r rawExec) queryRow(ctx context.Context, q string, args ...any) interface{ Scan(...any) error } {
	return r.db.QueryRowContext(ctx, q, args...)
}
func (r rawExec) query(ctx context.Context, q string, args ...any) (*rowsWrap, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return &rowsWrap{next: rows.Next, scan: rows.Scan, close: func() { _ = rows.Close() }, err: rows.Err}, nil
}

func (s *Store) withExec(ctx context.Context, write bool, fn func(execAdapter, scope.ScopeBinding) error) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	if ex, err := dbport.Current(ctx); err == nil {
		return fn(uowExec{ex: ex}, b)
	} else if !errors.Is(err, uow.ErrRequired) {
		return err
	}
	d := s.Dialect.Effective()
	if write || (d.Engine == dbport.EnginePostgres && d.EffectiveRLSMode() == dbport.RLSEnforced) {
		//archguard:allow-raw-sql reason=standalone mailtemplate store transaction outside UOW
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if d.Engine == dbport.EnginePostgres {
			if _, err := tx.ExecContext(ctx, "SELECT set_config('app.tenant_id', $1, true), set_config('app.scope_kind', $2, true), set_config('app.scope_id', $3, true)",
				b.Ref.TenantID, b.Ref.Kind, b.Ref.ID); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := fn(rawExec{db: tx}, b); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	return fn(rawExec{db: s.DB}, b)
}

const selectCols = "tenant_id, scope_kind, scope_id, kind, name, locale, subject, html_body, text_body, updated_by, version, created_at, updated_at"

func scanOverride(scanner interface{ Scan(...any) error }) (mmt.OverrideRecord, error) {
	var (
		rec        mmt.OverrideRecord
		kindStr    string
		createdRaw any
		updatedRaw any
	)
	if err := scanner.Scan(
		&rec.TenantID, &rec.ScopeKind, &rec.ScopeID, &kindStr, &rec.Name, &rec.Locale,
		&rec.Subject, &rec.HTMLBody, &rec.TextBody, &rec.UpdatedBy, &rec.Version,
		&createdRaw, &updatedRaw,
	); err != nil {
		return mmt.OverrideRecord{}, err
	}
	rec.Kind = mmt.OverrideKind(kindStr)
	createdAt, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return mmt.OverrideRecord{}, err
	}
	updatedAt, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return mmt.OverrideRecord{}, err
	}
	rec.CreatedAt = createdAt
	rec.UpdatedAt = updatedAt
	return rec, nil
}

func (s *Store) getExec(ctx context.Context, ex execAdapter, b scope.ScopeBinding, kind mmt.OverrideKind, name, locale string) (mmt.OverrideRecord, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND kind = %s AND name = %s AND locale = %s",
		selectCols, s.table(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	rec, err := scanOverride(ex.queryRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, string(kind), name, locale))
	if errors.Is(err, sql.ErrNoRows) {
		return mmt.OverrideRecord{}, false, nil
	}
	if err != nil {
		return mmt.OverrideRecord{}, false, err
	}
	return rec, true, nil
}

func (s *Store) Get(ctx context.Context, kind mmt.OverrideKind, name, locale string) (mmt.OverrideRecord, bool, error) {
	if s == nil || ctx == nil {
		return mmt.OverrideRecord{}, false, mmt.ErrInvalid
	}
	normLoc := i18n.NormalizeLocale(locale)
	var (
		out   mmt.OverrideRecord
		found bool
	)
	err := s.withExec(ctx, false, func(ex execAdapter, b scope.ScopeBinding) error {
		var err error
		out, found, err = s.getExec(ctx, ex, b, kind, strings.TrimSpace(name), normLoc)
		return err
	})
	return out, found, err
}

func (s *Store) Upsert(ctx context.Context, rec mmt.OverrideRecord, expectedVersion int64) (mmt.OverrideRecord, error) {
	if s == nil || ctx == nil {
		return mmt.OverrideRecord{}, mmt.ErrInvalid
	}
	if expectedVersion < 0 {
		return mmt.OverrideRecord{}, mmt.ErrInvalid
	}
	d := s.Dialect.Effective()
	now := s.now()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	rec.Locale = i18n.NormalizeLocale(rec.Locale)
	rec.Name = strings.TrimSpace(rec.Name)

	var out mmt.OverrideRecord
	err := s.withExec(ctx, true, func(ex execAdapter, b scope.ScopeBinding) error {
		rec.TenantID = b.Ref.TenantID
		rec.ScopeKind = b.Ref.Kind
		rec.ScopeID = b.Ref.ID
		existing, exists, err := s.getExec(ctx, ex, b, rec.Kind, rec.Name, rec.Locale)
		if err != nil {
			return err
		}
		if expectedVersion > 0 && (!exists || existing.Version != expectedVersion) {
			return mmt.ErrConflict
		}
		if !exists {
			rec.Version = 1
			placeholders := make([]string, 13)
			for i := range placeholders {
				placeholders[i] = d.Placeholder(i + 1)
			}
			q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", s.table(), selectCols, strings.Join(placeholders, ", "))
			if _, err := ex.exec(ctx, q,
				rec.TenantID, rec.ScopeKind, rec.ScopeID, string(rec.Kind), rec.Name, rec.Locale,
				rec.Subject, rec.HTMLBody, rec.TextBody, rec.UpdatedBy, rec.Version,
				dbport.TimestampParam(d, rec.CreatedAt), dbport.TimestampParam(d, rec.UpdatedAt),
			); err != nil {
				return err
			}
			out = rec
			return nil
		}
		q := fmt.Sprintf(
			"UPDATE %s SET subject = %s, html_body = %s, text_body = %s, updated_by = %s, version = version + 1, updated_at = %s "+
				"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND kind = %s AND name = %s AND locale = %s AND version = %s",
			s.table(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
			d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12),
		)
		affected, err := ex.exec(ctx, q,
			rec.Subject, rec.HTMLBody, rec.TextBody, rec.UpdatedBy, dbport.TimestampParam(d, rec.UpdatedAt),
			b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, string(rec.Kind), rec.Name, rec.Locale, existing.Version,
		)
		if err != nil {
			return err
		}
		if affected == 0 {
			return mmt.ErrConflict
		}
		rec.CreatedAt = existing.CreatedAt
		rec.Version = existing.Version + 1
		out = rec
		return nil
	})
	return out, err
}

func (s *Store) Delete(ctx context.Context, kind mmt.OverrideKind, name, locale string) error {
	if s == nil || ctx == nil {
		return mmt.ErrInvalid
	}
	d := s.Dialect.Effective()
	normLoc := i18n.NormalizeLocale(locale)
	trimmedName := strings.TrimSpace(name)
	return s.withExec(ctx, true, func(ex execAdapter, b scope.ScopeBinding) error {
		q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND kind = %s AND name = %s AND locale = %s",
			s.table(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		)
		affected, err := ex.exec(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, string(kind), trimmedName, normLoc)
		if err != nil {
			return err
		}
		if affected == 0 {
			return mmt.ErrNotFound
		}
		return nil
	})
}

func (s *Store) ListForName(ctx context.Context, kind mmt.OverrideKind, name string) ([]mmt.OverrideRecord, error) {
	if s == nil || ctx == nil {
		return nil, mmt.ErrInvalid
	}
	d := s.Dialect.Effective()
	trimmedName := strings.TrimSpace(name)
	var out []mmt.OverrideRecord
	err := s.withExec(ctx, false, func(ex execAdapter, b scope.ScopeBinding) error {
		q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND kind = %s AND name = %s ORDER BY locale ASC",
			selectCols, s.table(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		rows, err := ex.query(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, string(kind), trimmedName)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			rec, err := scanOverride(rows)
			if err != nil {
				return err
			}
			out = append(out, rec)
		}
		return rows.Err()
	})
	return out, err
}
