package external

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSingleflightBarrierLeaderCancelIsolation(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "sf-barrier"}
	entered := make(chan struct{})
	release := make(chan struct{})
	var joined atomic.Int64
	allJoined := make(chan struct{})
	var calls atomic.Int64

	prov, err := NewProvider(ProviderConfig{
		Kind:     "git.repo",
		Identity: func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "t1", true },
		Clock:    clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (ExternalSnapshot, error) {
			if calls.Add(1) == 1 {
				close(entered)
				<-release
			}
			return ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"reader"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	const waiters = 15
	prov.flights.onShare = func() {
		if joined.Add(1) == waiters {
			close(allJoined)
		}
	}

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	leaderErrCh := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := prov.Resolve(leaderCtx, alice, repo)
		leaderErrCh <- err
	}()
	<-entered

	waiterErrs := make([]error, waiters)
	for i := range waiterErrs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := prov.Resolve(context.Background(), alice, repo)
			waiterErrs[idx] = err
		}(i)
	}
	<-allJoined
	cancelLeader()
	if err := <-leaderErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader error = %v, want Canceled", err)
	}
	close(release)
	wg.Wait()
	for i, werr := range waiterErrs {
		if werr != nil {
			t.Fatalf("waiter %d poisoned by leader cancel: %v", i, werr)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected singleflight 1 upstream call, got %d", calls.Load())
	}

	// Panic recovery inside flight broadcasts error cleanly without deadlock.
	panicProv, err := NewProvider(ProviderConfig{
		Kind:     "git.repo",
		Identity: func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "t1", true },
		Clock:    clk,
		FetchAuthority: func(context.Context, scope.PrincipalRef, scope.ScopeRef) (ExternalSnapshot, error) {
			panic("boom")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := panicProv.Resolve(context.Background(), alice, repo); err == nil {
		t.Fatal("expected error on panicked fetch")
	}
	_ = time.Second
}
