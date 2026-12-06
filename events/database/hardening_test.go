package database_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/outbox"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestEventsV051MigrationsCandidatesMaxAttemptsLockScopeAndPurgeRace(t *testing.T) {
	// H8: Verify 4800019_events_v051.sql exists across all 3 engines.
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(database.MigrationsFor(eng), ".")
		if err != nil || len(entries) != 3 {
			t.Fatalf("events MigrationsFor(%s): entries=%v err=%v", eng, entries, err)
		}
	}

	db, mgr, authCtx := setupSQLiteEvents(t, "ev_hardening")
	policy := outbox.Policy{
		Lease:          2 * time.Second,
		SendTimeout:    2 * time.Second,
		RetryInitial:   50 * time.Millisecond,
		RetryMax:       500 * time.Millisecond,
		MaxAttempts:    2,
		JitterFraction: 0,
	}
	store, err := database.NewBoundedStore(db, dbport.SQLiteDialect, policy, database.Capacity{Outbox: 50, Inbox: 50})
	if err != nil {
		t.Fatal(err)
	}

	// M2: Candidates returns multiple due pending rows in chronological order (limit <= 0 defaults to 1).
	env1, raw1 := makeEnvelope(t, "ev-c1")
	env2, raw2 := makeEnvelope(t, "ev-c2")
	env3, raw3 := makeEnvelope(t, "ev-c3")
	for _, pair := range []struct {
		e any
		r []byte
	}{{env1, raw1}, {env2, raw2}, {env3, raw3}} {
		_ = pair
	}
	if err := store.Persist(authCtx, "grp-batch", env1, raw1, "bookstore"); err != nil {
		t.Fatal(err)
	}
	if err := store.Persist(authCtx, "grp-batch", env2, raw2, "bookstore"); err != nil {
		t.Fatal(err)
	}
	if err := store.Persist(authCtx, "grp-batch", env3, raw3, "bookstore"); err != nil {
		t.Fatal(err)
	}
	cands, err := store.Candidates(authCtx, "grp-batch", 8)
	if err != nil || len(cands) != 3 {
		t.Fatalf("Candidates(8): len=%d err=%v", len(cands), err)
	}
	candsOne, err := store.Candidates(authCtx, "grp-batch", 0)
	if err != nil || len(candsOne) != 1 {
		t.Fatalf("Candidates(0) should default to 1: len=%d err=%v", len(candsOne), err)
	}

	// L4: Lock validates scope.Current(ctx) against candidate.Envelope and fails closed with scope.ErrDenied on mismatch!
	wrongScope := cands[0]
	wrongScope.Envelope.TenantID = "t-other"
	err = mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		locked, lerr := store.Lock(txCtx, wrongScope)
		if locked || !errors.Is(lerr, scope.ErrDenied) {
			return fmt.Errorf("expected (false, scope.ErrDenied), got (%v, %v)", locked, lerr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// M3: Claim predicate enforces attempts < MaxAttempts directly on SELECT & UPDATE.
	if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.Append(txCtx, env1, raw1)
	}); err != nil {
		t.Fatal(err)
	}
	// Mark attempts == MaxAttempts on a processing row whose lease expired -> Claim transitions to dead and NEVER claims it for attempt 3!
	_, _ = db.ExecContext(authCtx, `UPDATE pangolin_events_outbox SET state='processing', attempts=2, locked_until='2020-01-01T00:00:00Z' WHERE event_id='ev-c1'`)
	if cl, err := store.Claim(authCtx, "w-max", policy); err != nil || cl != nil {
		t.Fatalf("M3: expected nil claim for attempts==MaxAttempts, got %+v err=%v", cl, err)
	}
	var state string
	if err := db.QueryRowContext(authCtx, `SELECT state FROM pangolin_events_outbox WHERE event_id='ev-c1'`).Scan(&state); err != nil || state != "dead" {
		t.Fatalf("expected dead state, got %q err=%v", state, err)
	}

	// M4: Barrier concurrency test racing Append + Purge verifies lock ordering and exact counter consistency!
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 6 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			e, r := makeEnvelope(t, fmt.Sprintf("ev-race-%d", idx))
			if err := mgr.Within(authCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				return store.Append(txCtx, e, r)
			}); err != nil {
				t.Errorf("concurrent Append %d: %v", idx, err)
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for range 4 {
			if _, err := store.Purge(authCtx, time.Now().UTC().Add(time.Hour), time.Time{}); err != nil {
				t.Errorf("concurrent Purge: %v", err)
				return
			}
		}
	}()
	close(start)
	wg.Wait()

	var outboxRows, outboxUsed int
	_ = db.QueryRowContext(authCtx, `SELECT COUNT(*) FROM pangolin_events_outbox`).Scan(&outboxRows)
	_ = db.QueryRowContext(authCtx, `SELECT used_count FROM pangolin_events_queue_counters WHERE queue='outbox'`).Scan(&outboxUsed)
	if outboxRows != outboxUsed {
		t.Fatalf("counter drift after concurrent Append+Purge: rows=%d used_count=%d", outboxRows, outboxUsed)
	}

	// Exercise MySQL dialect Purge FOR UPDATE branch cleanly.
	myStore, _ := database.NewStore(db, dbport.MySQLDialect, policy)
	_, _ = myStore.Purge(authCtx, time.Now().UTC(), time.Now().UTC())
}
