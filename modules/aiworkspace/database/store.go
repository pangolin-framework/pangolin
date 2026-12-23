// Package database implements durable three-database (PostgreSQL, MySQL,
// SQLite) storage for modules/aiworkspace.
package database

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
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

// MigrationsFor returns the aiworkspace SQL migrations for engine.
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

// Store persists workspaces, batch tool policies, and reference-only MCP
// connections across PostgreSQL, MySQL, and SQLite.
type Store struct {
	DB      *sql.DB
	Dialect dbport.Dialect
}

var _ aiworkspace.Store = (*Store)(nil)

// NewStore validates db and returns a durable aiworkspace.Store.
func NewStore(db *sql.DB, dialect dbport.Dialect) (*Store, error) {
	if db == nil {
		return nil, aiworkspace.ErrInvalid
	}
	return &Store{DB: db, Dialect: dialect.Effective()}, nil
}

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

func nullTimeParam(d dbport.Dialect, t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return dbport.TimestampParam(d, t.UTC())
}

func boolParam(d dbport.Dialect, b bool) any {
	if d.Engine == dbport.EngineSQLite {
		if b {
			return 1
		}
		return 0
	}
	return b
}

func nullBoolParam(d dbport.Dialect, b *bool) any {
	if b == nil {
		return nil
	}
	return boolParam(d, *b)
}

func scanBool(raw any) (bool, error) {
	switch v := raw.(type) {
	case bool:
		return v, nil
	case int64:
		return v != 0, nil
	case int:
		return v != 0, nil
	case []byte:
		return string(v) == "1" || strings.EqualFold(string(v), "true"), nil
	default:
		return false, fmt.Errorf("%w: unexpected bool value %T", aiworkspace.ErrInvalid, raw)
	}
}

func scanNullBool(raw any) (*bool, error) {
	if raw == nil {
		return nil, nil
	}
	b, err := scanBool(raw)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// CreateWorkspace inserts a new workspace row scoped to ws.Owner.
func (s *Store) CreateWorkspace(ctx context.Context, ws aiworkspace.Workspace) error {
	if ws.ID == "" || scope.Validate(ws.Owner) != nil {
		return aiworkspace.ErrInvalid
	}
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	tbl := d.Table("pangolin_aiworkspace", "workspaces")
	var disKind, disID string
	if ws.DisabledBy != nil {
		disKind, disID = ws.DisabledBy.Kind, ws.DisabledBy.ID
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id,scope_kind,scope_id,workspace_id,template_id,template_version,name,model,instructions,enabled,revision,created_by_kind,created_by_id,created_at,updated_at,disabled_at,disabled_by_kind,disabled_by_id) VALUES (%s)",
		tbl, placeholders(d, 18),
	)
	_, err = ex.exec(ctx, q,
		ws.Owner.TenantID, ws.Owner.Kind, ws.Owner.ID, ws.ID,
		ws.TemplateID, ws.TemplateVersion, ws.Name, ws.Model, ws.Instructions,
		boolParam(d, ws.Enabled), 1,
		ws.CreatedBy.Kind, ws.CreatedBy.ID,
		dbport.TimestampParam(d, ws.CreatedAt.UTC()),
		dbport.TimestampParam(d, ws.UpdatedAt.UTC()),
		nullTimeParam(d, ws.DisabledAt), disKind, disID,
	)
	if isUniqueErr(err) {
		return aiworkspace.ErrConflict
	}
	return err
}

// GetWorkspace fetches one workspace strictly inside owner.
func (s *Store) GetWorkspace(ctx context.Context, owner scope.ScopeRef, id string) (aiworkspace.Workspace, error) {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return aiworkspace.Workspace{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id,scope_kind,scope_id,workspace_id,template_id,template_version,name,model,instructions,enabled,revision,created_by_kind,created_by_id,created_at,updated_at,disabled_at,disabled_by_kind,disabled_by_id FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND workspace_id=%s",
		d.Table("pangolin_aiworkspace", "workspaces"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	row := ex.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID, id)
	ws, err := scanWorkspace(row.Scan)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return aiworkspace.Workspace{}, aiworkspace.ErrNotFound
	}
	return ws, err
}

// ListWorkspaces lists all workspaces strictly inside owner.
func (s *Store) ListWorkspaces(ctx context.Context, owner scope.ScopeRef) ([]aiworkspace.Workspace, error) {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id,scope_kind,scope_id,workspace_id,template_id,template_version,name,model,instructions,enabled,revision,created_by_kind,created_by_id,created_at,updated_at,disabled_at,disabled_by_kind,disabled_by_id FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s ORDER BY workspace_id ASC",
		d.Table("pangolin_aiworkspace", "workspaces"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
	)
	rows, err := ex.query(ctx, q, owner.TenantID, owner.Kind, owner.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []aiworkspace.Workspace
	for rows.Next() {
		ws, sErr := scanWorkspace(rows.Scan)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, ws)
	}
	return out, rows.Err()
}

// UpdateWorkspace updates one workspace using optimistic revision CAS.
func (s *Store) UpdateWorkspace(ctx context.Context, ws aiworkspace.Workspace, expectedRevision int64) (aiworkspace.Workspace, error) {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return aiworkspace.Workspace{}, err
	}
	d := s.Dialect.Effective()
	var disKind, disID string
	if ws.DisabledBy != nil {
		disKind, disID = ws.DisabledBy.Kind, ws.DisabledBy.ID
	}
	q := fmt.Sprintf(
		"UPDATE %s SET name=%s,model=%s,instructions=%s,enabled=%s,revision=revision+1,updated_at=%s,disabled_at=%s,disabled_by_kind=%s,disabled_by_id=%s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND workspace_id=%s AND revision=%s",
		d.Table("pangolin_aiworkspace", "workspaces"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
		d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12), d.Placeholder(13),
	)
	affected, err := ex.exec(ctx, q,
		ws.Name, ws.Model, ws.Instructions, boolParam(d, ws.Enabled),
		dbport.TimestampParam(d, ws.UpdatedAt.UTC()), nullTimeParam(d, ws.DisabledAt), disKind, disID,
		ws.Owner.TenantID, ws.Owner.Kind, ws.Owner.ID, ws.ID, expectedRevision,
	)
	if err != nil {
		return aiworkspace.Workspace{}, err
	}
	if affected == 0 {
		if _, gErr := s.GetWorkspace(ctx, ws.Owner, ws.ID); errors.Is(gErr, aiworkspace.ErrNotFound) {
			return aiworkspace.Workspace{}, aiworkspace.ErrNotFound
		}
		return aiworkspace.Workspace{}, aiworkspace.ErrConflict
	}
	return s.GetWorkspace(ctx, ws.Owner, ws.ID)
}

// PutToolPolicy inserts (expectedRevision==0) or updates with CAS (expectedRevision>0).
func (s *Store) PutToolPolicy(ctx context.Context, rec aiworkspace.ToolPolicyRecord, expectedRevision int64) (aiworkspace.ToolPolicyRecord, error) {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return aiworkspace.ToolPolicyRecord{}, err
	}
	d := s.Dialect.Effective()
	tbl := d.Table("pangolin_aiworkspace", "tool_policies")
	if expectedRevision == 0 {
		q := fmt.Sprintf(
			"INSERT INTO %s (tenant_id,scope_kind,scope_id,workspace_id,tool_name,enabled,requires_approval,revision,updated_at) VALUES (%s)",
			tbl, placeholders(d, 9),
		)
		_, err = ex.exec(ctx, q,
			rec.Scope.TenantID, rec.Scope.Kind, rec.Scope.ID, rec.WorkspaceID, rec.ToolName,
			nullBoolParam(d, rec.Enabled), nullBoolParam(d, rec.RequiresApproval),
			1, dbport.TimestampParam(d, rec.UpdatedAt.UTC()),
		)
		if isUniqueErr(err) {
			return aiworkspace.ToolPolicyRecord{}, aiworkspace.ErrConflict
		}
		if err != nil {
			return aiworkspace.ToolPolicyRecord{}, err
		}
		rec.Revision = 1
		return rec, nil
	}
	q := fmt.Sprintf(
		"UPDATE %s SET enabled=%s,requires_approval=%s,revision=revision+1,updated_at=%s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND workspace_id=%s AND tool_name=%s AND revision=%s",
		tbl,
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		d.Placeholder(4), d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8), d.Placeholder(9),
	)
	affected, err := ex.exec(ctx, q,
		nullBoolParam(d, rec.Enabled), nullBoolParam(d, rec.RequiresApproval),
		dbport.TimestampParam(d, rec.UpdatedAt.UTC()),
		rec.Scope.TenantID, rec.Scope.Kind, rec.Scope.ID, rec.WorkspaceID, rec.ToolName, expectedRevision,
	)
	if err != nil {
		return aiworkspace.ToolPolicyRecord{}, err
	}
	if affected == 0 {
		return aiworkspace.ToolPolicyRecord{}, aiworkspace.ErrConflict
	}
	rec.Revision = expectedRevision + 1
	return rec, nil
}

// DeleteToolPolicy removes one override row so inheritance resumes.
func (s *Store) DeleteToolPolicy(ctx context.Context, owner scope.ScopeRef, workspaceID, toolName string) error {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND workspace_id=%s AND tool_name=%s",
		d.Table("pangolin_aiworkspace", "tool_policies"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4), d.Placeholder(5),
	)
	affected, err := ex.exec(ctx, q, owner.TenantID, owner.Kind, owner.ID, workspaceID, toolName)
	if err != nil {
		return err
	}
	if affected == 0 {
		return aiworkspace.ErrNotFound
	}
	return nil
}

// ReadToolPoliciesBatch loads all matching policy overrides across scopes,
// workspaceID (plus empty scope-level rules), and toolNames (plus "*") in one query.
func (s *Store) ReadToolPoliciesBatch(ctx context.Context, scopes []scope.ScopeRef, workspaceID string, toolNames []string) ([]aiworkspace.ToolPolicyRecord, uint64, error) {
	if len(scopes) == 0 {
		return nil, 0, nil
	}
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return nil, 0, err
	}
	d := s.Dialect.Effective()
	tbl := d.Table("pangolin_aiworkspace", "tool_policies")

	var args []any
	idx := 1
	scopeClauses := make([]string, len(scopes))
	for i, sc := range scopes {
		scopeClauses[i] = fmt.Sprintf("(tenant_id=%s AND scope_kind=%s AND scope_id=%s)", d.Placeholder(idx), d.Placeholder(idx+1), d.Placeholder(idx+2))
		args = append(args, sc.TenantID, sc.Kind, sc.ID)
		idx += 3
	}
	where := "(" + strings.Join(scopeClauses, " OR ") + ")"
	if workspaceID == "" {
		where += fmt.Sprintf(" AND workspace_id=%s", d.Placeholder(idx))
		args = append(args, "")
		idx++
	} else {
		where += fmt.Sprintf(" AND (workspace_id='' OR workspace_id=%s)", d.Placeholder(idx))
		args = append(args, workspaceID)
		idx++
	}
	if len(toolNames) > 0 {
		toolPH := make([]string, len(toolNames))
		for i, tn := range toolNames {
			toolPH[i] = d.Placeholder(idx)
			args = append(args, tn)
			idx++
		}
		where += " AND tool_name IN (" + strings.Join(toolPH, ",") + ")"
	}

	q := fmt.Sprintf("SELECT tenant_id,scope_kind,scope_id,workspace_id,tool_name,enabled,requires_approval,revision,updated_at FROM %s WHERE %s", tbl, where)
	rows, err := ex.query(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var (
		out     []aiworkspace.ToolPolicyRecord
		version uint64
	)
	for rows.Next() {
		var (
			rec        aiworkspace.ToolPolicyRecord
			rawEnabled any
			rawReqAppr any
			rawUpdated any
		)
		if err := rows.Scan(&rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.ID, &rec.WorkspaceID, &rec.ToolName, &rawEnabled, &rawReqAppr, &rec.Revision, &rawUpdated); err != nil {
			return nil, 0, err
		}
		rec.Enabled, err = scanNullBool(rawEnabled)
		if err != nil {
			return nil, 0, err
		}
		rec.RequiresApproval, err = scanNullBool(rawReqAppr)
		if err != nil {
			return nil, 0, err
		}
		rec.UpdatedAt, err = dbport.ParseTimestamp(rawUpdated)
		if err != nil {
			return nil, 0, err
		}
		version += uint64(rec.Revision) + 1
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, version, nil
}

// CreateMCPConnection inserts a reference-only MCP connection row.
func (s *Store) CreateMCPConnection(ctx context.Context, conn aiworkspace.MCPConnection) error {
	if conn.ID == "" || scope.Validate(conn.Owner) != nil {
		return aiworkspace.ErrInvalid
	}
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	argsJSON, err := json.Marshal(conn.Args)
	if err != nil {
		return err
	}
	if conn.Args == nil {
		argsJSON = []byte("[]")
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"INSERT INTO %s (tenant_id,scope_kind,scope_id,connection_id,workspace_id,name,transport,endpoint_url,command,args_json,secret_ref,enabled,revision,created_at,updated_at) VALUES (%s)",
		d.Table("pangolin_aiworkspace", "mcp_connections"), placeholders(d, 15),
	)
	_, err = ex.exec(ctx, q,
		conn.Owner.TenantID, conn.Owner.Kind, conn.Owner.ID, conn.ID, conn.WorkspaceID,
		conn.Name, conn.Transport, conn.EndpointURL, conn.Command, string(argsJSON),
		conn.SecretRef, boolParam(d, conn.Enabled), 1,
		dbport.TimestampParam(d, conn.CreatedAt.UTC()), dbport.TimestampParam(d, conn.UpdatedAt.UTC()),
	)
	if isUniqueErr(err) {
		return aiworkspace.ErrConflict
	}
	return err
}

// GetMCPConnection fetches one MCP connection strictly inside owner.
func (s *Store) GetMCPConnection(ctx context.Context, owner scope.ScopeRef, id string) (aiworkspace.MCPConnection, error) {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return aiworkspace.MCPConnection{}, err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"SELECT tenant_id,scope_kind,scope_id,connection_id,workspace_id,name,transport,endpoint_url,command,args_json,secret_ref,enabled,revision,created_at,updated_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND connection_id=%s",
		d.Table("pangolin_aiworkspace", "mcp_connections"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	conn, err := scanMCPConnection(ex.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID, id).Scan)
	if errors.Is(err, dbport.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return aiworkspace.MCPConnection{}, aiworkspace.ErrNotFound
	}
	return conn, err
}

// ListMCPConnections lists MCP connections strictly inside owner (optionally filtered by workspaceID).
func (s *Store) ListMCPConnections(ctx context.Context, owner scope.ScopeRef, workspaceID string) ([]aiworkspace.MCPConnection, error) {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return nil, err
	}
	d := s.Dialect.Effective()
	tbl := d.Table("pangolin_aiworkspace", "mcp_connections")
	var (
		q    string
		args []any
	)
	if workspaceID == "" {
		q = fmt.Sprintf("SELECT tenant_id,scope_kind,scope_id,connection_id,workspace_id,name,transport,endpoint_url,command,args_json,secret_ref,enabled,revision,created_at,updated_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s ORDER BY connection_id ASC",
			tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3))
		args = []any{owner.TenantID, owner.Kind, owner.ID}
	} else {
		q = fmt.Sprintf("SELECT tenant_id,scope_kind,scope_id,connection_id,workspace_id,name,transport,endpoint_url,command,args_json,secret_ref,enabled,revision,created_at,updated_at FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND workspace_id=%s ORDER BY connection_id ASC",
			tbl, d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4))
		args = []any{owner.TenantID, owner.Kind, owner.ID, workspaceID}
	}
	rows, err := ex.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []aiworkspace.MCPConnection
	for rows.Next() {
		conn, sErr := scanMCPConnection(rows.Scan)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, conn)
	}
	return out, rows.Err()
}

// UpdateMCPConnection updates one MCP connection with optimistic revision CAS.
func (s *Store) UpdateMCPConnection(ctx context.Context, conn aiworkspace.MCPConnection, expectedRevision int64) (aiworkspace.MCPConnection, error) {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return aiworkspace.MCPConnection{}, err
	}
	argsJSON, err := json.Marshal(conn.Args)
	if err != nil {
		return aiworkspace.MCPConnection{}, err
	}
	if conn.Args == nil {
		argsJSON = []byte("[]")
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"UPDATE %s SET workspace_id=%s,name=%s,transport=%s,endpoint_url=%s,command=%s,args_json=%s,secret_ref=%s,enabled=%s,revision=revision+1,updated_at=%s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND connection_id=%s AND revision=%s",
		d.Table("pangolin_aiworkspace", "mcp_connections"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
		d.Placeholder(5), d.Placeholder(6), d.Placeholder(7), d.Placeholder(8),
		d.Placeholder(9), d.Placeholder(10), d.Placeholder(11), d.Placeholder(12), d.Placeholder(13), d.Placeholder(14),
	)
	affected, err := ex.exec(ctx, q,
		conn.WorkspaceID, conn.Name, conn.Transport, conn.EndpointURL, conn.Command,
		string(argsJSON), conn.SecretRef, boolParam(d, conn.Enabled),
		dbport.TimestampParam(d, conn.UpdatedAt.UTC()),
		conn.Owner.TenantID, conn.Owner.Kind, conn.Owner.ID, conn.ID, expectedRevision,
	)
	if err != nil {
		return aiworkspace.MCPConnection{}, err
	}
	if affected == 0 {
		if _, gErr := s.GetMCPConnection(ctx, conn.Owner, conn.ID); errors.Is(gErr, aiworkspace.ErrNotFound) {
			return aiworkspace.MCPConnection{}, aiworkspace.ErrNotFound
		}
		return aiworkspace.MCPConnection{}, aiworkspace.ErrConflict
	}
	return s.GetMCPConnection(ctx, conn.Owner, conn.ID)
}

// DeleteMCPConnection deletes one connection strictly inside owner.
func (s *Store) DeleteMCPConnection(ctx context.Context, owner scope.ScopeRef, id string) error {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return err
	}
	d := s.Dialect.Effective()
	q := fmt.Sprintf(
		"DELETE FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s AND connection_id=%s",
		d.Table("pangolin_aiworkspace", "mcp_connections"),
		d.Placeholder(1), d.Placeholder(2), d.Placeholder(3), d.Placeholder(4),
	)
	affected, err := ex.exec(ctx, q, owner.TenantID, owner.Kind, owner.ID, id)
	if err != nil {
		return err
	}
	if affected == 0 {
		return aiworkspace.ErrNotFound
	}
	return nil
}

// CountActiveData sums workspaces, policies, and MCP connections owned by owner.
func (s *Store) CountActiveData(ctx context.Context, owner scope.ScopeRef) (int64, error) {
	ex, err := s.resolveExec(ctx)
	if err != nil {
		return 0, err
	}
	d := s.Dialect.Effective()
	var total int64
	for _, tblName := range []string{"workspaces", "tool_policies", "mcp_connections"} {
		q := fmt.Sprintf(
			"SELECT COUNT(*) FROM %s WHERE tenant_id=%s AND scope_kind=%s AND scope_id=%s",
			d.Table("pangolin_aiworkspace", tblName),
			d.Placeholder(1), d.Placeholder(2), d.Placeholder(3),
		)
		var c int64
		if err := ex.queryRow(ctx, q, owner.TenantID, owner.Kind, owner.ID).Scan(&c); err != nil {
			return 0, err
		}
		total += c
	}
	return total, nil
}

func scanWorkspace(scan func(...any) error) (aiworkspace.Workspace, error) {
	var (
		ws            aiworkspace.Workspace
		rawEnabled    any
		rawCreated    any
		rawUpdated    any
		rawDisabledAt any
		disKind       string
		disID         string
	)
	if err := scan(
		&ws.Owner.TenantID, &ws.Owner.Kind, &ws.Owner.ID, &ws.ID,
		&ws.TemplateID, &ws.TemplateVersion, &ws.Name, &ws.Model, &ws.Instructions,
		&rawEnabled, &ws.Revision, &ws.CreatedBy.Kind, &ws.CreatedBy.ID,
		&rawCreated, &rawUpdated, &rawDisabledAt, &disKind, &disID,
	); err != nil {
		return aiworkspace.Workspace{}, err
	}
	var err error
	ws.Enabled, err = scanBool(rawEnabled)
	if err != nil {
		return aiworkspace.Workspace{}, err
	}
	ws.CreatedAt, err = dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return aiworkspace.Workspace{}, err
	}
	ws.UpdatedAt, err = dbport.ParseTimestamp(rawUpdated)
	if err != nil {
		return aiworkspace.Workspace{}, err
	}
	if rawDisabledAt != nil {
		t, pErr := dbport.ParseTimestamp(rawDisabledAt)
		if pErr != nil {
			return aiworkspace.Workspace{}, pErr
		}
		ws.DisabledAt = &t
	}
	if disKind != "" || disID != "" {
		ws.DisabledBy = &scope.PrincipalRef{Kind: disKind, ID: disID}
	}
	return ws, nil
}

func scanMCPConnection(scan func(...any) error) (aiworkspace.MCPConnection, error) {
	var (
		c          aiworkspace.MCPConnection
		argsJSON   string
		rawEnabled any
		rawCreated any
		rawUpdated any
	)
	if err := scan(
		&c.Owner.TenantID, &c.Owner.Kind, &c.Owner.ID, &c.ID, &c.WorkspaceID,
		&c.Name, &c.Transport, &c.EndpointURL, &c.Command, &argsJSON,
		&c.SecretRef, &rawEnabled, &c.Revision, &rawCreated, &rawUpdated,
	); err != nil {
		return aiworkspace.MCPConnection{}, err
	}
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &c.Args); err != nil {
			return aiworkspace.MCPConnection{}, err
		}
	}
	var err error
	c.Enabled, err = scanBool(rawEnabled)
	if err != nil {
		return aiworkspace.MCPConnection{}, err
	}
	c.CreatedAt, err = dbport.ParseTimestamp(rawCreated)
	if err != nil {
		return aiworkspace.MCPConnection{}, err
	}
	c.UpdatedAt, err = dbport.ParseTimestamp(rawUpdated)
	if err != nil {
		return aiworkspace.MCPConnection{}, err
	}
	return c, nil
}

func placeholders(d dbport.Dialect, n int) string {
	ph := make([]string, n)
	for i := range ph {
		ph[i] = d.Placeholder(i + 1)
	}
	return strings.Join(ph, ",")
}

func isUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "primary key constraint")
}
