// Package cache defines the backend-neutral distributed cache abstraction
// (Store, Key, Typed, Options), bounded in-process Memory implementation, Nop
// fallback, and per-request ambient memoization for panGOlin modules.
//
// It depends solely on the Go standard library and kernel/{ambient,clock,config}
// so security, persistence, platform, and business modules can depend on it
// without introducing import cycles or pulling Redis into the core go.mod.
package cache

import (
	"context"
	"reflect"
	"strings"
	"time"
)

// Item pairs a structured Key with its raw byte payload for batch writes.
type Item struct {
	Key   Key
	Value []byte
}

// Stats reports backend-local cache metrics without unbounded tenant labels.
type Stats struct {
	Hits          uint64
	Misses        uint64
	Loads         uint64
	Coalesced     uint64
	Invalidations uint64
	Evictions     uint64
}

// Store is the pluggable distributed cache contract injected by the host via DI
// and optionally replaced by external adapters such as platform/cache/redis.
type Store interface {
	Get(ctx context.Context, k Key) ([]byte, bool, error)
	Set(ctx context.Context, k Key, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, k Key) error
	DeleteMany(ctx context.Context, keys ...Key) error
	GetMany(ctx context.Context, keys []Key) (map[Key][]byte, error)
	SetMany(ctx context.Context, items []Item, ttl time.Duration) error
	Load(ctx context.Context, k Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error)
}

// BackendDescriber is optionally implemented by cache backends for startup
// diagnostics and cache.require_distributed enforcement.
type BackendDescriber interface {
	Backend() string
}

// SetNXStore is optionally implemented by cache backends that support atomic
// set-if-not-exists for contention-safe epoch stamp initialization.
type SetNXStore interface {
	SetNX(ctx context.Context, k Key, value []byte, ttl time.Duration) (bool, error)
}

// IsNilStore reports whether store is nil or holds a typed-nil value.
func IsNilStore(store Store) bool {
	if store == nil {
		return true
	}
	v := reflect.ValueOf(store)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// Effective returns store if non-nil (including typed-nil check), else Nop().
// It NEVER allocates a hidden private Memory cache.
func Effective(store Store) Store {
	if IsNilStore(store) {
		return Nop()
	}
	return store
}

// BackendOf returns the normalized backend identifier for store ("nop",
// "memory", "redis", or "custom").
func BackendOf(store Store) string {
	if IsNilStore(store) {
		return "nop"
	}
	if bd, ok := store.(BackendDescriber); ok {
		if name := strings.TrimSpace(bd.Backend()); name != "" {
			return name
		}
	}
	return "custom"
}
