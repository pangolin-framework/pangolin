package hierarchy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const defaultHierarchyCacheTTL = 30 * time.Second

type cachedHierarchySnapshot struct {
	Snapshot     Snapshot          `json:"s"`
	AncestorVers map[string]string `json:"av,omitempty"`
}

func (p *Provider) cacheStore() kcache.Store {
	return kcache.Effective(p.cfg.Cache)
}

func (p *Provider) cacheTTL() time.Duration {
	if p.cfg.CacheTTL > 0 {
		return p.cfg.CacheTTL
	}
	return defaultHierarchyCacheTTL
}

func (p *Provider) cacheActive() bool {
	return kcache.BackendOf(p.cacheStore()) != "nop"
}

func hierarchyVerKey(ref scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "ver", ref.Kind, ref.ID)
}

func keyScopeDigest(ctx context.Context, principal scope.PrincipalRef) string {
	if !isAPIKeyPrincipal(principal) {
		return "n"
	}
	sc, ok := identity.KeyScope(ctx)
	if !ok {
		return "none"
	}
	raw, _ := json.Marshal(sc)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func hierarchyMemoKey(ctx context.Context, ref scope.ScopeRef, principal scope.PrincipalRef, anonymous bool) (kcache.Key, error) {
	mode := "u"
	if anonymous {
		mode = "a"
	}
	return kcache.NewKey("scope", ref.TenantID, "hmemo", ref.Kind, ref.ID, mode, principal.Kind, principal.ID, keyScopeDigest(ctx, principal))
}

func hierarchyParentsMemoKey(ref scope.ScopeRef, principal scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "hpmemo", ref.Kind, ref.ID, principal.Kind, principal.ID)
}

func (p *Provider) loadVer(ctx context.Context, ref scope.ScopeRef) (string, bool) {
	vk, err := hierarchyVerKey(ref)
	if err != nil {
		return "", false
	}
	raw, err := p.cacheStore().Load(ctx, vk, p.cacheTTL(), func(context.Context) ([]byte, error) {
		return []byte(rand.Text()), nil
	})
	if err != nil || len(raw) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "hierarchy cache version lookup degraded", "kind", ref.Kind, "error", err)
		}
		return "", false
	}
	return string(raw), true
}

func clearHierarchyMemo(ctx context.Context, ref scope.ScopeRef) {
	b, ok := scope.Current(ctx)
	if !ok {
		return
	}
	var keys []kcache.Key
	if mk, err := hierarchyMemoKey(ctx, ref, b.Principal, false); err == nil {
		keys = append(keys, mk)
	}
	if mk, err := hierarchyMemoKey(ctx, ref, b.Principal, true); err == nil {
		keys = append(keys, mk)
	}
	if mk, err := hierarchyParentsMemoKey(ref, b.Principal); err == nil {
		keys = append(keys, mk)
	}
	if len(keys) > 0 {
		kcache.MemoDelete(ctx, keys...)
	}
}

// InvalidateNode removes the node version stamp in O(1) after commit and clears
// any matching per-request memo entry.
func (p *Provider) InvalidateNode(ctx context.Context, ref scope.ScopeRef) error {
	if p == nil || scope.Validate(ref) != nil {
		return nil
	}
	clearHierarchyMemo(ctx, ref)
	vk, err := hierarchyVerKey(ref)
	if err != nil {
		return nil
	}
	if !p.cacheActive() {
		return nil
	}
	return uow.CacheInvalidateAfterCommit(ctx, p.cacheStore(), vk)
}

func (p *Provider) readCachedSnapshot(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef, anonymous bool) (Snapshot, kcache.Key, bool) {
	if uow.InWriteTransaction(ctx) {
		return Snapshot{}, kcache.Key{}, false
	}
	mk, mkErr := hierarchyMemoKey(ctx, ref, principal, anonymous)
	if mkErr == nil {
		if snap, ok := kcache.MemoGet[Snapshot](ctx, mk); ok {
			return snap, kcache.Key{}, true
		}
	}
	if !p.cacheActive() {
		return Snapshot{}, kcache.Key{}, false
	}
	nodeVer, ok := p.loadVer(ctx, ref)
	if !ok {
		return Snapshot{}, kcache.Key{}, false
	}
	mode := "u"
	if anonymous {
		mode = "a"
	}
	ck, err := kcache.NewKey("scope", ref.TenantID, "hsnap", ref.Kind, ref.ID, nodeVer, mode, principal.Kind, principal.ID, keyScopeDigest(ctx, principal))
	if err != nil {
		return Snapshot{}, kcache.Key{}, false
	}
	raw, hit, err := p.cacheStore().Get(ctx, ck)
	if err != nil {
		slog.WarnContext(ctx, "hierarchy cache read degraded", "kind", ref.Kind, "error", err)
		return Snapshot{}, ck, false
	}
	if !hit {
		return Snapshot{}, ck, false
	}
	var cached cachedHierarchySnapshot
	if json.Unmarshal(raw, &cached) != nil {
		return Snapshot{}, ck, false
	}
	if len(cached.AncestorVers) > 0 {
		keys := make([]kcache.Key, 0, len(cached.AncestorVers))
		want := make(map[kcache.Key]string, len(cached.AncestorVers))
		for _, anc := range cached.Snapshot.Ancestors {
			if anc.Ref.Kind == "tenant" {
				continue
			}
			av, exists := cached.AncestorVers[anc.Ref.Kind+"/"+anc.Ref.ID]
			if !exists {
				return Snapshot{}, ck, false
			}
			vk, kerr := hierarchyVerKey(anc.Ref)
			if kerr != nil {
				return Snapshot{}, ck, false
			}
			keys = append(keys, vk)
			want[vk] = av
		}
		if len(keys) > 0 {
			got, gerr := p.cacheStore().GetMany(ctx, keys)
			if gerr != nil {
				return Snapshot{}, ck, false
			}
			for vk, expected := range want {
				rawVer, exists := got[vk]
				if !exists || string(rawVer) != expected {
					return Snapshot{}, ck, false
				}
			}
		}
	}
	if mkErr == nil {
		kcache.MemoSet(ctx, mk, cached.Snapshot)
	}
	return cached.Snapshot, ck, true
}

func (p *Provider) storeCachedSnapshot(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef, anonymous bool, ck kcache.Key, snap Snapshot) {
	if uow.InWriteTransaction(ctx) {
		return
	}
	if mk, err := hierarchyMemoKey(ctx, ref, principal, anonymous); err == nil {
		kcache.MemoSet(ctx, mk, snap)
	}
	if !p.cacheActive() || ck.Namespace == "" {
		return
	}
	ancVers := make(map[string]string, len(snap.Ancestors))
	for _, anc := range snap.Ancestors {
		if anc.Ref.Kind == "tenant" {
			continue
		}
		av, ok := p.loadVer(ctx, anc.Ref)
		if !ok {
			return
		}
		ancVers[anc.Ref.Kind+"/"+anc.Ref.ID] = av
	}
	encoded, err := json.Marshal(cachedHierarchySnapshot{
		Snapshot:     snap,
		AncestorVers: ancVers,
	})
	if err != nil {
		return
	}
	if err := p.cacheStore().Set(ctx, ck, encoded, p.cacheTTL()); err != nil {
		slog.WarnContext(ctx, "hierarchy cache write skipped", "kind", ref.Kind, "error", err)
	}
}

func (p *Provider) readCachedParents(ctx context.Context, b scope.ScopeBinding) ([]scope.ParentLink, kcache.Key, bool) {
	if uow.InWriteTransaction(ctx) {
		return nil, kcache.Key{}, false
	}
	if mk, err := hierarchyParentsMemoKey(b.Ref, b.Principal); err == nil {
		if links, ok := kcache.MemoGet[[]scope.ParentLink](ctx, mk); ok {
			return slices.Clone(links), kcache.Key{}, true
		}
	}
	if !p.cacheActive() {
		return nil, kcache.Key{}, false
	}
	nodeVer, ok := p.loadVer(ctx, b.Ref)
	if !ok {
		return nil, kcache.Key{}, false
	}
	ck, err := kcache.NewKey("scope", b.Ref.TenantID, "hparents", b.Ref.Kind, b.Ref.ID, nodeVer, b.Principal.Kind, b.Principal.ID)
	if err != nil {
		return nil, kcache.Key{}, false
	}
	raw, hit, err := p.cacheStore().Get(ctx, ck)
	if err != nil || !hit {
		return nil, ck, false
	}
	var links []scope.ParentLink
	if json.Unmarshal(raw, &links) != nil {
		return nil, ck, false
	}
	if mk, err := hierarchyParentsMemoKey(b.Ref, b.Principal); err == nil {
		kcache.MemoSet(ctx, mk, slices.Clone(links))
	}
	return links, ck, true
}

func (p *Provider) storeCachedParents(ctx context.Context, b scope.ScopeBinding, ck kcache.Key, links []scope.ParentLink) {
	if uow.InWriteTransaction(ctx) {
		return
	}
	if mk, err := hierarchyParentsMemoKey(b.Ref, b.Principal); err == nil {
		kcache.MemoSet(ctx, mk, slices.Clone(links))
	}
	if !p.cacheActive() || ck.Namespace == "" {
		return
	}
	if encoded, err := json.Marshal(links); err == nil {
		_ = p.cacheStore().Set(ctx, ck, encoded, p.cacheTTL())
	}
}

func (s *DeclarativeStore) invalidateNode(ctx context.Context, ref scope.ScopeRef) {
	clearHierarchyMemo(ctx, ref)
	if s == nil || s.cache == nil || kcache.BackendOf(s.cache) == "nop" {
		return
	}
	if vk, err := hierarchyVerKey(ref); err == nil {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cache, vk)
	}
}
