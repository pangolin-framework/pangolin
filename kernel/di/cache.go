package di

import (
	"context"
	"fmt"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
)

const (
	cacheTokenName        = "github.com/pangolin-framework/pangolin/kernel/cache.Store"
	cacheOptionsTokenName = "github.com/pangolin-framework/pangolin/kernel/cache.Options"
)

// CacheKey is the canonical DI token for kernel/cache.Store, matching
// module.Contract[cache.Store]().
var CacheKey = NewKey[kcache.Store](cacheTokenName)

// CacheOptionsKey is the canonical DI token for kernel/cache.Options, matching
// module.Contract[cache.Options]().
var CacheOptionsKey = NewKey[kcache.Options](cacheOptionsTokenName)

// CacheOptionsProvider builds the canonical Singleton Provider for
// kernel/cache.Options. When opts is non-nil, its effective value is cloned at
// factory invocation time (Seal) so runtime config loading can populate it
// before Seal runs.
func CacheOptionsProvider(opts *kcache.Options) Provider {
	return Provider{
		Key:      CacheOptionsKey,
		Lifetime: Singleton,
		Factory: func(context.Context, Resolver) (any, Cleanup, error) {
			eff := kcache.DefaultOptions()
			if opts != nil {
				eff = opts.Clone()
			}
			if err := eff.Validate(); err != nil {
				return nil, nil, err
			}
			return eff, nil, nil
		},
	}
}

// CacheProvider builds the canonical Singleton Provider for kernel/cache.Store.
// When store is nil (or typed-nil), the factory resolves ClockKey from the
// container and builds a bounded kcache.Memory Singleton.
func CacheProvider(store kcache.Store, opts *kcache.Options) Provider {
	var deps []Token
	if kcache.IsNilStore(store) {
		deps = []Token{ClockKey}
	}
	return Provider{
		Key:       CacheKey,
		Lifetime:  Singleton,
		DependsOn: deps,
		Factory: func(ctx context.Context, resolver Resolver) (any, Cleanup, error) {
			if !kcache.IsNilStore(store) {
				return store, nil, nil
			}
			var resolvedClk clock.Clock
			if !isNilInterface(resolver) {
				if c, err := ResolveClock(ctx, resolver); err == nil && c != nil {
					resolvedClk = c
				}
			}
			resolvedClk = clock.Effective(resolvedClk)
			effOpts := kcache.DefaultOptions()
			if opts != nil {
				if opts.Validate() == nil {
					effOpts = opts.Clone()
				} else {
					if opts.KeyPrefix != "" {
						effOpts.KeyPrefix = opts.KeyPrefix
					}
					if opts.MemoryCapacity > 0 {
						effOpts.MemoryCapacity = opts.MemoryCapacity
					}
				}
			}
			mem, err := kcache.NewMemoryWithOptions(effOpts, resolvedClk)
			if err != nil {
				return nil, nil, err
			}
			return mem, nil, nil
		},
	}
}

// ProvideCacheOptions registers CacheOptionsKey as a Singleton on b.
func ProvideCacheOptions(b Builder, opts *kcache.Options) error {
	if isNilInterface(b) {
		return fmt.Errorf("di ProvideCacheOptions: builder is nil")
	}
	return b.Provide(CacheOptionsProvider(opts))
}

// ReplaceCacheOptions replaces CacheOptionsKey on b with an audited reason.
func ReplaceCacheOptions(b Builder, opts *kcache.Options, reason string) error {
	if isNilInterface(b) {
		return fmt.Errorf("di ReplaceCacheOptions: builder is nil")
	}
	return b.Replace(CacheOptionsProvider(opts), reason)
}

// ResolveCacheOptions resolves kernel/cache.Options from resolver.
func ResolveCacheOptions(ctx context.Context, resolver Resolver) (kcache.Options, error) {
	return ResolveKey(ctx, resolver, CacheOptionsKey)
}

// ProvideCache registers CacheKey as a Singleton on b.
func ProvideCache(b Builder, store kcache.Store, opts *kcache.Options) error {
	if isNilInterface(b) {
		return fmt.Errorf("di ProvideCache: builder is nil")
	}
	return b.Provide(CacheProvider(store, opts))
}

// ReplaceCache replaces CacheKey on b with an audited reason.
func ReplaceCache(b Builder, store kcache.Store, opts *kcache.Options, reason string) error {
	if isNilInterface(b) {
		return fmt.Errorf("di ReplaceCache: builder is nil")
	}
	return b.Replace(CacheProvider(store, opts), reason)
}

// ResolveCache resolves kernel/cache.Store from resolver using CacheKey.
func ResolveCache(ctx context.Context, resolver Resolver) (kcache.Store, error) {
	return ResolveKey(ctx, resolver, CacheKey)
}
