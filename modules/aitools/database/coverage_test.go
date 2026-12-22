package database_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	aidb "github.com/pangolin-framework/pangolin/modules/aitools/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"io/fs"
	"strings"
)

func TestApprovalStoreUOWAndErrorCoverage(t *testing.T) {
	if _, err := aidb.NewStore(nil, dbport.SQLiteDialect); err == nil {
		t.Fatal("expected error for nil db")
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apr.db"), MaxOpen: 2})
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
	raw, _ := fs.ReadFile(aidb.MigrationsFor(dbport.EngineSQLite), "4950001_aitools_approvals.sql")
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
	store, err := aidb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	err = mgr.Within(sctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		rec := aitools.ApprovalRecord{
			ApprovalID: "uow-1", Owner: owner, Initiator: scope.PrincipalRef{Kind: "user", ID: "u1"},
			ToolSource: "local", ToolName: "t", ToolVersion: "1.0.0", SchemaHash: "h",
			ArgsDigest: "d", EncryptedArgs: []byte("x"), Status: aitools.ApprovalPending,
			CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
		}
		if _, err := store.Create(work, rec); err != nil {
			return err
		}
		got, err := store.Get(work, owner, "uow-1")
		if err != nil || got.ApprovalID != "uow-1" {
			return err
		}
		decBy := scope.PrincipalRef{Kind: "user", ID: "admin"}
		decAt := clk.Now()
		_, err = store.Transition(work, owner, "uow-1", 1, aitools.ApprovalTransitionUpdate{
			Status: aitools.ApprovalApproved, DecidedBy: &decBy, DecidedAt: &decAt, UpdatedAt: clk.Now(),
		})
		return err
	})
	if err != nil {
		t.Fatalf("UOW approval flow failed: %v", err)
	}
	// Invalid inputs & cancelled context.
	if _, err := store.Create(context.Background(), aitools.ApprovalRecord{}); err == nil {
		t.Fatal("expected invalid create error")
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Get(cctx, owner, "uow-1"); err == nil {
		t.Fatal("expected cancelled context error")
	}
	if _, err := store.Transition(context.Background(), owner, "missing", 1, aitools.ApprovalTransitionUpdate{
		Status: aitools.ApprovalRejected, UpdatedAt: clk.Now(),
	}); err == nil {
		t.Fatal("expected missing approval error")
	}
	if _, err := store.Transition(context.Background(), owner, "missing", 1, aitools.ApprovalTransitionUpdate{
		Status: aitools.ApprovalExecuting, ClaimToken: "c1", UpdatedAt: clk.Now(),
	}); err == nil {
		t.Fatal("expected claim missing error")
	}
	if _, err := store.Transition(context.Background(), owner, "missing", 1, aitools.ApprovalTransitionUpdate{
		Status: aitools.ApprovalSucceeded, RequireClaim: "c1", UpdatedAt: clk.Now(),
	}); err == nil {
		t.Fatal("expected require claim missing error")
	}
	// Duplicate create and closed-DB error branches.
	dupRec := aitools.ApprovalRecord{
		ApprovalID: "dup-1", Owner: owner, Initiator: scope.PrincipalRef{Kind: "user", ID: "u1"},
		ToolSource: "local", ToolName: "t", ToolVersion: "1.0.0", SchemaHash: "h",
		ArgsDigest: "d", EncryptedArgs: []byte("x"), Status: aitools.ApprovalPending,
		CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
	}
	if _, err := store.Create(context.Background(), dupRec); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(context.Background(), dupRec); err == nil {
		t.Fatal("expected duplicate conflict")
	}
	_ = db.Close()
	if _, err := store.Create(context.Background(), dupRec); err == nil {
		t.Fatal("expected closed DB create error")
	}
	if _, err := store.Get(context.Background(), owner, "dup-1"); err == nil {
		t.Fatal("expected closed DB get error")
	}
	if _, err := store.Transition(context.Background(), owner, "dup-1", 1, aitools.ApprovalTransitionUpdate{Status: aitools.ApprovalRejected, UpdatedAt: clk.Now()}); err == nil {
		t.Fatal("expected closed DB transition error")
	}
	// Confirm MigrationsFor handles all engines cleanly.
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if aidb.MigrationsFor(eng) == nil {
			t.Fatalf("nil migrations for %v", eng)
		}
	}
	// Unmigrated sqlite UOW triggers uowExec.exec/queryRow error paths cleanly.
	emptyRes, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "empty.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = emptyRes.Pool().Close() }()
	emptyMgr, err := uow.NewManager(emptyRes, uow.DefaultOptions{
		DefaultTimeout: 3 * time.Second, CleanupTimeout: time.Second,
		HookTimeout: 50 * time.Millisecond, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	emptyStore, err := aidb.NewStore(emptyRes.Pool(), dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	_ = emptyMgr.Within(sctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		_, _ = emptyStore.Create(work, dupRec)
		_, _ = emptyStore.Get(work, owner, "dup-1")
		_, _ = emptyStore.Transition(work, owner, "dup-1", 1, aitools.ApprovalTransitionUpdate{Status: aitools.ApprovalRejected, UpdatedAt: clk.Now()})
		return nil
	})
}
