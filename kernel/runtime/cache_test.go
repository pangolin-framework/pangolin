package runtime_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
)

type fakeDistCache struct{ *kcache.Memory }

func (fakeDistCache) Backend() string { return "redis" }

type cacheConsumerSvc struct{ store kcache.Store }

func newCacheConsumerSvc(store kcache.Store) *cacheConsumerSvc { return &cacheConsumerSvc{store: store} }

type rootCacheMod struct {
	got     kcache.Store
	replace kcache.Store
}

func (*rootCacheMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "cachemod", Version: "0.1.0"}
}

func (m *rootCacheMod) Configure(b module.RootBuilder) error {
	if m.replace != nil {
		if err := di.ReplaceCache(b, m.replace, nil, "distributed override"); err != nil {
			return err
		}
	}
	return module.AddSingleton(b.Services(), newCacheConsumerSvc)
}

func (m *rootCacheMod) Start(ctx context.Context, rt module.Runtime) error {
	svc, err := module.Resolve[*cacheConsumerSvc](ctx, rt.Services())
	if err != nil {
		return err
	}
	m.got = svc.store
	return nil
}

func TestRuntimeBuiltInCacheAndRequireDistributed(t *testing.T) {
	baseDefaults := map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
	}
	fakeClk := clock.NewSentinelFake()

	// 1. Default root host injects bounded Memory backed by DI Clock.
	mod := &rootCacheMod{}
	h, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
	}, []config.Source{{Name: "defaults", Values: baseDefaults}})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.StartRoot(t.Context(), h, mod); err != nil {
		t.Fatalf("StartRoot: %v", err)
	}
	if kcache.BackendOf(mod.got) != "memory" {
		t.Fatalf("backend=%q, want memory", kcache.BackendOf(mod.got))
	}
	k, _ := kcache.NewKey("rt", "t1", "k", "1")
	_ = mod.got.Set(t.Context(), k, []byte("ok"), 5*time.Second)
	fakeClk.Advance(6 * time.Second)
	if _, hit, _ := mod.got.Get(t.Context(), k); hit {
		t.Fatal("runtime built-in Memory did not use fakeClk")
	}
	_ = h.Stop(t.Context())

	// 2. cache.require_distributed=true rejects memory backend on startup.
	reqDefaults := map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
		"cache.require_distributed":  "true",
	}
	hFail, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
	}, []config.Source{{Name: "defaults", Values: reqDefaults}})
	if err != nil {
		t.Fatal(err)
	}
	err = runtime.StartRoot(t.Context(), hFail, &rootCacheMod{})
	if err == nil || !strings.Contains(err.Error(), "require_distributed") {
		t.Fatalf("expected require_distributed startup refusal, got %v", err)
	}

	// 3. cache.require_distributed=true rejects nop backend.
	hNop, _ := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
		Cache:          kcache.Nop(),
	}, []config.Source{{Name: "defaults", Values: reqDefaults}})
	if err := runtime.StartRoot(t.Context(), hNop, &rootCacheMod{}); err == nil || !strings.Contains(err.Error(), "require_distributed") {
		t.Fatalf("expected nop refused, got %v", err)
	}

	// 4. cache.require_distributed=true passes when module replaces with distributed backend.
	mem, _ := kcache.NewMemory(16, fakeClk)
	modDist := &rootCacheMod{replace: fakeDistCache{Memory: mem}}
	hOK, _ := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
		CacheOptions:   &kcache.Options{RequireDistributed: true, MemoryCapacity: 64},
	}, []config.Source{{Name: "defaults", Values: baseDefaults}})
	if err := runtime.StartRoot(t.Context(), hOK, modDist); err != nil {
		t.Fatalf("distributed replace should pass: %v", err)
	}
	if kcache.BackendOf(modDist.got) != "redis" {
		t.Fatalf("got backend=%q, want redis", kcache.BackendOf(modDist.got))
	}
	_ = hOK.Stop(t.Context())

	// 5. Legacy Host.Start also provides built-in cache and enforces require_distributed.
	legacyHost, _ := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
		Cache:          fakeDistCache{Memory: mem},
	}, []config.Source{{Name: "defaults", Values: reqDefaults}})
	if err := legacyHost.Start(t.Context(), []module.Module{{
		Name:    "legacy-cache",
		Version: "0.1.0",
		Start: func(ctx context.Context, rt module.Runtime) error {
			got, err := di.ResolveCache(ctx, rt.Services())
			if err != nil || kcache.BackendOf(got) != "redis" {
				t.Fatalf("legacy ResolveCache: %q %v", kcache.BackendOf(got), err)
			}
			return nil
		},
	}}); err != nil {
		t.Fatalf("legacy Start: %v", err)
	}
	_ = legacyHost.Stop(t.Context())

	// 6. Audited di.ReplaceCacheOptions overrides RequireDistributed=true to false,
	// and DisableKeyPrefix=true with empty KeyPrefix is preserved.
	overrideOpts := kcache.DefaultOptions()
	overrideOpts.RequireDistributed = false
	overrideOpts.DisableKeyPrefix = true
	overrideOpts.KeyPrefix = ""
	overrideMod := &optionsOverrideMod{opts: overrideOpts}
	hOverride, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
		CacheOptions:   &kcache.Options{RequireDistributed: true, MemoryCapacity: 64},
	}, []config.Source{{Name: "defaults", Values: reqDefaults}})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.StartRoot(t.Context(), hOverride, overrideMod); err != nil {
		t.Fatalf("ReplaceCacheOptions(RequireDistributed=false) should override host option, got %v", err)
	}
	if overrideMod.gotOpts.RequireDistributed || overrideMod.gotOpts.KeyPrefix != "" || !overrideMod.gotOpts.DisableKeyPrefix {
		t.Fatalf("unexpected overridden opts: %+v", overrideMod.gotOpts)
	}
	if err := hOverride.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}

	// 7. Negative DefaultTTL in runtime.Options.CacheOptions fails closed with kcache.ErrInvalid at StartRoot.
	hNeg, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
		CacheOptions:   &kcache.Options{DefaultTTL: -1 * time.Second},
	}, []config.Source{{Name: "defaults", Values: reqDefaults}})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.StartRoot(t.Context(), hNeg, &optionsOverrideMod{opts: kcache.DefaultOptions()}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatalf("negative DefaultTTL must fail StartRoot with ErrInvalid, got %v", err)
	}
}

type optionsOverrideMod struct {
	opts    kcache.Options
	gotOpts kcache.Options
}

func (*optionsOverrideMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "opts-override", Version: "0.1.0"}
}

func (m *optionsOverrideMod) Configure(b module.RootBuilder) error {
	return di.ReplaceCacheOptions(b, &m.opts, "explicit test override")
}

func (m *optionsOverrideMod) Start(ctx context.Context, rt module.Runtime) error {
	opts, err := di.ResolveCacheOptions(ctx, rt.Services())
	if err != nil {
		return err
	}
	m.gotOpts = opts
	return nil
}
