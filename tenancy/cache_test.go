package tenancy_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

type spyAuthority struct {
	calls atomic.Int32
	rev   string
	err   error
}

func (s *spyAuthority) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	s.calls.Add(1)
	return s.rev, s.err
}

func TestCachedAuthorityMemoNegativeAndNoUnavailableCache(t *testing.T) {
	clk := clock.NewSentinelFake()
	store, _ := kcache.NewMemory(32, clk)
	inner := &spyAuthority{rev: "rev-1"}
	auth, err := tenancy.NewCachedAuthority(inner, store,
		tenancy.WithAuthorityCacheTTL(time.Minute),
		tenancy.WithAuthorityNegativeTTL(5*time.Second),
		tenancy.WithAuthorityClock(clk),
	)
	if err != nil {
		t.Fatal(err)
	}
	p := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// Per-request memo reduces repeated calls to 1 (even with Nop store).
	nopAuth, _ := tenancy.NewCachedAuthority(inner, kcache.Nop())
	reqCtx := kcache.WithRequestMemo(t.Context())
	for range 3 {
		rev, err := nopAuth.Check(reqCtx, p, "t1")
		if err != nil || rev != "rev-1" {
			t.Fatalf("Check: %q %v", rev, err)
		}
	}
	if inner.calls.Load() != 1 {
		t.Fatalf("expected 1 inner call with memo, got %d", inner.calls.Load())
	}
	// Detach clears memo.
	detached := uow.Detach(reqCtx)
	if _, err := nopAuth.Check(detached, p, "t1"); err != nil {
		t.Fatal(err)
	}
	if inner.calls.Load() != 2 {
		t.Fatalf("expected memo cleared after Detach, got %d calls", inner.calls.Load())
	}

	// Distributed positive cache + Invalidate.
	inner.calls.Store(0)
	if _, err := auth.Check(t.Context(), p, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Check(t.Context(), p, "t1"); err != nil {
		t.Fatal(err)
	}
	if inner.calls.Load() != 1 {
		t.Fatalf("expected distributed hit (1 call), got %d", inner.calls.Load())
	}
	if err := auth.Invalidate(t.Context(), "t1", p); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.Check(t.Context(), p, "t1"); err != nil {
		t.Fatal(err)
	}
	if inner.calls.Load() != 2 {
		t.Fatalf("expected reload after Invalidate, got %d", inner.calls.Load())
	}

	// Negative cache for ErrDenied.
	inner.calls.Store(0)
	inner.rev = ""
	inner.err = scope.ErrDenied
	p2 := scope.PrincipalRef{Kind: "user", ID: "bob"}
	if _, err := auth.Check(t.Context(), p2, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := auth.Check(t.Context(), p2, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if inner.calls.Load() != 1 {
		t.Fatalf("expected ErrDenied negatively cached, got %d calls", inner.calls.Load())
	}

	// ErrAuthorityUnavailable MUST NOT be cached.
	inner.calls.Store(0)
	inner.err = scope.ErrAuthorityUnavailable
	p3 := scope.PrincipalRef{Kind: "user", ID: "carol"}
	for range 2 {
		if _, err := auth.Check(t.Context(), p3, "t1"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
			t.Fatal(err)
		}
	}
	if inner.calls.Load() != 2 {
		t.Fatalf("ErrAuthorityUnavailable must never be cached, got %d calls", inner.calls.Load())
	}
}
