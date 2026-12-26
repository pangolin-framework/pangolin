package features

import (
	"context"
	"crypto/rand"
	"log/slog"
	"maps"
	"strings"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

const (
	defaultEditionCacheTTL    = 60 * time.Second
	defaultEditionNegativeTTL = 10 * time.Second
)

// CachedEditionStore wraps an EditionStore with distributed caching and an
// O(1) global edition epoch (edver) so PlanEvaluator.Resolve hits 0 DB queries
// on warm caches.
type CachedEditionStore struct {
	inner  EditionStore
	store  kcache.Store
	posTTL time.Duration
	negTTL time.Duration
}

// CachedEditionStoreOption customizes CachedEditionStore.
type CachedEditionStoreOption func(*CachedEditionStore) error

// WithEditionCacheTTL sets the TTL for editions and tenant bindings (default 60s).
func WithEditionCacheTTL(d time.Duration) CachedEditionStoreOption {
	return func(c *CachedEditionStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.posTTL = d
		return nil
	}
}

// WithEditionCacheNegativeTTL sets the negative TTL for missing entries (default 10s).
func WithEditionCacheNegativeTTL(d time.Duration) CachedEditionStoreOption {
	return func(c *CachedEditionStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.negTTL = d
		return nil
	}
}

// NewCachedEditionStore creates a CachedEditionStore backed by inner and store.
func NewCachedEditionStore(inner EditionStore, store kcache.Store, opts ...CachedEditionStoreOption) (*CachedEditionStore, error) {
	if inner == nil {
		return nil, ErrInvalid
	}
	c := &CachedEditionStore{
		inner:  inner,
		store:  kcache.Effective(store),
		posTTL: defaultEditionCacheTTL,
		negTTL: defaultEditionNegativeTTL,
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

// PlanEvaluatorOption customizes NewPlanEvaluator.
type PlanEvaluatorOption func(*PlanEvaluator) error

// WithPlanCache wraps the evaluator's EditionStore with NewCachedEditionStore.
func WithPlanCache(store kcache.Store, ttl time.Duration) PlanEvaluatorOption {
	return func(e *PlanEvaluator) error {
		if kcache.IsNilStore(store) {
			return ErrInvalid
		}
		var opts []CachedEditionStoreOption
		if ttl > 0 {
			opts = append(opts, WithEditionCacheTTL(ttl))
		}
		wrapped, err := NewCachedEditionStore(e.store, store, opts...)
		if err != nil {
			return err
		}
		e.store = wrapped
		return nil
	}
}

func (c *CachedEditionStore) active(ctx context.Context) bool {
	return c != nil && kcache.BackendOf(c.store) != "nop" && !uow.InWriteTransaction(ctx)
}

func edVerKey() (kcache.Key, error) { return kcache.HostKey("features", "edver", "global") }
func editionKey(id string) (kcache.Key, error) {
	return kcache.HostKey("features", "edition", id)
}
func tenantEdKey(tenantID, edver string) (kcache.Key, error) {
	return kcache.NewKey("features", tenantID, "ted", edver, "binding")
}
func tenantOverridesKey(tenantID string) (kcache.Key, error) {
	return kcache.NewKey("features", tenantID, "tov", "all")
}

func (c *CachedEditionStore) loadEdVer(ctx context.Context) (string, bool) {
	k, err := edVerKey()
	if err != nil {
		return "", false
	}
	raw, err := c.store.Load(ctx, k, c.posTTL, func(context.Context) ([]byte, error) {
		return []byte(rand.Text()), nil
	})
	if err != nil || len(raw) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "features edition epoch lookup degraded", "error", err)
		}
		return "", false
	}
	return string(raw), true
}

func cloneEdition(ed Edition) Edition {
	out := ed
	if ed.Features != nil {
		out.Features = maps.Clone(ed.Features)
	}
	return out
}

func (c *CachedEditionStore) UpsertEdition(ctx context.Context, ed Edition) error {
	if err := c.inner.UpsertEdition(ctx, ed); err != nil {
		return err
	}
	if k, err := editionKey(strings.TrimSpace(ed.ID)); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
	return nil
}

func (c *CachedEditionStore) GetEdition(ctx context.Context, id string) (Edition, bool, error) {
	id = strings.TrimSpace(id)
	if !c.active(ctx) || id == "" {
		return c.inner.GetEdition(ctx, id)
	}
	k, err := editionKey(id)
	if err != nil {
		return c.inner.GetEdition(ctx, id)
	}
	typed, err := kcache.NewTyped[kcache.Entry[Edition]](c.store)
	if err != nil {
		return c.inner.GetEdition(ctx, id)
	}
	if entry, hit, gerr := typed.Get(ctx, k); gerr == nil && hit {
		if !entry.Found {
			return Edition{}, false, nil
		}
		return cloneEdition(entry.Value), true, nil
	}
	ed, found, err := c.inner.GetEdition(ctx, id)
	if err != nil {
		return Edition{}, false, err
	}
	ttl := c.negTTL
	if found {
		ttl = c.posTTL
	}
	_ = typed.Set(ctx, k, kcache.Entry[Edition]{Found: found, Value: cloneEdition(ed)}, ttl)
	return ed, found, nil
}

func (c *CachedEditionStore) ListEditions(ctx context.Context) ([]Edition, error) {
	return c.inner.ListEditions(ctx)
}

func (c *CachedEditionStore) DeleteEdition(ctx context.Context, id string) error {
	if err := c.inner.DeleteEdition(ctx, id); err != nil {
		return err
	}
	var keys []kcache.Key
	if k, err := editionKey(strings.TrimSpace(id)); err == nil {
		keys = append(keys, k)
	}
	if vk, err := edVerKey(); err == nil {
		keys = append(keys, vk)
	}
	_ = uow.CacheInvalidateAfterCommit(ctx, c.store, keys...)
	return nil
}

func (c *CachedEditionStore) AssignTenantEdition(ctx context.Context, tenantID, editionID string) error {
	if err := c.inner.AssignTenantEdition(ctx, tenantID, editionID); err != nil {
		return err
	}
	tid := strings.TrimSpace(tenantID)
	if kcache.BackendOf(c.store) == "nop" {
		return nil
	}
	vk, err := edVerKey()
	if err != nil {
		return nil
	}
	_ = uow.AfterCommit(ctx, func(hctx context.Context) error {
		raw, hit, gerr := c.store.Get(hctx, vk)
		if gerr != nil {
			return c.store.Delete(hctx, vk)
		}
		if !hit || len(raw) == 0 {
			return nil
		}
		tk, terr := tenantEdKey(tid, string(raw))
		if terr != nil {
			return c.store.Delete(hctx, vk)
		}
		return c.store.Delete(hctx, tk)
	})
	return nil
}

func (c *CachedEditionStore) GetTenantEdition(ctx context.Context, tenantID string) (string, bool, error) {
	tid := strings.TrimSpace(tenantID)
	if !c.active(ctx) || tid == "" {
		return c.inner.GetTenantEdition(ctx, tid)
	}
	edver, ok := c.loadEdVer(ctx)
	if !ok {
		return c.inner.GetTenantEdition(ctx, tid)
	}
	k, err := tenantEdKey(tid, edver)
	if err != nil {
		return c.inner.GetTenantEdition(ctx, tid)
	}
	typed, err := kcache.NewTyped[kcache.Entry[string]](c.store)
	if err != nil {
		return c.inner.GetTenantEdition(ctx, tid)
	}
	if entry, hit, gerr := typed.Get(ctx, k); gerr == nil && hit {
		return entry.Value, entry.Found, nil
	}
	edID, found, err := c.inner.GetTenantEdition(ctx, tid)
	if err != nil {
		return "", false, err
	}
	ttl := c.negTTL
	if found {
		ttl = c.posTTL
	}
	_ = typed.Set(ctx, k, kcache.Entry[string]{Found: found, Value: edID}, ttl)
	return edID, found, nil
}

func (c *CachedEditionStore) SetTenantOverride(ctx context.Context, tenantID, featureName, value string) error {
	if err := c.inner.SetTenantOverride(ctx, tenantID, featureName, value); err != nil {
		return err
	}
	if k, err := tenantOverridesKey(strings.TrimSpace(tenantID)); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
	return nil
}

func (c *CachedEditionStore) DeleteTenantOverride(ctx context.Context, tenantID, featureName string) error {
	if err := c.inner.DeleteTenantOverride(ctx, tenantID, featureName); err != nil {
		return err
	}
	if k, err := tenantOverridesKey(strings.TrimSpace(tenantID)); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
	return nil
}

func (c *CachedEditionStore) ListTenantOverrides(ctx context.Context, tenantID string) (map[string]string, error) {
	tid := strings.TrimSpace(tenantID)
	if !c.active(ctx) || tid == "" {
		return c.inner.ListTenantOverrides(ctx, tid)
	}
	k, err := tenantOverridesKey(tid)
	if err != nil {
		return c.inner.ListTenantOverrides(ctx, tid)
	}
	res, err := uow.CacheReadThrough(ctx, c.store, k, c.posTTL, func(lctx context.Context) (map[string]string, error) {
		return c.inner.ListTenantOverrides(lctx, tid)
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		return map[string]string{}, nil
	}
	return maps.Clone(res), nil
}

var _ EditionStore = (*CachedEditionStore)(nil)
