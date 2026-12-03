package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func TestPGL001AndPGL002ConcurrentCapacityRollbackDuplicateAndPurge(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "events_cap.db")
	res, err := sqlite.Open(sqlite.Config{
		Path:    dbPath + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)",
		MaxOpen: 1, // SQLite serializes writes cleanly without driver busy contention
	})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer res.Pool().Close()

	sources := migration.JoinFS(map[string]fs.FS{
		"events": database.MigrationsFor(dbport.EngineSQLite),
	})
	runner, err := migration.New(res.Pool(), dbport.SQLiteDialect, sources, 0, 9999999)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "events", Directory: "events"}}); err != nil {
		t.Fatalf("migration.Apply: %v", err)
	}

	policy := outbox.Policy{Lease: 5 * time.Second, SendTimeout: 2 * time.Second, MaxAttempts: 3, RetryInitial: time.Millisecond, RetryMax: time.Second}
	const limit = 5
	store, err := database.NewBoundedStore(res.Pool(), dbport.SQLiteDialect, policy, database.Capacity{
		Outbox: limit,
		Inbox:  limit,
	})
	if err != nil {
		t.Fatalf("NewBoundedStore: %v", err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	principal := scope.PrincipalRef{Kind: "user", ID: "u-cap"}
	idReader := func(context.Context) (scope.PrincipalRef, string, bool) {
		return principal, "t-cap", true
	}
	tResolver, _ := tenancy.NewResolver(idReader, staticTenantAuthority{})
	tCtx, err := tResolver.Resolve(ctx, "", "")
	if err != nil {
		t.Fatalf("Resolve tenant: %v", err)
	}
	reg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority:  staticTenantAuthority{},
		Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	boundCtx, err := reg.Bind(tCtx, scope.ScopeRef{TenantID: "t-cap", Kind: "tenant", ID: "t-cap"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}

	fixedNow := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	makeEnv := func(id string) (distributed.Envelope, []byte) {
		env := distributed.Envelope{
			ID:            id,
			Type:          "order.created",
			SchemaVersion: 1,
			OccurredAt:    fixedNow,
			TenantID:      "t-cap",
			ScopeKind:     "tenant",
			ScopeID:       "t-cap",
			Producer:      "orders",
			CorrelationID: "trace-cap",
			Payload:       json.RawMessage(`{"id":"` + id + `"}`),
		}
		raw, err := distributed.Encode(env)
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		return env, raw
	}

	// 1. Rolled-back outbox append must NOT consume capacity.
	rollbackSentinel := errors.New("abort-tx")
	err = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
		env, raw := makeEnv("ev-rollback-1")
		if err := store.Append(work, env, raw); err != nil {
			return err
		}
		return rollbackSentinel
	})
	if !errors.Is(err, rollbackSentinel) {
		t.Fatalf("expected rollbackSentinel, got %v", err)
	}

	// 2. Concurrent outbox Appends across 20 goroutines must strictly admit at most `limit` rows.
	const workers = 20
	var outboxOK, outboxCap atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			env, raw := makeEnv(fmt.Sprintf("ev-out-%02d", idx))
			err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return store.Append(work, env, raw)
			})
			switch {
			case err == nil:
				outboxOK.Add(1)
			case errors.Is(err, database.ErrCapacity):
				outboxCap.Add(1)
			default:
				t.Errorf("worker %d unexpected outbox error: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()
	if outboxOK.Load() != limit || outboxCap.Load() != workers-limit {
		t.Fatalf("outbox concurrent capacity violated: ok=%d cap=%d want ok=%d cap=%d", outboxOK.Load(), outboxCap.Load(), limit, workers-limit)
	}

	// Verify actual DB row count and counter match exactly `limit`.
	var outboxRows, outboxCounter int
	_ = res.Pool().QueryRowContext(ctx, "SELECT COUNT(*) FROM pangolin_events_outbox").Scan(&outboxRows)
	_ = res.Pool().QueryRowContext(ctx, "SELECT used_count FROM pangolin_events_queue_counters WHERE queue='outbox'").Scan(&outboxCounter)
	if outboxRows != limit || outboxCounter != limit {
		t.Fatalf("outbox mismatch: rows=%d counter=%d want=%d", outboxRows, outboxCounter, limit)
	}

	// 3. Concurrent inbox Persists across 20 goroutines must strictly admit at most `limit` distinct rows.
	var inboxOK, inboxCap atomic.Int32
	var firstAdmittedID atomic.Value
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("ev-in-%02d", idx)
			env, raw := makeEnv(id)
			err := store.Persist(ctx, "grp-a", env, raw, "orders")
			switch {
			case err == nil:
				inboxOK.Add(1)
				firstAdmittedID.CompareAndSwap(nil, id)
			case errors.Is(err, database.ErrCapacity):
				inboxCap.Add(1)
			default:
				t.Errorf("worker %d unexpected inbox error: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()
	if inboxOK.Load() != limit || inboxCap.Load() != workers-limit {
		t.Fatalf("inbox concurrent capacity violated: ok=%d cap=%d want ok=%d cap=%d", inboxOK.Load(), inboxCap.Load(), limit, workers-limit)
	}

	// 4. Duplicate inbox Persist when queue is FULL must succeed idempotently without consuming capacity.
	dupID := firstAdmittedID.Load().(string)
	dupEnv, dupRaw := makeEnv(dupID)
	if err := store.Persist(ctx, "grp-a", dupEnv, dupRaw, "orders"); err != nil {
		t.Fatalf("duplicate inbox persist when full must succeed, got %v", err)
	}

	// 5. Complete & Purge outbox rows restores capacity so new Appends succeed again.
	for i := 0; i < 2; i++ {
		claim, err := store.Claim(ctx, "w-1", policy)
		if err != nil || claim == nil {
			t.Fatalf("Claim %d: claim=%v err=%v", i, claim, err)
		}
		if err := store.Complete(ctx, *claim, true, 0, ""); err != nil {
			t.Fatalf("Complete %d: %v", i, err)
		}
	}
	purged, err := store.Purge(ctx, time.Now().UTC().Add(time.Minute), time.Time{})
	if err != nil || purged != 2 {
		t.Fatalf("Purge outbox: purged=%d err=%v, want 2", purged, err)
	}
	// Now 2 new appends must succeed and the 3rd must hit ErrCapacity.
	for i := 0; i < 3; i++ {
		env, raw := makeEnv(fmt.Sprintf("ev-post-purge-%d", i))
		err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			return store.Append(work, env, raw)
		})
		if i < 2 && err != nil {
			t.Fatalf("post-purge append %d failed: %v", i, err)
		}
		if i == 2 && !errors.Is(err, database.ErrCapacity) {
			t.Fatalf("post-purge append 2 expected ErrCapacity, got %v", err)
		}
	}
}
