package runtime

import (
	"context"
	"fmt"
	"log/slog"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
)

func resolveCacheOptions(base *kcache.Options, reader config.Reader) (kcache.Options, error) {
	opts := kcache.DefaultOptions()
	if base != nil {
		if base.Validate() == nil {
			opts = base.Clone()
		} else {
			if base.KeyPrefix != "" {
				opts.KeyPrefix = base.KeyPrefix
			}
			if base.DefaultTTL > 0 {
				opts.DefaultTTL = base.DefaultTTL
			}
			if base.NegativeTTL > 0 {
				opts.NegativeTTL = base.NegativeTTL
			}
			if base.MemoryCapacity > 0 {
				opts.MemoryCapacity = base.MemoryCapacity
			}
			if base.NamespaceTTLs != nil {
				opts.NamespaceTTLs = base.Clone().NamespaceTTLs
			}
			opts.RequireDistributed = base.RequireDistributed
		}
	}
	if err := kcache.BindOptions(reader, &opts); err != nil {
		return kcache.Options{}, err
	}
	return opts, nil
}

func checkCacheBackend(ctx context.Context, c di.Container, hostOpts kcache.Options) error {
	store, err := di.ResolveCache(ctx, c)
	if err != nil {
		return fmt.Errorf("cache backend resolve: %w", err)
	}
	requireDist := hostOpts.RequireDistributed
	if containerOpts, optErr := di.ResolveCacheOptions(ctx, c); optErr == nil {
		requireDist = containerOpts.RequireDistributed
	}
	backend := kcache.BackendOf(store)
	attrs := []any{
		"backend", backend,
		"require_distributed", requireDist,
	}
	if backend == "memory" {
		attrs = append(attrs, "scope", "single-node")
	}
	slog.InfoContext(ctx, "cache backend initialized", attrs...)
	if requireDist && (backend == "memory" || backend == "nop") {
		return fmt.Errorf("cache.require_distributed is true, but resolved backend is %q (single-node/no-op); register a distributed cache module such as platform/cache/redis", backend)
	}
	return nil
}
