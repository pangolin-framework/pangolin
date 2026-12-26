package organization

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const defaultScopeCacheTTL = 30 * time.Second

type orgCachedSnapshot struct {
	Snapshot  Snapshot `json:"s"`
	ParentVer string   `json:"pv,omitempty"`
}

func (s *Store) cacheStore() kcache.Store {
	return kcache.Effective(s.options.Cache)
}

func (s *Store) cacheTTL() time.Duration {
	if s.options.CacheTTL > 0 {
		return s.options.CacheTTL
	}
	return defaultScopeCacheTTL
}

func (s *Store) cacheActive() bool {
	return kcache.BackendOf(s.cacheStore()) != "nop"
}

func orgNodeVerKey(ref scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "ver", ref.Kind, ref.ID)
}

func orgSnapMemoKey(ref scope.ScopeRef, p scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "orgmemo", ref.Kind, ref.ID, p.Kind, p.ID)
}

func orgParentsMemoKey(ref scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "orgpmemo", ref.Kind, ref.ID)
}

func (s *Store) loadNodeVer(ctx context.Context, ref scope.ScopeRef) (string, bool) {
	vk, err := orgNodeVerKey(ref)
	if err != nil {
		return "", false
	}
	raw, err := s.cacheStore().Load(ctx, vk, s.cacheTTL(), func(context.Context) ([]byte, error) {
		return []byte(rand.Text()), nil
	})
	if err != nil || len(raw) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "organization scope cache version lookup degraded", "kind", ref.Kind, "error", err)
		}
		return "", false
	}
	return string(raw), true
}

func (s *Store) getNodeVer(ctx context.Context, ref scope.ScopeRef) (string, bool) {
	vk, err := orgNodeVerKey(ref)
	if err != nil {
		return "", false
	}
	raw, hit, err := s.cacheStore().Get(ctx, vk)
	if err != nil || !hit || len(raw) == 0 {
		return "", false
	}
	return string(raw), true
}

// InvalidateScopeCache deletes the node version stamp in O(1) after commit and
// clears any matching per-request memo entries.
func (s *Store) InvalidateScopeCache(ctx context.Context, refs ...scope.ScopeRef) error {
	if s == nil || len(refs) == 0 {
		return nil
	}
	var verKeys []kcache.Key
	var memoKeys []kcache.Key
	b, hasBinding := scope.Current(ctx)
	for _, ref := range refs {
		if scope.Validate(ref) != nil {
			continue
		}
		if vk, err := orgNodeVerKey(ref); err == nil {
			verKeys = append(verKeys, vk)
		}
		if mk, err := orgParentsMemoKey(ref); err == nil {
			memoKeys = append(memoKeys, mk)
		}
		if hasBinding {
			if mk, err := orgSnapMemoKey(ref, b.Principal); err == nil {
				memoKeys = append(memoKeys, mk)
			}
		}
	}
	if len(memoKeys) > 0 {
		kcache.MemoDelete(ctx, memoKeys...)
	}
	if !s.cacheActive() || len(verKeys) == 0 {
		return nil
	}
	return uow.CacheInvalidateAfterCommit(ctx, s.cacheStore(), verKeys...)
}

func (s *Store) readCachedSnapshot(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (Snapshot, kcache.Key, string, string, bool) {
	if uow.InWriteTransaction(ctx) {
		return Snapshot{}, kcache.Key{}, "", "", false
	}
	if mk, err := orgSnapMemoKey(ref, p); err == nil {
		if snap, ok := kcache.MemoGet[Snapshot](ctx, mk); ok {
			return snap, kcache.Key{}, "", "", true
		}
	}
	if !s.cacheActive() {
		return Snapshot{}, kcache.Key{}, "", "", false
	}
	nodeVer, ok := s.loadNodeVer(ctx, ref)
	if !ok {
		return Snapshot{}, kcache.Key{}, "", "", false
	}
	tenantRef := scope.ScopeRef{TenantID: ref.TenantID, Kind: "tenant", ID: ref.TenantID}
	tenantVer, ok := s.loadNodeVer(ctx, tenantRef)
	if !ok {
		return Snapshot{}, kcache.Key{}, "", "", false
	}
	ck, err := kcache.NewKey("scope", ref.TenantID, "orgsnap", ref.Kind, ref.ID, nodeVer, tenantVer, p.Kind, p.ID)
	if err != nil {
		return Snapshot{}, kcache.Key{}, "", "", false
	}
	raw, hit, err := s.cacheStore().Get(ctx, ck)
	if err != nil {
		slog.WarnContext(ctx, "organization scope cache read degraded", "kind", ref.Kind, "error", err)
		return Snapshot{}, ck, nodeVer, tenantVer, false
	}
	if !hit {
		return Snapshot{}, ck, nodeVer, tenantVer, false
	}
	var cached orgCachedSnapshot
	if json.Unmarshal(raw, &cached) != nil {
		return Snapshot{}, ck, nodeVer, tenantVer, false
	}
	if cached.Snapshot.ParentID != "" {
		parentRef := scope.ScopeRef{TenantID: ref.TenantID, Kind: "org.enterprise", ID: cached.Snapshot.ParentID}
		pver, ok := s.getNodeVer(ctx, parentRef)
		if !ok || pver != cached.ParentVer {
			return Snapshot{}, ck, nodeVer, tenantVer, false
		}
	}
	if mk, err := orgSnapMemoKey(ref, p); err == nil {
		kcache.MemoSet(ctx, mk, cached.Snapshot)
	}
	return cached.Snapshot, ck, nodeVer, tenantVer, true
}

func (s *Store) storeCachedSnapshot(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef, ck kcache.Key, snap Snapshot) {
	if uow.InWriteTransaction(ctx) {
		return
	}
	if mk, err := orgSnapMemoKey(ref, p); err == nil {
		kcache.MemoSet(ctx, mk, snap)
	}
	if !s.cacheActive() || ck.Namespace == "" {
		return
	}
	entry := orgCachedSnapshot{Snapshot: snap}
	if snap.ParentID != "" {
		parentRef := scope.ScopeRef{TenantID: ref.TenantID, Kind: "org.enterprise", ID: snap.ParentID}
		pver, ok := s.loadNodeVer(ctx, parentRef)
		if !ok {
			return
		}
		entry.ParentVer = pver
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return
	}
	if err := s.cacheStore().Set(ctx, ck, encoded, s.cacheTTL()); err != nil {
		slog.WarnContext(ctx, "organization scope cache write skipped", "kind", ref.Kind, "error", err)
	}
}

func (s *Store) readCachedParents(ctx context.Context, ref scope.ScopeRef) ([]scope.ParentLink, kcache.Key, bool) {
	if uow.InWriteTransaction(ctx) {
		return nil, kcache.Key{}, false
	}
	if mk, err := orgParentsMemoKey(ref); err == nil {
		if links, ok := kcache.MemoGet[[]scope.ParentLink](ctx, mk); ok {
			return slices.Clone(links), kcache.Key{}, true
		}
	}
	if !s.cacheActive() {
		return nil, kcache.Key{}, false
	}
	nodeVer, ok := s.loadNodeVer(ctx, ref)
	if !ok {
		return nil, kcache.Key{}, false
	}
	ck, err := kcache.NewKey("scope", ref.TenantID, "parents", ref.Kind, ref.ID, nodeVer)
	if err != nil {
		return nil, kcache.Key{}, false
	}
	raw, hit, err := s.cacheStore().Get(ctx, ck)
	if err != nil || !hit {
		return nil, ck, false
	}
	var links []scope.ParentLink
	if json.Unmarshal(raw, &links) != nil {
		return nil, ck, false
	}
	if mk, err := orgParentsMemoKey(ref); err == nil {
		kcache.MemoSet(ctx, mk, slices.Clone(links))
	}
	return links, ck, true
}

func (s *Store) storeCachedParents(ctx context.Context, ref scope.ScopeRef, ck kcache.Key, links []scope.ParentLink) {
	if uow.InWriteTransaction(ctx) {
		return
	}
	if mk, err := orgParentsMemoKey(ref); err == nil {
		kcache.MemoSet(ctx, mk, slices.Clone(links))
	}
	if !s.cacheActive() || ck.Namespace == "" {
		return
	}
	if encoded, err := json.Marshal(links); err == nil {
		_ = s.cacheStore().Set(ctx, ck, encoded, s.cacheTTL())
	}
}
