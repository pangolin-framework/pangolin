package authcache

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

const defaultMaxPendingKeys = 4096

type pendingEntry struct {
	ttl time.Duration
	seq uint64
}

// Guard protects a service's versioned authentication snapshots.
// Its zero value permits reads. Do not copy it after first use.
type Guard struct {
	unsafe     atomic.Bool
	recoverMu  sync.Mutex
	stateMu    sync.Mutex
	seq        uint64
	maxPending int
	permanent  bool
	pending    map[kcache.Key]pendingEntry
}

// Bypass reports whether a failed epoch rotation requires authoritative reads.
func (g *Guard) Bypass() bool { return g.unsafe.Load() }

func (g *Guard) recordPending(keys []kcache.Key, ttl time.Duration) {
	if len(keys) == 0 {
		return
	}
	g.stateMu.Lock()
	defer g.stateMu.Unlock()
	if g.permanent {
		g.unsafe.Store(true)
		return
	}
	limit := g.maxPending
	if limit <= 0 {
		limit = defaultMaxPendingKeys
	}
	if g.pending == nil {
		g.pending = make(map[kcache.Key]pendingEntry, len(keys))
	}
	for _, k := range keys {
		g.seq++
		entry := g.pending[k]
		if ttl > entry.ttl {
			entry.ttl = ttl
		}
		entry.seq = g.seq
		g.pending[k] = entry
		if len(g.pending) > limit {
			g.permanent = true
			g.pending = nil
			g.unsafe.Store(true)
			return
		}
	}
	g.unsafe.Store(true)
}

// BypassOrRecover reports whether reads must bypass the cache. When bypassed,
// one caller attempts to delete or rotate every missed epoch key; once all
// pending invalidations succeed (and capacity was never exceeded), caching
// resumes automatically.
func (g *Guard) BypassOrRecover(ctx context.Context, store kcache.Store) bool {
	if !g.unsafe.Load() {
		return false
	}
	if ctx == nil || ctx.Err() != nil || kcache.IsNilStore(store) || kcache.BackendOf(store) == "nop" {
		return true
	}
	if !g.recoverMu.TryLock() {
		return true
	}
	defer g.recoverMu.Unlock()

	g.stateMu.Lock()
	if g.permanent {
		g.stateMu.Unlock()
		return true
	}
	if len(g.pending) == 0 {
		g.unsafe.Store(false)
		g.stateMu.Unlock()
		return false
	}
	snap := maps.Clone(g.pending)
	g.stateMu.Unlock()

	allKeys := make([]kcache.Key, 0, len(snap))
	for k := range snap {
		allKeys = append(allKeys, k)
	}
	delErr := store.DeleteMany(ctx, allKeys...)
	var stillFailed map[kcache.Key]bool
	if delErr != nil {
		stillFailed = make(map[kcache.Key]bool)
		for k, entry := range snap {
			if err := store.Set(ctx, k, []byte(rand.Text()), entry.ttl); err != nil {
				stillFailed[k] = true
			}
		}
	}

	g.stateMu.Lock()
	for k, entry := range snap {
		if stillFailed[k] {
			continue
		}
		if cur, ok := g.pending[k]; ok && cur.seq == entry.seq {
			delete(g.pending, k)
		}
	}
	if !g.permanent && len(g.pending) == 0 {
		g.unsafe.Store(false)
		g.stateMu.Unlock()
		slog.InfoContext(ctx, "authentication cache invalidation recovered, resuming cache")
		return false
	}
	g.stateMu.Unlock()
	return true
}

// Invalidate schedules epoch deletion at commit. If deletion fails, replace
// each epoch with a fresh token so other instances also reject old snapshots.
// Keys where both operations fail are queued for self-healing by BypassOrRecover
// (up to a bounded cap, after which the instance bypasses the cache permanently).
func (g *Guard) Invalidate(ctx context.Context, store kcache.Store, ttl time.Duration, keys ...kcache.Key) {
	if kcache.IsNilStore(store) || kcache.BackendOf(store) == "nop" || len(keys) == 0 {
		return
	}
	copied := slices.Clone(keys)
	callbackRan := false
	err := uow.AfterCommit(ctx, func(c context.Context) error {
		callbackRan = true
		delErr := store.DeleteMany(c, copied...)
		if delErr == nil {
			return nil
		}
		var (
			failed     error
			failedKeys []kcache.Key
		)
		for _, key := range copied {
			if err := store.Set(c, key, []byte(rand.Text()), ttl); err != nil {
				failed = errors.Join(failed, err)
				failedKeys = append(failedKeys, key)
			}
		}
		if failed != nil {
			g.recordPending(failedKeys, ttl)
			slog.ErrorContext(c, "authentication cache invalidation failed, bypassing cache", "count", len(failedKeys))
			return errors.Join(delErr, failed)
		}
		slog.WarnContext(c, "authentication cache delete failed, rotated epochs", "count", len(copied))
		return nil
	})
	if err != nil && !callbackRan {
		g.recordPending(copied, ttl)
	}
}
