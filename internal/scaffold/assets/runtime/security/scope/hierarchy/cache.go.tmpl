package hierarchy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

type hierarchyReadState struct {
	ck           kcache.Key
	nodeVerKey   kcache.Key
	nodeVer      string
	tenantMemKey kcache.Key
	tenantMemVer string
	hasTenantMem bool
	preAncVers   map[string]string
	preAncKeys   map[string]kcache.Key
	distAllowed  bool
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

func (p *Provider) epochTTL() time.Duration {
	return kcache.EffectiveEpochTTL(p.cacheTTL(), p.cfg.CacheEpochTTL)
}

func (p *Provider) cacheActive() bool {
	return kcache.BackendOf(p.cacheStore()) != "nop"
}

func (p *Provider) allowCrossRequestCache(ctx context.Context) bool {
	if !p.cacheActive() {
		return false
	}
	if scope.RequiresFreshAuthority(ctx) && !p.cfg.AllowCrossRequestAdmitCache {
		return false
	}
	return true
}

func hierarchyVerKey(ref scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "ver", ref.Kind, ref.ID)
}

func hierarchyAncHintKey(ref scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "hanc", ref.Kind, ref.ID)
}

func hierarchyTenantMemVerKey(tenantID string, principal scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("tenancy", tenantID, "memver", principal.Kind, principal.ID)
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

func (p *Provider) loadVerKey(ctx context.Context, vk kcache.Key) (string, bool) {
	ver, err := kcache.LoadEpoch(ctx, p.cacheStore(), vk, p.epochTTL())
	if err != nil || ver == "" {
		if err != nil {
			slog.WarnContext(ctx, "hierarchy cache version lookup degraded", "kind", vk.Kind, "error", err)
		}
		return "", false
	}
	return ver, true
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
	var keys []kcache.Key
	if vk, err := hierarchyVerKey(ref); err == nil {
		keys = append(keys, vk)
	}
	if hk, err := hierarchyAncHintKey(ref); err == nil {
		keys = append(keys, hk)
	}
	if len(keys) == 0 || !p.cacheActive() {
		return nil
	}
	return uow.CacheInvalidateAfterCommit(ctx, p.cacheStore(), keys...)
}

func (p *Provider) readCachedSnapshot(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef, anonymous bool) (Snapshot, hierarchyReadState, bool) {
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return Snapshot{}, hierarchyReadState{}, false
	}
	mk, mkErr := hierarchyMemoKey(ctx, ref, principal, anonymous)
	if mkErr == nil {
		if snap, ok := kcache.MemoGet[Snapshot](ctx, mk); ok {
			return snap, hierarchyReadState{}, true
		}
	}
	if !p.allowCrossRequestCache(ctx) {
		return Snapshot{}, hierarchyReadState{}, false
	}
	nvk, err := hierarchyVerKey(ref)
	if err != nil {
		return Snapshot{}, hierarchyReadState{}, false
	}
	nodeVer, ok := p.loadVerKey(ctx, nvk)
	if !ok {
		return Snapshot{}, hierarchyReadState{}, false
	}
	st := hierarchyReadState{
		nodeVerKey:  nvk,
		nodeVer:     nodeVer,
		preAncVers:  make(map[string]string),
		preAncKeys:  make(map[string]kcache.Key),
		distAllowed: true,
	}
	tenantMemVer := "anon"
	if !anonymous {
		tvk, terr := hierarchyTenantMemVerKey(ref.TenantID, principal)
		if terr != nil {
			return Snapshot{}, hierarchyReadState{}, false
		}
		tv, tok := p.loadVerKey(ctx, tvk)
		if !tok {
			return Snapshot{}, hierarchyReadState{}, false
		}
		st.tenantMemKey = tvk
		st.tenantMemVer = tv
		st.hasTenantMem = true
		tenantMemVer = tv
	}
	// Seqlock: pre-load known ancestor version stamps BEFORE DB read using cached hint.
	if hk, herr := hierarchyAncHintKey(ref); herr == nil {
		if rawHint, hhit, gerr := p.cacheStore().Get(ctx, hk); gerr == nil && hhit && len(rawHint) > 0 {
			var ancRefs []scope.ScopeRef
			if json.Unmarshal(rawHint, &ancRefs) == nil {
				for _, ar := range ancRefs {
					if ar.Kind == "tenant" || ar.TenantID != ref.TenantID {
						continue
					}
					if avk, aerr := hierarchyVerKey(ar); aerr == nil {
						if av, aok := p.loadVerKey(ctx, avk); aok {
							id := ar.Kind + "/" + ar.ID
							st.preAncVers[id] = av
							st.preAncKeys[id] = avk
						}
					}
				}
			}
		}
	}
	mode := "u"
	if anonymous {
		mode = "a"
	}
	ck, err := kcache.NewKey("scope", ref.TenantID, "hsnap", ref.Kind, ref.ID, nodeVer, tenantMemVer, mode, principal.Kind, principal.ID, keyScopeDigest(ctx, principal))
	if err != nil {
		return Snapshot{}, hierarchyReadState{}, false
	}
	st.ck = ck
	raw, hit, err := p.cacheStore().Get(ctx, ck)
	if err != nil {
		slog.WarnContext(ctx, "hierarchy cache read degraded", "kind", ref.Kind, "error", err)
		return Snapshot{}, st, false
	}
	if !hit {
		return Snapshot{}, st, false
	}
	var cached cachedHierarchySnapshot
	if json.Unmarshal(raw, &cached) != nil {
		return Snapshot{}, st, false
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
				return Snapshot{}, st, false
			}
			vk, kerr := hierarchyVerKey(anc.Ref)
			if kerr != nil {
				return Snapshot{}, st, false
			}
			keys = append(keys, vk)
			want[vk] = av
		}
		if len(keys) > 0 {
			got, gerr := p.cacheStore().GetMany(ctx, keys)
			if gerr != nil {
				return Snapshot{}, st, false
			}
			for vk, expected := range want {
				rawVer, exists := got[vk]
				if !exists || string(rawVer) != expected {
					return Snapshot{}, st, false
				}
			}
		}
	}
	if mkErr == nil {
		kcache.MemoSet(ctx, mk, cached.Snapshot)
	}
	return cached.Snapshot, st, true
}

func (p *Provider) confirmAncestors(ctx context.Context, tenantID string, missing []ancestorStamp) bool {
	if len(missing) == 0 {
		return true
	}
	err := p.withQueryer(ctx, tenantID, func(txCtx context.Context, q Queryer) error {
		for _, anc := range missing {
			rec, rerr := p.readCatalogRecord(txCtx, q, anc.Ref)
			if rerr != nil {
				return rerr
			}
			if rec.State != anc.State || rec.Version != anc.Version {
				return errors.New("ancestor changed during snapshot")
			}
		}
		return nil
	})
	return err == nil
}

func (p *Provider) storeCachedSnapshot(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef, anonymous bool, st hierarchyReadState, snap Snapshot) {
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return
	}
	if mk, err := hierarchyMemoKey(ctx, ref, principal, anonymous); err == nil {
		kcache.MemoSet(ctx, mk, snap)
	}
	if !st.distAllowed || st.ck.Namespace == "" || !p.cacheActive() {
		return
	}
	verifyKeys := []kcache.Key{st.nodeVerKey}
	wantVers := map[kcache.Key]string{st.nodeVerKey: st.nodeVer}
	if st.hasTenantMem {
		verifyKeys = append(verifyKeys, st.tenantMemKey)
		wantVers[st.tenantMemKey] = st.tenantMemVer
	}
	ancVers := make(map[string]string, len(snap.Ancestors))
	var missingConfirm []ancestorStamp
	var ancRefs []scope.ScopeRef
	for _, anc := range snap.Ancestors {
		if anc.Ref.Kind == "tenant" {
			continue
		}
		ancRefs = append(ancRefs, anc.Ref)
		id := anc.Ref.Kind + "/" + anc.Ref.ID
		if av, ok := st.preAncVers[id]; ok {
			ancVers[id] = av
			avk := st.preAncKeys[id]
			verifyKeys = append(verifyKeys, avk)
			wantVers[avk] = av
			continue
		}
		avk, kerr := hierarchyVerKey(anc.Ref)
		if kerr != nil {
			return
		}
		av, ok := p.loadVerKey(ctx, avk)
		if !ok {
			return
		}
		ancVers[id] = av
		verifyKeys = append(verifyKeys, avk)
		wantVers[avk] = av
		missingConfirm = append(missingConfirm, anc)
	}
	if len(missingConfirm) > 0 {
		if hk, herr := hierarchyAncHintKey(ref); herr == nil {
			if encodedHint, jerr := json.Marshal(ancRefs); jerr == nil {
				_ = p.cacheStore().Set(ctx, hk, encodedHint, p.epochTTL())
			}
		}
		if !p.confirmAncestors(ctx, ref.TenantID, missingConfirm) {
			return
		}
	}
	// Seqlock verification: abort caching if ANY version stamp changed during the read.
	got, gerr := p.cacheStore().GetMany(ctx, verifyKeys)
	if gerr != nil {
		return
	}
	for vk, want := range wantVers {
		if raw, exists := got[vk]; !exists || string(raw) != want {
			return
		}
	}
	encoded, err := json.Marshal(cachedHierarchySnapshot{
		Snapshot:     snap,
		AncestorVers: ancVers,
	})
	if err != nil {
		return
	}
	if err := p.cacheStore().Set(ctx, st.ck, encoded, p.cacheTTL()); err != nil {
		slog.WarnContext(ctx, "hierarchy cache write skipped", "kind", ref.Kind, "error", err)
	}
}

func (p *Provider) readCachedParents(ctx context.Context, b scope.ScopeBinding) ([]scope.ParentLink, kcache.Key, bool) {
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return nil, kcache.Key{}, false
	}
	if mk, err := hierarchyParentsMemoKey(b.Ref, b.Principal); err == nil {
		if links, ok := kcache.MemoGet[[]scope.ParentLink](ctx, mk); ok {
			return slices.Clone(links), kcache.Key{}, true
		}
	}
	if !p.allowCrossRequestCache(ctx) {
		return nil, kcache.Key{}, false
	}
	nvk, err := hierarchyVerKey(b.Ref)
	if err != nil {
		return nil, kcache.Key{}, false
	}
	nodeVer, ok := p.loadVerKey(ctx, nvk)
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
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return
	}
	if mk, err := hierarchyParentsMemoKey(b.Ref, b.Principal); err == nil {
		kcache.MemoSet(ctx, mk, slices.Clone(links))
	}
	if !p.allowCrossRequestCache(ctx) || ck.Namespace == "" {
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
	var keys []kcache.Key
	if vk, err := hierarchyVerKey(ref); err == nil {
		keys = append(keys, vk)
	}
	if hk, err := hierarchyAncHintKey(ref); err == nil {
		keys = append(keys, hk)
	}
	if len(keys) > 0 {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cache, keys...)
	}
}
