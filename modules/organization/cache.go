package organization

import (
	"context"
	"encoding/json"
	"fmt"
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
	ParentID  string   `json:"pid,omitempty"`
	ParentVer string   `json:"pv,omitempty"`
}

type orgSnapReadState struct {
	ck           kcache.Key
	nodeVerKey   kcache.Key
	nodeVer      string
	tenantMemKey kcache.Key
	tenantMemVer string
	preParentID  string
	preParentKey kcache.Key
	preParentVer string
	distAllowed  bool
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

func (s *Store) epochTTL() time.Duration {
	return kcache.EffectiveEpochTTL(s.cacheTTL(), s.options.CacheEpochTTL)
}

func (s *Store) cacheCleanupTimeout() time.Duration {
	if s.options.CacheCleanupTimeout > 0 {
		return s.options.CacheCleanupTimeout
	}
	return time.Second
}

func (s *Store) cacheActive() bool {
	return kcache.BackendOf(s.cacheStore()) != "nop"
}

func orgNodeVerKey(ref scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "ver", ref.Kind, ref.ID)
}

func orgParentHintKey(ref scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "orgphint", ref.Kind, ref.ID)
}

func tenantMemVerKey(tenantID string, p scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("tenancy", tenantID, "memver", p.Kind, p.ID)
}

func orgSnapMemoKey(ref scope.ScopeRef, p scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "orgmemo", ref.Kind, ref.ID, p.Kind, p.ID)
}

func orgParentsMemoKey(ref scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("scope", ref.TenantID, "orgpmemo", ref.Kind, ref.ID)
}

func (s *Store) loadVerKey(ctx context.Context, vk kcache.Key) (string, bool) {
	ver, err := kcache.LoadEpoch(ctx, s.cacheStore(), vk, s.epochTTL())
	if err != nil || ver == "" {
		if err != nil {
			slog.WarnContext(ctx, "organization scope cache version lookup degraded", "kind", vk.Kind, "error", err)
		}
		return "", false
	}
	return ver, true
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
		if hk, err := orgParentHintKey(ref); err == nil {
			verKeys = append(verKeys, hk)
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

func (s *Store) allowCrossRequestCache(ctx context.Context) bool {
	if !s.cacheActive() {
		return false
	}
	if scope.RequiresFreshAuthority(ctx) && !s.options.AllowCrossRequestAdmitCache {
		return false
	}
	return true
}

func (s *Store) readCachedSnapshot(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (Snapshot, orgSnapReadState, bool) {
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return Snapshot{}, orgSnapReadState{}, false
	}
	if mk, err := orgSnapMemoKey(ref, p); err == nil {
		if snap, ok := kcache.MemoGet[Snapshot](ctx, mk); ok {
			return snap, orgSnapReadState{}, true
		}
	}
	if !s.allowCrossRequestCache(ctx) {
		return Snapshot{}, orgSnapReadState{}, false
	}
	nvk, err1 := orgNodeVerKey(ref)
	tvk, err2 := tenantMemVerKey(ref.TenantID, p)
	if err1 != nil || err2 != nil {
		return Snapshot{}, orgSnapReadState{}, false
	}
	nodeVer, ok := s.loadVerKey(ctx, nvk)
	if !ok {
		return Snapshot{}, orgSnapReadState{}, false
	}
	tenantMemVer, ok := s.loadVerKey(ctx, tvk)
	if !ok {
		return Snapshot{}, orgSnapReadState{}, false
	}
	st := orgSnapReadState{
		nodeVerKey:   nvk,
		nodeVer:      nodeVer,
		tenantMemKey: tvk,
		tenantMemVer: tenantMemVer,
		distAllowed:  true,
	}
	// Seqlock: pre-load parent enterprise version stamp BEFORE DB read using cached hint.
	if hk, herr := orgParentHintKey(ref); herr == nil {
		if rawHint, hhit, gerr := s.cacheStore().Get(ctx, hk); gerr == nil && hhit && len(rawHint) > 0 {
			pid := string(rawHint)
			parentRef := scope.ScopeRef{TenantID: ref.TenantID, Kind: "org.enterprise", ID: pid}
			if pvk, perr := orgNodeVerKey(parentRef); perr == nil {
				if pver, pok := s.loadVerKey(ctx, pvk); pok {
					st.preParentID = pid
					st.preParentKey = pvk
					st.preParentVer = pver
				}
			}
		}
	}
	ck, err := kcache.NewKey("scope", ref.TenantID, "orgsnap", ref.Kind, ref.ID, nodeVer, tenantMemVer, p.Kind, p.ID)
	if err != nil {
		return Snapshot{}, orgSnapReadState{}, false
	}
	st.ck = ck
	raw, hit, err := s.cacheStore().Get(ctx, ck)
	if err != nil {
		slog.WarnContext(ctx, "organization scope cache read degraded", "kind", ref.Kind, "error", err)
		return Snapshot{}, st, false
	}
	if !hit {
		return Snapshot{}, st, false
	}
	var cached orgCachedSnapshot
	if json.Unmarshal(raw, &cached) != nil {
		return Snapshot{}, st, false
	}
	if cached.ParentID != "" {
		parentRef := scope.ScopeRef{TenantID: ref.TenantID, Kind: "org.enterprise", ID: cached.ParentID}
		pver, ok := s.getNodeVer(ctx, parentRef)
		if !ok || pver != cached.ParentVer {
			return Snapshot{}, st, false
		}
	}
	if mk, err := orgSnapMemoKey(ref, p); err == nil {
		kcache.MemoSet(ctx, mk, cached.Snapshot)
	}
	return cached.Snapshot, st, true
}

func (s *Store) confirmParentState(ctx context.Context, tenantID, parentID, wantState string, wantVer int64) bool {
	tx, err := s.authority.BeginReadTx(ctx)
	if err != nil {
		return false
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cacheCleanupTimeout())
		defer cancel()
		_ = tx.Rollback(clean)
	}()
	d := s.dialect
	q := fmt.Sprintf("SELECT state, version FROM %s WHERE tenant_id=%s AND scope_kind='org.enterprise' AND scope_id=%s",
		s.tbl("pangolin", "resource_scopes"), d.Placeholder(1), d.Placeholder(2))
	var st string
	var ver int64
	if err := tx.QueryRow(ctx, q, tenantID, parentID).Scan(&st, &ver); err != nil {
		return false
	}
	return st == wantState && ver == wantVer
}

func (s *Store) storeCachedSnapshot(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef, st orgSnapReadState, snap Snapshot) {
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return
	}
	if mk, err := orgSnapMemoKey(ref, p); err == nil {
		kcache.MemoSet(ctx, mk, snap)
	}
	if !st.distAllowed || st.ck.Namespace == "" || !s.cacheActive() {
		return
	}
	entry := orgCachedSnapshot{Snapshot: snap, ParentID: snap.ParentID}
	verifyKeys := []kcache.Key{st.nodeVerKey, st.tenantMemKey}
	wantVers := map[kcache.Key]string{
		st.nodeVerKey:   st.nodeVer,
		st.tenantMemKey: st.tenantMemVer,
	}
	if snap.ParentID != "" {
		parentRef := scope.ScopeRef{TenantID: ref.TenantID, Kind: "org.enterprise", ID: snap.ParentID}
		if st.preParentID == snap.ParentID && st.preParentVer != "" {
			entry.ParentVer = st.preParentVer
			verifyKeys = append(verifyKeys, st.preParentKey)
			wantVers[st.preParentKey] = st.preParentVer
		} else {
			// Cold parent discovery: seed parent version stamp, store hint, and
			// confirm parent (state, version) wasn't modified concurrently.
			pvk, perr := orgNodeVerKey(parentRef)
			if perr != nil {
				return
			}
			pver, ok := s.loadVerKey(ctx, pvk)
			if !ok {
				return
			}
			if hk, herr := orgParentHintKey(ref); herr == nil {
				_ = s.cacheStore().Set(ctx, hk, []byte(snap.ParentID), s.epochTTL())
			}
			if !s.confirmParentState(ctx, ref.TenantID, snap.ParentID, snap.ParentState, snap.ParentVersion) {
				return
			}
			entry.ParentVer = pver
			verifyKeys = append(verifyKeys, pvk)
			wantVers[pvk] = pver
		}
	}
	got, gerr := s.cacheStore().GetMany(ctx, verifyKeys)
	if gerr != nil {
		return
	}
	for vk, want := range wantVers {
		if raw, exists := got[vk]; !exists || string(raw) != want {
			return
		}
	}
	encoded, err := json.Marshal(entry)
	if err != nil {
		return
	}
	if err := s.cacheStore().Set(ctx, st.ck, encoded, s.cacheTTL()); err != nil {
		slog.WarnContext(ctx, "organization scope cache write skipped", "kind", ref.Kind, "error", err)
	}
}

func (s *Store) readCachedParents(ctx context.Context, ref scope.ScopeRef) ([]scope.ParentLink, kcache.Key, bool) {
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return nil, kcache.Key{}, false
	}
	if mk, err := orgParentsMemoKey(ref); err == nil {
		if links, ok := kcache.MemoGet[[]scope.ParentLink](ctx, mk); ok {
			return slices.Clone(links), kcache.Key{}, true
		}
	}
	if !s.allowCrossRequestCache(ctx) {
		return nil, kcache.Key{}, false
	}
	nvk, err := orgNodeVerKey(ref)
	if err != nil {
		return nil, kcache.Key{}, false
	}
	nodeVer, ok := s.loadVerKey(ctx, nvk)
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
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return
	}
	if mk, err := orgParentsMemoKey(ref); err == nil {
		kcache.MemoSet(ctx, mk, slices.Clone(links))
	}
	if !s.allowCrossRequestCache(ctx) || ck.Namespace == "" {
		return
	}
	if encoded, err := json.Marshal(links); err == nil {
		_ = s.cacheStore().Set(ctx, ck, encoded, s.cacheTTL())
	}
}
