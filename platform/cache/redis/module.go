package redis

import (
	"fmt"

	goredis "github.com/redis/go-redis/v9"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/platform/cache"
)

// Module replaces the host's built-in single-node kernel/cache.Store with a
// Redis-backed KernelCache through an audited DI replacement. Optionally, when
// both AppName and AppVersion are set, it also exports a scoped
// platform/cache.Store backed by the same KernelCache.
type Module struct {
	Client       goredis.UniversalClient
	Options      []Option
	CacheOptions *kcache.Options
	AppName      string
	AppVersion   string
}

var (
	_ module.MetadataProvider = (*Module)(nil)
	_ module.Configurer       = (*Module)(nil)
)

// ModuleMetadata implements module.MetadataProvider.
func (*Module) ModuleMetadata() module.Metadata {
	return module.Metadata{
		Name:    "platform/cache/redis",
		Version: "0.11.0-dev",
	}
}

// Configure builds KernelCache and replaces the built-in kernel/cache.Store
// singleton with an explicit audited reason.
func (m *Module) Configure(b module.RootBuilder) error {
	if m == nil || m.Client == nil {
		return fmt.Errorf("platform/cache/redis Module: nil Client")
	}
	kc, err := NewKernelCache(m.Client, m.Options...)
	if err != nil {
		return err
	}
	if err := b.Replace(di.CacheProvider(kc, m.CacheOptions), "platform/cache/redis distributed cache"); err != nil {
		return err
	}
	if m.CacheOptions != nil {
		if err := b.Replace(di.CacheOptionsProvider(m.CacheOptions), "platform/cache/redis cache options"); err != nil {
			return err
		}
	}
	if m.AppName != "" && m.AppVersion != "" {
		scoped, err := cache.NewScoped(kc, m.AppName, m.AppVersion)
		if err != nil {
			return err
		}
		if err := module.AddAndExportSingleton[cache.Store](b.Services(), func() *cache.Scoped { return scoped }); err != nil {
			return err
		}
	}
	return nil
}
