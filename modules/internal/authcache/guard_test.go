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
