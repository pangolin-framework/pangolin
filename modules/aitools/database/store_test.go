package database_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	aidb "github.com/pangolin-framework/pangolin/modules/aitools/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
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
	raw, err := fs.ReadFile(aidb.MigrationsFor(dbport.EngineSQLite), "4950001_aitools_approvals.sql")
	if err != nil {
		t.Fatalf("read sqlite migration: %v", err)
	}
	up := strings.Split(string(raw), "-- +goose Down")[0]
	up = strings.ReplaceAll(up, "-- +goose Up", "")
	if _, err := db.Exec(up); err != nil {
		t.Fatalf("apply sqlite migration: %v", err)
	}
	return db
}

func TestApprovalStoreMigrationsContainRLSAndPortability(t *testing.T) {
	pgRaw, err := fs.ReadFile(aidb.MigrationsFor(dbport.EnginePostgres), "4950001_aitools_approvals.sql")
	if err != nil {
		t.Fatalf("read postgres migration: %v", err)
	}
	pg := string(pgRaw)
	for _, want := range []string{"ENABLE ROW LEVEL SECURITY", "FORCE ROW LEVEL SECURITY", "pangolin_app", "app.tenant_id", "app.scope_kind", "app.scope_id"} {
		if !strings.Contains(pg, want) {
			t.Fatalf("postgres migration missing %q", want)
		}
	}
	myRaw, err := fs.ReadFile(aidb.MigrationsFor(dbport.EngineMySQL), "4950001_aitools_approvals.sql")
	if err != nil || !strings.Contains(string(myRaw), "pangolin_aitools_approvals") {
		t.Fatalf("mysql migration invalid: err=%v", err)
	}
}

func TestApprovalStoreSQLiteCRUDIsolationEncryptionAndCAS(t *testing.T) {
	db := openMigratedSQLite(t)
	store, err := aidb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if !store.Durable() {
		t.Fatal("expected Durable() == true")
	}

	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	memStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	ring, err := keyring.NewManager(memStore, keyring.WithClock(clk))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	enc, err := keyring.NewAESGCMEncryptor(ring, true)
	if err != nil {
		t.Fatalf("NewAESGCMEncryptor: %v", err)
	}

	ctx := context.Background()
	ownerA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	ownerB := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-b"}
	plain := []byte(`{"amount":42}`)
	aad := aitools.ApprovalAAD(ownerA, "apr-1", "order.create")
	ct, err := enc.Encrypt(ctx, "aitools.approval", plain, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	rec := aitools.ApprovalRecord{
		ApprovalID:     "apr-1",
		Owner:          ownerA,
		Initiator:      scope.PrincipalRef{Kind: "user", ID: "u1"},
		AuthSource:     aitools.AuthSourceRef{Method: "oidc_mcp", ClientID: "cli-1", GrantID: "g-1"},
		ToolSource:     "local",
		ToolName:       "order.create",
		ToolVersion:    "1.0.0",
		SchemaHash:     "sha-1",
		ArgsDigest:     aitools.DigestArgs(plain),
		EncryptedArgs:  ct,
		IdempotencyOp:  "order.create",
		IdempotencyKey: "k-1",
		Status:         aitools.ApprovalPending,
		ExpiresAt:      clk.Now().Add(time.Hour),
		Revision:       1,
		CreatedAt:      clk.Now(),
		UpdatedAt:      clk.Now(),
	}
	if _, err := store.Create(ctx, rec); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Cross-owner isolation.
	if _, err := store.Get(ctx, ownerB, "apr-1"); !errors.Is(err, aitools.ErrNotFound) {
		t.Fatalf("cross-owner read must fail with ErrNotFound, got %v", err)
	}

	got, err := store.Get(ctx, ownerA, "apr-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	pt, err := enc.Decrypt(ctx, "aitools.approval", got.EncryptedArgs, aad)
	if err != nil || !bytes.Equal(pt, plain) {
		t.Fatalf("decrypt round-trip failed: pt=%q err=%v", string(pt), err)
	}
	if _, err := enc.Decrypt(ctx, "aitools.approval", got.EncryptedArgs, aitools.ApprovalAAD(ownerB, "apr-1", "order.create")); err == nil {
		t.Fatal("wrong owner AAD must fail decryption")
	}

	// Approve then race 4 concurrent claim attempts.
	decider := scope.PrincipalRef{Kind: "user", ID: "admin"}
	decAt := clk.Now().Add(time.Minute)
	approved, err := store.Transition(ctx, ownerA, "apr-1", 1, aitools.ApprovalTransitionUpdate{
		Status:         aitools.ApprovalApproved,
		DecidedBy:      &decider,
		DecidedAt:      &decAt,
		DecisionReason: "ok",
		UpdatedAt:      decAt,
	})
	if err != nil || approved.Revision != 2 {
		t.Fatalf("approve transition failed: %+v err=%v", approved, err)
	}

	var wg sync.WaitGroup
	var winners atomic.Int32
	var winnerClaim string
	var mu sync.Mutex
	for _, tok := range []string{"clm-1", "clm-2", "clm-3", "clm-4"} {
		wg.Add(1)
		go func(token string) {
			defer wg.Done()
			res, e := store.Transition(ctx, ownerA, "apr-1", 2, aitools.ApprovalTransitionUpdate{
				Status:     aitools.ApprovalExecuting,
				ClaimToken: token,
				UpdatedAt:  clk.Now().Add(2 * time.Minute),
			})
			if e == nil {
				winners.Add(1)
				mu.Lock()
				winnerClaim = res.ClaimToken
				mu.Unlock()
			} else if !errors.Is(e, aitools.ErrApprovalClaimConflict) {
				t.Errorf("unexpected error during CAS race: %v", e)
			}
		}(tok)
	}
	wg.Wait()
	if winners.Load() != 1 || winnerClaim == "" {
		t.Fatalf("expected exactly 1 CAS winner, got %d (claim=%q)", winners.Load(), winnerClaim)
	}

	// Wrong claim_token cannot finalize.
	if _, err := store.Transition(ctx, ownerA, "apr-1", 3, aitools.ApprovalTransitionUpdate{
		Status:       aitools.ApprovalSucceeded,
		RequireClaim: "wrong-claim",
		UpdatedAt:    clk.Now().Add(3 * time.Minute),
	}); !errors.Is(err, aitools.ErrApprovalClaimConflict) {
		t.Fatalf("wrong claim token must fail, got %v", err)
	}
	// Right claim_token succeeds.
	done, err := store.Transition(ctx, ownerA, "apr-1", 3, aitools.ApprovalTransitionUpdate{
		Status:       aitools.ApprovalSucceeded,
		RequireClaim: winnerClaim,
		UpdatedAt:    clk.Now().Add(3 * time.Minute),
	})
	if err != nil || done.Status != aitools.ApprovalSucceeded || done.Revision != 4 {
		t.Fatalf("expected Succeeded rev=4, got %+v err=%v", done, err)
	}
}
