package di_test

import (
	"context"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/di"
)

func TestCacheDIProvidersAndReplacement(t *testing.T) {
	// Default memory backed by container clock.
	reg, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fakeClk := clock.NewSentinelFake()
	if err := di.ProvideClock(reg, fakeClk); err != nil {
		t.Fatal(err)
	}
	opts := kcache.DefaultOptions()
	opts.MemoryCapacity = 32
	if err := di.ProvideCacheOptions(reg, &opts); err != nil {
		t.Fatal(err)
	}
	if err := di.ProvideCache(reg, nil, &opts); err != nil {
		t.Fatal(err)
	}
	c, err := reg.Seal(t.Context())
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	defer func() { _ = c.Close(t.Context()) }()

	store, err := di.ResolveCache(t.Context(), c)
	if err != nil {
		t.Fatalf("ResolveCache: %v", err)
	}
	if kcache.BackendOf(store) != "memory" {
		t.Fatalf("backend=%q, want memory", kcache.BackendOf(store))
	}
	k, _ := kcache.NewKey("ns", "t1", "k", "1")
	if err := store.Set(t.Context(), k, []byte("v"), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	fakeClk.Advance(6 * time.Second)
	if _, hit, _ := store.Get(t.Context(), k); hit {
		t.Fatal("default Memory cache did not use injected DI Clock")
	}
	gotOpts, err := di.ResolveCacheOptions(t.Context(), c)
	if err != nil || gotOpts.MemoryCapacity != 32 {
		t.Fatalf("ResolveCacheOptions: %+v %v", gotOpts, err)
	}

	// Standalone ProvideCache(reg, nil, nil) without CacheOptionsProvider works.
	reg2, _ := di.NewRegistry(time.Second)
	_ = di.ProvideClock(reg2, fakeClk)
	if err := di.ProvideCache(reg2, nil, nil); err != nil {
		t.Fatal(err)
	}
	custom, _ := kcache.NewMemory(8, fakeClk)
	if err := di.ReplaceCache(reg2, custom, nil, "explicit replace"); err != nil {
		t.Fatal(err)
	}
	_ = di.ProvideCacheOptions(reg2, nil)
	if err := di.ReplaceCacheOptions(reg2, &opts, "opts replace"); err != nil {
		t.Fatal(err)
	}
	c2, err := reg2.Seal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c2.Close(t.Context()) }()
	got2, err := di.ResolveCache(t.Context(), c2)
	if err != nil || got2 != custom {
		t.Fatalf("ReplaceCache failed: %v", err)
	}

	// Nil builder guards.
	if err := di.ProvideCache(nil, nil, nil); err == nil {
		t.Fatal("nil builder ProvideCache")
	}
	if err := di.ReplaceCache(nil, nil, nil, "r"); err == nil {
		t.Fatal("nil builder ReplaceCache")
	}
	if err := di.ProvideCacheOptions(nil, nil); err == nil {
		t.Fatal("nil builder ProvideCacheOptions")
	}
	if err := di.ReplaceCacheOptions(nil, nil, "r"); err == nil {
		t.Fatal("nil builder ReplaceCacheOptions")
	}
	_ = context.Background()
}
