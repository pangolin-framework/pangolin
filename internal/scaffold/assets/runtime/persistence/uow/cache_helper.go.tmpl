package uow

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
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

type stampedConfig struct {
	epochTTL time.Duration
}

// StampedOption customizes CacheReadStamped.
type StampedOption func(*stampedConfig) error

// WithEpochTTL sets an explicit TTL for the version-stamp epoch key used by
// CacheReadStamped instead of the default max(posTTL*4, 5m) floor.
func WithEpochTTL(d time.Duration) StampedOption {
	return func(c *stampedConfig) error {
		if d <= 0 {
			return kcache.ErrInvalid
		}
		c.epochTTL = d
		return nil
	}
}

// CacheReadStamped reads a typed Entry[T] using a per-entity version stamp
// acquired BEFORE calling load(ctx), eliminating the cache-aside race where a
// slow reader writes stale state after a writer commits and deletes the stamp.
// It bypasses cache reads/writes whenever store is nil/nop, posTTL <= 0, or ctx
// is inside a live ReadWrite root UOW (including Required ReadOnly children).
func CacheReadStamped[T any](
	ctx context.Context,
	store kcache.Store,
	verKey kcache.Key,
	dataKey func(ver string) (kcache.Key, error),
	posTTL, negTTL time.Duration,
	load func(context.Context) (kcache.Entry[T], error),
	opts ...StampedOption,
) (kcache.Entry[T], error) {
	var zero kcache.Entry[T]
	if load == nil || dataKey == nil {
		return zero, kcache.ErrInvalid
	}
	var cfg stampedConfig
	for _, opt := range opts {
		if opt == nil {
			return zero, kcache.ErrInvalid
		}
		if err := opt(&cfg); err != nil {
			return zero, err
		}
	}
	if kcache.IsNilStore(store) || kcache.BackendOf(store) == "nop" || posTTL <= 0 || InWriteTransaction(ctx) {
		return load(ctx)
	}
	epochTTL := kcache.EffectiveEpochTTL(posTTL, cfg.epochTTL)
	ver, err := kcache.LoadEpoch(ctx, store, verKey, epochTTL)
	if err != nil {
		slog.WarnContext(ctx, "cache epoch lookup degraded to authoritative store",
			"namespace", verKey.Namespace,
			"kind", verKey.Kind,
			"error", err,
		)
		return load(ctx)
	}
	dk, err := dataKey(ver)
	if err != nil {
		return load(ctx)
	}
	typed, err := kcache.NewTyped[kcache.Entry[T]](store)
	if err != nil {
		return load(ctx)
	}
	if entry, hit, gerr := typed.Get(ctx, dk); gerr == nil && hit {
		return entry, nil
	} else if gerr != nil {
		slog.WarnContext(ctx, "stamped cache read degraded to authoritative store",
			"namespace", dk.Namespace,
			"kind", dk.Kind,
			"error", gerr,
		)
	}
	entry, err := load(ctx)
	if err != nil {
		return zero, err
	}
	ttl := posTTL
	if !entry.Found {
		if negTTL <= 0 {
			return entry, nil
		}
		ttl = negTTL
	}
	if serr := typed.Set(ctx, dk, entry, ttl); serr != nil {
		slog.WarnContext(ctx, "stamped cache write skipped after authoritative load",
			"namespace", dk.Namespace,
			"kind", dk.Kind,
			"error", serr,
		)
	}
	return entry, nil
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

// AuthCacheGuard protects a service's versioned authentication snapshots.
// Its zero value permits reads. Do not copy it after first use.
type AuthCacheGuard struct{ unsafe atomic.Bool }

// Bypass reports whether a failed epoch rotation requires authoritative reads.
func (g *AuthCacheGuard) Bypass() bool { return g.unsafe.Load() }

// Invalidate schedules epoch deletion at commit. If deletion fails, replace
// each epoch with a fresh token so other instances also reject old snapshots.
// A backend refusing both operations disables local reads for this instance.
func (g *AuthCacheGuard) Invalidate(ctx context.Context, store kcache.Store, ttl time.Duration, keys ...kcache.Key) {
	if kcache.IsNilStore(store) || kcache.BackendOf(store) == "nop" || len(keys) == 0 {
		return
	}
	copied := slices.Clone(keys)
	err := AfterCommit(ctx, func(c context.Context) error {
		delErr := store.DeleteMany(c, copied...)
		if delErr == nil {
			return nil
		}
		var failed error
		for _, key := range copied {
			if err := store.Set(c, key, []byte(rand.Text()), ttl); err != nil {
				failed = errors.Join(failed, err)
			}
		}
		if failed != nil {
			g.unsafe.Store(true)
			slog.ErrorContext(c, "authentication cache invalidation failed, bypassing cache", "count", len(copied))
			return errors.Join(delErr, failed)
		}
		slog.WarnContext(c, "authentication cache delete failed, rotated epochs", "count", len(copied))
		return nil
	})
	if err != nil {
		g.unsafe.Store(true)
	}
}
