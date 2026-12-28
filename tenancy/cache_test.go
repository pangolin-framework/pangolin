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

type barrierAuthority struct {
	entered chan struct{}
	release chan struct{}
	first   atomic.Bool
	rev     atomic.Value
}

func (b *barrierAuthority) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	if b.first.CompareAndSwap(false, true) {
		close(b.entered)
		<-b.release
		return "rev-stale", nil
	}
	v, _ := b.rev.Load().(string)
	return v, nil
}

func TestCachedAuthoritySlowReaderBarrier(t *testing.T) {
	clk := clock.NewSentinelFake()
	store, err := kcache.NewMemory(32, clk)
	if err != nil {
		t.Fatal(err)
	}
	ba := &barrierAuthority{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	ba.rev.Store("rev-fresh")
	auth, err := tenancy.NewCachedAuthority(ba, store, tenancy.WithAuthorityClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	p := scope.PrincipalRef{Kind: "user", ID: "alice"}

	done := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		rev, cerr := auth.Check(t.Context(), p, "t1")
		done <- rev
		errCh <- cerr
	}()

	<-ba.entered
	// Concurrent revocation deletes memver while the slow reader is still in DB.
	if err := tenancy.InvalidateTenantMembership(t.Context(), store, "t1", p); err != nil {
		t.Fatal(err)
	}
	close(ba.release)

	gotRev := <-done
	if err := <-errCh; err != nil {
		t.Fatalf("slow reader returned unexpected error: %v", err)
	}
	if gotRev != "rev-stale" {
		t.Fatalf("unexpected first read result: %q", gotRev)
	}
	// Next read MUST NOT see "rev-stale" under the new version stamp.
	nextRev, err := auth.Check(t.Context(), p, "t1")
	if err != nil {
		t.Fatalf("follow-up Check failed: %v", err)
	}
	if nextRev != "rev-fresh" {
		t.Fatalf("slow reader poisoned cache with %q, want rev-fresh", nextRev)
	}
}

type memRevTestRes struct{}
type memRevTestTx struct{}

func (memRevTestRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, memRevTestTx{}, nil
}
func (memRevTestTx) Commit(context.Context) error   { return nil }
func (memRevTestTx) Rollback(context.Context) error { return nil }

func TestCachedAuthorityReadWriteAdmitBypassesRequestMemo(t *testing.T) {
	clk := clock.NewSentinelFake()
	var revoked atomic.Bool
	inner := &dynamicTenancyAuth{fn: func() (string, error) {
		if revoked.Load() {
			return "", scope.ErrDenied
		}
		return "rev-1", nil
	}}
	auth, err := tenancy.NewCachedAuthority(inner, kcache.Nop(), tenancy.WithAuthorityClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	tr, err := tenancy.NewResolver(idFn, auth)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority:  auth,
		Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(memRevTestRes{}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	reqCtx := kcache.WithRequestMemo(t.Context())
	tCtx, err := tr.Resolve(reqCtx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	bound, err := reg.Bind(tCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	revoked.Store(true)
	err = mgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error {
		t.Fatal("ReadWrite callback must NOT run after concurrent revocation")
		return nil
	})
	if !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ReadWrite Admit to bypass RequestMemo and return ErrDenied, got %v", err)
	}
	if _, err := tenancy.NewCachedAuthority(inner, kcache.Nop(), tenancy.WithAuthorityEpochTTL(0)); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("zero WithAuthorityEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := tenancy.NewCachedAuthority(inner, kcache.Nop(), tenancy.WithAuthorityEpochTTL(10*time.Minute)); err != nil {
		t.Fatalf("positive WithAuthorityEpochTTL failed: %v", err)
	}
}

type dynamicTenancyAuth struct{ fn func() (string, error) }

func (d *dynamicTenancyAuth) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	return d.fn()
}

func TestCachedAuthorityDefaultHostTenantID(t *testing.T) {
	clk := clock.NewSentinelFake()
	store, err := kcache.NewMemory(32, clk)
	if err != nil {
		t.Fatal(err)
	}
	inner := &spyAuthority{rev: "rev-host"}
	auth, err := tenancy.NewCachedAuthority(inner, store, tenancy.WithAuthorityClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	rev, err := auth.Check(t.Context(), alice, tenancy.DefaultHostTenantID)
	if err != nil || rev != "rev-host" {
		t.Fatalf("first Check(host) = (%q, %v)", rev, err)
	}
	rev, err = auth.Check(t.Context(), alice, tenancy.DefaultHostTenantID)
	if err != nil || rev != "rev-host" || inner.calls.Load() != 1 {
		t.Fatalf("cached Check(host) = (%q, %v, calls=%d)", rev, err, inner.calls.Load())
	}
	if err := tenancy.InvalidateTenantMembership(t.Context(), store, tenancy.DefaultHostTenantID, alice); err != nil {
		t.Fatalf("InvalidateTenantMembership(host): %v", err)
	}
	rev, err = auth.Check(t.Context(), alice, tenancy.DefaultHostTenantID)
	if err != nil || rev != "rev-host" || inner.calls.Load() != 2 {
		t.Fatalf("post-invalidate Check(host) = (%q, %v, calls=%d)", rev, err, inner.calls.Load())
	}
}
