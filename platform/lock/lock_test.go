package lock

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryLockerLifecycleAndFencing(t *testing.T) {
	now := time.Now()
	locker := NewMemory(WithClock(func() time.Time { return now }))
	ctx := context.Background()

	l1, err := locker.Acquire(ctx, "cron:leader", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if l1.Key() != "cron:leader" || l1.Token() == "" || l1.FencingToken() != 1 {
		t.Fatalf("unexpected lease1: key=%q tok=%q fence=%d", l1.Key(), l1.Token(), l1.FencingToken())
	}
	if !l1.ExpiresAt().Equal(now.Add(5 * time.Second)) {
		t.Fatalf("unexpected expiresAt: %v", l1.ExpiresAt())
	}

	// Second acquisition fails with ErrNotAcquired while held.
	if _, err := locker.Acquire(ctx, "cron:leader", 5*time.Second); !errors.Is(err, ErrNotAcquired) {
		t.Fatalf("expected ErrNotAcquired, got %v", err)
	}

	// Renew extends deadline.
	now = now.Add(3 * time.Second)
	if err := l1.Renew(ctx, 10*time.Second); err != nil {
		t.Fatalf("renew failed: %v", err)
	}
	if !l1.ExpiresAt().Equal(now.Add(10 * time.Second)) {
		t.Fatalf("unexpected renewed expiresAt: %v", l1.ExpiresAt())
	}

	// Release is idempotent and allows next holder with higher fencing token.
	if err := l1.Release(ctx); err != nil {
		t.Fatalf("release failed: %v", err)
	}
	if err := l1.Release(ctx); err != nil {
		t.Fatalf("second release should be idempotent, got %v", err)
	}
	if err := l1.Renew(ctx, time.Second); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("renew after release should fail with ErrLeaseLost, got %v", err)
	}

	l2, err := locker.Acquire(ctx, "cron:leader", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if l2.FencingToken() != 2 {
		t.Fatalf("expected monotonic fence 2, got %d", l2.FencingToken())
	}

	// Expiry allows takeover and causes old holder's Renew/Release to report ErrLeaseLost.
	now = now.Add(6 * time.Second)
	l3, err := locker.Acquire(ctx, "cron:leader", 5*time.Second)
	if err != nil || l3.FencingToken() != 3 {
		t.Fatalf("takeover failed: lease=%v err=%v", l3, err)
	}
	if err := l2.Renew(ctx, 5*time.Second); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on expired renew, got %v", err)
	}
	if err := l2.Release(ctx); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on expired release, got %v", err)
	}
	_ = l3.Release(ctx)
}

func TestAcquireWaitAndAutoRenew(t *testing.T) {
	locker := NewMemory()
	ctx := context.Background()

	l1, err := locker.Acquire(ctx, "job:1", 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(35 * time.Millisecond)
		_ = l1.Release(context.Background())
	}()

	l2, err := AcquireWait(ctx, locker, "job:1", 200*time.Millisecond, WithRetryInterval(5*time.Millisecond), WithMaxRetryInterval(20*time.Millisecond))
	if err != nil {
		t.Fatalf("AcquireWait failed: %v", err)
	}
	if l2.FencingToken() != 2 {
		t.Fatalf("expected fence 2, got %d", l2.FencingToken())
	}

	stop, lost := StartAutoRenew(ctx, l2, 80*time.Millisecond, 20*time.Millisecond)
	time.Sleep(65 * time.Millisecond)
	select {
	case err := <-lost:
		t.Fatalf("unexpected auto-renew failure: %v", err)
	default:
	}
	stop()
	_ = l2.Release(ctx)

	// AutoRenew reports ErrLeaseLost when lease is released externally.
	l3, _ := locker.Acquire(ctx, "job:2", 80*time.Millisecond)
	stop3, lost3 := StartAutoRenew(ctx, l3, 80*time.Millisecond, 15*time.Millisecond)
	defer stop3()
	_ = l3.Release(ctx)
	select {
	case err := <-lost3:
		if !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("expected ErrLeaseLost, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for auto-renew loss signal")
	}
}

func TestLockValidationAndConcurrency(t *testing.T) {
	locker := NewMemory()
	ctx := context.Background()

	if _, err := locker.Acquire(nil, "k", time.Second); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx: %v", err)
	}
	if _, err := locker.Acquire(ctx, " bad ", time.Second); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad key: %v", err)
	}
	if _, err := locker.Acquire(ctx, "k", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero ttl: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := locker.Acquire(cancelled, "k", time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled acquire: %v", err)
	}

	if _, err := AcquireWait(ctx, nil, "k", time.Second); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil locker AcquireWait: %v", err)
	}
	held, _ := locker.Acquire(ctx, "busy", time.Minute)
	defer held.Release(ctx)
	shortCtx, shortCancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer shortCancel()
	if _, err := AcquireWait(shortCtx, locker, "busy", time.Minute, WithRetryInterval(10*time.Millisecond), WithMaxRetryInterval(5*time.Millisecond)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}

	stop, lost := StartAutoRenew(ctx, held, time.Second, time.Second)
	stop()
	if err := <-lost; !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for interval >= ttl, got %v", err)
	}
	if err := held.Renew(ctx, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero ttl renew: %v", err)
	}
	if err := held.Renew(cancelled, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled renew: %v", err)
	}
	if err := held.Release(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx release: %v", err)
	}
	// Release MUST clean up even when caller's ctx is already canceled.
	if err := held.Release(cancelled); err != nil {
		t.Fatalf("cancelled release should still unlock, got %v", err)
	}
	reacq, err := locker.Acquire(ctx, "busy", time.Minute)
	if err != nil {
		t.Fatalf("lock leaked after cancelled release: %v", err)
	}
	_ = reacq.Release(ctx)

	// Concurrent acquisition race: exactly one winner while held.
	var winners atomic.Int32
	var heldLease Lease
	var heldMu sync.Mutex
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if l, err := locker.Acquire(ctx, "race", time.Minute); err == nil {
				winners.Add(1)
				heldMu.Lock()
				heldLease = l
				heldMu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	if heldLease != nil {
		_ = heldLease.Release(ctx)
	}
	if winners.Load() != 1 {
		t.Fatalf("expected exactly 1 concurrent winner, got %d", winners.Load())
	}
}
