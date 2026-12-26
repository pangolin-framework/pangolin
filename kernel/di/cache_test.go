package di_test

import (
	"context"
	"errors"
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

	// #4: Partial struct literal (&Options{MemoryCapacity: 500}) keeps default "pg" prefix,
	// whereas valid DefaultOptions() with explicit KeyPrefix: "" preserves empty prefix.
	regPartial, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := di.ProvideClock(regPartial, fakeClk); err != nil {
		t.Fatal(err)
	}
	partial := kcache.Options{MemoryCapacity: 500}
	if err := di.ProvideCache(regPartial, nil, &partial); err != nil {
		t.Fatal(err)
	}
	cPartial, err := regPartial.Seal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := cPartial.Close(t.Context()); cerr != nil {
			t.Errorf("close cPartial: %v", cerr)
		}
	}()
	sPartial, err := di.ResolveCache(t.Context(), cPartial)
	if err != nil {
		t.Fatal(err)
	}
	if err := sPartial.Set(t.Context(), k, []byte("prefixed"), time.Minute); err != nil {
		t.Fatal(err)
	}
	memPartial, ok := sPartial.(*kcache.Memory)
	if !ok {
		t.Fatalf("expected *kcache.Memory for partial options, got %T", sPartial)
	}
	if _, hit, gerr := memPartial.Get(t.Context(), k); gerr != nil || !hit {
		t.Fatalf("expected hit with default 'pg' prefix before clearing: hit=%v err=%v", hit, gerr)
	}
	memPartial.SetKeyPrefix("")
	if _, hit, gerr := memPartial.Get(t.Context(), k); gerr != nil || hit {
		t.Fatalf("partial Options{MemoryCapacity: 500} must preserve default 'pg' key prefix: hit=%v err=%v", hit, gerr)
	}

	regEmpty, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := di.ProvideClock(regEmpty, fakeClk); err != nil {
		t.Fatal(err)
	}
	emptyPref := kcache.DefaultOptions()
	emptyPref.DisableKeyPrefix = true
	emptyPref.KeyPrefix = ""
	if err := di.ProvideCache(regEmpty, nil, &emptyPref); err != nil {
		t.Fatal(err)
	}
	cEmpty, err := regEmpty.Seal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := cEmpty.Close(t.Context()); cerr != nil {
			t.Errorf("close cEmpty: %v", cerr)
		}
	}()
	sEmpty, err := di.ResolveCache(t.Context(), cEmpty)
	if err != nil {
		t.Fatal(err)
	}
	if err := sEmpty.Set(t.Context(), k, []byte("unprefixed"), time.Minute); err != nil {
		t.Fatal(err)
	}
	memEmpty := sEmpty.(*kcache.Memory)
	if err := memEmpty.SetKeyPrefix("pg"); err != nil {
		t.Fatal(err)
	}
	if _, hit, gerr := memEmpty.Get(t.Context(), k); gerr != nil || hit {
		t.Fatalf("DisableKeyPrefix=true with empty KeyPrefix must NOT force 'pg' prefix: hit=%v err=%v", hit, gerr)
	}

	// Round 4 #1: partial struct setting DefaultTTL+NegativeTTL+MemoryCapacity keeps "pg";
	// CacheOptionsProvider matches CacheProvider; negative values return ErrInvalid.
	regRichPartial, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := di.ProvideClock(regRichPartial, fakeClk); err != nil {
		t.Fatal(err)
	}
	richPartial := kcache.Options{DefaultTTL: 45 * time.Second, NegativeTTL: 10 * time.Second, MemoryCapacity: 500}
	if err := di.ProvideCacheOptions(regRichPartial, &richPartial); err != nil {
		t.Fatal(err)
	}
	if err := di.ProvideCache(regRichPartial, nil, &richPartial); err != nil {
		t.Fatal(err)
	}
	cRich, err := regRichPartial.Seal(t.Context())
	if err != nil {
		t.Fatalf("ProvideCacheOptions must normalize partial Options identically to ProvideCache: %v", err)
	}
	defer func() {
		if cerr := cRich.Close(t.Context()); cerr != nil {
			t.Errorf("close cRich: %v", cerr)
		}
	}()
	gotRichOpts, err := di.ResolveCacheOptions(t.Context(), cRich)
	if err != nil {
		t.Fatal(err)
	}
	if gotRichOpts.KeyPrefix != "pg" || gotRichOpts.DefaultTTL != 45*time.Second || gotRichOpts.NegativeTTL != 10*time.Second || gotRichOpts.MemoryCapacity != 500 || gotRichOpts.MinEpochTTL != 5*time.Minute {
		t.Fatalf("unexpected normalized rich partial options: %+v", gotRichOpts)
	}
	regNeg, err := di.NewRegistry(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := di.ProvideClock(regNeg, fakeClk); err != nil {
		t.Fatal(err)
	}
	negOpts := kcache.Options{DefaultTTL: -5 * time.Second}
	if err := di.ProvideCache(regNeg, nil, &negOpts); err != nil {
		t.Fatal(err)
	}
	if _, err := regNeg.Seal(t.Context()); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatalf("negative DefaultTTL must fail Seal with ErrInvalid, got %v", err)
	}
	_ = context.Background()
}
