// Package database implements the official durable three-database
// (PostgreSQL, MySQL, SQLite) aitools.ApprovalStore adapter.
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

	"github.com/pangolin-framework/pangolin/modules/aitools"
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

// MigrationsFor returns the aitools approval SQL migrations for engine.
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

// Store persists tool approvals across PostgreSQL, MySQL, and SQLite.
// Operations participate in an active persistence/uow transaction when present
// via database.Current(ctx); otherwise they use DB directly.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ aitools.ApprovalStore = (*Store)(nil)

// NewStore validates db and returns a durable ApprovalStore.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, aitools.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

// Durable reports that this store persists approvals across process restarts.
func (*Store) Durable() bool { return true }

type queryExec interface {
	exec(ctx context.Context, query string, args ...any) (int64, error)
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

// Create inserts a new approval record scoped strictly to rec.Owner.
func (s *Store) Create(ctx context.Context, rec aitools.ApprovalRecord) (aitools.ApprovalRecord, error) {
	if rec.ApprovalID == "" || scope.Validate(rec.Owner) != nil || rec.ToolName == "" {
		return aitools.ApprovalRecord{}, aitools.ErrInvalid
	}
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return aitools.ApprovalRecord{}, err
	}
	if rec.Revision <= 0 {
		rec.Revision = 1
	}
	authJSON, err := json.Marshal(rec.AuthSource)
	if err != nil {
		return aitools.ApprovalRecord{}, err
	}
	actorKind, actorID := "", ""
	if rec.Actor != nil {
		actorKind, actorID = rec.Actor.Kind, rec.Actor.ID
	}
	decByKind, decByID := "", ""
	if rec.DecidedBy != nil {
		decByKind, decByID = rec.DecidedBy.Kind, rec.DecidedBy.ID
	}
	d := s.Dialect.Effective()
	var expParam any
	if !rec.ExpiresAt.IsZero() {
		expParam = dbport.TimestampParam(d, rec.ExpiresAt.UTC())
	}
	var decAtParam any
	if rec.DecidedAt != nil && !rec.DecidedAt.IsZero() {
		decAtParam = dbport.TimestampParam(d, rec.DecidedAt.UTC())
	}
	encArgs := rec.EncryptedArgs
	if encArgs == nil {
		encArgs = []byte{}
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id,scope_kind,scope_id,approval_id,parent_approval_id,initiator_kind,initiator_id,actor_kind,actor_id,auth_source_json,workspace_id,run_id,call_id,tool_source,tool_name,tool_version,schema_hash,args_digest,encrypted_args,idempotency_op,idempotency_key,status,expires_at,decided_by_kind,decided_by_id,decided_at,decision_reason,claim_token,revision,created_at,updated_at) VALUES (%s)",
		d.Table("pangolin_aitools", "approvals"),
		d.Placeholders(1, 31),
	)
	if _, err := ex.exec(ctx, q,
		rec.Owner.TenantID, rec.Owner.Kind, rec.Owner.ID, rec.ApprovalID, rec.ParentApprovalID,
		rec.Initiator.Kind, rec.Initiator.ID, actorKind, actorID, string(authJSON),
		rec.WorkspaceID, rec.RunID, rec.CallID, rec.ToolSource, rec.ToolName, rec.ToolVersion,
		rec.SchemaHash, rec.ArgsDigest, encArgs, rec.IdempotencyOp, rec.IdempotencyKey,
		string(rec.Status), expParam, decByKind, decByID, decAtParam, rec.DecisionReason,
		rec.ClaimToken, rec.Revision, dbport.TimestampParam(d, rec.CreatedAt.UTC()), dbport.TimestampParam(d, rec.UpdatedAt.UTC()),
	); err != nil {
		return aitools.ApprovalRecord{}, err
	}
	return rec, nil
}

// Get loads one approval record strictly matching owner and approvalID.
func (s *Store) Get(ctx context.Context, owner scope.ScopeRef, approvalID string) (aitools.ApprovalRecord, error) {
	if scope.Validate(owner) != nil || approvalID == "" {
		return aitools.ApprovalRecord{}, aitools.ErrInvalid
	}
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return aitools.ApprovalRecord{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id,scope_kind,scope_id,approval_id,parent_approval_id,initiator_kind,initiator_id,actor_kind,actor_id,auth_source_json,workspace_id,run_id,call_id,tool_source,tool_name,tool_version,schema_hash,args_digest,encrypted_args,idempotency_op,idempotency_key,status,expires_at,decided_by_kind,decided_by_id,decided_at,decision_reason,claim_token,revision,created_at,updated_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND approval_id=%s",
		d.Table("pangolin_aitools", "approvals"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	var rec aitools.ApprovalRecord
	var actorKind, actorID, authJSON, statusStr, decByKind, decByID string
	var rawExp, rawDecAt, rawCreated, rawUpdated any
	err = ex.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID, approvalID).Scan(
		&rec.Owner.TenantID, &rec.Owner.Kind, &rec.Owner.ID, &rec.ApprovalID, &rec.ParentApprovalID,
		&rec.Initiator.Kind, &rec.Initiator.ID, &actorKind, &actorID, &authJSON,
		&rec.WorkspaceID, &rec.RunID, &rec.CallID, &rec.ToolSource, &rec.ToolName, &rec.ToolVersion,
		&rec.SchemaHash, &rec.ArgsDigest, &rec.EncryptedArgs, &rec.IdempotencyOp, &rec.IdempotencyKey,
		&statusStr, &rawExp, &decByKind, &decByID, &rawDecAt, &rec.DecisionReason,
		&rec.ClaimToken, &rec.Revision, &rawCreated, &rawUpdated,
	)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return aitools.ApprovalRecord{}, aitools.ErrNotFound
	}
	if err != nil {
		return aitools.ApprovalRecord{}, err
	}
	rec.Status = aitools.ApprovalStatus(statusStr)
	if actorKind != "" || actorID != "" {
		rec.Actor = &scope.PrincipalRef{Kind: actorKind, ID: actorID}
	}
	if decByKind != "" || decByID != "" {
		rec.DecidedBy = &scope.PrincipalRef{Kind: decByKind, ID: decByID}
	}
	if authJSON != "" {
		if err := json.Unmarshal([]byte(authJSON), &rec.AuthSource); err != nil {
			return aitools.ApprovalRecord{}, err
		}
	}
	if t, ok, err := parseOptionalTimestamp(rawExp); err != nil {
		return aitools.ApprovalRecord{}, err
	} else if ok {
		rec.ExpiresAt = t
	}
	if t, ok, err := parseOptionalTimestamp(rawDecAt); err != nil {
		return aitools.ApprovalRecord{}, err
	} else if ok {
		rec.DecidedAt = &t
	}
	if t, err := dbport.ParseTimestamp(rawCreated); err != nil {
		return aitools.ApprovalRecord{}, err
	} else {
		rec.CreatedAt = t
	}
	if t, err := dbport.ParseTimestamp(rawUpdated); err != nil {
		return aitools.ApprovalRecord{}, err
	} else {
		rec.UpdatedAt = t
	}
	return rec, nil
}

// Transition performs an optimistic-lock CAS update (and optional claim_token
// fencing) on one approval record.
func (s *Store) Transition(ctx context.Context, owner scope.ScopeRef, approvalID string, expectedRevision int64, update aitools.ApprovalTransitionUpdate) (aitools.ApprovalRecord, error) {
	if scope.Validate(owner) != nil || approvalID == "" || expectedRevision <= 0 {
		return aitools.ApprovalRecord{}, aitools.ErrInvalid
	}
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return aitools.ApprovalRecord{}, err
	}
	d := s.Dialect.Effective()
	sets := []string{
		"status=" + d.Placeholder(1),
		"updated_at=" + d.Placeholder(2),
		"revision=revision+1",
	}
	args := []any{string(update.Status), dbport.TimestampParam(d, update.UpdatedAt.UTC())}
	idx := 3
	if update.DecidedBy != nil {
		sets = append(sets, "decided_by_kind="+d.Placeholder(idx), "decided_by_id="+d.Placeholder(idx+1))
		args = append(args, update.DecidedBy.Kind, update.DecidedBy.ID)
		idx += 2
	}
	if update.DecidedAt != nil {
		sets = append(sets, "decided_at="+d.Placeholder(idx))
		args = append(args, dbport.TimestampParam(d, update.DecidedAt.UTC()))
		idx++
	}
	if update.DecisionReason != "" {
		sets = append(sets, "decision_reason="+d.Placeholder(idx))
		args = append(args, update.DecisionReason)
		idx++
	}
	if update.ClaimToken != "" {
		sets = append(sets, "claim_token="+d.Placeholder(idx))
		args = append(args, update.ClaimToken)
		idx++
	}
	where := fmt.Sprintf("tenant_id=%s AND scope_kind=%s AND scope_id=%s AND approval_id=%s AND revision=%s",
		d.Placeholder(idx), d.Placeholder(idx+1), d.Placeholder(idx+2), d.Placeholder(idx+3), d.Placeholder(idx+4))
	args = append(args, owner.TenantID, owner.Kind, owner.ID, approvalID, expectedRevision)
	idx += 5
	if update.RequireClaim != "" {
		where += " AND claim_token=" + d.Placeholder(idx)
		args = append(args, update.RequireClaim)
	}
	q := fmt.Sprintf("UPDATE %s SET %s WHERE %s",
		d.Table("pangolin_aitools", "approvals"),
		joinComma(sets),
		where,
	)
	affected, err := ex.exec(ctx, q, args...)
	if err != nil {
		return aitools.ApprovalRecord{}, err
	}
	if affected != 1 {
		return aitools.ApprovalRecord{}, aitools.ErrApprovalClaimConflict
	}
	return s.Get(ctx, owner, approvalID)
}

func joinComma(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	out := parts[0]
	for _, p := range parts[1:] {
		out += ", " + p
	}
	return out
}

func parseOptionalTimestamp(raw any) (time.Time, bool, error) {
	if raw == nil {
		return time.Time{}, false, nil
	}
	switch tv := raw.(type) {
	case string:
		if tv == "" {
			return time.Time{}, false, nil
		}
	case []byte:
		if len(tv) == 0 {
			return time.Time{}, false, nil
		}
	case sql.NullString:
		if !tv.Valid || tv.String == "" {
			return time.Time{}, false, nil
		}
		raw = tv.String
	case sql.NullTime:
		if !tv.Valid {
			return time.Time{}, false, nil
		}
		return tv.Time.UTC(), true, nil
	}
	t, err := dbport.ParseTimestamp(raw)
	if err != nil {
		return time.Time{}, false, err
	}
	return t.UTC(), true, nil
}
