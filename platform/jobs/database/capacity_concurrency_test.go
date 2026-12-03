package database_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestJobsCapacityConcurrentHardLimitRollbackAndPurge(t *testing.T) {
	const limit = 5
	const workers = 16

	db, mgr, store, boundCtx := setupSQLiteJobs(t, "jobs-capacity-race", limit)
	b, _ := scope.Current(boundCtx)

	// 1. Rollback must not consume capacity.
	rollbackErr := errors.New("intentional rollback")
	err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		if e := store.Enqueue(work, jobs.Job{
			ID:       "job-rollback",
			Type:     "emails.send",
			Version:  1,
			Owner:    b.Ref,
			Actor:    b.Principal,
			Payload:  json.RawMessage(`{"to":"rb@example.com"}`),
			DueAt:    time.Now().UTC().Add(-time.Second),
			Deadline: time.Now().UTC().Add(time.Hour),
		}); e != nil {
			return e
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("expected rollback error, got %v", err)
	}

	// 2. Concurrent enqueue from multiple goroutines must strictly respect limit.
	var wg sync.WaitGroup
	start := make(chan struct{})
	var succeeded, capRejected atomic.Int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			e := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
				return store.Enqueue(work, jobs.Job{
					ID:       fmt.Sprintf("job-conc-%d", i),
					Type:     "emails.send",
					Version:  1,
					Owner:    b.Ref,
					Actor:    b.Principal,
					Payload:  json.RawMessage(`{"to":"c@example.com"}`),
					DueAt:    time.Now().UTC().Add(-time.Second),
					Deadline: time.Now().UTC().Add(time.Hour),
				})
			})
			switch {
			case e == nil:
				succeeded.Add(1)
			case errors.Is(e, jobs.ErrCapacity):
				capRejected.Add(1)
			default:
				t.Errorf("worker %d unexpected error: %v", i, e)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	var totalRows, usedCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pangolin_jobs_jobs`).Scan(&totalRows); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT used_count FROM pangolin_jobs_queue_counters WHERE queue='jobs'`).Scan(&usedCount); err != nil {
		t.Fatal(err)
	}
	if totalRows != limit || int(succeeded.Load()) != limit || usedCount != limit {
		t.Fatalf("capacity breach: succeeded=%d rejected=%d totalRows=%d usedCount=%d want=%d",
			succeeded.Load(), capRejected.Load(), totalRows, usedCount, limit)
	}

	// 3. Complete one job, backdate finished_at past retention, Purge, and confirm capacity recovers.
	ctx := context.Background()
	claim, err := store.Claim(ctx, "worker-cap")
	if err != nil || claim == nil {
		t.Fatalf("Claim: (%+v, %v)", claim, err)
	}
	if err := store.Finish(ctx, *claim, true, 0, ""); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	oldTime := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	if _, err := db.Exec(`UPDATE pangolin_jobs_jobs SET finished_at=? WHERE id=?`, oldTime, claim.Job.ID); err != nil {
		t.Fatalf("backdate finished_at: %v", err)
	}
	purged, err := store.Purge(ctx)
	if err != nil || purged != 1 {
		t.Fatalf("Purge = (%d, %v), want (1, nil)", purged, err)
	}
	if err := mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(work context.Context) error {
		return store.Enqueue(work, jobs.Job{
			ID:       "job-after-purge",
			Type:     "emails.send",
			Version:  1,
			Owner:    b.Ref,
			Actor:    b.Principal,
			Payload:  json.RawMessage(`{"to":"after@example.com"}`),
			DueAt:    time.Now().UTC(),
			Deadline: time.Now().UTC().Add(time.Hour),
		})
	}); err != nil {
		t.Fatalf("Enqueue after Purge failed: %v", err)
	}
}
