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
		var err error
		opts, err = base.Normalize()
		if err != nil {
			return kcache.Options{}, err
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
