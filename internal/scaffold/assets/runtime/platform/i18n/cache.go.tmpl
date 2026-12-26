package i18n

import (
	"context"
	"strings"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

const (
	defaultOverrideCacheTTL       = 30 * time.Second
	defaultOverrideNegativeTTL    = 5 * time.Second
)

// CachedOverrideStore wraps an OverrideStore to cache the global override
// version and per-tenant IANA timezone entries using version-stamped keys in
// a shared kernel/cache.Store.
type CachedOverrideStore struct {
	inner    OverrideStore
	store    kcache.Store
	ttl      time.Duration
	negTTL   time.Duration
	epochTTL time.Duration
}

// CachedOverrideStoreOption customizes CachedOverrideStore.
type CachedOverrideStoreOption func(*CachedOverrideStore) error

// WithOverrideCacheTTL sets the TTL for cached override versions and tenant
// timezones (default 30s).
func WithOverrideCacheTTL(d time.Duration) CachedOverrideStoreOption {
	return func(c *CachedOverrideStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.ttl = d
		return nil
	}
}

// WithOverrideNegativeCacheTTL sets the negative cache TTL for missing tenant
// timezone lookups (default min(ttl, 5s)).
func WithOverrideNegativeCacheTTL(d time.Duration) CachedOverrideStoreOption {
	return func(c *CachedOverrideStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.negTTL = d
		return nil
	}
}

// WithOverrideCacheEpochTTL overrides the TTL for i18n version-stamp epoch
// keys (default max(ttl*4, 5m)).
func WithOverrideCacheEpochTTL(d time.Duration) CachedOverrideStoreOption {
	return func(c *CachedOverrideStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.epochTTL = d
		return nil
	}
}

func (c *CachedOverrideStore) effectiveNegTTL() time.Duration {
	if c.negTTL > 0 {
		return c.negTTL
	}
	if c.ttl > 0 && c.ttl < defaultOverrideNegativeTTL {
		return c.ttl
	}
	return defaultOverrideNegativeTTL
}

// NewCachedOverrideStore wraps inner with store.
func NewCachedOverrideStore(inner OverrideStore, store kcache.Store, opts ...CachedOverrideStoreOption) (*CachedOverrideStore, error) {
	if inner == nil {
		return nil, ErrInvalid
	}
	c := &CachedOverrideStore{
		inner: inner,
		store: kcache.Effective(store),
		ttl:   defaultOverrideCacheTTL,
	}
	for _, opt := range opts {
		if opt == nil {
			return nil, ErrInvalid
		}
		if err := opt(c); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func i18nGlobalVerEpochKey() (kcache.Key, error) {
	return kcache.HostKey("i18n", "verepoch", "global")
}

func i18nTenantTZVerKey(tenantID string) (kcache.Key, error) {
	return kcache.NewKey("i18n", tenantID, "tzver", "iana")
}

func (c *CachedOverrideStore) Version(ctx context.Context) (int64, error) {
	if c == nil || c.inner == nil {
		return 0, ErrInvalid
	}
	vk, err := i18nGlobalVerEpochKey()
	if err != nil {
		return c.inner.Version(ctx)
	}
	entry, err := uow.CacheReadStamped(ctx, c.store, vk, func(ver string) (kcache.Key, error) {
		return kcache.HostKey("i18n", "ver", "global", ver)
	}, c.ttl, c.ttl, func(lctx context.Context) (kcache.Entry[int64], error) {
		v, gerr := c.inner.Version(lctx)
		if gerr != nil {
			return kcache.Entry[int64]{}, gerr
		}
		return kcache.Entry[int64]{Found: true, Value: v}, nil
	}, uow.WithEpochTTL(kcache.EffectiveEpochTTL(c.ttl, c.epochTTL)))
	if err != nil {
		return 0, err
	}
	return entry.Value, nil
}

func (c *CachedOverrideStore) ListOverrides(ctx context.Context, tenantID string) ([]Override, error) {
	return c.inner.ListOverrides(ctx, tenantID)
}

func (c *CachedOverrideStore) SetOverride(ctx context.Context, o Override) error {
	if err := c.inner.SetOverride(ctx, o); err != nil {
		return err
	}
	if k, err := i18nGlobalVerEpochKey(); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
	return nil
}

func (c *CachedOverrideStore) DeleteOverride(ctx context.Context, tenantID, resource, locale, key string) error {
	if err := c.inner.DeleteOverride(ctx, tenantID, resource, locale, key); err != nil {
		return err
	}
	if k, err := i18nGlobalVerEpochKey(); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
	return nil
}

func (c *CachedOverrideStore) GetTenantTimezone(ctx context.Context, tenantID string) (string, bool, error) {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return c.inner.GetTenantTimezone(ctx, tenantID)
	}
	vk, err := i18nTenantTZVerKey(tid)
	if err != nil {
		return c.inner.GetTenantTimezone(ctx, tenantID)
	}
	entry, err := uow.CacheReadStamped(ctx, c.store, vk, func(ver string) (kcache.Key, error) {
		return kcache.NewKey("i18n", tid, "tz", "iana", ver)
	}, c.ttl, c.effectiveNegTTL(), func(lctx context.Context) (kcache.Entry[string], error) {
		tz, found, gerr := c.inner.GetTenantTimezone(lctx, tid)
		if gerr != nil {
			return kcache.Entry[string]{}, gerr
		}
		return kcache.Entry[string]{Found: found, Value: tz}, nil
	}, uow.WithEpochTTL(kcache.EffectiveEpochTTL(c.ttl, c.epochTTL)))
	if err != nil {
		return "", false, err
	}
	return entry.Value, entry.Found, nil
}

func (c *CachedOverrideStore) SetTenantTimezone(ctx context.Context, tenantID, timezone string) error {
	if err := c.inner.SetTenantTimezone(ctx, tenantID, timezone); err != nil {
		return err
	}
	var keys []kcache.Key
	if vk, err := i18nGlobalVerEpochKey(); err == nil {
		keys = append(keys, vk)
	}
	if tk, err := i18nTenantTZVerKey(strings.TrimSpace(tenantID)); err == nil {
		keys = append(keys, tk)
	}
	_ = uow.CacheInvalidateAfterCommit(ctx, c.store, keys...)
	return nil
}

var _ OverrideStore = (*CachedOverrideStore)(nil)
