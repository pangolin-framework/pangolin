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
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	adb "github.com/pangolin-framework/pangolin/modules/aiagent/database"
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
	raw, err := fs.ReadFile(adb.MigrationsFor(dbport.EngineSQLite), "4950002_aiagent.sql")
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	up := strings.ReplaceAll(strings.Split(string(raw), "-- +goose Down")[0], "-- +goose Up", "")
	if _, err := db.Exec(up); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	return db
}

func TestAgentMigrationsContainRLSAndThreeDBFiles(t *testing.T) {
	pgRaw, err := fs.ReadFile(adb.MigrationsFor(dbport.EnginePostgres), "4950002_aiagent.sql")
	if err != nil {
		t.Fatalf("read pg: %v", err)
	}
	pg := string(pgRaw)
	for _, tbl := range []string{"conversations", "messages", "runs", "tool_calls", "provider_contexts"} {
		if !strings.Contains(pg, "ALTER TABLE pangolin_aiagent."+tbl+" FORCE ROW LEVEL SECURITY") {
			t.Fatalf("missing FORCE RLS on %s", tbl)
		}
	}
	myRaw, err := fs.ReadFile(adb.MigrationsFor(dbport.EngineMySQL), "4950002_aiagent.sql")
	if err != nil || !strings.Contains(string(myRaw), "pangolin_aiagent_provider_contexts") {
		t.Fatalf("invalid mysql migration: err=%v", err)
	}
}

func TestAgentThreeLayerSQLiteStoreAndIsolation(t *testing.T) {
	db := openMigratedSQLite(t)
	store, err := adb.NewStore(db, dbport.SQLiteDialect)
	if err != nil || !store.Durable() {
		t.Fatalf("NewStore: %v", err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	ownerA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	ownerB := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-b"}
	user := scope.PrincipalRef{Kind: "user", ID: "u1"}

	keyA := aiagent.ConversationKey{Owner: ownerA, Principal: user, ConversationID: "c1"}
	keyB := aiagent.ConversationKey{Owner: ownerB, Principal: user, ConversationID: "c1"}
	convA, err := store.ConversationStore().GetOrCreate(ctx, keyA, clk.Now())
	if err != nil {
		t.Fatalf("GetOrCreate A: %v", err)
	}
	convA, err = store.ConversationStore().AppendMessagesCAS(ctx, keyA, convA.Revision, []ai.Message{ai.TextMessage(ai.RoleUser, "secret A")}, clk.Now())
	if err != nil || len(convA.Messages) != 1 {
		t.Fatalf("AppendMessagesCAS A: %+v err=%v", convA, err)
	}
	if _, err := store.ConversationStore().AppendMessagesCAS(ctx, keyA, 1, []ai.Message{ai.TextMessage(ai.RoleUser, "stale")}, clk.Now()); !errors.Is(err, aiagent.ErrConflict) {
		t.Fatalf("expected ErrConflict on stale revision, got %v", err)
	}
	convB, err := store.ConversationStore().GetOrCreate(ctx, keyB, clk.Now())
	if err != nil || len(convB.Messages) != 0 {
		t.Fatalf("org-b conversation must stay isolated: %+v err=%v", convB, err)
	}

	// RunStore CRUD + CAS + tool_calls upsert.
	run, err := store.RunStore().Create(ctx, aiagent.RunRecord{
		RunID: "r1", ConversationID: "c1", Owner: ownerA, Principal: user,
		Provider: "openai", Model: "m1", Status: aiagent.RunRunning,
		ToolCalls: []aiagent.ToolCallRecord{{CallID: "tc1", Seq: 1, ToolName: "t", Arguments: []byte(`{}`), Status: aiagent.ToolCallPlanned, CreatedAt: clk.Now(), UpdatedAt: clk.Now()}},
		CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
	})
	if err != nil {
		t.Fatalf("RunStore.Create: %v", err)
	}
	if _, err := store.RunStore().Get(ctx, ownerB, "r1"); !errors.Is(err, aiagent.ErrNotFound) {
		t.Fatalf("cross-owner run read must fail, got %v", err)
	}
	run.Status = aiagent.RunCompleted
	run.ToolCalls[0].Status = aiagent.ToolCallSucceeded
	saved, err := store.RunStore().SaveCAS(ctx, ownerA, "r1", run.Revision, run)
	if err != nil || saved.Revision != 2 || saved.ToolCalls[0].Status != aiagent.ToolCallSucceeded {
		t.Fatalf("RunStore.SaveCAS: %+v err=%v", saved, err)
	}

	// ProviderContextStore CAS + invalidation.
	ctxKeyA := aiagent.ProviderContextKey{Owner: ownerA, Principal: user, ConversationID: "c1"}
	snap, err := store.ContextStore().SaveCAS(ctx, ctxKeyA, 0, aiagent.ProviderContextSnapshot{
		Provider: "openai", Model: "m1", AuthRevision: "rev1", PolicyVersion: "p1",
		OpaqueContext: []byte(`[{"id":"x"}]`), CompactedAt: clk.Now(), UpdatedAt: clk.Now(),
	})
	if err != nil || snap.ContextRevision != 1 {
		t.Fatalf("ContextStore.SaveCAS create: %+v err=%v", snap, err)
	}
	if err := store.ContextStore().Invalidate(ctx, ctxKeyA, clk.Now()); err != nil {
		t.Fatalf("Invalidate: %v", err)
	}
	if _, err := store.ContextStore().Get(ctx, ctxKeyA); !errors.Is(err, aiagent.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after Invalidate, got %v", err)
	}
}
