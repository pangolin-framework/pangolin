package database_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	wsdb "github.com/pangolin-framework/pangolin/modules/aiworkspace/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	_ "modernc.org/sqlite"
)

func openMigratedSQLite(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	raw, err := fs.ReadFile(wsdb.MigrationsFor(dbport.EngineSQLite), "4950003_aiworkspace.sql")
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	up := strings.ReplaceAll(strings.Split(string(raw), "-- +goose Down")[0], "-- +goose Up", "")
	if _, err := db.Exec(up); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	return db
}

func ptrBool(v bool) *bool { return &v }

func TestWorkspaceMigrationsContainRLSAndThreeDBFiles(t *testing.T) {
	pgRaw, err := fs.ReadFile(wsdb.MigrationsFor(dbport.EnginePostgres), "4950003_aiworkspace.sql")
	if err != nil {
		t.Fatalf("read pg: %v", err)
	}
	pg := string(pgRaw)
	for _, tbl := range []string{"workspaces", "tool_policies", "mcp_connections"} {
		if !strings.Contains(pg, "ALTER TABLE pangolin_aiworkspace."+tbl+" ENABLE ROW LEVEL SECURITY") {
			t.Fatalf("missing ENABLE RLS on %s", tbl)
		}
		if !strings.Contains(pg, "ALTER TABLE pangolin_aiworkspace."+tbl+" FORCE ROW LEVEL SECURITY") {
			t.Fatalf("missing FORCE RLS on %s", tbl)
		}
	}
	if !strings.Contains(pg, "pangolin_app") {
		t.Fatalf("missing pangolin_app RLS policy")
	}
	myRaw, err := fs.ReadFile(wsdb.MigrationsFor(dbport.EngineMySQL), "4950003_aiworkspace.sql")
	if err != nil || !strings.Contains(string(myRaw), "pangolin_aiworkspace_tool_policies") {
		t.Fatalf("invalid mysql migration: err=%v", err)
	}
}

func TestWorkspaceSQLiteCRUDCASBatchInheritanceAndIsolation(t *testing.T) {
	db := openMigratedSQLite(t)
	store, err := wsdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()

	tenant := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	ent := scope.ScopeRef{TenantID: "t1", Kind: "org.enterprise", ID: "ent-1"}
	orgA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	orgB := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-b"}

	ws := aiworkspace.Workspace{
		ID: "ws-1", Owner: orgA, TemplateID: "tpl", TemplateVersion: "1.0.0",
		Name: "WS A", Model: "gpt-5", Instructions: "hello", Enabled: true,
		CreatedBy: scope.PrincipalRef{Kind: "user", ID: "u1"},
		CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
	}
	if err := store.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if err := store.CreateWorkspace(ctx, ws); !errors.Is(err, aiworkspace.ErrConflict) {
		t.Fatalf("expected duplicate ErrConflict, got %v", err)
	}
	if _, err := store.GetWorkspace(ctx, orgB, "ws-1"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("cross-scope GetWorkspace must fail, got %v", err)
	}
	ws.Name = "WS A Updated"
	ws.Enabled = false
	disAt := clk.Now()
	ws.DisabledAt = &disAt
	ws.DisabledBy = &scope.PrincipalRef{Kind: "user", ID: "u1"}
	updated, err := store.UpdateWorkspace(ctx, ws, 1)
	if err != nil || updated.Revision != 2 || updated.Enabled || updated.DisabledAt == nil {
		t.Fatalf("UpdateWorkspace: %+v err=%v", updated, err)
	}
	if _, err := store.UpdateWorkspace(ctx, ws, 1); !errors.Is(err, aiworkspace.ErrConflict) {
		t.Fatalf("stale UpdateWorkspace must return ErrConflict, got %v", err)
	}
	listA, err := store.ListWorkspaces(ctx, orgA)
	if err != nil || len(listA) != 1 {
		t.Fatalf("ListWorkspaces A: %d err=%v", len(listA), err)
	}

	// Tool policy batch inheritance across Global -> Tenant -> Enterprise -> Org -> Workspace.
	if _, err := store.PutToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: scope.ScopeRef{}, ToolName: "doc.read", Enabled: ptrBool(true), UpdatedAt: clk.Now()}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: tenant, ToolName: "doc.draft", RequiresApproval: ptrBool(true), UpdatedAt: clk.Now()}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: ent, ToolName: "doc.draft", Enabled: ptrBool(false), UpdatedAt: clk.Now()}, 0); err != nil {
		t.Fatal(err)
	}
	wsPol, err := store.PutToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: orgA, WorkspaceID: "ws-1", ToolName: "doc.draft", RequiresApproval: ptrBool(false), UpdatedAt: clk.Now()}, 0)
	if err != nil || wsPol.Revision != 1 {
		t.Fatalf("PutToolPolicy ws: %+v err=%v", wsPol, err)
	}
	if _, err := store.PutToolPolicy(ctx, aiworkspace.ToolPolicyRecord{Scope: orgA, WorkspaceID: "ws-1", ToolName: "doc.draft", RequiresApproval: ptrBool(true), UpdatedAt: clk.Now()}, 0); !errors.Is(err, aiworkspace.ErrConflict) {
		t.Fatalf("duplicate PutToolPolicy must return ErrConflict, got %v", err)
	}
	wsPol.RequiresApproval = ptrBool(true)
	wsPol, err = store.PutToolPolicy(ctx, wsPol, 1)
	if err != nil || wsPol.Revision != 2 {
		t.Fatalf("Update PutToolPolicy CAS: %+v err=%v", wsPol, err)
	}
	recs, ver, err := store.ReadToolPoliciesBatch(ctx, []scope.ScopeRef{orgA, ent, tenant, {}}, "ws-1", []string{"doc.read", "doc.draft", "*"})
	if err != nil || len(recs) != 4 || ver == 0 {
		t.Fatalf("ReadToolPoliciesBatch: len=%d ver=%d err=%v", len(recs), ver, err)
	}
	if err := store.DeleteToolPolicy(ctx, orgA, "ws-1", "doc.draft"); err != nil {
		t.Fatalf("DeleteToolPolicy: %v", err)
	}
	if err := store.DeleteToolPolicy(ctx, orgA, "ws-1", "doc.draft"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing policy, got %v", err)
	}

	// MCP connection CRUD + CAS + isolation.
	conn := aiworkspace.MCPConnection{
		ID: "c1", Owner: orgA, WorkspaceID: "ws-1", Name: "Docs",
		Transport: "http", EndpointURL: "https://mcp.example.com",
		SecretRef: "keyring://docs", Enabled: true, CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
	}
	if err := store.CreateMCPConnection(ctx, conn); err != nil {
		t.Fatalf("CreateMCPConnection: %v", err)
	}
	if _, err := store.GetMCPConnection(ctx, orgB, "c1"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("cross-scope GetMCPConnection must fail, got %v", err)
	}
	conn.Name = "Docs v2"
	conn.Args = []string{"--flag"}
	connUp, err := store.UpdateMCPConnection(ctx, conn, 1)
	if err != nil || connUp.Revision != 2 || connUp.Name != "Docs v2" {
		t.Fatalf("UpdateMCPConnection: %+v err=%v", connUp, err)
	}
	conns, err := store.ListMCPConnections(ctx, orgA, "ws-1")
	if err != nil || len(conns) != 1 {
		t.Fatalf("ListMCPConnections: %d err=%v", len(conns), err)
	}
	count, err := store.CountActiveData(ctx, orgA)
	if err != nil || count != 2 {
		t.Fatalf("expected 2 active rows (1 workspace + 1 connection), got %d err=%v", count, err)
	}
	if err := store.DeleteMCPConnection(ctx, orgA, "c1"); err != nil {
		t.Fatalf("DeleteMCPConnection: %v", err)
	}
}
