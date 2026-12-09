package lock

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

func TestMemoryLockerLifecycleAndFencing(t *testing.T) {
	now := time.Now()
	locker := NewMemory(WithClock(clock.Func(func() time.Time { return now })))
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
	fake := clock.NewSentinelFake()
	locker := NewMemory(WithClock(fake))
	ctx := t.Context()

	l1, err := locker.Acquire(ctx, "job:1", 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	waitDone := make(chan struct{})
	var (
		l2   Lease
		wErr error
	)
	go func() {
		defer close(waitDone)
		l2, wErr = AcquireWait(ctx, locker, "job:1", 200*time.Millisecond,
			WithRetryInterval(5*time.Millisecond),
			WithMaxRetryInterval(20*time.Millisecond),
			WithWaitClock(fake),
		)
	}()
	if err := fake.WaitForWaiters(ctx, 1); err != nil {
		t.Fatalf("WaitForWaiters AcquireWait: %v", err)
	}
	if err := l1.Release(ctx); err != nil {
		t.Fatal(err)
	}
	fake.Advance(20 * time.Millisecond)
	<-waitDone
	if wErr != nil {
		t.Fatalf("AcquireWait failed: %v", wErr)
	}
	if l2.FencingToken() != 2 {
		t.Fatalf("expected fence 2, got %d", l2.FencingToken())
	}

	expBefore := l2.ExpiresAt()
	stop, lost := StartAutoRenew(ctx, l2, 200*time.Millisecond, 20*time.Millisecond, WithRenewClock(fake))
	if err := fake.WaitForWaiters(ctx, 1); err != nil {
		t.Fatalf("WaitForWaiters auto-renew: %v", err)
	}
	fake.Advance(20 * time.Millisecond)
	for !l2.ExpiresAt().After(expBefore) {
		runtime.Gosched()
	}
	select {
	case err := <-lost:
		t.Fatalf("unexpected auto-renew failure: %v", err)
	default:
	}
	stop()
	if err := <-lost; err != nil {
		t.Fatalf("unexpected auto-renew error on stop: %v", err)
	}
	_ = l2.Release(ctx)

	// AutoRenew reports ErrLeaseLost when lease is released externally.
	l3, _ := locker.Acquire(ctx, "job:2", 80*time.Millisecond)
	stop3, lost3 := StartAutoRenew(ctx, l3, 80*time.Millisecond, 15*time.Millisecond, WithRenewClock(fake))
	defer stop3()
	if err := fake.WaitForWaiters(ctx, 1); err != nil {
		t.Fatalf("WaitForWaiters auto-renew 3: %v", err)
	}
	_ = l3.Release(ctx)
	fake.Advance(15 * time.Millisecond)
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

func TestAcquireWaitAndAutoRenewWithFakeClock(t *testing.T) {
	fake := clock.NewSentinelFake()
	locker := NewMemory(WithClock(fake))
	ctx := context.Background()

	l1, err := locker.Acquire(ctx, "virt:1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	acquired := make(chan Lease, 1)
	acqErr := make(chan error, 1)
	go func() {
		l, err := AcquireWait(ctx, locker, "virt:1", time.Minute,
			WithRetryInterval(10*time.Second),
			WithMaxRetryInterval(30*time.Second),
			WithWaitClock(fake),
			WithWaitClock(nil),
			nil,
		)
		if err != nil {
			acqErr <- err
			return
		}
		acquired <- l
	}()

	waitCtx, waitCancel := context.WithTimeout(ctx, 2*time.Second)
	defer waitCancel()
	if err := fake.WaitForWaiters(waitCtx, 1); err != nil {
		t.Fatalf("WaitForWaiters 1: %v", err)
	}
	// First retry wakes up while l1 still holds lock -> backoff doubles to 20s.
	fake.Advance(10 * time.Second)
	if err := fake.WaitForWaiters(waitCtx, 1); err != nil {
		t.Fatalf("WaitForWaiters 2: %v", err)
	}
	if err := l1.Release(ctx); err != nil {
		t.Fatal(err)
	}
	fake.Advance(20 * time.Second)

	var l2 Lease
	select {
	case err := <-acqErr:
		t.Fatalf("AcquireWait with fake clock failed: %v", err)
	case l2 = <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for AcquireWait")
	}
	if l2.FencingToken() != 2 {
		t.Fatalf("expected fence 2, got %d", l2.FencingToken())
	}

	// StartAutoRenew with WithRenewClock extends virtual lease deterministically without sleeping.
	expBefore := l2.ExpiresAt()
	stop, lost := StartAutoRenew(ctx, l2, time.Minute, 20*time.Second, WithRenewClock(fake), WithRenewClock(nil), nil)
	if err := fake.WaitForWaiters(waitCtx, 1); err != nil {
		t.Fatalf("WaitForWaiters renew: %v", err)
	}
	fake.Advance(20 * time.Second)
	deadline := time.Now().Add(2 * time.Second)
	for !l2.ExpiresAt().After(expBefore) {
		if time.Now().After(deadline) {
			t.Fatalf("auto-renew did not extend virtual lease: before=%v after=%v", expBefore, l2.ExpiresAt())
		}
		runtime.Gosched()
	}
	// Release externally -> next virtual tick reports ErrLeaseLost.
	if err := l2.Release(ctx); err != nil {
		t.Fatal(err)
	}
	fake.Advance(20 * time.Second)
	select {
	case err := <-lost:
		if !errors.Is(err, ErrLeaseLost) {
			t.Fatalf("expected ErrLeaseLost on virtual auto-renew, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for virtual auto-renew loss")
	}
	stop()
}
