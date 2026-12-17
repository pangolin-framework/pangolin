//go:build integration

package databasecontracts

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Exercise connection and semaphore reuse after repeated nested conflicts.
// Every parent must commit a distinct marker, with no child residue.
func TestSQLiteWriterPressure(t *testing.T) {
	db, m := sqliteWriterFixture(t, "?_pragma=journal_mode(WAL)")
	bound := binding(t, "tenant-a")
	ctx, stop := context.WithTimeout(bound, 2*time.Minute)
	defer stop()
	const workers, rounds = 16, 100
	var wg sync.WaitGroup
	gate := make(chan struct{})
	var samples [workers]time.Duration
	started := time.Now()
	for i := range workers {
		wg.Go(func() {
			<-gate
			for k := range rounds {
				id := i*rounds + k + 1
				err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
					if err := insertMarker(c, id); err != nil {
						return err
					}
					ts := time.Now()
					err := m.Within(c, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(child context.Context) error { return insertMarker(child, -id) })
					samples[i] = max(samples[i], time.Since(ts))
					var failure uow.Error
					if !errors.Is(err, uow.ErrSQLiteWriterConflict) || !errors.As(err, &failure) || failure.Outcome() != uow.NotStarted {
						return fmt.Errorf("child outcome %v", err)
					}
					return nil
				})
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	close(gate)
	wg.Wait()
	var longest time.Duration
	for _, s := range samples {
		longest = max(longest, s)
	}
	var n, sum int
	if err := db.Pool().QueryRow("SELECT COUNT(*),SUM(id) FROM writes").Scan(&n, &sum); err != nil || n != workers*rounds || sum != n*(n+1)/2 {
		t.Fatal(err, n, sum)
	}
	if longest >= 100*time.Millisecond || db.Pool().Stats().InUse != 0 {
		t.Fatal(longest, db.Pool().Stats())
	}
	t.Logf("parents=%d conflicts=%d max refusal=%v elapsed=%v", n, n, longest, time.Since(started))
	// A cancelled waiter cannot consume the writer permit or poison its owner.
	other, another := sqliteWriterFixture(t, "")
	if err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if err := insertMarker(c, n+1); err != nil {
			return err
		}
		waiter, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		defer cancel()
		e := m.Within(waiter, uow.Options{Mode: uow.ReadWrite}, func(context.Context) error { return errors.New("admitted queued writer") })
		if !errors.Is(e, context.DeadlineExceeded) {
			return fmt.Errorf("queued writer: %v", e)
		}
		return another.Within(c, uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew}, func(child context.Context) error { return insertMarker(child, 1) })
	}); err != nil {
		t.Fatal(err, errors.Unwrap(err))
	}
	if err := other.Pool().QueryRow("SELECT COUNT(*) FROM writes").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error { return insertMarker(c, workers*rounds+2) }); err != nil {
		t.Fatal(err)
	}
}

func TestReviewSQLiteReenterWriterAcrossResources(t *testing.T) {
	for _, firstWrite := range []bool{true, false} {
		t.Run(fmt.Sprint(firstWrite), func(t *testing.T) {
			db, a := sqliteWriterFixture(t, "")
			_, b := sqliteWriterFixture(t, "")
			rw := uow.Options{Mode: uow.ReadWrite, Propagation: uow.RequiresNew, Timeout: 2 * time.Second}
			err := a.Within(binding(t, "tenant-a"), rw, func(parent context.Context) error {
				if firstWrite {
					if err := insertMarker(parent, 1); err != nil {
						return err
					}
				}
				return b.Within(parent, rw, func(other context.Context) error {
					if err := insertMarker(other, 10); err != nil {
						return err
					}
					before := time.Now()
					e := a.Within(other, rw, func(child context.Context) error { return insertMarker(child, 2) })
					if firstWrite {
						if !errors.Is(e, uow.ErrSQLiteWriterConflict) || time.Since(before) >= 100*time.Millisecond {
							t.Errorf("A-B-A conflict: %v after %v", e, time.Since(before))
						}
						return nil
					}
					return e
				})
			})
			if err != nil {
				t.Fatal(err, errors.Unwrap(err))
			}
			var id, n int
			if e := db.Pool().QueryRow("SELECT COUNT(*), MIN(id) FROM writes").Scan(&n, &id); e != nil || n != 1 || firstWrite && id != 1 || !firstWrite && id != 2 {
				t.Fatal(n, id, e)
			}
		})
	}
}
