package keyring

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

const (
	defaultKeyringCacheTTL      = 60 * time.Second
	defaultKeyringCacheCapacity = 256
)

type localKeyID struct {
	purpose string
	keyID   string
}

type localKeyEntry struct {
	key       Key
	ver       string
	expiresAt time.Time
}

type keyCacheState struct {
	store    kcache.Store
	ttl      time.Duration
	epochTTL time.Duration
	capacity int

	mu     sync.RWMutex
	gen    uint64
	active map[string]localKeyEntry
	byID   map[localKeyID]localKeyEntry
}

func (cs *keyCacheState) currentGen() uint64 {
	cs.mu.RLock()
	g := cs.gen
	cs.mu.RUnlock()
	return g
}

// CacheOption customizes optional Manager caching enabled via WithCache.
type CacheOption func(*keyCacheState) error

// WithCacheTTL sets the TTL for keyring version stamps and in-process entries
// (default 60s).
func WithCacheTTL(d time.Duration) CacheOption {
	return func(s *keyCacheState) error {
		if d <= 0 {
			return fmt.Errorf("%w: cache TTL must be positive", ErrInvalid)
		}
		s.ttl = d
		return nil
	}
}

// WithCacheCapacity sets the maximum number of keys retained in each in-process
// map (active and byID, default 256).
func WithCacheCapacity(n int) CacheOption {
	return func(s *keyCacheState) error {
		if n < 1 {
			return fmt.Errorf("%w: cache capacity must be >= 1", ErrInvalid)
		}
		s.capacity = n
		return nil
	}
}

// WithCacheEpochTTL overrides the TTL for external keyring version-stamp epoch
// keys (default max(ttl*4, 5m)).
func WithCacheEpochTTL(d time.Duration) CacheOption {
	return func(s *keyCacheState) error {
		if d <= 0 {
			return fmt.Errorf("%w: cache epoch TTL must be positive", ErrInvalid)
		}
		s.epochTTL = d
		return nil
	}
}

// WithCache enables two-tier caching on Manager:
//   - Secret key material stays STRICTLY in process memory (cloned on read).
//   - External cache.Store stores ONLY a non-secret random version stamp at
//     HostKey("keyring", "ver", purpose), allowing cluster-wide invalidation
//     without exposing plaintext keys to Redis.
func WithCache(store kcache.Store, opts ...CacheOption) ManagerOption {
	return func(m *Manager) error {
		if kcache.IsNilStore(store) {
			return fmt.Errorf("%w: nil cache store", ErrInvalid)
		}
		cs := &keyCacheState{
			store:    store,
			ttl:      defaultKeyringCacheTTL,
			capacity: defaultKeyringCacheCapacity,
			active:   make(map[string]localKeyEntry),
			byID:     make(map[localKeyID]localKeyEntry),
		}
		for _, opt := range opts {
			if opt == nil {
				return fmt.Errorf("%w: nil cache option", ErrInvalid)
			}
			if err := opt(cs); err != nil {
				return err
			}
		}
		m.keyCache = cs
		return nil
	}
}

func keyringVersionKey(purpose string) (kcache.Key, error) {
	return kcache.HostKey("keyring", "ver", purpose)
}

func (cs *keyCacheState) activeCacheUsable(ctx context.Context) bool {
	return cs != nil && kcache.BackendOf(cs.store) != "nop" && !uow.InWriteTransaction(ctx)
}

func (cs *keyCacheState) loadVersion(ctx context.Context, purpose string) (string, bool) {
	k, err := keyringVersionKey(purpose)
	if err != nil {
		return "", false
	}
	epochTTL := kcache.EffectiveEpochTTL(cs.ttl, cs.epochTTL)
	ver, err := kcache.LoadEpoch(ctx, cs.store, k, epochTTL)
	if err != nil || ver == "" {
		if err != nil {
			slog.WarnContext(ctx, "keyring cache version lookup degraded to store", "purpose", purpose, "error", err)
		}
		return "", false
	}
	return ver, true
}

func (cs *keyCacheState) getActiveLocal(purpose, ver string, now time.Time) (Key, bool) {
	cs.mu.RLock()
	e, ok := cs.active[purpose]
	cs.mu.RUnlock()
	if !ok || e.ver != ver || !now.Before(e.expiresAt) {
		return Key{}, false
	}
	return e.key.Clone(), true
}

func (cs *keyCacheState) putActiveLocal(purpose, ver string, startGen uint64, k Key, now time.Time) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.gen != startGen {
		return
	}
	if prev, exists := cs.active[purpose]; exists {
		prev.key.Material.Zero()
	} else if len(cs.active) >= cs.capacity {
		var victim string
		var earliest time.Time
		for p, e := range cs.active {
			if victim == "" || e.expiresAt.Before(earliest) {
				victim, earliest = p, e.expiresAt
			}
		}
		if prev, ok := cs.active[victim]; ok {
			prev.key.Material.Zero()
		}
		delete(cs.active, victim)
	}
	cs.active[purpose] = localKeyEntry{key: k.Clone(), ver: ver, expiresAt: now.Add(cs.ttl)}
}

func (cs *keyCacheState) getByIDLocal(purpose, keyID, ver string, now time.Time) (Key, bool) {
	cs.mu.RLock()
	e, ok := cs.byID[localKeyID{purpose: purpose, keyID: keyID}]
	cs.mu.RUnlock()
	if !ok || e.ver != ver || !now.Before(e.expiresAt) {
		return Key{}, false
	}
	return e.key.Clone(), true
}

func (cs *keyCacheState) putByIDLocal(purpose, keyID, ver string, startGen uint64, k Key, now time.Time) {
	id := localKeyID{purpose: purpose, keyID: keyID}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.gen != startGen {
		return
	}
	if prev, exists := cs.byID[id]; exists {
		prev.key.Material.Zero()
	} else if len(cs.byID) >= cs.capacity {
		var victim localKeyID
		found := false
		var earliest time.Time
		for cur, e := range cs.byID {
			if !found || e.expiresAt.Before(earliest) {
				victim, earliest, found = cur, e.expiresAt, true
			}
		}
		if prev, ok := cs.byID[victim]; ok {
			prev.key.Material.Zero()
		}
		delete(cs.byID, victim)
	}
	cs.byID[id] = localKeyEntry{key: k.Clone(), ver: ver, expiresAt: now.Add(cs.ttl)}
}

func (cs *keyCacheState) clearPurposeLocal(purpose string) {
	cs.mu.Lock()
	cs.gen++
	if prev, ok := cs.active[purpose]; ok {
		prev.key.Material.Zero()
		delete(cs.active, purpose)
	}
	for id, prev := range cs.byID {
		if id.purpose == purpose {
			prev.key.Material.Zero()
			delete(cs.byID, id)
		}
	}
	cs.mu.Unlock()
}

func (m *Manager) invalidatePurposeAfterCommit(ctx context.Context, purpose string) error {
	if m.keyCache == nil {
		return nil
	}
	k, err := keyringVersionKey(purpose)
	if err != nil {
		return err
	}
	return uow.AfterCommit(ctx, func(hctx context.Context) error {
		m.keyCache.clearPurposeLocal(purpose)
		if kcache.BackendOf(m.keyCache.store) == "nop" {
			return nil
		}
		if err := m.keyCache.store.Delete(hctx, k); err != nil {
			slog.WarnContext(hctx, "keyring cache invalidation failed", "purpose", purpose, "error", err)
			return err
		}
		return nil
	})
}

func (cs *keyCacheState) versionMatches(ctx context.Context, purpose, ver string) bool {
	k, err := keyringVersionKey(purpose)
	if err != nil {
		return false
	}
	raw, hit, gerr := cs.store.Get(ctx, k)
	return gerr == nil && hit && string(raw) == ver
}

func (m *Manager) cachedActive(ctx context.Context, purpose string) (Key, error) {
	if !m.keyCache.activeCacheUsable(ctx) {
		return m.store.Active(ctx, purpose)
	}
	startGen := m.keyCache.currentGen()
	ver, ok := m.keyCache.loadVersion(ctx, purpose)
	if !ok {
		return m.store.Active(ctx, purpose)
	}
	now := m.now()
	if k, hit := m.keyCache.getActiveLocal(purpose, ver, now); hit {
		return k, nil
	}
	k, err := m.store.Active(ctx, purpose)
	if err != nil {
		return Key{}, err
	}
	if m.keyCache.versionMatches(ctx, purpose, ver) {
		m.keyCache.putActiveLocal(purpose, ver, startGen, k, now)
	}
	return k, nil
}

func (m *Manager) cachedGet(ctx context.Context, purpose, keyID string) (Key, error) {
	if !m.keyCache.activeCacheUsable(ctx) {
		return m.store.Get(ctx, purpose, keyID)
	}
	startGen := m.keyCache.currentGen()
	ver, ok := m.keyCache.loadVersion(ctx, purpose)
	if !ok {
		return m.store.Get(ctx, purpose, keyID)
	}
	now := m.now()
	if k, hit := m.keyCache.getByIDLocal(purpose, keyID, ver, now); hit {
		return k, nil
	}
	k, err := m.store.Get(ctx, purpose, keyID)
	if err != nil {
		return Key{}, err
	}
	if m.keyCache.versionMatches(ctx, purpose, ver) {
		m.keyCache.putByIDLocal(purpose, keyID, ver, startGen, k, now)
	}
	return k, nil
}
