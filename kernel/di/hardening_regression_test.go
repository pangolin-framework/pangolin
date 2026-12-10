package di

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSealCleanupSucceedsWhenCallerContextExpired(t *testing.T) {
	t.Run("error after caller deadline still cleans prior singletons", func(t *testing.T) {
		r, err := NewRegistry(500 * time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		var cleaned atomic.Bool
		kA := NewKey[*int]("a-singleton")
		kZ := NewKey[*int]("z-expiring")
		if err := r.Provide(Provider{kA, Singleton, nil, func(context.Context, Resolver) (any, Cleanup, error) {
			v := 1
			return &v, func(cctx context.Context) error {
				if cctx.Err() != nil {
					return cctx.Err()
				}
				if dl, ok := cctx.Deadline(); !ok || time.Until(dl) <= 0 {
					return errors.New("expected fresh positive cleanup deadline")
				}
				cleaned.Store(true)
				return nil
			}, nil
		}}); err != nil {
			t.Fatal(err)
		}
		if err := r.Provide(Provider{kZ, Singleton, nil, func(ctx context.Context, _ Resolver) (any, Cleanup, error) {
			<-ctx.Done()
			return nil, nil, ctx.Err()
		}}); err != nil {
			t.Fatal(err)
		}
		sealCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err = r.Seal(sealCtx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
		if !cleaned.Load() {
			t.Fatal("singleton A cleanup did not complete because Close inherited expired Seal context")
		}
	})

	t.Run("panic after caller deadline still cleans prior singletons before re-panicking", func(t *testing.T) {
		r, err := NewRegistry(500 * time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		var cleaned atomic.Bool
		kA := NewKey[*int]("a-singleton")
		kZ := NewKey[*int]("z-panicking")
		if err := r.Provide(Provider{kA, Singleton, nil, func(context.Context, Resolver) (any, Cleanup, error) {
			v := 1
			return &v, func(cctx context.Context) error {
				if cctx.Err() != nil {
					return cctx.Err()
				}
				cleaned.Store(true)
				return nil
			}, nil
		}}); err != nil {
			t.Fatal(err)
		}
		if err := r.Provide(Provider{kZ, Singleton, nil, func(ctx context.Context, _ Resolver) (any, Cleanup, error) {
			<-ctx.Done()
			panic("seal-panic-after-deadline")
		}}); err != nil {
			t.Fatal(err)
		}
		sealCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		defer cancel()
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_, _ = r.Seal(sealCtx)
		}()
		if recovered != "seal-panic-after-deadline" {
			t.Fatalf("recovered = %v, want seal-panic-after-deadline", recovered)
		}
		if !cleaned.Load() {
			t.Fatal("singleton A cleanup did not complete on Seal panic with expired context")
		}
	})
}

func TestWaitCloseIgnoresExpiredOrCanceledDeadlineAndHonorsLiveDeadline(t *testing.T) {
	makeContainer := func(release <-chan struct{}) (Container, *atomic.Bool) {
		r, err := NewRegistry(500 * time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		var cleaned atomic.Bool
		k := NewKey[*int]("svc")
		if err := r.Provide(Provider{k, Singleton, nil, func(context.Context, Resolver) (any, Cleanup, error) {
			v := 1
			return &v, func(cctx context.Context) error {
				if cctx.Err() != nil {
					return cctx.Err()
				}
				if release != nil {
					<-release
				}
				cleaned.Store(true)
				return nil
			}, nil
		}}); err != nil {
			t.Fatal(err)
		}
		c, err := r.Seal(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return c, &cleaned
	}

	// 1. Already-expired deadline context must NOT abort waitClose prematurely.
	c1, cleaned1 := makeContainer(nil)
	expiredCtx, cancel1 := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel1()
	if err := c1.Close(expiredCtx); err != nil {
		t.Fatalf("Close(expiredCtx) = %v, want nil", err)
	}
	if !cleaned1.Load() {
		t.Fatal("Close(expiredCtx) returned before cleanup finished")
	}

	// 2. Canceled context with a future deadline must NOT copy deadline and must complete cleanly.
	c2, cleaned2 := makeContainer(nil)
	canceledCtx, cancel2 := context.WithTimeout(context.Background(), 5*time.Millisecond)
	cancel2()
	if err := c2.Close(canceledCtx); err != nil {
		t.Fatalf("Close(canceledCtx) = %v, want nil", err)
	}
	if !cleaned2.Load() {
		t.Fatal("Close(canceledCtx) returned before cleanup finished")
	}

	// 3. Live context with shorter remaining deadline MUST bound waitClose.
	blockCleanup := make(chan struct{})
	c3, _ := makeContainer(blockCleanup)
	liveShort, cancel3 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel3()
	if err := c3.Close(liveShort); !errors.Is(err, context.DeadlineExceeded) {
		close(blockCleanup)
		t.Fatalf("Close(liveShort) = %v, want DeadlineExceeded", err)
	}
	close(blockCleanup)
	// Subsequent Close with background context waits for completion cleanly.
	if err := c3.Close(context.Background()); err != nil {
		t.Fatalf("follow-up Close = %v", err)
	}
}

func TestDICloseConcurrencyWithExpiredContexts(t *testing.T) {
	r, err := NewRegistry(500 * time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	k := NewKey[*int]("conc")
	if err := r.Provide(Provider{k, Singleton, nil, func(context.Context, Resolver) (any, Cleanup, error) {
		v := 1
		return &v, func(cctx context.Context) error {
			if cctx.Err() != nil {
				return cctx.Err()
			}
			calls.Add(1)
			return nil
		}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	c, err := r.Seal(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	expired, cancelExp := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExp()
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()

	var wg sync.WaitGroup
	ctxs := []context.Context{expired, canceled, context.Background(), nil}
	for i := 0; i < 16; i++ {
		ctx := ctxs[i%len(ctxs)]
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Close(ctx); err != nil {
				t.Errorf("concurrent Close(%v) = %v", ctx, err)
			}
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("cleanup calls = %d, want 1", got)
	}
}

func TestSingletonConstructionDecoupledFromRequestScope(t *testing.T) {
	type reqCtxKey struct{}
	started := make(chan struct{})
	release := make(chan struct{})
	var cleaned atomic.Int32
	var leakedReqVal atomic.Value
	k := NewKey[*int]("lazy-singleton")
	id, err := identity(k)
	if err != nil {
		t.Fatal(err)
	}

	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	c := &container{
		providers: map[tokenID]Provider{
			id: {
				Key:      k,
				Lifetime: Singleton,
				Factory: func(fctx context.Context, _ Resolver) (any, Cleanup, error) {
					if v := fctx.Value(reqCtxKey{}); v != nil {
						leakedReqVal.Store(v)
					}
					close(started)
					<-release
					if fctx.Err() != nil {
						return nil, nil, fctx.Err()
					}
					v := 42
					return &v, func(context.Context) error {
						cleaned.Add(1)
						return nil
					}, nil
				},
			},
		},
		singletons:       map[tokenID]any{},
		singletonFlights: map[tokenID]*flight{},
		scopes:           map[*operation]bool{},
		lifeCtx:          lifeCtx,
		lifeCancel:       lifeCancel,
		activeZero:       closedSignal(),
		closeDone:        make(chan struct{}),
		timeout:          500 * time.Millisecond,
	}

	reqCtx, reqCancel := context.WithCancel(context.WithValue(context.Background(), reqCtxKey{}, "request-secret"))
	sc, err := c.OpenScope(reqCtx)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var got any
	var resolveErr error
	go func() {
		defer close(done)
		got, resolveErr = sc.Resolve(reqCtx, k)
	}()

	<-started
	reqCancel()
	closeDone := make(chan error, 1)
	go func() { closeDone <- sc.Close(context.Background()) }()
	op := sc.(*operation)
	for {
		c.mu.Lock()
		isClosed := op.closed
		c.mu.Unlock()
		if isClosed {
			break
		}
		runtime.Gosched()
	}
	close(release)
	<-done
	if resolveErr != nil {
		t.Fatalf("singleton construction should survive request scope cancellation/close, got %v", resolveErr)
	}
	if leaked := leakedReqVal.Load(); leaked != nil {
		t.Fatalf("singleton factory must not observe request context values, got %v", leaked)
	}
	if ptr, ok := got.(*int); !ok || *ptr != 42 {
		t.Fatalf("unexpected singleton value: %#v", got)
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("scope Close failed: %v", err)
	}
	if cleaned.Load() != 0 {
		t.Fatalf("singleton cleanup must not run on request scope close, got %d", cleaned.Load())
	}
	// Subsequent caller obtains the cached singleton.
	got2, err := c.Resolve(context.Background(), k)
	if err != nil || got2 != got {
		t.Fatalf("expected cached singleton, got (%#v, %v)", got2, err)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatalf("container Close failed: %v", err)
	}
	if cleaned.Load() != 1 {
		t.Fatalf("singleton cleanup must run once on container close, got %d", cleaned.Load())
	}
}
