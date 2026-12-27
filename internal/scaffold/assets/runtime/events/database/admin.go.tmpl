package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	PermissionQueueRead       = "events.queue.read"
	PermissionQueueReadGlobal = "events.queue.read.global"
	PermissionQueueReplay     = "events.queue.replay"
)

// QueueStats reports cross-database backlog counts for outbox or inbox.
type QueueStats struct {
	Queue      string        `json:"queue"`
	Pending    int64         `json:"pending"`
	Processing int64         `json:"processing"`
	Dead       int64         `json:"dead"`
	OldestAge  time.Duration `json:"oldest_age"`
}

// DeadEntry summarizes a dead-letter outbox or inbox row without exposing raw payload secrets.
type DeadEntry struct {
	EventID       string    `json:"event_id"`
	ConsumerGroup string    `json:"consumer_group,omitempty"`
	TenantID      string    `json:"tenant_id"`
	ScopeKind     string    `json:"scope_kind"`
	ScopeID       string    `json:"scope_id"`
	Attempts      int       `json:"attempts"`
	LastError     string    `json:"last_error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func (s *Store) queryRow(ctx context.Context, q string, args ...any) (dbport.Row, error) {
	if ex, err := dbport.Current(ctx); err == nil && ex != nil {
		return ex.QueryRow(ctx, q, args...), nil
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	return s.db.QueryRowContext(ctx, q, args...), nil
}

type adminStdRows struct{ *sql.Rows }

func (r adminStdRows) Close() { _ = r.Rows.Close() }

func (s *Store) queryRows(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	if ex, err := dbport.Current(ctx); err == nil && ex != nil {
		return ex.Query(ctx, q, args...)
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return adminStdRows{Rows: rows}, nil
}

// AdminStats returns pending/processing/dead counts and oldest backlog age
// scoped to the caller's active ScopeRef owner.
func (s *Store) AdminStats(ctx context.Context, queue string) (QueueStats, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return QueueStats{}, scope.ErrDenied
	}
	return s.adminStats(ctx, queue, &b.Ref)
}

// AdminStatsGlobal returns unfiltered cluster-wide queue counts for authorized
// Host observability endpoints.
func (s *Store) AdminStatsGlobal(ctx context.Context, queue string) (QueueStats, error) {
	return s.adminStats(ctx, queue, nil)
}

func (s *Store) adminStats(ctx context.Context, queue string, owner *scope.ScopeRef) (QueueStats, error) {
	if s == nil || s.db == nil || (queue != "outbox" && queue != "inbox") {
		return QueueStats{}, ErrCapacity
	}
	d := s.dialect
	tbl := s.outboxTable()
	if queue == "inbox" {
		tbl = s.inboxTable()
	}
	q := fmt.Sprintf(
		"SELECT COALESCE(SUM(CASE WHEN state='pending' THEN 1 ELSE 0 END),0), "+
			"COALESCE(SUM(CASE WHEN state='processing' THEN 1 ELSE 0 END),0), "+
			"COALESCE(SUM(CASE WHEN state='dead' THEN 1 ELSE 0 END),0), "+
			"MIN(CASE WHEN state IN('pending','processing') THEN created_at ELSE NULL END) FROM %s",
		tbl,
	)
	var args []any
	if owner != nil {
		q += fmt.Sprintf(" WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s", d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
		args = []any{owner.TenantID, owner.Kind, owner.ID}
	}
	row, err := s.queryRow(ctx, q, args...)
	if err != nil {
		return QueueStats{}, err
	}
	st := QueueStats{Queue: queue}
	var oldest any
	if err := row.Scan(&st.Pending, &st.Processing, &st.Dead, &oldest); err != nil {
		return QueueStats{}, err
	}
	if oldest != nil {
		if ts, err := dbport.ParseTimestamp(oldest); err == nil {
			if age := s.now().Sub(ts); age > 0 {
				st.OldestAge = age
			}
		}
	}
	return st, nil
}

// ListDead lists dead-letter entries scoped to the caller's active ScopeRef
// owner with bounded pagination.
func (s *Store) ListDead(ctx context.Context, queue string, limit, offset int) ([]DeadEntry, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	return s.listDead(ctx, queue, limit, offset, &b.Ref)
}

// ListDeadGlobal lists dead-letter entries across all owners for authorized
// Host observability endpoints.
func (s *Store) ListDeadGlobal(ctx context.Context, queue string, limit, offset int) ([]DeadEntry, error) {
	return s.listDead(ctx, queue, limit, offset, nil)
}

func (s *Store) listDead(ctx context.Context, queue string, limit, offset int, owner *scope.ScopeRef) ([]DeadEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	d := s.dialect
	var (
		tbl    string
		cgExpr string
		errCol string
	)
	switch queue {
	case "outbox":
		tbl = s.outboxTable()
		cgExpr = "''"
		errCol = "COALESCE(last_error,'')"
	case "inbox":
		tbl = s.inboxTable()
		cgExpr = "consumer_group"
		errCol = "''"
	default:
		return nil, ErrCapacity
	}
	var (
		q    string
		args []any
	)
	if owner != nil {
		q = fmt.Sprintf(
			"SELECT event_id, %s, tenant_id, scope_kind, scope_id, attempts, %s, created_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND state='dead' ORDER BY created_at DESC LIMIT %s OFFSET %s",
			cgExpr, errCol, tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		)
		args = []any{owner.TenantID, owner.Kind, owner.ID, limit, offset}
	} else {
		q = fmt.Sprintf(
			"SELECT event_id, %s, tenant_id, scope_kind, scope_id, attempts, %s, created_at FROM %s WHERE state='dead' ORDER BY created_at DESC LIMIT %s OFFSET %s",
			cgExpr, errCol, tbl, d.Placeholder(1), d.Placeholder(2),
		)
		args = []any{limit, offset}
	}
	rows, err := s.queryRows(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeadEntry
	for rows.Next() {
		var e DeadEntry
		var rawC any
		if err := rows.Scan(&e.EventID, &e.ConsumerGroup, &e.TenantID, &e.ScopeKind, &e.ScopeID, &e.Attempts, &e.LastError, &rawC); err != nil {
			return nil, err
		}
		e.CreatedAt, _ = dbport.ParseTimestamp(rawC)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ReplayDeadBatch atomically resets dead-letter entries back to pending while
// preserving original event IDs and ScopeRef owners, requiring authorization
// and writing a mandatory platform/audit record in the same writable UOW.
func (s *Store) ReplayDeadBatch(ctx context.Context, authz policy.Authorizer, queue string, eventIDs []string, trace string) (int64, error) {
	if authz == nil || len(eventIDs) == 0 || len(eventIDs) > 200 || (queue != "outbox" && queue != "inbox") {
		return 0, scope.ErrInvalid
	}
	if err := policy.Require(ctx, authz, PermissionQueueReplay, nil); err != nil {
		return 0, err
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return 0, scope.ErrDenied
	}
	if err := uow.Check(ctx, true); err != nil {
		return 0, err
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return 0, err
	}
	d := s.dialect
	tbl := s.outboxTable()
	if queue == "inbox" {
		tbl = s.inboxTable()
	}
	nowP := dbport.TimestampParam(d, s.now())
	phs := make([]string, len(eventIDs))
	args := []any{nowP, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID}
	for i, id := range eventIDs {
		phs[i] = d.Placeholder(5 + i)
		args = append(args, strings.TrimSpace(id))
	}
	upd := fmt.Sprintf(
		"UPDATE %s SET state='pending', attempts=0, next_attempt_at=%s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND state='dead' AND event_id IN (%s)",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), strings.Join(phs, ","),
	)
	res, err := ex.Exec(ctx, upd, args...)
	if err != nil {
		return 0, err
	}
	rec := audit.NewRecorder(d)
	rec.Clock = s.clock
	ar := audit.Record{
		Action:   "events.dlq.replay",
		Resource: fmt.Sprintf("%s:%d", queue, res.RowsAffected),
		Result:   "replayed",
		Trace:    strings.TrimSpace(trace),
	}
	if err := rec.Record(ctx, ar); err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}
