// Package database implements durable three-database (PostgreSQL, MySQL,
// SQLite) storage adapters for modules/aiagent's three-layer storage model.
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

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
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

// MigrationsFor returns the aiagent SQL migrations for engine.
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

// Store persists conversations, messages, runs, tool calls, and invalidatable
// provider context snapshots across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

// NewStore validates db and returns a durable three-layer Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, aiagent.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

// Durable reports that this adapter persists records durably across restarts.
func (*Store) Durable() bool { return true }

// ConversationStore returns the ConversationStore adapter view.
func (s *Store) ConversationStore() aiagent.ConversationStore { return convStore{s} }

// RunStore returns the RunStore adapter view.
func (s *Store) RunStore() aiagent.RunStore { return runStore{s} }

// ContextStore returns the ProviderContextStore adapter view.
func (s *Store) ContextStore() aiagent.ProviderContextStore { return ctxStore{s} }

type convStore struct{ s *Store }
type runStore struct{ s *Store }
type ctxStore struct{ s *Store }

func (convStore) Durable() bool { return true }
func (runStore) Durable() bool  { return true }

type sqlRows interface {
	Next() bool
	Scan(dest ...any) error
	Close()
	Err() error
}

type stdRows struct{ *sql.Rows }

func (r stdRows) Close() { _ = r.Rows.Close() }

type queryExec interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
	query(ctx context.Context, query string, args ...any) (sqlRows, error)
	queryRow(ctx context.Context, query string, args ...any) dbport.Row
}

type uowExec struct{ ex dbport.Executor }

func (e uowExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.ex.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}
func (e uowExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	return e.ex.Query(ctx, query, args...)
}
func (e uowExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.ex.QueryRow(ctx, query, args...)
}

type stdExec struct{ db *sql.DB }

func (e stdExec) exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := e.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
func (e stdExec) query(ctx context.Context, query string, args ...any) (sqlRows, error) {
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return stdRows{Rows: rows}, nil
}
func (e stdExec) queryRow(ctx context.Context, query string, args ...any) dbport.Row {
	return e.db.QueryRowContext(ctx, query, args...)
}

func (s *Store) resolveExec(ctx context.Context) (queryExec, error) {
	ex, err := dbport.Current(ctx)
	if err == nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		return uowExec{ex: ex}, nil
	}
	if !errors.Is(err, uow.ErrRequired) {
		return nil, err
	}
	if cerr := ctx.Err(); cerr != nil {
		return nil, cerr
	}
	return stdExec{db: s.DB}, nil
}

func (c convStore) GetOrCreate(ctx context.Context, key aiagent.ConversationKey, now time.Time) (aiagent.ConversationRecord, error) {
	if !key.Valid() {
		return aiagent.ConversationRecord{}, aiagent.ErrInvalid
	}
	ex, err := c.s.resolveExec(ctx)
	if err != nil {
		return aiagent.ConversationRecord{}, err
	}
	d := c.s.Dialect.Effective()
	tbl := d.Table("pangolin_aiagent", "conversations")
	insSQL := d.InsertIgnoreSQL(tbl, []string{"tenant_id", "scope_kind", "scope_id", "principal_kind", "principal_id", "workspace_id", "conversation_id", "revision", "created_at", "updated_at"})
	if _, err := ex.exec(ctx, insSQL,
		key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID,
		key.WorkspaceID, key.ConversationID, 1, dbport.TimestampParam(d, now.UTC()), dbport.TimestampParam(d, now.UTC()),
	); err != nil {
		return aiagent.ConversationRecord{}, err
	}
	return c.load(ctx, ex, key)
}

func (c convStore) load(ctx context.Context, ex queryExec, key aiagent.ConversationKey) (aiagent.ConversationRecord, error) {
	d := c.s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT revision,created_at,updated_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND workspace_id=%s AND conversation_id=%s",
		d.Table("pangolin_aiagent", "conversations"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	var rec aiagent.ConversationRecord
	rec.Key = key
	var rawCreated, rawUpdated any
	err := ex.queryRow(ctx, q, key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID, key.WorkspaceID, key.ConversationID).Scan(&rec.Revision, &rawCreated, &rawUpdated)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return aiagent.ConversationRecord{}, aiagent.ErrNotFound
	}
	if err != nil {
		return aiagent.ConversationRecord{}, err
	}
	rec.CreatedAt, err = dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return aiagent.ConversationRecord{}, err
	}
	rec.UpdatedAt, err = dbport.ParseTimestamp(rawUpdated)
	if err != nil {
		return aiagent.ConversationRecord{}, err
	}
	mq := fmt.Sprintf(
		"SELECT message_json FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND workspace_id=%s AND conversation_id=%s ORDER BY seq ASC",
		d.Table("pangolin_aiagent", "messages"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	rows, err := ex.query(ctx, mq, key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID, key.WorkspaceID, key.ConversationID)
	if err != nil {
		return aiagent.ConversationRecord{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return aiagent.ConversationRecord{}, err
		}
		var msg ai.Message
		if err := json.Unmarshal([]byte(raw), &msg); err != nil {
			return aiagent.ConversationRecord{}, err
		}
		rec.Messages = append(rec.Messages, msg)
	}
	return rec, rows.Err()
}

func (c convStore) AppendMessagesCAS(ctx context.Context, key aiagent.ConversationKey, expectedRevision int64, messages []ai.Message, updatedAt time.Time) (aiagent.ConversationRecord, error) {
	if !key.Valid() || expectedRevision <= 0 {
		return aiagent.ConversationRecord{}, aiagent.ErrInvalid
	}
	ex, err := c.s.resolveExec(ctx)
	if err != nil {
		return aiagent.ConversationRecord{}, err
	}
	d := c.s.Dialect.Effective()
	updSQL := fmt.Sprintf(
		"UPDATE %s SET revision=revision+1, updated_at=%s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND workspace_id=%s AND conversation_id=%s AND revision=%s",
		d.Table("pangolin_aiagent", "conversations"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
	)
	affected, err := ex.exec(ctx, updSQL,
		dbport.TimestampParam(d, updatedAt.UTC()),
		key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID, key.WorkspaceID, key.ConversationID, expectedRevision,
	)
	if err != nil {
		return aiagent.ConversationRecord{}, err
	}
	if affected != 1 {
		return aiagent.ConversationRecord{}, aiagent.ErrConflict
	}
	var maxSeq int64
	seqSQL := fmt.Sprintf(
		"SELECT COALESCE(MAX(seq),0) FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND workspace_id=%s AND conversation_id=%s",
		d.Table("pangolin_aiagent", "messages"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	if err := ex.queryRow(ctx, seqSQL, key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID, key.WorkspaceID, key.ConversationID).Scan(&maxSeq); err != nil {
		return aiagent.ConversationRecord{}, err
	}
	insMsgSQL := fmt.Sprintf(
		"INSERT INTO %s (tenant_id,scope_kind,scope_id,principal_kind,principal_id,workspace_id,conversation_id,seq,message_json,created_at) VALUES (%s)",
		d.Table("pangolin_aiagent", "messages"),
		d.Placeholders(1, 10),
	)
	for i, msg := range messages {
		raw, err := json.Marshal(msg)
		if err != nil {
			return aiagent.ConversationRecord{}, err
		}
		if _, err := ex.exec(ctx, insMsgSQL,
			key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID,
			key.WorkspaceID, key.ConversationID, maxSeq+int64(i+1), string(raw), dbport.TimestampParam(d, updatedAt.UTC()),
		); err != nil {
			return aiagent.ConversationRecord{}, err
		}
	}
	return c.load(ctx, ex, key)
}

func (r runStore) Create(ctx context.Context, rec aiagent.RunRecord) (aiagent.RunRecord, error) {
	if rec.RunID == "" || rec.ConversationID == "" || scope.Validate(rec.Owner) != nil || rec.Principal.ID == "" {
		return aiagent.RunRecord{}, aiagent.ErrInvalid
	}
	ex, err := r.s.resolveExec(ctx)
	if err != nil {
		return aiagent.RunRecord{}, err
	}
	if rec.Revision <= 0 {
		rec.Revision = 1
	}
	usageJSON, _ := json.Marshal(rec.Usage)
	d := r.s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id,scope_kind,scope_id,run_id,conversation_id,workspace_id,principal_kind,principal_id,provider,model,auth_revision,policy_version,status,step_count,tool_call_count,usage_json,claim_token,final_text,last_error_code,revision,created_at,updated_at) VALUES (%s)",
		d.Table("pangolin_aiagent", "runs"),
		d.Placeholders(1, 22),
	)
	if _, err := ex.exec(ctx, q,
		rec.Owner.TenantID, rec.Owner.Kind, rec.Owner.ID, rec.RunID, rec.ConversationID, rec.WorkspaceID,
		rec.Principal.Kind, rec.Principal.ID, rec.Provider, rec.Model, rec.AuthRevision, rec.PolicyVersion,
		string(rec.Status), rec.StepCount, rec.ToolCallCount, string(usageJSON), rec.ClaimToken,
		rec.FinalText, rec.LastErrorCode, rec.Revision, dbport.TimestampParam(d, rec.CreatedAt.UTC()), dbport.TimestampParam(d, rec.UpdatedAt.UTC()),
	); err != nil {
		return aiagent.RunRecord{}, err
	}
	if err := r.upsertToolCalls(ctx, ex, rec); err != nil {
		return aiagent.RunRecord{}, err
	}
	return rec, nil
}

func (r runStore) Get(ctx context.Context, owner scope.ScopeRef, runID string) (aiagent.RunRecord, error) {
	if scope.Validate(owner) != nil || runID == "" {
		return aiagent.RunRecord{}, aiagent.ErrInvalid
	}
	ex, err := r.s.resolveExec(ctx)
	if err != nil {
		return aiagent.RunRecord{}, err
	}
	d := r.s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id,scope_kind,scope_id,run_id,conversation_id,workspace_id,principal_kind,principal_id,provider,model,auth_revision,policy_version,status,step_count,tool_call_count,usage_json,claim_token,final_text,last_error_code,revision,created_at,updated_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND run_id=%s",
		d.Table("pangolin_aiagent", "runs"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var rec aiagent.RunRecord
	var statusStr, usageJSON string
	var rawCreated, rawUpdated any
	err = ex.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID, runID).Scan(
		&rec.Owner.TenantID, &rec.Owner.Kind, &rec.Owner.ID, &rec.RunID, &rec.ConversationID, &rec.WorkspaceID,
		&rec.Principal.Kind, &rec.Principal.ID, &rec.Provider, &rec.Model, &rec.AuthRevision, &rec.PolicyVersion,
		&statusStr, &rec.StepCount, &rec.ToolCallCount, &usageJSON, &rec.ClaimToken,
		&rec.FinalText, &rec.LastErrorCode, &rec.Revision, &rawCreated, &rawUpdated,
	)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return aiagent.RunRecord{}, aiagent.ErrNotFound
	}
	if err != nil {
		return aiagent.RunRecord{}, err
	}
	rec.Status = aiagent.RunStatus(statusStr)
	_ = json.Unmarshal([]byte(usageJSON), &rec.Usage)
	rec.CreatedAt, err = dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return aiagent.RunRecord{}, err
	}
	rec.UpdatedAt, err = dbport.ParseTimestamp(rawUpdated)
	if err != nil {
		return aiagent.RunRecord{}, err
	}
	tq := fmt.Sprintf(
		"SELECT call_id,seq,tool_name,arguments_json,status,approval_id,result_text,is_error,created_at,updated_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND run_id=%s ORDER BY seq ASC",
		d.Table("pangolin_aiagent", "tool_calls"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	rows, err := ex.query(ctx, tq, owner.TenantID, owner.Kind, owner.ID, runID)
	if err != nil {
		return aiagent.RunRecord{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var tc aiagent.ToolCallRecord
		var argsStr, stStr string
		var rawErr, rawTC, rawTU any
		if err := rows.Scan(&tc.CallID, &tc.Seq, &tc.ToolName, &argsStr, &stStr, &tc.ApprovalID, &tc.Result, &rawErr, &rawTC, &rawTU); err != nil {
			return aiagent.RunRecord{}, err
		}
		tc.Arguments = []byte(argsStr)
		tc.Status = aiagent.ToolCallStatus(stStr)
		tc.IsError, _ = dbport.ParseBool(rawErr)
		tc.CreatedAt, _ = dbport.ParseTimestamp(rawTC)
		tc.UpdatedAt, _ = dbport.ParseTimestamp(rawTU)
		rec.ToolCalls = append(rec.ToolCalls, tc)
	}
	return rec, rows.Err()
}

func (r runStore) SaveCAS(ctx context.Context, owner scope.ScopeRef, runID string, expectedRevision int64, rec aiagent.RunRecord) (aiagent.RunRecord, error) {
	if scope.Validate(owner) != nil || runID == "" || expectedRevision <= 0 {
		return aiagent.RunRecord{}, aiagent.ErrInvalid
	}
	ex, err := r.s.resolveExec(ctx)
	if err != nil {
		return aiagent.RunRecord{}, err
	}
	usageJSON, _ := json.Marshal(rec.Usage)
	d := r.s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET provider=%s,model=%s,auth_revision=%s,policy_version=%s,status=%s,step_count=%s,tool_call_count=%s,usage_json=%s,claim_token=%s,final_text=%s,last_error_code=%s,updated_at=%s,revision=revision+1 WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND run_id=%s AND revision=%s",
		d.Table("pangolin_aiagent", "runs"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6),
		d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12),
		d.Placeholder(13), d.Placeholder(14), d.Placeholder(15), d.Placeholder(16), d.Placeholder(17),
	)
	affected, err := ex.exec(ctx, q,
		rec.Provider, rec.Model, rec.AuthRevision, rec.PolicyVersion, string(rec.Status), rec.StepCount,
		rec.ToolCallCount, string(usageJSON), rec.ClaimToken, rec.FinalText, rec.LastErrorCode,
		dbport.TimestampParam(d, rec.UpdatedAt.UTC()),
		owner.TenantID, owner.Kind, owner.ID, runID, expectedRevision,
	)
	if err != nil {
		return aiagent.RunRecord{}, err
	}
	if affected != 1 {
		return aiagent.RunRecord{}, aiagent.ErrConflict
	}
	if err := r.upsertToolCalls(ctx, ex, rec); err != nil {
		return aiagent.RunRecord{}, err
	}
	return r.Get(ctx, owner, runID)
}

func (r runStore) upsertToolCalls(ctx context.Context, ex queryExec, rec aiagent.RunRecord) error {
	d := r.s.Dialect.Effective()
	tbl := d.Table("pangolin_aiagent", "tool_calls")
	for _, tc := range rec.ToolCalls {
		var q string
		if d.Engine == dbport.EngineMySQL {
			q = fmt.Sprintf(
				"INSERT INTO %s (tenant_id,scope_kind,scope_id,run_id,call_id,seq,tool_name,arguments_json,status,approval_id,result_text,is_error,created_at,updated_at) VALUES (%s) ON DUPLICATE KEY UPDATE status=VALUES(status),approval_id=VALUES(approval_id),result_text=VALUES(result_text),is_error=VALUES(is_error),updated_at=VALUES(updated_at)",
				tbl, d.Placeholders(1, 14),
			)
		} else {
			q = fmt.Sprintf(
				"INSERT INTO %s (tenant_id,scope_kind,scope_id,run_id,call_id,seq,tool_name,arguments_json,status,approval_id,result_text,is_error,created_at,updated_at) VALUES (%s) ON CONFLICT (tenant_id,scope_kind,scope_id,run_id,call_id) DO UPDATE SET status=EXCLUDED.status,approval_id=EXCLUDED.approval_id,result_text=EXCLUDED.result_text,is_error=EXCLUDED.is_error,updated_at=EXCLUDED.updated_at",
				tbl, d.Placeholders(1, 14),
			)
		}
		if _, err := ex.exec(ctx, q,
			rec.Owner.TenantID, rec.Owner.Kind, rec.Owner.ID, rec.RunID, tc.CallID, tc.Seq,
			tc.ToolName, string(tc.Arguments), string(tc.Status), tc.ApprovalID, tc.Result,
			tc.IsError, dbport.TimestampParam(d, tc.CreatedAt.UTC()), dbport.TimestampParam(d, tc.UpdatedAt.UTC()),
		); err != nil {
			return err
		}
	}
	return nil
}

func (c ctxStore) Get(ctx context.Context, key aiagent.ProviderContextKey) (aiagent.ProviderContextSnapshot, error) {
	if scope.Validate(key.Owner) != nil || key.ConversationID == "" {
		return aiagent.ProviderContextSnapshot{}, aiagent.ErrInvalid
	}
	ex, err := c.s.resolveExec(ctx)
	if err != nil {
		return aiagent.ProviderContextSnapshot{}, err
	}
	d := c.s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT provider,model,auth_revision,policy_version,context_revision,opaque_context,compacted_at,revision,updated_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND workspace_id=%s AND conversation_id=%s",
		d.Table("pangolin_aiagent", "provider_contexts"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	var snap aiagent.ProviderContextSnapshot
	snap.Key = key
	var rawCmp, rawUpd any
	err = ex.queryRow(ctx, q, key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID, key.WorkspaceID, key.ConversationID).Scan(
		&snap.Provider, &snap.Model, &snap.AuthRevision, &snap.PolicyVersion, &snap.ContextRevision, &snap.OpaqueContext, &rawCmp, &snap.Revision, &rawUpd,
	)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return aiagent.ProviderContextSnapshot{}, aiagent.ErrNotFound
	}
	if err != nil {
		return aiagent.ProviderContextSnapshot{}, err
	}
	if rawCmp != nil {
		if s, ok := rawCmp.(string); !ok || s != "" {
			snap.CompactedAt, _ = dbport.ParseTimestamp(rawCmp)
		}
	}
	snap.UpdatedAt, _ = dbport.ParseTimestamp(rawUpd)
	return snap, nil
}

func (c ctxStore) SaveCAS(ctx context.Context, key aiagent.ProviderContextKey, expectedRevision int64, snap aiagent.ProviderContextSnapshot) (aiagent.ProviderContextSnapshot, error) {
	if scope.Validate(key.Owner) != nil || key.ConversationID == "" {
		return aiagent.ProviderContextSnapshot{}, aiagent.ErrInvalid
	}
	ex, err := c.s.resolveExec(ctx)
	if err != nil {
		return aiagent.ProviderContextSnapshot{}, err
	}
	d := c.s.Dialect.Effective()
	tbl := d.Table("pangolin_aiagent", "provider_contexts")
	var cmpParam any
	if !snap.CompactedAt.IsZero() {
		cmpParam = dbport.TimestampParam(d, snap.CompactedAt.UTC())
	}
	if expectedRevision == 0 {
		q := fmt.Sprintf(
			"INSERT INTO %s (tenant_id,scope_kind,scope_id,principal_kind,principal_id,workspace_id,conversation_id,provider,model,auth_revision,policy_version,context_revision,opaque_context,compacted_at,revision,updated_at) VALUES (%s)",
			tbl, d.Placeholders(1, 16),
		)
		if _, err := ex.exec(ctx, q,
			key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID,
			key.WorkspaceID, key.ConversationID, snap.Provider, snap.Model, snap.AuthRevision,
			snap.PolicyVersion, 1, snap.OpaqueContext, cmpParam, 1, dbport.TimestampParam(d, snap.UpdatedAt.UTC()),
		); err != nil {
			return aiagent.ProviderContextSnapshot{}, aiagent.ErrConflict
		}
		return c.Get(ctx, key)
	}
	q := fmt.Sprintf(
		"UPDATE %s SET provider=%s,model=%s,auth_revision=%s,policy_version=%s,context_revision=context_revision+1,opaque_context=%s,compacted_at=%s,revision=revision+1,updated_at=%s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND workspace_id=%s AND conversation_id=%s AND revision=%s",
		tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
		d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9), d.Placeholder(10),
		d.Placeholder(11), d.Placeholder(12), d.Placeholder(13), d.Placeholder(14), d.Placeholder(15),
	)
	affected, err := ex.exec(ctx, q,
		snap.Provider, snap.Model, snap.AuthRevision, snap.PolicyVersion, snap.OpaqueContext,
		cmpParam, dbport.TimestampParam(d, snap.UpdatedAt.UTC()),
		key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID,
		key.WorkspaceID, key.ConversationID, expectedRevision,
	)
	if err != nil {
		return aiagent.ProviderContextSnapshot{}, err
	}
	if affected != 1 {
		return aiagent.ProviderContextSnapshot{}, aiagent.ErrConflict
	}
	return c.Get(ctx, key)
}

func (c ctxStore) Invalidate(ctx context.Context, key aiagent.ProviderContextKey, _ time.Time) error {
	ex, err := c.s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := c.s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND principal_kind=%s AND principal_id=%s AND workspace_id=%s AND conversation_id=%s",
		d.Table("pangolin_aiagent", "provider_contexts"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7),
	)
	_, err = ex.exec(ctx, q, key.Owner.TenantID, key.Owner.Kind, key.Owner.ID, key.Principal.Kind, key.Principal.ID, key.WorkspaceID, key.ConversationID)
	return err
}
