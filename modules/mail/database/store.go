package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Store persists metadata-only outbound mail delivery records across
// PostgreSQL, MySQL, and SQLite. It automatically joins an active UOW
// executor when present and uses a scoped standalone transaction otherwise.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
	Clock   clock.Clock
}

// NewStore creates a Store backed by db and dialect.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", mmail.ErrInvalid)
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) now() time.Time { return clock.Effective(s.Clock).Now().UTC() }

func (s *Store) table() string {
	return s.Dialect.Effective().Table("pangolin_mail", "deliveries")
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
		//archguard:allow-raw-sql reason=standalone mail store transaction outside UOW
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

func (s *Store) scanRecord(scanner interface{ Scan(...any) error }) (mmail.DeliveryRecord, error) {
	var (
		rec        mmail.DeliveryRecord
		idem       sql.NullString
		statusStr  string
		rcptsJSON  string
		createdRaw any
		updatedRaw any
		sentRaw    any
	)
	if err := scanner.Scan(
		&rec.ID, &rec.TenantID, &rec.ScopeKind, &rec.ScopeID, &idem,
		&statusStr, &rec.FromAddress, &rcptsJSON, &rec.Subject,
		&rec.AttemptCount, &rec.LastError, &rec.JobID, &rec.CreatedBy,
		&rec.Version, &createdRaw, &updatedRaw, &sentRaw,
	); err != nil {
		return mmail.DeliveryRecord{}, err
	}
	if idem.Valid {
		rec.IdempotencyKey = idem.String
	}
	rec.Status = mmail.DeliveryStatus(statusStr)
	if rcptsJSON != "" {
		if err := json.Unmarshal([]byte(rcptsJSON), &rec.Recipients); err != nil {
			return mmail.DeliveryRecord{}, err
		}
	}
	createdAt, err := dbport.ParseTimestamp(createdRaw)
	if err != nil {
		return mmail.DeliveryRecord{}, err
	}
	updatedAt, err := dbport.ParseTimestamp(updatedRaw)
	if err != nil {
		return mmail.DeliveryRecord{}, err
	}
	rec.CreatedAt = createdAt
	rec.UpdatedAt = updatedAt
	if sentRaw != nil {
		ts, err := dbport.ParseTimestamp(sentRaw)
		if err != nil {
			return mmail.DeliveryRecord{}, err
		}
		rec.SentAt = &ts
	}
	return rec, nil
}

const selectCols = "id, tenant_id, scope_kind, scope_id, idempotency_key, status, from_address, recipients_json, subject, attempt_count, last_error, job_id, created_by, version, created_at, updated_at, sent_at"

func (s *Store) getByIdemExec(ctx context.Context, ex execAdapter, b scope.ScopeBinding, key string) (mmail.DeliveryRecord, bool, error) {
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND idempotency_key = %s",
		selectCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
	rec, err := s.scanRecord(ex.queryRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return mmail.DeliveryRecord{}, false, nil
	}
	if err != nil {
		return mmail.DeliveryRecord{}, false, err
	}
	return rec, true, nil
}

func (s *Store) Create(ctx context.Context, rec mmail.DeliveryRecord) (mmail.DeliveryRecord, bool, error) {
	if s == nil || ctx == nil {
		return mmail.DeliveryRecord{}, false, mmail.ErrInvalid
	}
	d := s.Dialect.Effective()
	rcptsJSON, err := json.Marshal(rec.Recipients)
	if err != nil {
		return mmail.DeliveryRecord{}, false, err
	}
	var idem any
	trimmedKey := strings.TrimSpace(rec.IdempotencyKey)
	if trimmedKey != "" {
		idem = trimmedKey
	}
	if rec.Version <= 0 {
		rec.Version = 1
	}
	now := s.now()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = now
	}
	var sentParam any
	if rec.SentAt != nil {
		sentParam = dbport.TimestampParam(d, rec.SentAt.UTC())
	}

	var (
		out     mmail.DeliveryRecord
		created bool
	)
	err = s.withExec(ctx, true, func(ex execAdapter, b scope.ScopeBinding) error {
		rec.TenantID = b.Ref.TenantID
		rec.ScopeKind = b.Ref.Kind
		rec.ScopeID = b.Ref.ID
		rec.IdempotencyKey = trimmedKey
		if trimmedKey != "" {
			if existing, found, err := s.getByIdemExec(ctx, ex, b, trimmedKey); err != nil {
				return err
			} else if found {
				out = existing
				created = false
				return nil
			}
		}
		placeholders := make([]string, 17)
		for i := range placeholders {
			placeholders[i] = d.Placeholder(i + 1)
		}
		q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", s.table(), selectCols, strings.Join(placeholders, ", "))
		_, insErr := ex.exec(ctx, q,
			rec.ID, rec.TenantID, rec.ScopeKind, rec.ScopeID, idem,
			string(rec.Status), rec.FromAddress, string(rcptsJSON), rec.Subject,
			rec.AttemptCount, rec.LastError, rec.JobID, rec.CreatedBy,
			rec.Version, dbport.TimestampParam(d, rec.CreatedAt), dbport.TimestampParam(d, rec.UpdatedAt), sentParam,
		)
		if insErr != nil {
			if trimmedKey != "" {
				if existing, found, gErr := s.getByIdemExec(ctx, ex, b, trimmedKey); gErr == nil && found {
					out = existing
					created = false
					return nil
				}
			}
			return insErr
		}
		out = rec
		created = true
		return nil
	})
	return out, created, err
}

func (s *Store) GetByID(ctx context.Context, id string) (mmail.DeliveryRecord, error) {
	if s == nil || ctx == nil || strings.TrimSpace(id) == "" {
		return mmail.DeliveryRecord{}, mmail.ErrInvalid
	}
	d := s.Dialect.Effective()
	var out mmail.DeliveryRecord
	err := s.withExec(ctx, false, func(ex execAdapter, b scope.ScopeBinding) error {
		q := fmt.Sprintf("SELECT %s FROM %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
			selectCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		rec, err := s.scanRecord(ex.queryRow(ctx, q, id, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID))
		if errors.Is(err, sql.ErrNoRows) {
			return mmail.ErrNotFound
		}
		if err != nil {
			return err
		}
		out = rec
		return nil
	})
	return out, err
}

func (s *Store) GetByIdempotencyKey(ctx context.Context, key string) (mmail.DeliveryRecord, bool, error) {
	if s == nil || ctx == nil {
		return mmail.DeliveryRecord{}, false, mmail.ErrInvalid
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return mmail.DeliveryRecord{}, false, nil
	}
	var (
		out   mmail.DeliveryRecord
		found bool
	)
	err := s.withExec(ctx, false, func(ex execAdapter, b scope.ScopeBinding) error {
		var err error
		out, found, err = s.getByIdemExec(ctx, ex, b, trimmed)
		return err
	})
	return out, found, err
}

func (s *Store) UpdateState(ctx context.Context, id string, expectedVersion int64, status mmail.DeliveryStatus, attempts int, lastError string, sentAt *time.Time) (mmail.DeliveryRecord, error) {
	if s == nil || ctx == nil || strings.TrimSpace(id) == "" || expectedVersion <= 0 {
		return mmail.DeliveryRecord{}, mmail.ErrInvalid
	}
	d := s.Dialect.Effective()
	updatedAt := s.now()
	var sentParam any
	if sentAt != nil {
		sentParam = dbport.TimestampParam(d, sentAt.UTC())
	}
	if len(lastError) > 250 {
		lastError = lastError[:250]
	}
	var out mmail.DeliveryRecord
	err := s.withExec(ctx, true, func(ex execAdapter, b scope.ScopeBinding) error {
		q := fmt.Sprintf(
			"UPDATE %s SET status = %s, attempt_count = %s, last_error = %s, sent_at = COALESCE(%s, sent_at), version = version + 1, updated_at = %s "+
				"WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND version = %s",
			s.table(),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
			d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10),
		)
		affected, err := ex.exec(ctx, q,
			string(status), attempts, lastError, sentParam, dbport.TimestampParam(d, updatedAt),
			id, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, expectedVersion,
		)
		if err != nil {
			return err
		}
		if affected == 0 {
			selQ := fmt.Sprintf("SELECT version FROM %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
				s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
			var v int64
			if err := ex.queryRow(ctx, selQ, id, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID).Scan(&v); errors.Is(err, sql.ErrNoRows) {
				return mmail.ErrNotFound
			} else if err != nil {
				return err
			}
			return mmail.ErrConflict
		}
		selQ := fmt.Sprintf("SELECT %s FROM %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
			selectCols, s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		rec, err := s.scanRecord(ex.queryRow(ctx, selQ, id, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID))
		if err != nil {
			return err
		}
		out = rec
		return nil
	})
	return out, err
}

func (s *Store) List(ctx context.Context, req mmail.ListDeliveriesRequest) (paging.PageResult[mmail.DeliveryRecord], error) {
	if s == nil || ctx == nil {
		return paging.PageResult[mmail.DeliveryRecord]{}, mmail.ErrInvalid
	}
	norm, err := (paging.Config{
		AllowedSorts: []string{"created_at", "id"},
		DefaultSorts: []paging.SortField{{Field: "created_at", Desc: true}, {Field: "id", Desc: true}},
	}).Normalize(req.Page)
	if err != nil {
		return paging.PageResult[mmail.DeliveryRecord]{}, err
	}
	d := s.Dialect.Effective()
	var result paging.PageResult[mmail.DeliveryRecord]
	err = s.withExec(ctx, false, func(ex execAdapter, b scope.ScopeBinding) error {
		where := []string{
			fmt.Sprintf("tenant_id = %s", d.Placeholder(1)),
			fmt.Sprintf("scope_kind = %s", d.Placeholder(2)),
			fmt.Sprintf("scope_id = %s", d.Placeholder(3)),
		}
		args := []any{b.Ref.TenantID, b.Ref.Kind, b.Ref.ID}
		if req.Status != "" {
			where = append(where, fmt.Sprintf("status = %s", d.Placeholder(len(args)+1)))
			args = append(args, string(req.Status))
		}
		whereSQL := strings.Join(where, " AND ")

		var total int64
		countQ := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", s.table(), whereSQL)
		if err := ex.queryRow(ctx, countQ, args...).Scan(&total); err != nil {
			return err
		}

		orderParts := make([]string, 0, len(norm.Sorts))
		for _, sf := range norm.Sorts {
			dir := "ASC"
			if sf.Desc {
				dir = "DESC"
			}
			col := "created_at"
			if sf.Field == "id" {
				col = "id"
			}
			orderParts = append(orderParts, col+" "+dir)
		}
		orderSQL := strings.Join(orderParts, ", ")

		if norm.UsingCursor() {
			var curCreatedRaw any
			curQ := fmt.Sprintf("SELECT created_at FROM %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s",
				s.table(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
			if err := ex.queryRow(ctx, curQ, norm.Cursor, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID).Scan(&curCreatedRaw); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("%w: unknown cursor", paging.ErrCursorInvalid)
				}
				return err
			}
			curCreated, err := dbport.ParseTimestamp(curCreatedRaw)
			if err != nil {
				return err
			}
			p1 := d.Placeholder(len(args) + 1)
			p2 := d.Placeholder(len(args) + 2)
			p3 := d.Placeholder(len(args) + 3)
			op := "<"
			if len(norm.Sorts) > 0 && norm.Sorts[0].Field == "created_at" && !norm.Sorts[0].Desc {
				op = ">"
			}
			whereSQL += fmt.Sprintf(" AND (created_at %s %s OR (created_at = %s AND id %s %s))", op, p1, p2, op, p3)
			tsParam := dbport.TimestampParam(d, curCreated)
			args = append(args, tsParam, tsParam, norm.Cursor)
		}

		limArg := len(args) + 1
		offArg := len(args) + 2
		args = append(args, norm.FetchLimit(), norm.Offset)
		if norm.UsingCursor() {
			args[len(args)-1] = 0
		}
		listQ := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY %s LIMIT %s OFFSET %s",
			selectCols, s.table(), whereSQL, orderSQL, d.Placeholder(limArg), d.Placeholder(offArg))
		rows, err := ex.query(ctx, listQ, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var items []mmail.DeliveryRecord
		for rows.Next() {
			rec, err := s.scanRecord(rows)
			if err != nil {
				return err
			}
			items = append(items, rec)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		hasMore := len(items) > norm.Limit
		if hasMore {
			items = items[:norm.Limit]
		}
		if items == nil {
			items = []mmail.DeliveryRecord{}
		}
		nextCursor := ""
		if hasMore && len(items) > 0 {
			nextCursor = items[len(items)-1].ID
		}
		result = paging.PageResult[mmail.DeliveryRecord]{
			Items:      items,
			Total:      total,
			Limit:      norm.Limit,
			Offset:     norm.Offset,
			NextCursor: nextCursor,
			HasMore:    hasMore,
		}
		return nil
	})
	return result, err
}
