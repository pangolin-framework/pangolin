package jobs

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type fakeStore struct {
	claim                                      *Claim
	claimErr, finishErr, cancelErr, releaseErr error
	cancelled                                  bool
	released                                   bool
}

func (s *fakeStore) Claim(context.Context, string) (*Claim, error) { return s.claim, s.claimErr }
func (s *fakeStore) Finish(context.Context, Claim, bool, time.Duration, string) error {
	return s.finishErr
}
func (s *fakeStore) Cancelled(context.Context, Claim) (bool, error) { return s.cancelled, s.cancelErr }
func (s *fakeStore) Release(context.Context, Claim) error           { s.released = true; return s.releaseErr }
func workerPolicy() Policy {
	return Policy{Lease: time.Second, ExecutionTimeout: 100 * time.Millisecond, CleanupTimeout: 100 * time.Millisecond, PollInterval: time.Millisecond, RetryInitial: time.Millisecond, RetryMax: time.Second, MaxAttempts: 3, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour}
}
func TestWorkerFailures(t *testing.T) {
	valid := Job{ID: "j", Type: "test", Version: 1, Owner: scope.ScopeRef{TenantID: "t", Kind: "tenant", ID: "t"}, Actor: scope.PrincipalRef{ID: "user", Kind: "user"}, Payload: json.RawMessage(`{}`), DueAt: time.Now(), Deadline: time.Now().Add(time.Minute)}
	bind := func(ctx context.Context, j Job) (context.Context, error) {
		r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{ID: "worker", Kind: "service"}, j.Owner.TenantID, true
		})
		return r.Bind(ctx, j.Owner)
	}
	actor := func(context.Context, Job) error { return nil }
	for _, name := range []string{"empty", "claim-error", "bad-schema", "bind-error", "wrong-binding", "delegation", "cancelled", "cancel-error", "panic", "finish-error", "shutdown-release"} {
		t.Run(name, func(t *testing.T) {
			store := &fakeStore{claim: &Claim{Job: valid, Token: "token", Attempts: 1}}
			binder := bind
			check := actor
			handler := func(context.Context, Job) error { return nil }
			ctx := context.Background()
			switch name {
			case "empty":
				store.claim = nil
			case "claim-error":
				store.claimErr = ErrInvalid
			case "bad-schema":
				store.claim.Job.Version = 2
			case "bind-error":
				binder = func(context.Context, Job) (context.Context, error) { return nil, scope.ErrDenied }
			case "wrong-binding":
				binder = func(ctx context.Context, _ Job) (context.Context, error) { return ctx, nil }
			case "delegation":
				store.claim.Job.Delegated = true
				check = func(context.Context, Job) error { return scope.ErrDenied }
			case "cancelled":
				store.cancelled = true
			case "cancel-error":
				store.cancelErr = ErrLeaseLost
			case "panic":
				handler = func(context.Context, Job) error { panic("secret") }
			case "finish-error":
				store.finishErr = ErrLeaseLost
			case "shutdown-release":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				handler = func(context.Context, Job) error { cancel(); return nil }
			}
			registry, e := NewRegistry(32, Definition{Type: "test", Version: 1, Validate: func(json.RawMessage) error { return nil }, Handle: handler})
			if e != nil {
				t.Fatal(e)
			}
			w, e := NewWorker(store, registry, workerPolicy(), "w", binder, check, nil)
			if e != nil {
				t.Fatal(e)
			}
			ok, e := w.Process(ctx)
			if name == "empty" {
				if ok || e != nil {
					t.Fatal(ok, e)
				}
			} else if ok || e == nil {
				t.Fatal("failure accepted", ok, e)
			}
			if name == "shutdown-release" && !store.released {
				t.Fatal("lease not released")
			}
			if e = w.Quiesce(context.Background()); e != nil {
				t.Fatal(e)
			}
			w.Cancel()
			if e = w.Drain(context.Background()); e != nil {
				t.Fatal(e)
			}
			if _, e = w.Process(context.Background()); e == nil {
				t.Fatal("admitted after quiesce")
			}
		})
	}
	registry, _ := NewRegistry(32, Definition{Type: "test", Version: 1, Validate: func(json.RawMessage) error { return nil }, Handle: func(context.Context, Job) error { return nil }})
	if _, err := NewWorker(&fakeStore{}, registry, Policy{}, "w", bind, actor, nil); err == nil {
		t.Fatal("invalid worker")
	}
}

type observerFunc func(context.Context, string, time.Duration)

func (f observerFunc) Job(ctx context.Context, result string, d time.Duration) { f(ctx, result, d) }

type dynamicCancelStore struct {
	fakeStore
	isCancelled atomic.Bool
}

func (s *dynamicCancelStore) Cancelled(context.Context, Claim) (bool, error) {
	return s.isCancelled.Load(), s.cancelErr
}

func TestWorkerWithDeterministicClock(t *testing.T) {
	fake := clock.NewSentinelFake()
	bind := func(ctx context.Context, j Job) (context.Context, error) {
		r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{ID: "worker", Kind: "service"}, j.Owner.TenantID, true
		})
		return r.Bind(ctx, j.Owner)
	}
	actor := func(context.Context, Job) error { return nil }
	pol := workerPolicy()
	pol.PollInterval = 5 * time.Second
	pol.ExecutionTimeout = 30 * time.Second
	pol.Lease = 60 * time.Second

	// 1. Observer duration reflects virtual clock advance and short deadline branch.
	var mu sync.Mutex
	var gotResult string
	var gotDuration time.Duration
	obs := observerFunc(func(_ context.Context, res string, d time.Duration) {
		mu.Lock()
		gotResult = res
		gotDuration = d
		mu.Unlock()
	})
	store := &fakeStore{
		claim: &Claim{
			Job: Job{
				ID: "j-clk", Type: "test", Version: 1,
				Owner:    scope.ScopeRef{TenantID: "t", Kind: "tenant", ID: "t"},
				Actor:    scope.PrincipalRef{ID: "user", Kind: "user"},
				Payload:  json.RawMessage(`{}`),
				DueAt:    clock.SentinelTime,
				Deadline: clock.SentinelTime.Add(10 * time.Second), // < ExecutionTimeout
			},
			Token: "tok", Attempts: 1,
		},
	}
	reg, err := NewRegistry(64, Definition{
		Type: "test", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle: func(ctx context.Context, _ Job) error {
			fake.Advance(250 * time.Millisecond)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWorker(store, reg, pol, "w-clk", bind, actor, obs, WithWorkerClock(fake), WithWorkerClock(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := w.Process(context.Background())
	if err != nil || !ok {
		t.Fatalf("Process with fake clock: ok=%v err=%v", ok, err)
	}
	mu.Lock()
	if gotResult != "succeeded" || gotDuration != 250*time.Millisecond {
		t.Fatalf("observer got result=%q dur=%v, want succeeded 250ms", gotResult, gotDuration)
	}
	mu.Unlock()

	// 2. Deadline already passed relative to virtual clock triggers until <= 0 immediate timeout.
	pastJob := store.claim.Job
	pastJob.DueAt = clock.SentinelTime.Add(-2 * time.Minute)
	pastJob.Deadline = clock.SentinelTime.Add(-time.Minute)
	pastStore := &fakeStore{claim: &Claim{Job: pastJob, Token: "tok-past", Attempts: 1}}
	pastReg, _ := NewRegistry(64, Definition{
		Type: "test", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle: func(ctx context.Context, _ Job) error {
			<-ctx.Done()
			return ctx.Err()
		},
	})
	wPast, err := NewWorker(pastStore, pastReg, pol, "w-past", bind, actor, nil, WithWorkerClock(fake))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := wPast.Process(context.Background()); err == nil || ok {
		t.Fatalf("expected deadline exceeded on expired virtual deadline, got ok=%v err=%v", ok, err)
	}

	// 3. Cancel monitor ticker driven deterministically by fake.Advance(pol.PollInterval).
	cancelStore := &dynamicCancelStore{
		fakeStore: fakeStore{
			claim: &Claim{
				Job: Job{
					ID: "j-cancel", Type: "test", Version: 1,
					Owner:    scope.ScopeRef{TenantID: "t", Kind: "tenant", ID: "t"},
					Actor:    scope.PrincipalRef{ID: "user", Kind: "user"},
					Payload:  json.RawMessage(`{}`),
					DueAt:    fake.Now(),
					Deadline: fake.Now().Add(time.Minute),
				},
				Token: "tok-c", Attempts: 1,
			},
		},
	}
	entered := make(chan struct{})
	cancelReg, _ := NewRegistry(64, Definition{
		Type: "test", Version: 1,
		Validate: func(json.RawMessage) error { return nil },
		Handle: func(ctx context.Context, _ Job) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		},
	})
	wCancel, err := NewWorker(cancelStore, cancelReg, pol, "w-cancel", bind, actor, nil, WithWorkerClock(fake))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, e := wCancel.Process(context.Background())
		done <- e
	}()
	<-entered
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer waitCancel()
	if err := fake.WaitForWaiters(waitCtx, 1); err != nil {
		t.Fatalf("WaitForWaiters cancel ticker: %v", err)
	}
	cancelStore.isCancelled.Store(true)
	fake.Advance(pol.PollInterval)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancel error from virtual ticker")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for virtual cancel monitor")
	}
}

func TestWorkerInstallsRequestMemoBeforeBind(t *testing.T) {
	fake := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	store := &fakeStore{
		claim: &Claim{
			Job: Job{
				ID:       "j-memo",
				Type:     "test",
				Version:  1,
				Owner:    scope.ScopeRef{TenantID: "t", Kind: "tenant", ID: "t"},
				Actor:    scope.PrincipalRef{ID: "user", Kind: "user"},
				Payload:  json.RawMessage(`{}`),
				DueAt:    fake.Now(),
				Deadline: fake.Now().Add(time.Minute),
			},
			Token:    "tok-m",
			Attempts: 1,
		},
	}
	memoKey, err := kcache.NewKey("jobs", "t", "memo", "probe")
	if err != nil {
		t.Fatal(err)
	}
	var bindSawMemo, handleSawMemo bool
	reg, err := NewRegistry(16, Definition{
		Type:     "test",
		Version:  1,
		Validate: func(json.RawMessage) error { return nil },
		Handle: func(ctx context.Context, _ Job) error {
			val, ok := kcache.MemoGet[string](ctx, memoKey)
			handleSawMemo = ok && val == "from-bind"
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	bind := func(ctx context.Context, j Job) (context.Context, error) {
		kcache.MemoSet(ctx, memoKey, "from-bind")
		_, bindSawMemo = kcache.MemoGet[string](ctx, memoKey)
		r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{ID: "worker", Kind: "service"}, j.Owner.TenantID, true
		})
		return r.Bind(ctx, j.Owner)
	}
	w, err := NewWorker(store, reg, workerPolicy(), "w-memo", bind, func(context.Context, Job) error { return nil }, nil, WithWorkerClock(fake))
	if err != nil {
		t.Fatal(err)
	}
	ok, err := w.Process(context.Background())
	if err != nil || !ok {
		t.Fatalf("Process: ok=%v err=%v", ok, err)
	}
	if !bindSawMemo || !handleSawMemo {
		t.Fatalf("expected request memo installed before bind and visible in handler: bind=%v handle=%v", bindSawMemo, handleSawMemo)
	}
}
