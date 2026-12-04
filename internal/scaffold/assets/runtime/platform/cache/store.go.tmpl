package cache

import (
	"context"
	"time"
)

// Item pairs a Resource with its raw byte payload for batch writes.
type Item struct {
	Resource Resource
	Value    []byte
}

// Store is the backend-neutral cache port implemented by Memory and external
// adapters such as platform/cache/redis.
type Store interface {
	Get(ctx context.Context, r Resource) ([]byte, bool, error)
	Set(ctx context.Context, r Resource, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, r Resource) error
	GetMany(ctx context.Context, resources []Resource) (map[Resource][]byte, error)
	SetMany(ctx context.Context, items []Item, ttl time.Duration) error
	Load(ctx context.Context, r Resource, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error)
}

var _ Store = (*Memory)(nil)

// GetMany fetches multiple resources in a single lock acquisition. Missing or
// expired entries are omitted from the returned map. Every resource key is
// validated up front before reading.
func (m *Memory) GetMany(ctx context.Context, resources []Resource) (map[Resource][]byte, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(resources) == 0 {
		return map[Resource][]byte{}, nil
	}
	keys := make([]string, len(resources))
	for i, r := range resources {
		k, err := Key(ctx, m.application, m.version, r)
		if err != nil {
			return nil, err
		}
		keys[i] = k
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	out := make(map[Resource][]byte, len(resources))
	for i, k := range keys {
		e, ok := m.entries[k]
		if ok && now.Before(e.expires) {
			m.stats.Hits++
			out[resources[i]] = append([]byte(nil), e.value...)
			continue
		}
		if ok {
			delete(m.entries, k)
		}
		m.stats.Misses++
	}
	return out, nil
}

// SetMany writes multiple items atomically under a single TTL. All keys and TTL
// are validated before mutating state so partial invalid calls leave cache untouched.
func (m *Memory) SetMany(ctx context.Context, items []Item, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	keys := make([]string, len(items))
	for i, it := range items {
		k, err := Key(ctx, m.application, m.version, it.Resource)
		if err != nil {
			return err
		}
		keys[i] = k
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, k := range keys {
		if f := m.flights[k]; f != nil {
			f.fenced = true
		}
		m.put(k, items[i].Value, ttl)
	}
	return nil
}
