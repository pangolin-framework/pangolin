package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/app"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

type appCacheSvc struct{ store kcache.Store }

func newAppCacheSvc(store kcache.Store) *appCacheSvc { return &appCacheSvc{store: store} }

type appCacheMod struct {
	got kcache.Store
}

func (*appCacheMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "appcache", Version: "0.1.0"}
}
func (*appCacheMod) Configure(b module.RootBuilder) error {
	return module.AddSingleton(b.Services(), newAppCacheSvc)
}
func (m *appCacheMod) Start(ctx context.Context, rt module.Runtime) error {
	svc, err := module.Resolve[*appCacheSvc](ctx, rt.Services())
	if err != nil {
		return err
	}
	m.got = svc.store
	return nil
}

func TestAppWithCacheAndOptions(t *testing.T) {
	clk := clock.NewSentinelFake()
	custom, err := kcache.NewMemory(16, clk)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	mod := &appCacheMod{}
	opts := kcache.DefaultOptions()
	opts.MemoryCapacity = 32
	if err := app.Run(ctx, mod,
		app.WithClock(clk),
		app.WithCache(custom),
		app.WithCacheOptions(opts),
		app.OnReady(cancel),
	); err != nil {
		t.Fatalf("app.Run: %v", err)
	}
	if mod.got != custom {
		t.Fatalf("app.WithCache did not propagate custom cache store")
	}
	_ = time.Second
}
