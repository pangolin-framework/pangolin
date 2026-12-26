// Package database implements dialect-neutral storage for modules/approval
// across PostgreSQL (FORCE RLS), MySQL 8.4 (utf8mb4_bin), and SQLite (4960010).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/pangolin-framework/pangolin/modules/approval"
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

type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ approval.Store = (*Store)(nil)
var _ approval.TaskAdminStore = (*Store)(nil)
var _ approval.StageRoundStore = (*Store)(nil)

func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, approval.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) reqTbl() string  { return s.Dialect.Effective().Table("pangolin_approval", "requests") }
func (s *Store) taskTbl() string { return s.Dialect.Effective().Table("pangolin_approval", "tasks") }
func (s *Store) delTbl() string  { return s.Dialect.Effective().Table("pangolin_approval", "delegations") }

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

func (s *Store) readRow(ctx context.Context, q string, args ...any) (dbport.Row, error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return ex.QueryRow(ctx, q, args...), nil
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	return s.DB.QueryRowContext(ctx, q, args...), nil
}

func (s *Store) readRows(ctx context.Context, q string, args ...any) (dbport.Rows, error) {
	if ex, err := dbport.Current(ctx); err == nil {
		return ex.Query(ctx, q, args...)
	} else if !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{rows}, nil
}

func (s *Store) InsertRequest(ctx context.Context, req approval.Request) error {
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, req.CreatedAt.UTC())
	round := req.CurrentStageRound
	if round <= 0 {
		round = 1
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, workflow_instance_id, resource_type, resource_id, snapshot_hash, maker_kind, maker_id, current_stage, current_stage_round, quorum_mode, quorum_required, status, version, created_at, updated_at) VALUES (%s)",
		s.reqTbl(), d.Placeholders(1, 18),
	)
	_, err = ex.Exec(ctx, q, req.ID, req.TenantID, req.ScopeKind, req.ScopeID, req.WorkflowInstanceID, req.ResourceType, req.ResourceID, req.SnapshotHash, req.Maker.Kind, req.Maker.ID, req.CurrentStage, round, string(req.QuorumMode), req.QuorumRequired, req.Status, req.Version, ts, ts)
	return err
}

func (s *Store) GetRequest(ctx context.Context, id string) (approval.Request, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return approval.Request{}, false, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, workflow_instance_id, resource_type, resource_id, snapshot_hash, maker_kind, maker_id, current_stage, current_stage_round, quorum_mode, quorum_required, status, version, created_at, updated_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.reqTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	row, err := s.readRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
	if err != nil {
		return approval.Request{}, false, err
	}
	var req approval.Request
	var modeStr string
	var rawC, rawU any
	if err := row.Scan(&req.ID, &req.TenantID, &req.ScopeKind, &req.ScopeID, &req.WorkflowInstanceID, &req.ResourceType, &req.ResourceID, &req.SnapshotHash, &req.Maker.Kind, &req.Maker.ID, &req.CurrentStage, &req.CurrentStageRound, &modeStr, &req.QuorumRequired, &req.Status, &req.Version, &rawC, &rawU); err != nil {
		if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return approval.Request{}, false, nil
		}
		return approval.Request{}, false, err
	}
	req.QuorumMode = approval.QuorumMode(modeStr)
	req.CreatedAt, _ = dbport.ParseTimestamp(rawC)
	req.UpdatedAt, _ = dbport.ParseTimestamp(rawU)
	return req, true, nil
}

func (s *Store) UpdateRequestStatus(ctx context.Context, id, status string, expectedVersion int64, updatedAt time.Time) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET status = %s, version = version + 1, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND version = %s",
		s.reqTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	res, err := ex.Exec(ctx, q, status, dbport.TimestampParam(d, updatedAt.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id, expectedVersion)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return approval.ErrConflict
	}
	return nil
}

func (s *Store) InsertTask(ctx context.Context, t approval.Task) error {
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	round := t.StageRound
	if round <= 0 {
		round = 1
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, request_id, stage, stage_round, assignee_kind, assignee_id, state, created_at) VALUES (%s)",
		s.taskTbl(), d.Placeholders(1, 11),
	)
	_, err = ex.Exec(ctx, q, t.ID, t.TenantID, t.ScopeKind, t.ScopeID, t.RequestID, t.Stage, round, t.Assignee.Kind, t.Assignee.ID, t.State, dbport.TimestampParam(d, t.CreatedAt.UTC()))
	return err
}

func (s *Store) GetTask(ctx context.Context, id string) (approval.Task, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return approval.Task{}, false, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, request_id, stage, stage_round, assignee_kind, assignee_id, state, acted_by_id, delegated_from_id, comment, created_at, acted_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s",
		s.taskTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	row, err := s.readRow(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
	if err != nil {
		return approval.Task{}, false, err
	}
	t, err := scanTask(row)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return approval.Task{}, false, nil
	}
	if err != nil {
		return approval.Task{}, false, err
	}
	return t, true, nil
}

func (s *Store) ListTasksByRequestStage(ctx context.Context, requestID, stage string) ([]approval.Task, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, request_id, stage, stage_round, assignee_kind, assignee_id, state, acted_by_id, delegated_from_id, comment, created_at, acted_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND request_id = %s AND stage = %s ORDER BY created_at ASC",
		s.taskTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	return s.queryTasks(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, requestID, stage)
}

func (s *Store) ListTasksByRequestStageRound(ctx context.Context, requestID, stage string, stageRound int64) ([]approval.Task, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, request_id, stage, stage_round, assignee_kind, assignee_id, state, acted_by_id, delegated_from_id, comment, created_at, acted_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND request_id = %s AND stage = %s AND stage_round = %s ORDER BY created_at ASC",
		s.taskTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	return s.queryTasks(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, requestID, stage, stageRound)
}

func (s *Store) ListPendingTasksForAssignee(ctx context.Context, assignee scope.PrincipalRef, limit int) ([]approval.Task, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	if limit <= 0 {
		limit = 50
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, request_id, stage, stage_round, assignee_kind, assignee_id, state, acted_by_id, delegated_from_id, comment, created_at, acted_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND assignee_kind = %s AND assignee_id = %s AND state = 'pending' ORDER BY created_at ASC LIMIT %s",
		s.taskTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	return s.queryTasks(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, assignee.Kind, assignee.ID, limit)
}

func (s *Store) CompleteTask(ctx context.Context, id, state, actedByID, delegatedFromID, comment string, actedAt time.Time) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = %s, acted_by_id = %s, delegated_from_id = %s, comment = %s, acted_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND state = 'pending'",
		s.taskTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
	)
	res, err := ex.Exec(ctx, q, state, actedByID, delegatedFromID, comment, dbport.TimestampParam(d, actedAt.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return approval.ErrConflict
	}
	return nil
}

func (s *Store) CancelPendingTasks(ctx context.Context, requestID, stage string, actedAt time.Time) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET state = 'cancelled', acted_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND request_id = %s AND stage = %s AND state = 'pending'",
		s.taskTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	_, err = ex.Exec(ctx, q, dbport.TimestampParam(d, actedAt.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, requestID, stage)
	return err
}

func (s *Store) ReassignTask(ctx context.Context, id string, newAssignee scope.PrincipalRef, comment string) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET assignee_kind = %s, assignee_id = %s, comment = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND state = 'pending'",
		s.taskTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	res, err := ex.Exec(ctx, q, newAssignee.Kind, newAssignee.ID, comment, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return approval.ErrConflict
	}
	return nil
}

func (s *Store) UpdateRequestStage(ctx context.Context, id, stage string, expectedVersion int64, updatedAt time.Time) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET current_stage = %s, current_stage_round = current_stage_round + 1, version = version + 1, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND version = %s AND status = 'pending'",
		s.reqTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	res, err := ex.Exec(ctx, q, stage, dbport.TimestampParam(d, updatedAt.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id, expectedVersion)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return approval.ErrConflict
	}
	return nil
}

func (s *Store) UpdateRequestStageRound(ctx context.Context, id, stage string, stageRound int64, quorumRequired int, expectedVersion int64, updatedAt time.Time) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET current_stage = %s, current_stage_round = %s, quorum_required = %s, version = version + 1, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND version = %s AND status = 'pending'",
		s.reqTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
	)
	res, err := ex.Exec(ctx, q, stage, stageRound, quorumRequired, dbport.TimestampParam(d, updatedAt.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id, expectedVersion)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return approval.ErrConflict
	}
	return nil
}

func (s *Store) UpdateRequestQuorum(ctx context.Context, id string, quorumRequired int, expectedVersion int64, updatedAt time.Time) error {
	b, ok := scope.Current(ctx)
	if !ok {
		return scope.ErrDenied
	}
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET quorum_required = %s, version = version + 1, updated_at = %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND version = %s AND status = 'pending'",
		s.reqTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	res, err := ex.Exec(ctx, q, quorumRequired, dbport.TimestampParam(d, updatedAt.UTC()), b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, id, expectedVersion)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return approval.ErrConflict
	}
	return nil
}

func (s *Store) InsertDelegation(ctx context.Context, del approval.Delegation) error {
	ex, err := dbport.Current(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (id, tenant_id, scope_kind, scope_id, delegator_id, delegatee_id, starts_at, ends_at, revoked, created_at) VALUES (%s)",
		s.delTbl(), d.Placeholders(1, 10),
	)
	_, err = ex.Exec(ctx, q, del.ID, del.TenantID, del.ScopeKind, del.ScopeID, del.DelegatorID, del.DelegateeID, dbport.TimestampParam(d, del.StartsAt.UTC()), dbport.TimestampParam(d, del.EndsAt.UTC()), del.Revoked, dbport.TimestampParam(d, del.CreatedAt.UTC()))
	return err
}

func (s *Store) ListActiveDelegations(ctx context.Context, at time.Time) ([]approval.Delegation, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return nil, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	ts := dbport.TimestampParam(d, at.UTC())
	q := fmt.Sprintf(
		"SELECT id, tenant_id, scope_kind, scope_id, delegator_id, delegatee_id, starts_at, ends_at, revoked, created_at FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND revoked = %s AND starts_at <= %s AND ends_at > %s",
		s.delTbl(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
	)
	rows, err := s.readRows(ctx, q, b.Ref.TenantID, b.Ref.Kind, b.Ref.ID, false, ts, ts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []approval.Delegation
	for rows.Next() {
		var del approval.Delegation
		var rawS, rawE, rawC any
		var rawRev any
		if err := rows.Scan(&del.ID, &del.TenantID, &del.ScopeKind, &del.ScopeID, &del.DelegatorID, &del.DelegateeID, &rawS, &rawE, &rawRev, &rawC); err != nil {
			return nil, err
		}
		del.StartsAt, _ = dbport.ParseTimestamp(rawS)
		del.EndsAt, _ = dbport.ParseTimestamp(rawE)
		del.Revoked, _ = dbport.ParseBool(rawRev)
		del.CreatedAt, _ = dbport.ParseTimestamp(rawC)
		out = append(out, del)
	}
	return out, rows.Err()
}

func (s *Store) queryTasks(ctx context.Context, q string, args ...any) ([]approval.Task, error) {
	rows, err := s.readRows(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []approval.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func scanTask(r interface{ Scan(...any) error }) (approval.Task, error) {
	var t approval.Task
	var rawC, rawA any
	if err := r.Scan(&t.ID, &t.TenantID, &t.ScopeKind, &t.ScopeID, &t.RequestID, &t.Stage, &t.StageRound, &t.Assignee.Kind, &t.Assignee.ID, &t.State, &t.ActedByID, &t.DelegatedFromID, &t.Comment, &rawC, &rawA); err != nil {
		return approval.Task{}, err
	}
	t.CreatedAt, _ = dbport.ParseTimestamp(rawC)
	if rawA != nil {
		if ts, err := dbport.ParseTimestamp(rawA); err == nil {
			t.ActedAt = &ts
		}
	}
	return t, nil
}
