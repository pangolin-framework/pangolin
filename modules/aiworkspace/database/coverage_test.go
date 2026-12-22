package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	wsdb "github.com/pangolin-framework/pangolin/modules/aiworkspace/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestWorkspaceStoreUOWAndErrorCoverage(t *testing.T) {
	if _, err := wsdb.NewStore(nil, dbport.SQLiteDialect); err == nil {
		t.Fatal("expected error for nil db")
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ws.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		HookTimeout: 50 * time.Millisecond, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := fs.ReadFile(wsdb.MigrationsFor(dbport.EngineSQLite), "4950003_aiworkspace.sql")
	up := strings.ReplaceAll(strings.Split(string(raw), "-- +goose Down")[0], "-- +goose Up", "")
	if _, err := res.Pool().Exec(up); err != nil {
		t.Fatal(err)
	}
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "u1", Kind: "user"}, "t1", true
	})
	sctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	db := openMigratedSQLite(t)
	store, err := wsdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	owner := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	err = mgr.Within(sctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		ws := aiworkspace.Workspace{
			ID: "ws-uow", Owner: owner, TemplateID: "t", TemplateVersion: "1.0.0",
			Name: "WS", Model: "m1", Enabled: true, CreatedBy: scope.PrincipalRef{Kind: "user", ID: "u1"},
			CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
		}
		if err := store.CreateWorkspace(work, ws); err != nil {
			return err
		}
		if _, err := store.ListWorkspaces(work, owner); err != nil {
			return err
		}
		if _, err := store.UpdateWorkspace(work, ws, 1); err != nil {
			return err
		}
		if _, err := store.PutToolPolicy(work, aiworkspace.ToolPolicyRecord{Scope: owner, ToolName: "t1", Enabled: ptrBool(true), UpdatedAt: clk.Now()}, 0); err != nil {
			return err
		}
		if _, _, err := store.ReadToolPoliciesBatch(work, []scope.ScopeRef{owner}, "", []string{"t1"}); err != nil {
			return err
		}
		if _, _, err := store.ReadToolPoliciesBatch(work, nil, "", nil); err != nil {
			return err
		}
		conn := aiworkspace.MCPConnection{
			ID: "c-uow", Owner: owner, Name: "C", Transport: "http", EndpointURL: "https://mcp.example.com",
			SecretRef: "keyring://k", Enabled: true, CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
		}
		if err := store.CreateMCPConnection(work, conn); err != nil {
			return err
		}
		if _, err := store.ListMCPConnections(work, owner, ""); err != nil {
			return err
		}
		if _, err := store.UpdateMCPConnection(work, conn, 1); err != nil {
			return err
		}
		if _, err := store.CountActiveData(work, owner); err != nil {
			return err
		}
		if err := store.DeleteMCPConnection(work, owner, "c-uow"); err != nil {
			return err
		}
		return store.DeleteToolPolicy(work, owner, "", "t1")
	})
	if err != nil {
		t.Fatalf("UOW workspace store flow failed: %v", err)
	}
	// Extra error branches.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.GetWorkspace(cctx, owner, "ws-uow"); err == nil {
		t.Fatal("expected cancelled error")
	}
	if err := store.CreateWorkspace(context.Background(), aiworkspace.Workspace{}); err == nil {
		t.Fatal("expected invalid ws error")
	}
	if err := store.CreateMCPConnection(context.Background(), aiworkspace.MCPConnection{}); err == nil {
		t.Fatal("expected invalid conn error")
	}
	if _, err := store.UpdateWorkspace(context.Background(), aiworkspace.Workspace{ID: "missing", Owner: owner}, 1); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := store.UpdateMCPConnection(context.Background(), aiworkspace.MCPConnection{ID: "missing", Owner: owner}, 1); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := store.DeleteMCPConnection(context.Background(), owner, "missing"); !errors.Is(err, aiworkspace.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if wsdb.MigrationsFor(eng) == nil {
			t.Fatalf("nil migrations for %v", eng)
		}
	}
	_ = db.Close()
	if err := store.CreateWorkspace(context.Background(), aiworkspace.Workspace{ID: "x", Owner: owner}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.ListWorkspaces(context.Background(), owner); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.UpdateWorkspace(context.Background(), aiworkspace.Workspace{ID: "x", Owner: owner}, 1); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.PutToolPolicy(context.Background(), aiworkspace.ToolPolicyRecord{Scope: owner, ToolName: "x"}, 0); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.PutToolPolicy(context.Background(), aiworkspace.ToolPolicyRecord{Scope: owner, ToolName: "x"}, 1); err == nil {
		t.Fatal("expected closed DB error")
	}
	if err := store.DeleteToolPolicy(context.Background(), owner, "", "x"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, _, err := store.ReadToolPoliciesBatch(context.Background(), []scope.ScopeRef{owner}, "", []string{"x"}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if err := store.CreateMCPConnection(context.Background(), aiworkspace.MCPConnection{ID: "c", Owner: owner}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.GetMCPConnection(context.Background(), owner, "c"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.ListMCPConnections(context.Background(), owner, ""); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.UpdateMCPConnection(context.Background(), aiworkspace.MCPConnection{ID: "c", Owner: owner}, 1); err == nil {
		t.Fatal("expected closed DB error")
	}
	if err := store.DeleteMCPConnection(context.Background(), owner, "c"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.CountActiveData(context.Background(), owner); err == nil {
		t.Fatal("expected closed DB error")
	}
	// Unmigrated sqlite UOW triggers uowExec error branches cleanly.
	emptyRes, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "empty.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = emptyRes.Pool().Close() }()
	emptyMgr, _ := uow.NewManager(emptyRes, uow.DefaultOptions{
		DefaultTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		HookTimeout: 50 * time.Millisecond, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	emptyStore, _ := wsdb.NewStore(emptyRes.Pool(), dbport.SQLiteDialect)
	_ = emptyMgr.Within(sctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		_ = emptyStore.CreateWorkspace(work, aiworkspace.Workspace{ID: "x", Owner: owner})
		_, _ = emptyStore.ListWorkspaces(work, owner)
		_, _ = emptyStore.GetWorkspace(work, owner, "x")
		_, _, _ = emptyStore.ReadToolPoliciesBatch(work, []scope.ScopeRef{owner}, "", []string{"x"})
		return nil
	})
}
