package features

import (
	"context"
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

// CachedEditionStore wraps an EditionStore with version-stamped distributed
// caching and an O(1) global edition epoch (edver) so PlanEvaluator.Resolve
// hits 0 DB queries on warm caches and slow readers cannot poison post-commit
// invalidations.
type CachedEditionStore struct {
	inner       EditionStore
	store       kcache.Store
	posTTL      time.Duration
	negTTL      time.Duration
	explicitTTL time.Duration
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

// WithEditionCacheEpochTTL overrides the TTL for edition/tenant epoch stamp
// keys (default max(posTTL*4, 5m)).
func WithEditionCacheEpochTTL(d time.Duration) CachedEditionStoreOption {
	return func(c *CachedEditionStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.explicitTTL = d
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
// A non-positive ttl retains the default edition cache TTL for compatibility.
func WithPlanCache(store kcache.Store, ttl time.Duration, opts ...CachedEditionStoreOption) PlanEvaluatorOption {
	return func(e *PlanEvaluator) error {
		if kcache.IsNilStore(store) {
			return ErrInvalid
		}
		var allOpts []CachedEditionStoreOption
		if ttl > 0 {
			allOpts = append(allOpts, WithEditionCacheTTL(ttl))
		}
		allOpts = append(allOpts, opts...)
		wrapped, err := NewCachedEditionStore(e.store, store, allOpts...)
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

func (c *CachedEditionStore) epochTTL() time.Duration {
	return kcache.EffectiveEpochTTL(c.posTTL, c.explicitTTL)
}

func edVerKey() (kcache.Key, error) { return kcache.HostKey("features", "edver", "global") }
func editionVerKey(id string) (kcache.Key, error) {
	return kcache.HostKey("features", "editemver", id)
}
func tenantEdVerKey(tenantID string) (kcache.Key, error) {
	return kcache.NewKey("features", tenantID, "tedver", "binding")
}
func tenantOverridesVerKey(tenantID string) (kcache.Key, error) {
	return kcache.NewKey("features", tenantID, "tovver", "all")
}

func (c *CachedEditionStore) loadEdVer(ctx context.Context) (string, bool) {
	k, err := edVerKey()
	if err != nil {
		return "", false
	}
	ver, err := kcache.LoadEpoch(ctx, c.store, k, c.epochTTL())
	if err != nil || ver == "" {
		if err != nil {
			slog.WarnContext(ctx, "features edition epoch lookup degraded", "error", err)
		}
		return "", false
	}
	return ver, true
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
	if k, err := editionVerKey(strings.TrimSpace(ed.ID)); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
	return nil
}

func (c *CachedEditionStore) GetEdition(ctx context.Context, id string) (Edition, bool, error) {
	id = strings.TrimSpace(id)
	if !c.active(ctx) || id == "" {
		return c.inner.GetEdition(ctx, id)
	}
	vk, err := editionVerKey(id)
	if err != nil {
		return c.inner.GetEdition(ctx, id)
	}
	entry, err := uow.CacheReadStamped(ctx, c.store, vk, func(ver string) (kcache.Key, error) {
		return kcache.HostKey("features", "edition", id, ver)
	}, c.posTTL, c.negTTL, func(lctx context.Context) (kcache.Entry[Edition], error) {
		ed, found, gerr := c.inner.GetEdition(lctx, id)
		if gerr != nil {
			return kcache.Entry[Edition]{}, gerr
		}
		return kcache.Entry[Edition]{Found: found, Value: cloneEdition(ed)}, nil
	}, uow.WithEpochTTL(c.epochTTL()))
	if err != nil {
		return Edition{}, false, err
	}
	if !entry.Found {
		return Edition{}, false, nil
	}
	return cloneEdition(entry.Value), true, nil
}

func (c *CachedEditionStore) ListEditions(ctx context.Context) ([]Edition, error) {
	return c.inner.ListEditions(ctx)
}

func (c *CachedEditionStore) ListEditionsPage(ctx context.Context, q EditionPageQuery) ([]Edition, int64, error) {
	if ps, ok := c.inner.(PagedEditionStore); ok {
		return ps.ListEditionsPage(ctx, q)
	}
	if ctx == nil || q.Limit <= 0 || q.Offset < 0 {
		return nil, 0, ErrInvalid
	}
	all, err := c.inner.ListEditions(ctx)
	if err != nil {
		return nil, 0, err
	}
	total := int64(len(all))
	var out []Edition
	switch {
	case q.After != nil:
		for _, ed := range all {
			if ed.Code > q.After.Code || (ed.Code == q.After.Code && ed.ID > q.After.ID) {
				out = append(out, ed)
				if len(out) >= q.Limit {
					break
				}
			}
		}
	case q.Offset < len(all):
		end := min(len(all), q.Offset+q.Limit)
		out = append([]Edition(nil), all[q.Offset:end]...)
	}
	return out, total, nil
}

func (c *CachedEditionStore) DeleteEdition(ctx context.Context, id string) error {
	if err := c.inner.DeleteEdition(ctx, id); err != nil {
		return err
	}
	var keys []kcache.Key
	if k, err := editionVerKey(strings.TrimSpace(id)); err == nil {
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
	if k, err := tenantEdVerKey(tid); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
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
	vk, err := tenantEdVerKey(tid)
	if err != nil {
		return c.inner.GetTenantEdition(ctx, tid)
	}
	entry, err := uow.CacheReadStamped(ctx, c.store, vk, func(tedver string) (kcache.Key, error) {
		return kcache.NewKey("features", tid, "ted", edver, tedver, "binding")
	}, c.posTTL, c.negTTL, func(lctx context.Context) (kcache.Entry[string], error) {
		edID, found, gerr := c.inner.GetTenantEdition(lctx, tid)
		if gerr != nil {
			return kcache.Entry[string]{}, gerr
		}
		return kcache.Entry[string]{Found: found, Value: edID}, nil
	}, uow.WithEpochTTL(c.epochTTL()))
	if err != nil {
		return "", false, err
	}
	return entry.Value, entry.Found, nil
}

func (c *CachedEditionStore) SetTenantOverride(ctx context.Context, tenantID, featureName, value string) error {
	if err := c.inner.SetTenantOverride(ctx, tenantID, featureName, value); err != nil {
		return err
	}
	if k, err := tenantOverridesVerKey(strings.TrimSpace(tenantID)); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
	return nil
}

func (c *CachedEditionStore) DeleteTenantOverride(ctx context.Context, tenantID, featureName string) error {
	if err := c.inner.DeleteTenantOverride(ctx, tenantID, featureName); err != nil {
		return err
	}
	if k, err := tenantOverridesVerKey(strings.TrimSpace(tenantID)); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, c.store, k)
	}
	return nil
}

func (c *CachedEditionStore) ListTenantOverrides(ctx context.Context, tenantID string) (map[string]string, error) {
	tid := strings.TrimSpace(tenantID)
	if !c.active(ctx) || tid == "" {
		return c.inner.ListTenantOverrides(ctx, tid)
	}
	vk, err := tenantOverridesVerKey(tid)
	if err != nil {
		return c.inner.ListTenantOverrides(ctx, tid)
	}
	entry, err := uow.CacheReadStamped(ctx, c.store, vk, func(ver string) (kcache.Key, error) {
		return kcache.NewKey("features", tid, "tov", ver, "all")
	}, c.posTTL, c.negTTL, func(lctx context.Context) (kcache.Entry[map[string]string], error) {
		ov, gerr := c.inner.ListTenantOverrides(lctx, tid)
		if gerr != nil {
			return kcache.Entry[map[string]string]{}, gerr
		}
		if ov == nil {
			ov = map[string]string{}
		}
		return kcache.Entry[map[string]string]{Found: true, Value: ov}, nil
	}, uow.WithEpochTTL(c.epochTTL()))
	if err != nil {
		return nil, err
	}
	if entry.Value == nil {
		return map[string]string{}, nil
	}
	return maps.Clone(entry.Value), nil
}

var _ EditionStore = (*CachedEditionStore)(nil)
