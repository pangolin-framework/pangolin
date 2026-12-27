// Package database implements dialect-neutral persistence for modules/workflow
// across PostgreSQL (with FORCE RLS), MySQL 8.4, and SQLite (migration 4800005_workflow.sql).
package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/workflow"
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

// MigrationsFor returns the workflow SQL migrations for engine.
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

// Store implements workflow.Store across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore creates a dialect-neutral workflow Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, workflow.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

func (s *Store) instancesTable() string {
	return s.Dialect.Effective().Table("pangolin_workflow", "instances")
}
func (s *Store) eventsTable() string {
	return s.Dialect.Effective().Table("pangolin_workflow", "events")
}
func (s *Store) subsTable() string {
	return s.Dialect.Effective().Table("pangolin_workflow", "subscriptions")
}
func (s *Store) errorsTable() string {
	return s.Dialect.Effective().Table("pangolin_workflow", "errors")
}

func (s *Store) lockClause() string {
	if s.Dialect.Effective().Engine == dbport.EngineSQLite {
		return ""
	}
	return " FOR UPDATE SKIP LOCKED"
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

type dbRunner struct{ db *sql.DB }

func (r dbRunner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return aff, nil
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
	exec, err := dbport.Current(ctx)
	if err == nil && exec != nil {
		return uowRunner{e: exec}, nil
	}
	if errors.Is(err, uow.ErrRequired) {
		return dbRunner{db: s.DB}, nil
	}
	return nil, err
}

func scopeOwner(ctx context.Context, tenantID string) (string, string, bool, error) {
	b, ok := scope.Current(ctx)
	if !ok {
		return "", "", false, nil
	}
	if tenantID != "" && b.Ref.TenantID != tenantID {
		return "", "", false, scope.ErrDenied
	}
	return b.Ref.Kind, b.Ref.ID, true, nil
}

const instanceCols = "id, tenant_id, scope_kind, scope_id, workflow_name, definition_version, status, current_step, state_json, state_format, version, wait_event_name, wait_event_key, next_wake_at, retry_count, created_at, updated_at, completed_at"

func scanInstance(r dbport.Row) (workflow.Instance, error) {
	var inst workflow.Instance
	var statusStr string
	var rawWake, rawCreated, rawUpdated, rawCompleted any
	if err := r.Scan(
		&inst.ID, &inst.TenantID, &inst.ScopeKind, &inst.ScopeID,
		&inst.WorkflowName, &inst.DefinitionVersion, &statusStr, &inst.CurrentStep, &inst.StateJSON, &inst.StateFormat,
		&inst.Version, &inst.WaitEventName, &inst.WaitEventKey, &rawWake, &inst.RetryCount,
		&rawCreated, &rawUpdated, &rawCompleted,
	); err != nil {
		return workflow.Instance{}, err
	}
	inst.Status = workflow.Status(statusStr)
	if rawWake != nil {
		ts, err := dbport.ParseTimestamp(rawWake)
		if err != nil {
			return workflow.Instance{}, err
		}
		inst.NextWakeAt = &ts
	}
	createdAt, err := dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return workflow.Instance{}, err
	}
	inst.CreatedAt = createdAt
	updatedAt, err := dbport.ParseTimestamp(rawUpdated)
	if err != nil {
		return workflow.Instance{}, err
	}
	inst.UpdatedAt = updatedAt
	if rawCompleted != nil {
		ts, err := dbport.ParseTimestamp(rawCompleted)
		if err != nil {
			return workflow.Instance{}, err
		}
		inst.CompletedAt = &ts
	}
	return inst, nil
}

func optTS(d dbport.Dialect, t *time.Time) any {
	if t == nil {
		return nil
	}
	return dbport.TimestampParam(d, t.UTC())
}

func (s *Store) InsertInstance(ctx context.Context, inst workflow.Instance) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	if b, ok := scope.Current(ctx); ok {
		if b.Ref.TenantID != inst.TenantID || b.Ref.Kind != inst.ScopeKind || b.Ref.ID != inst.ScopeID {
			return scope.ErrDenied
		}
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", s.instancesTable(), instanceCols, d.Placeholders(1, 18))
	_, err = r.exec(ctx, q,
		inst.ID, inst.TenantID, inst.ScopeKind, inst.ScopeID,
		inst.WorkflowName, inst.DefinitionVersion, string(inst.Status), inst.CurrentStep, inst.StateJSON, inst.StateFormat,
		inst.Version, inst.WaitEventName, inst.WaitEventKey, optTS(d, inst.NextWakeAt), inst.RetryCount,
		dbport.TimestampParam(d, inst.CreatedAt.UTC()), dbport.TimestampParam(d, inst.UpdatedAt.UTC()), optTS(d, inst.CompletedAt),
	)
	if dbport.IsUniqueViolation(err) {
		return workflow.ErrConflict
	}
	return err
}

func (s *Store) GetInstance(ctx context.Context, tenantID, instanceID string) (workflow.Instance, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return workflow.Instance{}, false, err
	}
	if b, ok := scope.Current(ctx); ok && b.Ref.TenantID != tenantID {
		return workflow.Instance{}, false, scope.ErrDenied
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("SELECT %s FROM %s WHERE tenant_id = %s AND id = %s",
		instanceCols, s.instancesTable(), d.Placeholder(1), d.Placeholder(2))
	inst, err := scanInstance(r.queryRow(ctx, q, tenantID, instanceID))
	if errors.Is(err, sql.ErrNoRows) {
		return workflow.Instance{}, false, nil
	}
	if err != nil {
		return workflow.Instance{}, false, err
	}
	return inst, true, nil
}

func (s *Store) UpdateInstance(ctx context.Context, inst workflow.Instance, expectedVersion int64) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	if b, ok := scope.Current(ctx); ok {
		if b.Ref.TenantID != inst.TenantID || b.Ref.Kind != inst.ScopeKind || b.Ref.ID != inst.ScopeID {
			return scope.ErrDenied
		}
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET status = %s, current_step = %s, state_json = %s, state_format = %s, version = %s, "+
			"wait_event_name = %s, wait_event_key = %s, next_wake_at = %s, retry_count = %s, updated_at = %s, completed_at = %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND id = %s AND version = %s",
		s.instancesTable(),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10), d.Placeholder(11),
		d.Placeholder(12), d.Placeholder(13), d.Placeholder(14), d.Placeholder(15), d.Placeholder(16),
	)
	aff, err := r.exec(ctx, q,
		string(inst.Status), inst.CurrentStep, inst.StateJSON, inst.StateFormat, inst.Version,
		inst.WaitEventName, inst.WaitEventKey, optTS(d, inst.NextWakeAt), inst.RetryCount,
		dbport.TimestampParam(d, inst.UpdatedAt.UTC()), optTS(d, inst.CompletedAt),
		inst.TenantID, inst.ScopeKind, inst.ScopeID, inst.ID, expectedVersion,
	)
	if err != nil {
		return err
	}
	if aff == 0 {
		return workflow.ErrConflict
	}
	return nil
}

func (s *Store) ListInstances(ctx context.Context, tenantID string, filter workflow.ListFilter) ([]workflow.Instance, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	scopeKind, scopeID, hasScope, err := scopeOwner(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	where := []string{fmt.Sprintf("tenant_id = %s", d.Placeholder(1))}
	args := []any{tenantID}
	idx := 2
	if hasScope {
		where = append(where, fmt.Sprintf("scope_kind = %s", d.Placeholder(idx)))
		args = append(args, scopeKind)
		idx++
		where = append(where, fmt.Sprintf("scope_id = %s", d.Placeholder(idx)))
		args = append(args, scopeID)
		idx++
	}
	if strings.TrimSpace(filter.WorkflowName) != "" {
		where = append(where, fmt.Sprintf("workflow_name = %s", d.Placeholder(idx)))
		args = append(args, strings.TrimSpace(filter.WorkflowName))
		idx++
	}
	if filter.Status != "" {
		where = append(where, fmt.Sprintf("status = %s", d.Placeholder(idx)))
		args = append(args, string(filter.Status))
		idx++
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	offset := max(0, filter.Offset)
	args = append(args, limit, offset)
	q := fmt.Sprintf("SELECT %s FROM %s WHERE %s ORDER BY created_at DESC LIMIT %s OFFSET %s",
		instanceCols, s.instancesTable(), strings.Join(where, " AND "), d.Placeholder(idx), d.Placeholder(idx+1))
	rows, err := r.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]workflow.Instance, 0)
	for rows.Next() {
		inst, err := scanInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

func (s *Store) ListDueInstances(ctx context.Context, now time.Time, limit int) ([]workflow.Instance, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT %s FROM %s WHERE status IN (%s, %s) AND next_wake_at IS NOT NULL AND next_wake_at <= %s ORDER BY next_wake_at ASC LIMIT %s",
		instanceCols, s.instancesTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := r.query(ctx, q, string(workflow.StatusRunning), string(workflow.StatusWaiting), dbport.TimestampParam(d, now.UTC()), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []workflow.Instance
	for rows.Next() {
		inst, err := scanInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

func (s *Store) InsertEvent(ctx context.Context, ev workflow.EventRecord) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	scopeKind, scopeID, _, err := scopeOwner(ctx, ev.TenantID)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("INSERT INTO %s (id, tenant_id, scope_kind, scope_id, event_name, event_key, payload_json, published_at, consumed_at) VALUES (%s)",
		s.eventsTable(), d.Placeholders(1, 9))
	_, err = r.exec(ctx, q,
		ev.ID, ev.TenantID, scopeKind, scopeID, ev.EventName, ev.EventKey, ev.PayloadJSON,
		dbport.TimestampParam(d, ev.PublishedAt.UTC()), optTS(d, ev.ConsumedAt),
	)
	return err
}

const maxConsumeAttempts = 8

func (s *Store) ConsumeUnconsumedEvent(ctx context.Context, tenantID, eventName, eventKey string, consumedAt time.Time) (workflow.EventRecord, bool, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return workflow.EventRecord{}, false, err
	}
	scopeKind, scopeID, _, err := scopeOwner(ctx, tenantID)
	if err != nil {
		return workflow.EventRecord{}, false, err
	}
	d := s.Dialect.Effective()
	qSel := fmt.Sprintf(
		"SELECT id, tenant_id, event_name, event_key, payload_json, published_at FROM %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND event_name = %s AND event_key = %s AND consumed_at IS NULL "+
			"ORDER BY published_at ASC, id ASC LIMIT 1%s",
		s.eventsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), s.lockClause(),
	)
	qUpd := fmt.Sprintf(
		"UPDATE %s SET consumed_at = %s WHERE id = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND consumed_at IS NULL",
		s.eventsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	for range maxConsumeAttempts {
		var ev workflow.EventRecord
		var rawPub any
		err := r.queryRow(ctx, qSel, tenantID, scopeKind, scopeID, eventName, eventKey).Scan(
			&ev.ID, &ev.TenantID, &ev.EventName, &ev.EventKey, &ev.PayloadJSON, &rawPub,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return workflow.EventRecord{}, false, nil
		}
		if err != nil {
			return workflow.EventRecord{}, false, err
		}
		ts, err := dbport.ParseTimestamp(rawPub)
		if err != nil {
			return workflow.EventRecord{}, false, err
		}
		ev.PublishedAt = ts

		aff, err := r.exec(ctx, qUpd, dbport.TimestampParam(d, consumedAt.UTC()), ev.ID, tenantID, scopeKind, scopeID)
		if err != nil {
			return workflow.EventRecord{}, false, err
		}
		if aff == 0 {
			continue
		}
		t := consumedAt.UTC()
		ev.ConsumedAt = &t
		return ev, true, nil
	}
	return workflow.EventRecord{}, false, nil
}

func (s *Store) UpsertSubscription(ctx context.Context, sub workflow.Subscription) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	scopeKind, scopeID, _, err := scopeOwner(ctx, sub.TenantID)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := d.InsertIgnoreSQL(s.subsTable(), []string{"id", "tenant_id", "scope_kind", "scope_id", "instance_id", "event_name", "event_key", "created_at"})
	_, err = r.exec(ctx, q, sub.ID, sub.TenantID, scopeKind, scopeID, sub.InstanceID, sub.EventName, sub.EventKey, dbport.TimestampParam(d, sub.CreatedAt.UTC()))
	return err
}

func (s *Store) FindSubscriptions(ctx context.Context, tenantID, eventName, eventKey string) ([]workflow.Subscription, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	scopeKind, scopeID, _, err := scopeOwner(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT id, tenant_id, instance_id, event_name, event_key, created_at FROM %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND event_name = %s AND event_key = %s ORDER BY created_at ASC",
		s.subsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	rows, err := r.query(ctx, q, tenantID, scopeKind, scopeID, eventName, eventKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []workflow.Subscription
	for rows.Next() {
		var sub workflow.Subscription
		var rawCreated any
		if err := rows.Scan(&sub.ID, &sub.TenantID, &sub.InstanceID, &sub.EventName, &sub.EventKey, &rawCreated); err != nil {
			return nil, err
		}
		ts, err := dbport.ParseTimestamp(rawCreated)
		if err != nil {
			return nil, err
		}
		sub.CreatedAt = ts
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSubscriptionsForInstance(ctx context.Context, tenantID, instanceID string) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	scopeKind, scopeID, hasScope, err := scopeOwner(ctx, tenantID)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	if hasScope {
		q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND instance_id = %s",
			s.subsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		_, err = r.exec(ctx, q, tenantID, scopeKind, scopeID, instanceID)
		return err
	}
	q := fmt.Sprintf("DELETE FROM %s WHERE tenant_id = %s AND instance_id = %s",
		s.subsTable(), d.Placeholder(1), d.Placeholder(2))
	_, err = r.exec(ctx, q, tenantID, instanceID)
	return err
}

func (s *Store) InsertError(ctx context.Context, rec workflow.ErrorRecord) error {
	r, err := s.runner(ctx)
	if err != nil {
		return err
	}
	scopeKind, scopeID, _, err := scopeOwner(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf("INSERT INTO %s (id, tenant_id, scope_kind, scope_id, instance_id, step_name, message, attempt, occurred_at) VALUES (%s)",
		s.errorsTable(), d.Placeholders(1, 9))
	_, err = r.exec(ctx, q,
		rec.ID, rec.TenantID, scopeKind, scopeID, rec.InstanceID, rec.StepName, rec.Message, rec.Attempt,
		dbport.TimestampParam(d, rec.OccurredAt.UTC()),
	)
	return err
}

func (s *Store) ListErrors(ctx context.Context, tenantID, instanceID string) ([]workflow.ErrorRecord, error) {
	r, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	scopeKind, scopeID, hasScope, err := scopeOwner(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	var rows dbport.Rows
	if hasScope {
		q := fmt.Sprintf("SELECT id, tenant_id, instance_id, step_name, message, attempt, occurred_at FROM %s "+
			"WHERE tenant_id = %s AND scope_kind = %s AND scope_id = %s AND instance_id = %s ORDER BY occurred_at DESC",
			s.errorsTable(), d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		rows, err = r.query(ctx, q, tenantID, scopeKind, scopeID, instanceID)
	} else {
		q := fmt.Sprintf("SELECT id, tenant_id, instance_id, step_name, message, attempt, occurred_at FROM %s "+
			"WHERE tenant_id = %s AND instance_id = %s ORDER BY occurred_at DESC",
			s.errorsTable(), d.Placeholder(1), d.Placeholder(2))
		rows, err = r.query(ctx, q, tenantID, instanceID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []workflow.ErrorRecord
	for rows.Next() {
		var rec workflow.ErrorRecord
		var rawAt any
		if err := rows.Scan(&rec.ID, &rec.TenantID, &rec.InstanceID, &rec.StepName, &rec.Message, &rec.Attempt, &rawAt); err != nil {
			return nil, err
		}
		ts, err := dbport.ParseTimestamp(rawAt)
		if err != nil {
			return nil, err
		}
		rec.OccurredAt = ts
		out = append(out, rec)
	}
	return out, rows.Err()
}

var _ workflow.Store = (*Store)(nil)
