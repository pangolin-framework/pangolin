package lock_test

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
	pglock "github.com/pangolin-framework/pangolin/platform/lock/postgres"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_LCK_01_MutualExclusionAndRelease(t *testing.T) {
	clk := ucharness.NewDefaultClock()
	locker := lock.NewMemory(lock.WithClock(clk))
	ctx := context.Background()

	t.Run("happy-acquire-excludes-second-then-release-allows", func(t *testing.T) {
		l1, err := locker.Acquire(ctx, "res:Inv-1", time.Minute)
		if err != nil {
			t.Fatalf("Acquire 1: %v", err)
		}
		if _, err := locker.Acquire(ctx, "res:Inv-1", time.Minute); !errors.Is(err, lock.ErrNotAcquired) {
			t.Fatalf("second Acquire err = %v, want ErrNotAcquired", err)
		}
		if err := l1.Release(ctx); err != nil {
			t.Fatalf("Release: %v", err)
		}
		l2, err := locker.Acquire(ctx, "res:Inv-1", time.Minute)
		if err != nil {
			t.Fatalf("Acquire after Release: %v", err)
		}
		_ = l2.Release(ctx)
	})

	t.Run("negative-invalid-key-or-nonpositive-ttl-rejected", func(t *testing.T) {
		if _, err := locker.Acquire(ctx, "", time.Minute); !errors.Is(err, lock.ErrInvalid) {
			t.Fatalf("empty key err = %v, want ErrInvalid", err)
		}
		if _, err := locker.Acquire(ctx, " valid ", time.Minute); !errors.Is(err, lock.ErrInvalid) {
			t.Fatalf("whitespace key err = %v, want ErrInvalid", err)
		}
		if _, err := locker.Acquire(ctx, "k", 0); !errors.Is(err, lock.ErrInvalid) {
			t.Fatalf("zero TTL err = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-case-variant-keys-are-independent", func(t *testing.T) {
		lUpper, err := locker.Acquire(ctx, "res:INV-1", time.Minute)
		if err != nil {
			t.Fatalf("Acquire upper: %v", err)
		}
		lLower, err := locker.Acquire(ctx, "res:inv-1", time.Minute)
		if err != nil {
			t.Fatalf("Acquire lower: %v", err)
		}
		_ = lUpper.Release(ctx)
		_ = lLower.Release(ctx)
	})
}

func TestUC_LCK_02_TTLExpirationAndMonotonicFencingToken(t *testing.T) {
	clk := ucharness.NewDefaultClock()
	locker := lock.NewMemory(lock.WithClock(clk))
	ctx := context.Background()

	// Downstream resource enforcing monotonic fencing tokens.
	var highestFence uint64
	writeDownstream := func(fence uint64) error {
		if fence < highestFence {
			return errors.New("STALE_FENCING_TOKEN")
		}
		highestFence = fence
		return nil
	}

	t.Run("happy-ttl-expires-and-fencing-token-strictly-increases", func(t *testing.T) {
		l1, err := locker.Acquire(ctx, "job:1", 30*time.Second)
		if err != nil {
			t.Fatalf("Acquire 1: %v", err)
		}
		f1 := l1.FencingToken()
		if err := writeDownstream(f1); err != nil {
			t.Fatalf("downstream write f1: %v", err)
		}

		// Advance clock past TTL -> l1 expires, l2 acquires with f2 > f1.
		clk.Advance(31 * time.Second)
		l2, err := locker.Acquire(ctx, "job:1", 30*time.Second)
		if err != nil {
			t.Fatalf("Acquire 2 after TTL: %v", err)
		}
		f2 := l2.FencingToken()
		if f2 <= f1 {
			t.Fatalf("fencing token not monotonic: f1=%d f2=%d", f1, f2)
		}
		if err := writeDownstream(f2); err != nil {
			t.Fatalf("downstream write f2: %v", err)
		}
		// Stale holder l1's fencing token is rejected downstream!
		if err := writeDownstream(f1); err == nil {
			t.Fatal("expected stale fencing token f1 to be rejected downstream")
		}
		_ = l2.Release(ctx)
	})

	t.Run("negative-expired-lease-cannot-renew-or-release", func(t *testing.T) {
		l, _ := locker.Acquire(ctx, "job:exp", 10*time.Second)
		clk.Advance(15 * time.Second)
		if err := l.Renew(ctx, 10*time.Second); !errors.Is(err, lock.ErrLeaseLost) {
			t.Fatalf("expired Renew err = %v, want ErrLeaseLost", err)
		}
		if err := l.Release(ctx); !errors.Is(err, lock.ErrLeaseLost) {
			t.Fatalf("expired Release err = %v, want ErrLeaseLost", err)
		}
	})

	t.Run("boundary-renew-before-expiry-extends-ttl-and-keeps-fencing-token", func(t *testing.T) {
		l, _ := locker.Acquire(ctx, "job:renew", 20*time.Second)
		origFence := l.FencingToken()
		clk.Advance(15 * time.Second)
		if err := l.Renew(ctx, 20*time.Second); err != nil {
			t.Fatalf("Renew before expiry failed: %v", err)
		}
		if l.FencingToken() != origFence {
			t.Fatalf("Renew changed fencing token: %d -> %d", origFence, l.FencingToken())
		}
		clk.Advance(10 * time.Second)
		if _, err := locker.Acquire(ctx, "job:renew", 20*time.Second); !errors.Is(err, lock.ErrNotAcquired) {
			t.Fatalf("expected lock still held after Renew, got %v", err)
		}
		_ = l.Release(ctx)
	})
}

func TestUC_LCK_05_PostgresAdvisoryLockMutualExclusionAndPrefixIsolation(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		l1, err := pglock.New(env.AppDB, pglock.WithKeyPrefix("appA"), pglock.WithClock(clk))
		if err != nil {
			t.Fatalf("pglock.New(appA): %v", err)
		}
		l2, err := pglock.New(env.AppDB, pglock.WithKeyPrefix("appB"), pglock.WithClock(clk))
		if err != nil {
			t.Fatalf("pglock.New(appB): %v", err)
		}
		ctx := context.Background()

		t.Run("happy-same-prefix-excludes-across-connections-different-prefix-isolated", func(t *testing.T) {
			leaseA, err := l1.Acquire(ctx, "cron:tick", time.Minute)
			if err != nil {
				t.Fatalf("Acquire appA: %v", err)
			}
			// Second acquire on same prefix fails.
			if _, err := l1.Acquire(ctx, "cron:tick", time.Minute); !errors.Is(err, lock.ErrNotAcquired) {
				t.Fatalf("second Acquire appA err = %v, want ErrNotAcquired", err)
			}
			// Different prefix succeeds independently!
			leaseB, err := l2.Acquire(ctx, "cron:tick", time.Minute)
			if err != nil {
				t.Fatalf("Acquire appB: %v", err)
			}
			_ = leaseB.Release(ctx)
			_ = leaseA.Release(ctx)
		})

		t.Run("negative-invalid-key-rejected", func(t *testing.T) {
			if _, err := l1.Acquire(ctx, " bad ", time.Minute); !errors.Is(err, lock.ErrInvalid) {
				t.Fatalf("invalid key err = %v, want ErrInvalid", err)
			}
		})

		t.Run("boundary-advisory-key-prefix-deterministic-and-distinct", func(t *testing.T) {
			if pglock.AdvisoryKey("appA", "k") == pglock.AdvisoryKey("appB", "k") {
				t.Fatal("AdvisoryKey collided across prefixes")
			}
		})
	})
}

type failRenewLease struct {
	token   string
	fence   uint64
	calls   atomic.Int64
	failAt  int64
	err     error
	renewed chan int64
}

func (l *failRenewLease) Key() string                   { return "auto-key" }
func (l *failRenewLease) Token() string                 { return l.token }
func (l *failRenewLease) FencingToken() uint64          { return l.fence }
func (l *failRenewLease) ExpiresAt() time.Time          { return time.Time{} }
func (l *failRenewLease) Release(context.Context) error { return nil }
func (l *failRenewLease) Renew(context.Context, time.Duration) error {
	n := l.calls.Add(1)
	if l.renewed != nil {
		select {
		case l.renewed <- n:
		default:
		}
	}
	if n >= l.failAt {
		return l.err
	}
	return nil
}

func TestUC_LCK_03_AutoRenewExtendsLeaseAndNotifiesLostChannelOnError(t *testing.T) {
	t.Run("happy-auto-renew-keeps-memory-lease-alive-past-initial-ttl", func(t *testing.T) {
		clk := ucharness.NewSentinelClock()
		locker := lock.NewMemory(lock.WithClock(clk))
		lease, err := locker.Acquire(context.Background(), "renew:job", 60*time.Second)
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}
		stop, lost := lock.StartAutoRenew(context.Background(), lease, 60*time.Second, 15*time.Second, lock.WithRenewClock(clk))
		if err := clk.WaitForWaiters(t.Context(), 1); err != nil {
			t.Fatalf("WaitForWaiters: %v", err)
		}
		prevExp := lease.ExpiresAt()
		for i := 0; i < 5; i++ {
			clk.Advance(15 * time.Second)
			for !lease.ExpiresAt().After(prevExp) {
				select {
				case err := <-lost:
					t.Fatalf("unexpected lost error while renewing: %v", err)
				case <-t.Context().Done():
					t.Fatalf("timed out waiting for auto-renew #%d", i+1)
				default:
					runtime.Gosched()
				}
			}
			prevExp = lease.ExpiresAt()
		}
		// Another caller still cannot acquire while AutoRenew holds it (now past initial 60s TTL).
		if _, err := locker.Acquire(context.Background(), "renew:job", 60*time.Second); !errors.Is(err, lock.ErrNotAcquired) {
			t.Fatalf("competing Acquire err = %v, want ErrNotAcquired", err)
		}
		stop()
		for err := range lost {
			if err != nil {
				t.Fatalf("unexpected lost error on stop: %v", err)
			}
		}
		_ = lease.Release(context.Background())
	})

	t.Run("negative-renew-failure-delivers-error-on-lost-channel", func(t *testing.T) {
		clk := ucharness.NewSentinelClock()
		errLost := errors.New("lease-expired")
		fl := &failRenewLease{token: "t1", fence: 1, failAt: 2, err: errLost, renewed: make(chan int64, 4)}
		stop, lost := lock.StartAutoRenew(context.Background(), fl, 50*time.Second, 10*time.Second, lock.WithRenewClock(clk))
		defer stop()
		if err := clk.WaitForWaiters(t.Context(), 1); err != nil {
			t.Fatalf("WaitForWaiters: %v", err)
		}
		clk.Advance(10 * time.Second)
		select {
		case <-fl.renewed:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for first renewal")
		}
		clk.Advance(10 * time.Second)
		select {
		case got := <-lost:
			if !errors.Is(got, errLost) {
				t.Fatalf("lost err = %v, want errLost", got)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for lost channel notification")
		}
	})

	t.Run("boundary-stop-cancels-renew-loop-cleanly", func(t *testing.T) {
		clk := ucharness.NewSentinelClock()
		fl := &failRenewLease{token: "t2", fence: 2, failAt: 1000, err: errors.New("unused")}
		stop, lost := lock.StartAutoRenew(context.Background(), fl, 50*time.Second, 10*time.Second, lock.WithRenewClock(clk))
		if err := clk.WaitForWaiters(t.Context(), 1); err != nil {
			t.Fatalf("WaitForWaiters: %v", err)
		}
		stop()
		for range lost {
		}
		before := fl.calls.Load()
		clk.Advance(100 * time.Second)
		if fl.calls.Load() != before {
			t.Fatalf("renew continued after stop: %d -> %d", before, fl.calls.Load())
		}
	})
}

func TestUC_LCK_04_AcquireWaitBoundedByContextDeadline(t *testing.T) {
	clk := ucharness.NewSentinelClock()
	locker := lock.NewMemory(lock.WithClock(clk))

	t.Run("negative-held-lock-times-out-at-ctx-deadline", func(t *testing.T) {
		held, err := locker.Acquire(context.Background(), "wait:key", 5*time.Minute)
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}
		defer func() { _ = held.Release(context.Background()) }()

		wctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if _, err := lock.AcquireWait(wctx, locker, "wait:key", time.Minute,
			lock.WithRetryInterval(5*time.Second),
			lock.WithMaxRetryInterval(10*time.Second),
			lock.WithWaitClock(clk),
		); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("AcquireWait timeout err = %v, want DeadlineExceeded", err)
		}
	})

	t.Run("happy-acquires-once-holder-releases-before-deadline", func(t *testing.T) {
		held, err := locker.Acquire(context.Background(), "wait:rel", 5*time.Minute)
		if err != nil {
			t.Fatalf("Acquire held: %v", err)
		}
		type waitRes struct {
			lease lock.Lease
			err   error
		}
		resCh := make(chan waitRes, 1)
		go func() {
			got, err := lock.AcquireWait(t.Context(), locker, "wait:rel", time.Minute,
				lock.WithRetryInterval(5*time.Second),
				lock.WithWaitClock(clk),
			)
			resCh <- waitRes{lease: got, err: err}
		}()
		if err := clk.WaitForWaiters(t.Context(), 1); err != nil {
			t.Fatalf("WaitForWaiters: %v", err)
		}
		if err := held.Release(context.Background()); err != nil {
			t.Fatalf("Release held: %v", err)
		}
		clk.Advance(5 * time.Second)
		res := <-resCh
		if res.err != nil {
			t.Fatalf("AcquireWait after release: %v", res.err)
		}
		_ = res.lease.Release(context.Background())
	})

	t.Run("boundary-invalid-key-fails-immediately-without-waiting", func(t *testing.T) {
		if _, err := lock.AcquireWait(t.Context(), locker, "", time.Minute, lock.WithWaitClock(clk)); !errors.Is(err, lock.ErrInvalid) {
			t.Fatalf("AcquireWait(empty key) err = %v, want ErrInvalid", err)
		}
	})
}
