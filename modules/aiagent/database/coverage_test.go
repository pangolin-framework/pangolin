package database_test

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	adb "github.com/pangolin-framework/pangolin/modules/aiagent/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestAgentStoreUOWAndErrorCoverage(t *testing.T) {
	if _, err := adb.NewStore(nil, dbport.SQLiteDialect); err == nil {
		t.Fatal("expected error for nil db")
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ag.db"), MaxOpen: 2})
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
	raw, _ := fs.ReadFile(adb.MigrationsFor(dbport.EngineSQLite), "4950002_aiagent.sql")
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
	store, err := adb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	if !store.ConversationStore().Durable() || !store.RunStore().Durable() {
		t.Fatal("expected Durable() == true")
	}
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	user := scope.PrincipalRef{Kind: "user", ID: "u1"}
	ck := aiagent.ConversationKey{Owner: owner, Principal: user, ConversationID: "c-uow"}
	pk := aiagent.ProviderContextKey{Owner: owner, Principal: user, ConversationID: "c-uow"}
	err = mgr.Within(sctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		conv, err := store.ConversationStore().GetOrCreate(work, ck, clk.Now())
		if err != nil {
			return err
		}
		if _, err := store.ConversationStore().AppendMessagesCAS(work, ck, conv.Revision, []ai.Message{ai.TextMessage(ai.RoleUser, "hi")}, clk.Now()); err != nil {
			return err
		}
		run, err := store.RunStore().Create(work, aiagent.RunRecord{
			RunID: "r-uow", ConversationID: "c-uow", Owner: owner, Principal: user,
			Provider: "p", Model: "m", Status: aiagent.RunRunning,
			ToolCalls: []aiagent.ToolCallRecord{{CallID: "tc1", Seq: 1, ToolName: "t", Arguments: []byte(`{}`), Status: aiagent.ToolCallPlanned, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}},
			CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
		})
		if err != nil {
			return err
		}
		if _, err := store.RunStore().Get(work, owner, "r-uow"); err != nil {
			return err
		}
		run.Status = aiagent.RunCompleted
		if _, err := store.RunStore().SaveCAS(work, owner, "r-uow", 1, run); err != nil {
			return err
		}
		if _, err := store.ContextStore().SaveCAS(work, pk, 0, aiagent.ProviderContextSnapshot{
			Provider: "p", Model: "m", AuthRevision: "r1", PolicyVersion: "pv1",
			ContextRevision: 1, OpaqueContext: []byte(`[]`), CompactedAt: clk.Now(), UpdatedAt: clk.Now(),
		}); err != nil {
			return err
		}
		if _, err := store.ContextStore().SaveCAS(work, pk, 1, aiagent.ProviderContextSnapshot{
			Provider: "p", Model: "m", AuthRevision: "r1", PolicyVersion: "pv1",
			ContextRevision: 2, OpaqueContext: []byte(`[1]`), CompactedAt: clk.Now(), UpdatedAt: clk.Now(),
		}); err != nil {
			return err
		}
		if _, err := store.ContextStore().Get(work, pk); err != nil {
			return err
		}
		return store.ContextStore().Invalidate(work, pk, clk.Now())
	})
	if err != nil {
		t.Fatalf("UOW agent store flow failed: %v", err)
	}
	// Error branches.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.ConversationStore().GetOrCreate(cctx, ck, clk.Now()); err == nil {
		t.Fatal("expected cancelled error")
	}
	if _, err := store.ConversationStore().GetOrCreate(context.Background(), aiagent.ConversationKey{}, clk.Now()); err == nil {
		t.Fatal("expected invalid key error")
	}
	if _, err := store.ContextStore().SaveCAS(context.Background(), pk, 99, aiagent.ProviderContextSnapshot{}); err == nil {
		t.Fatal("expected CAS error")
	}
	// Closed DB branches across all 3 sub-stores + MigrationsFor.
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		if adb.MigrationsFor(eng) == nil {
			t.Fatalf("nil migrations for %v", eng)
		}
	}
	_ = db.Close()
	if _, err := store.ConversationStore().GetOrCreate(context.Background(), ck, clk.Now()); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.ConversationStore().AppendMessagesCAS(context.Background(), ck, 1, []ai.Message{ai.TextMessage(ai.RoleUser, "x")}, clk.Now()); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.RunStore().Create(context.Background(), aiagent.RunRecord{RunID: "x", ConversationID: "c", Owner: owner, Principal: user, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.RunStore().Get(context.Background(), owner, "x"); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.RunStore().SaveCAS(context.Background(), owner, "x", 1, aiagent.RunRecord{UpdatedAt: clk.Now()}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.ContextStore().Get(context.Background(), pk); err == nil {
		t.Fatal("expected closed DB error")
	}
	if _, err := store.ContextStore().SaveCAS(context.Background(), pk, 0, aiagent.ProviderContextSnapshot{UpdatedAt: clk.Now()}); err == nil {
		t.Fatal("expected closed DB error")
	}
	if err := store.ContextStore().Invalidate(context.Background(), pk, clk.Now()); err == nil {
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
	emptyStore, _ := adb.NewStore(emptyRes.Pool(), dbport.SQLiteDialect)
	_ = emptyMgr.Within(sctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		_, _ = emptyStore.ConversationStore().GetOrCreate(work, ck, clk.Now())
		_, _ = emptyStore.RunStore().Get(work, owner, "x")
		_, _ = emptyStore.RunStore().Create(work, aiagent.RunRecord{
			RunID: "r-err", ConversationID: "c", Owner: owner, Principal: user,
			ToolCalls: []aiagent.ToolCallRecord{{CallID: "tc1", Seq: 1, ToolName: "t", Arguments: []byte(`{}`), Status: aiagent.ToolCallPlanned, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}},
			CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
		})
		_, _ = emptyStore.ContextStore().Get(work, pk)
		return nil
	})
	// Invalid keys & cancelled context branches across RunStore/ContextStore/ConversationStore.
	if _, err := store.ContextStore().Get(context.Background(), aiagent.ProviderContextKey{}); err == nil {
		t.Fatal("expected invalid key error")
	}
	if _, err := store.ContextStore().SaveCAS(context.Background(), aiagent.ProviderContextKey{}, 0, aiagent.ProviderContextSnapshot{}); err == nil {
		t.Fatal("expected invalid key error")
	}
	if err := store.ContextStore().Invalidate(cctx, pk, clk.Now()); err == nil {
		t.Fatal("expected cancelled invalidate error")
	}
	if _, err := store.RunStore().Get(cctx, owner, "x"); err == nil {
		t.Fatal("expected cancelled run get error")
	}
	if _, err := store.RunStore().Get(context.Background(), scope.ScopeRef{}, ""); err == nil {
		t.Fatal("expected invalid run get error")
	}
	if _, err := store.RunStore().SaveCAS(context.Background(), scope.ScopeRef{}, "", 1, aiagent.RunRecord{}); err == nil {
		t.Fatal("expected invalid run SaveCAS error")
	}
	if _, err := store.RunStore().SaveCAS(cctx, owner, "x", 1, aiagent.RunRecord{}); err == nil {
		t.Fatal("expected cancelled run SaveCAS error")
	}
	if _, err := store.ConversationStore().AppendMessagesCAS(cctx, ck, 1, nil, clk.Now()); err == nil {
		t.Fatal("expected cancelled append error")
	}
	if _, err := store.ConversationStore().AppendMessagesCAS(context.Background(), aiagent.ConversationKey{}, 1, nil, clk.Now()); err == nil {
		t.Fatal("expected invalid key append error")
	}
	if _, err := store.RunStore().Create(cctx, aiagent.RunRecord{RunID: "x", ConversationID: "c", Owner: owner, Principal: user, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}); err == nil {
		t.Fatal("expected cancelled run create error")
	}
	if _, err := store.RunStore().Create(context.Background(), aiagent.RunRecord{}); err == nil {
		t.Fatal("expected invalid run create error")
	}
}
