package authcache

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
)

type offline struct{ deleteUnavailable }

func (offline) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return errors.New("offline")
}

type deleteUnavailable struct{ kcache.Store }

func (deleteUnavailable) DeleteMany(context.Context, ...kcache.Key) error {
	return errors.New("delete unavailable")
}

func TestAuthCacheGuardRotationAndBypass(t *testing.T) {
	ctx := t.Context()
	mem, err := kcache.NewMemory(32, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	key, err := kcache.NewKey("auth", "tenant", "epoch", "a")
	if err != nil {
		t.Fatal(err)
	}
	var guard Guard
	if err := mem.Set(ctx, key, []byte("old"), time.Minute); err != nil {
		t.Fatal(err)
	}
	guard.Invalidate(ctx, deleteUnavailable{mem}, time.Minute, key)
	if raw, hit, err := mem.Get(ctx, key); err != nil || !hit || string(raw) == "old" || len(raw) == 0 || guard.Bypass() {
		t.Fatalf("epoch rotation: hit=%t err=%v bypass=%t", hit, err, guard.Bypass())
	}
	guard.Invalidate(ctx, mem, time.Minute, key)
	if _, hit, err := mem.Get(ctx, key); err != nil || hit || guard.Bypass() {
		t.Fatal("epoch deletion failed")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { guard.Invalidate(ctx, mem, time.Minute, key); _ = guard.Bypass() })
	}
	guard.Invalidate(ctx, offline{deleteUnavailable{mem}}, time.Minute, key)
	wg.Wait()
	if !guard.Bypass() {
		t.Fatal("reads should bypass failed cache")
	}
}

func TestAuthCacheGuardInvalidateNoOps(t *testing.T) {
	ctx := t.Context()
	mem, err := kcache.NewMemory(8, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	k, err := kcache.NewKey("t", "t1", "k", "1")
	if err != nil {
		t.Fatal(err)
	}
	var g1, g2, g3 Guard
	g1.Invalidate(ctx, nil, time.Minute, k)
	g2.Invalidate(ctx, kcache.Nop(), time.Minute, k)
	g3.Invalidate(ctx, mem, time.Minute)
	if g1.Bypass() || g2.Bypass() || g3.Bypass() {
		t.Fatal("nil/nop/empty AuthCacheGuard.Invalidate must not set Bypass")
	}
}

func TestAuthCacheGuardSelfHealingAndCap(t *testing.T) {
	ctx := t.Context()
	mem, err := kcache.NewMemory(32, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	k1, err := kcache.NewKey("auth", "tenant", "epoch", "1")
	if err != nil {
		t.Fatal(err)
	}
	k2, err := kcache.NewKey("auth", "tenant", "epoch", "2")
	if err != nil {
		t.Fatal(err)
	}
	k3, err := kcache.NewKey("auth", "tenant", "epoch", "3")
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.Set(ctx, k1, []byte("stale"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := mem.Set(ctx, k2, []byte("stale"), time.Minute); err != nil {
		t.Fatal(err)
	}

	var guard Guard
	guard.Invalidate(ctx, offline{deleteUnavailable{mem}}, time.Minute, k1, k2)
	if !guard.Bypass() {
		t.Fatal("expected bypass after failed invalidation")
	}
	if !guard.BypassOrRecover(ctx, offline{deleteUnavailable{mem}}) || !guard.Bypass() {
		t.Fatal("must remain bypassed while cache stays offline")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if !guard.BypassOrRecover(canceled, mem) || !guard.Bypass() {
		t.Fatal("canceled ctx must not clear pending keys")
	}
	if !guard.BypassOrRecover(ctx, nil) || !guard.BypassOrRecover(ctx, kcache.Nop()) {
		t.Fatal("nil/nop store must not clear pending keys")
	}
	if guard.BypassOrRecover(ctx, deleteUnavailable{mem}) || guard.Bypass() {
		t.Fatal("expected recovery via fallback Set epoch rotation")
	}
	for _, k := range []kcache.Key{k1, k2} {
		raw, hit, err := mem.Get(ctx, k)
		if err != nil || !hit || string(raw) == "stale" || len(raw) == 0 {
			t.Fatalf("key %v not rotated on recovery: hit=%t raw=%q err=%v", k, hit, raw, err)
		}
	}

	// Second failure recovers via healthy DeleteMany.
	if err := mem.Set(ctx, k1, []byte("stale2"), time.Minute); err != nil {
		t.Fatal(err)
	}
	guard.Invalidate(ctx, offline{deleteUnavailable{mem}}, time.Minute, k1)
	if !guard.Bypass() {
		t.Fatal("expected bypass on second failure")
	}
	if guard.BypassOrRecover(ctx, mem) || guard.Bypass() {
		t.Fatal("expected recovery via DeleteMany")
	}
	if _, hit, err := mem.Get(ctx, k1); err != nil || hit {
		t.Fatalf("expected k1 deleted on recovery: hit=%t err=%v", hit, err)
	}

	// Overflowing maxPending permanently bypasses the cache.
	capped := Guard{maxPending: 2}
	capped.Invalidate(ctx, offline{deleteUnavailable{mem}}, time.Minute, k1, k2)
	capped.Invalidate(ctx, offline{deleteUnavailable{mem}}, 2*time.Minute, k1)
	capped.Invalidate(ctx, offline{deleteUnavailable{mem}}, time.Minute, k3)
	capped.Invalidate(ctx, offline{deleteUnavailable{mem}}, time.Minute, k1)
	if !capped.BypassOrRecover(ctx, mem) || !capped.Bypass() {
		t.Fatal("guard exceeding maxPending must stay permanently bypassed")
	}

	// Healthy guard fast path and unsafe-with-empty-pending defensive recovery.
	var emptyUnsafe Guard
	if emptyUnsafe.BypassOrRecover(ctx, mem) {
		t.Fatal("healthy guard must return false")
	}
	emptyUnsafe.unsafe.Store(true)
	if emptyUnsafe.BypassOrRecover(ctx, mem) || emptyUnsafe.Bypass() {
		t.Fatal("unsafe guard with empty pending map should clear bypass")
	}
}
