package uow

import (
	"context"
	"log/slog"
	"slices"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
)

// CacheReadThrough reads a typed value through store, bypassing both reads and
// writes whenever store is nil/nop, ttl <= 0, or ctx is inside a ReadWrite UOW.
// Cache errors degrade gracefully to load(ctx) with a redacted warning log;
// loader errors are returned verbatim and never cached.
func CacheReadThrough[T any](
	ctx context.Context,
	store kcache.Store,
	k kcache.Key,
	ttl time.Duration,
	load func(context.Context) (T, error),
) (T, error) {
	var zero T
	if load == nil {
		return zero, kcache.ErrInvalid
	}
	if kcache.IsNilStore(store) || kcache.BackendOf(store) == "nop" || ttl <= 0 || InWriteTransaction(ctx) {
		return load(ctx)
	}
	typed, err := kcache.NewTyped[T](store)
	if err != nil {
		return load(ctx)
	}
	if val, hit, err := typed.Get(ctx, k); err == nil && hit {
		return val, nil
	} else if err != nil {
		slog.WarnContext(ctx, "cache read degraded to authoritative store",
			"namespace", k.Namespace,
			"kind", k.Kind,
			"error", err,
		)
	}
	val, err := load(ctx)
	if err != nil {
		return zero, err
	}
	if err := typed.Set(ctx, k, val, ttl); err != nil {
		slog.WarnContext(ctx, "cache write skipped after authoritative load",
			"namespace", k.Namespace,
			"kind", k.Kind,
			"error", err,
		)
	}
	return val, nil
}

// CacheInvalidateAfterCommit deletes keys from store only after the active UOW
// commits (or immediately when no UOW is active). Deletion failures are logged
// and returned to the caller/observer without altering committed DB outcomes.
func CacheInvalidateAfterCommit(ctx context.Context, store kcache.Store, keys ...kcache.Key) error {
	if kcache.IsNilStore(store) || kcache.BackendOf(store) == "nop" || len(keys) == 0 {
		return nil
	}
	copied := slices.Clone(keys)
	return AfterCommit(ctx, func(hctx context.Context) error {
		if err := store.DeleteMany(hctx, copied...); err != nil {
			slog.WarnContext(hctx, "post-commit cache invalidation failed",
				"namespace", copied[0].Namespace,
				"kind", copied[0].Kind,
				"count", len(copied),
				"error", err,
			)
			return err
		}
		return nil
	})
}
