package i18n_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/i18n"
)

type spyOverrideStore struct {
	ver       atomic.Int64
	verReads  atomic.Int32
	tzReads   atomic.Int32
	overrides []i18n.Override
	tz        map[string]string
}

func (s *spyOverrideStore) Version(context.Context) (int64, error) {
	s.verReads.Add(1)
	return s.ver.Load(), nil
}
func (s *spyOverrideStore) ListOverrides(context.Context, string) ([]i18n.Override, error) {
	return s.overrides, nil
}
func (s *spyOverrideStore) SetOverride(_ context.Context, o i18n.Override) error {
	s.overrides = append(s.overrides, o)
	s.ver.Add(1)
	return nil
}
func (s *spyOverrideStore) DeleteOverride(context.Context, string, string, string, string) error {
	s.overrides = nil
	s.ver.Add(1)
	return nil
}
func (s *spyOverrideStore) GetTenantTimezone(_ context.Context, tid string) (string, bool, error) {
	s.tzReads.Add(1)
	v, ok := s.tz[tid]
	return v, ok, nil
}
func (s *spyOverrideStore) SetTenantTimezone(_ context.Context, tid, tz string) error {
	if s.tz == nil {
		s.tz = map[string]string{}
	}
	s.tz[tid] = tz
	s.ver.Add(1)
	return nil
}

func TestI18nWithCacheEliminatesPerRequestVersionQuery(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	dist, _ := kcache.NewMemory(32, clk)
	spy := &spyOverrideStore{tz: map[string]string{"t1": "Asia/Taipei"}}
	wrapped, err := i18n.NewCachedOverrideStore(spy, dist, i18n.WithOverrideCacheTTL(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := i18n.NewManager(nil, "en", []string{"en"}, []i18n.Resource{{Name: "ui"}},
		i18n.WithOverrideStore(wrapped),
		i18n.WithCache(dist, time.Minute),
		i18n.WithClock(clk),
	)
	if err != nil {
		t.Fatal(err)
	}

	// First T() fetches Version once; subsequent calls hit cache (0 Version queries).
	_ = mgr.T(ctx, "ui", "hello")
	v0 := spy.verReads.Load()
	_ = mgr.T(ctx, "ui", "hello")
	_ = mgr.T(ctx, "ui", "hello")
	if spy.verReads.Load() != v0 {
		t.Fatalf("expected 0 extra Version queries, got %d->%d", v0, spy.verReads.Load())
	}

	// SetOverride invalidates cached version immediately.
	if err := wrapped.SetOverride(ctx, i18n.Override{Resource: "ui", Locale: "en", Key: "hello", Value: "hi-db"}); err != nil {
		t.Fatal(err)
	}
	if got := mgr.T(ctx, "ui", "hello"); got != "hi-db" {
		t.Fatalf("override not visible after SetOverride: %q", got)
	}
	// ResolveTenantTimezone + SetTenantTimezone invalidation.
	loc, err := mgr.ResolveTenantTimezone(ctx, "t1")
	if err != nil || loc.String() != "Asia/Taipei" {
		t.Fatalf("tz: %v %v", loc, err)
	}
	if err := wrapped.SetTenantTimezone(ctx, "t1", "UTC"); err != nil {
		t.Fatal(err)
	}
	loc2, err := mgr.ResolveTenantTimezone(ctx, "t1")
	if err != nil || loc2.String() != "UTC" {
		t.Fatalf("updated tz not visible: %v %v", loc2, err)
	}

	// Custom NegativeCacheTTL & EpochTTL options + NewManager must NOT swallow option errors.
	if _, err := i18n.NewCachedOverrideStore(spy, dist, i18n.WithOverrideCacheEpochTTL(0)); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatalf("zero WithOverrideCacheEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := i18n.NewCachedOverrideStore(spy, dist, i18n.WithOverrideNegativeCacheTTL(0)); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatalf("zero WithOverrideNegativeCacheTTL expected ErrInvalid, got %v", err)
	}
	if _, err := i18n.NewManager(nil, "en", []string{"en"}, []i18n.Resource{{Name: "ui"}},
		i18n.WithOverrideStore(spy),
		i18n.WithCache(dist, -time.Second),
	); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatalf("negative WithCache TTL must fail NewManager with ErrInvalid, got %v", err)
	}
	if _, err := i18n.NewManager(nil, "en", []string{"en"}, []i18n.Resource{{Name: "ui"}},
		i18n.WithOverrideStore(spy),
		i18n.WithCache(dist, time.Minute, i18n.WithOverrideCacheEpochTTL(0)),
	); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatalf("invalid WithCache option must NOT be swallowed by NewManager, got %v", err)
	}
	if _, err := i18n.NewManager(nil, "en", []string{"en"}, []i18n.Resource{{Name: "ui"}},
		i18n.WithOverrideStore(spy),
		i18n.WithCache(dist, time.Minute, nil),
	); !errors.Is(err, i18n.ErrInvalid) {
		t.Fatalf("nil WithCache option must fail NewManager with ErrInvalid, got %v", err)
	}
	wrappedCustom, err := i18n.NewCachedOverrideStore(spy, dist,
		i18n.WithOverrideCacheTTL(time.Minute),
		i18n.WithOverrideCacheEpochTTL(10*time.Minute),
		i18n.WithOverrideNegativeCacheTTL(2*time.Second),
	)
	if err != nil {
		t.Fatalf("custom NewCachedOverrideStore failed: %v", err)
	}
	if _, found, err := wrappedCustom.GetTenantTimezone(ctx, "missing-tenant"); err != nil || found {
		t.Fatalf("missing tenant tz failed: found=%v err=%v", found, err)
	}
	tzReads0 := spy.tzReads.Load()
	clk.Advance(time.Second)
	if _, found, err := wrappedCustom.GetTenantTimezone(ctx, "missing-tenant"); err != nil || found {
		t.Fatalf("missing tenant tz at 1s failed: found=%v err=%v", found, err)
	}
	if spy.tzReads.Load() != tzReads0 {
		t.Fatalf("expected negative cache hit at 1s: %d->%d", tzReads0, spy.tzReads.Load())
	}
	clk.Advance(2 * time.Second)
	if _, found, err := wrappedCustom.GetTenantTimezone(ctx, "missing-tenant"); err != nil || found {
		t.Fatalf("missing tenant tz at 3s failed: found=%v err=%v", found, err)
	}
	if spy.tzReads.Load() != tzReads0+1 {
		t.Fatalf("expected negative cache expiry after custom 2s TTL: %d->%d", tzReads0, spy.tzReads.Load())
	}
}
