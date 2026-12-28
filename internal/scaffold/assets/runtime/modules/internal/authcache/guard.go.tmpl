package authcache

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Guard protects a service's versioned authentication snapshots.
// Its zero value permits reads. Do not copy it after first use.
type Guard struct{ unsafe atomic.Bool }

// Bypass reports whether a failed epoch rotation requires authoritative reads.
func (g *Guard) Bypass() bool { return g.unsafe.Load() }

// Invalidate schedules epoch deletion at commit. If deletion fails, replace
// each epoch with a fresh token so other instances also reject old snapshots.
// A backend refusing both operations disables local reads for this instance.
func (g *Guard) Invalidate(ctx context.Context, store kcache.Store, ttl time.Duration, keys ...kcache.Key) {
	if kcache.IsNilStore(store) || kcache.BackendOf(store) == "nop" || len(keys) == 0 {
		return
	}
	copied := slices.Clone(keys)
	err := uow.AfterCommit(ctx, func(c context.Context) error {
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
