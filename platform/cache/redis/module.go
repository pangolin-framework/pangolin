package redis

import (
	"context"
	"fmt"

	goredis "github.com/redis/go-redis/v9"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/platform/cache"
)

// Module replaces the host's built-in single-node kernel/cache.Store with a
// Redis-backed KernelCache through an audited DI replacement.
//
// When CacheOptions is nil, the host's config-bound di.CacheOptionsKey is
// preserved (never overwritten), and KernelCache inherits Options.KeyPrefix
// unless Options explicitly includes WithPrefix. When both AppName and
// AppVersion are set, it also exports a scoped platform/cache.Store backed by
// the same KernelCache.
type Module struct {
	Client        goredis.UniversalClient
	Options       []Option
	CacheOptions  *kcache.Options
	AppName       string
	AppVersion    string
	ScopedOptions []cache.ScopedOption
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

// Configure replaces the built-in kernel/cache.Store singleton with a
// Redis-backed KernelCache via an explicit audited reason.
func (m *Module) Configure(b module.RootBuilder) error {
	if m == nil || m.Client == nil {
		return fmt.Errorf("platform/cache/redis Module: nil Client")
	}
	if m.CacheOptions != nil {
		if err := b.Replace(di.CacheOptionsProvider(m.CacheOptions), "platform/cache/redis cache options"); err != nil {
			return err
		}
	}
	var explicitCfg config
	for _, opt := range m.Options {
		if opt != nil {
			opt(&explicitCfg)
		}
	}
	hasExplicitPrefix := explicitCfg.prefixSet
	client := m.Client
	baseOpts := append([]Option(nil), m.Options...)
	provider := di.Provider{
		Key:       di.CacheKey,
		Lifetime:  di.Singleton,
		DependsOn: []di.Token{di.CacheOptionsKey},
		Factory: func(ctx context.Context, r di.Resolver) (any, di.Cleanup, error) {
			effectiveOpts := baseOpts
			if !hasExplicitPrefix {
				if hostOpts, err := di.ResolveCacheOptions(ctx, r); err == nil {
					effectiveOpts = append([]Option{WithPrefix(hostOpts.KeyPrefix)}, baseOpts...)
				}
			}
			kc, err := NewKernelCache(client, effectiveOpts...)
			if err != nil {
				return nil, nil, err
			}
			return kc, nil, nil
		},
	}
	if err := b.Replace(provider, "platform/cache/redis distributed cache"); err != nil {
		return err
	}
	if m.AppName != "" && m.AppVersion != "" {
		scopedOpts := append([]cache.ScopedOption(nil), m.ScopedOptions...)
		if err := module.AddAndExportSingleton[cache.Store](b.Services(), func(store kcache.Store) (*cache.Scoped, error) {
			return cache.NewScoped(store, m.AppName, m.AppVersion, scopedOpts...)
		}); err != nil {
			return err
		}
	}
	return nil
}
