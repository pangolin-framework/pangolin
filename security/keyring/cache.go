package keyring

import (
	"context"
	"crypto/rand"
	"errors"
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
	capacity int

	mu     sync.RWMutex
	active map[string]localKeyEntry
	byID   map[localKeyID]localKeyEntry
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
	raw, err := cs.store.Load(ctx, k, cs.ttl, func(context.Context) ([]byte, error) {
		return []byte(rand.Text()), nil
	})
	if err != nil || len(raw) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "keyring cache version lookup degraded to store", "purpose", purpose, "error", err)
		}
		return "", false
	}
	return string(raw), true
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

func (cs *keyCacheState) putActiveLocal(purpose, ver string, k Key, now time.Time) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, exists := cs.active[purpose]; !exists && len(cs.active) >= cs.capacity {
		var victim string
		var earliest time.Time
		for p, e := range cs.active {
			if victim == "" || e.expiresAt.Before(earliest) {
				victim, earliest = p, e.expiresAt
			}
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

func (cs *keyCacheState) putByIDLocal(purpose, keyID, ver string, k Key, now time.Time) {
	id := localKeyID{purpose: purpose, keyID: keyID}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if _, exists := cs.byID[id]; !exists && len(cs.byID) >= cs.capacity {
		var victim localKeyID
		found := false
		var earliest time.Time
		for cur, e := range cs.byID {
			if !found || e.expiresAt.Before(earliest) {
				victim, earliest, found = cur, e.expiresAt, true
			}
		}
		delete(cs.byID, victim)
	}
	cs.byID[id] = localKeyEntry{key: k.Clone(), ver: ver, expiresAt: now.Add(cs.ttl)}
}

func (cs *keyCacheState) clearPurposeLocal(purpose string) {
	cs.mu.Lock()
	delete(cs.active, purpose)
	for id := range cs.byID {
		if id.purpose == purpose {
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

func (m *Manager) cachedActive(ctx context.Context, purpose string) (Key, error) {
	if !m.keyCache.activeCacheUsable(ctx) {
		return m.store.Active(ctx, purpose)
	}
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
	m.keyCache.putActiveLocal(purpose, ver, k, now)
	return k, nil
}

func (m *Manager) cachedGet(ctx context.Context, purpose, keyID string) (Key, error) {
	if !m.keyCache.activeCacheUsable(ctx) {
		return m.store.Get(ctx, purpose, keyID)
	}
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
	m.keyCache.putByIDLocal(purpose, keyID, ver, k, now)
	return k, nil
}

func joinNonCommitErr(primary, inval error) error {
	if inval == nil {
		return primary
	}
	if errors.Is(primary, ErrKeyNotFound) {
		return primary
	}
	return errors.Join(primary, inval)
}
