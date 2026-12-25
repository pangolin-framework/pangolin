package http

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	defaultSlugCacheTTL         = 30 * time.Second
	defaultSlugNegativeCacheTTL = 5 * time.Second
	defaultSlugMaxCacheEntries  = 4096
)

// SlugLookupFunc translates a verified tenantID and HTTP request route params
// (for example /orgs/{org}/repos/{repo}) into an immutable ScopeRef and its
// current catalog version token. Returning scope.ErrDenied or a non-nil error
// fails closed. Returning zero ScopeRef with nil error indicates not found.
type SlugLookupFunc func(ctx context.Context, tenantID string, r *http.Request) (ref scope.ScopeRef, version string, err error)

// RouteScopeConfig configures RouteScopeResolver.
type RouteScopeConfig struct {
	Registry         *scope.Registry
	Lookup           SlugLookupFunc
	CacheKey         func(tenantID string, r *http.Request) string
	HeaderKind       string
	HeaderID         string
	CacheTTL         time.Duration
	NegativeCacheTTL time.Duration
	MaxCacheEntries  int
	Clock            clock.Clock
}

type slugCacheEntry struct {
	ref      scope.ScopeRef
	version  string
	notFound bool
	expires  time.Time
}

// RouteScopeResolver safely translates renameable URL route slugs into
// immutable ScopeRefs backed by a bounded tenant-isolated cache, rejects any
// contradicting X-Scope-Kind / X-Scope-ID headers (400 SCOPE_HINT_CONFLICT),
// and binds via scope.Registry. It never inspects HTTP request bodies.
type RouteScopeResolver struct {
	cfg     RouteScopeConfig
	mu      sync.RWMutex
	entries map[string]slugCacheEntry
}

// NewRouteScopeResolver validates cfg and returns a RouteScopeResolver.
func NewRouteScopeResolver(cfg RouteScopeConfig) (*RouteScopeResolver, error) {
	if cfg.Registry == nil || cfg.Lookup == nil {
		return nil, scope.ErrInvalid
	}
	if cfg.HeaderKind == "" {
		cfg.HeaderKind = "X-Scope-Kind"
	}
	if cfg.HeaderID == "" {
		cfg.HeaderID = "X-Scope-ID"
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = defaultSlugCacheTTL
	}
	if cfg.NegativeCacheTTL <= 0 {
		cfg.NegativeCacheTTL = defaultSlugNegativeCacheTTL
	}
	if cfg.MaxCacheEntries <= 0 {
		cfg.MaxCacheEntries = defaultSlugMaxCacheEntries
	}
	cfg.Clock = clock.Effective(cfg.Clock)
	return &RouteScopeResolver{
		cfg:     cfg,
		entries: map[string]slugCacheEntry{},
	}, nil
}

func (rs *RouteScopeResolver) now() time.Time {
	return clock.Effective(rs.cfg.Clock).Now().UTC()
}

func (rs *RouteScopeResolver) cacheKey(tenantID string, r *http.Request) string {
	raw := r.URL.Path
	if rs.cfg.CacheKey != nil {
		raw = rs.cfg.CacheKey(tenantID, r)
	}
	return tenantID + "\x00" + raw
}

// InvalidateTenant drops all cached slug entries belonging to tenantID.
func (rs *RouteScopeResolver) InvalidateTenant(tenantID string) {
	if rs == nil || tenantID == "" {
		return
	}
	prefix := tenantID + "\x00"
	rs.mu.Lock()
	for k := range rs.entries {
		if strings.HasPrefix(k, prefix) {
			delete(rs.entries, k)
		}
	}
	rs.mu.Unlock()
}

// InvalidateScope drops all cached slug entries mapping to ref (call on rename,
// archive, or cross-parent transfer).
func (rs *RouteScopeResolver) InvalidateScope(ref scope.ScopeRef) {
	if rs == nil {
		return
	}
	rs.mu.Lock()
	for k, e := range rs.entries {
		if !e.notFound && e.ref == ref {
			delete(rs.entries, k)
		}
	}
	rs.mu.Unlock()
}

// InvalidateAll clears the entire slug cache.
func (rs *RouteScopeResolver) InvalidateAll() {
	if rs == nil {
		return
	}
	rs.mu.Lock()
	clear(rs.entries)
	rs.mu.Unlock()
}

func (rs *RouteScopeResolver) checkHeaderConflict(r *http.Request, target scope.ScopeRef) error {
	kindVals := r.Header.Values(rs.cfg.HeaderKind)
	idVals := r.Header.Values(rs.cfg.HeaderID)
	if len(kindVals) == 0 && len(idVals) == 0 {
		return nil
	}
	if len(kindVals) > 1 || len(idVals) > 1 {
		return NewProblemError(http.StatusBadRequest, "SCOPE_HINT_CONFLICT", scope.ErrHintConflict)
	}
	if len(kindVals) == 1 {
		k := strings.TrimSpace(kindVals[0])
		if k != "" && k != target.Kind {
			return NewProblemError(http.StatusBadRequest, "SCOPE_HINT_CONFLICT", scope.ErrHintConflict)
		}
	}
	if len(idVals) == 1 {
		id := strings.TrimSpace(idVals[0])
		if id != "" && id != target.ID {
			return NewProblemError(http.StatusBadRequest, "SCOPE_HINT_CONFLICT", scope.ErrHintConflict)
		}
	}
	return nil
}

// Resolve resolves the route slug under the verified tenant, checks header hints
// for conflict, and binds the immutable ScopeRef via scope.Registry.
func (rs *RouteScopeResolver) Resolve(ctx context.Context, r *http.Request) (context.Context, error) {
	if rs == nil || ctx == nil || r == nil {
		return nil, scope.ErrDenied
	}
	_, tenantID, ok := identity.Identity(ctx)
	if !ok || strings.TrimSpace(tenantID) == "" {
		return nil, identity.ErrUnauthenticated
	}
	now := rs.now()
	ck := rs.cacheKey(tenantID, r)

	rs.mu.RLock()
	cached, hit := rs.entries[ck]
	rs.mu.RUnlock()

	var ref scope.ScopeRef
	if hit && now.Before(cached.expires) {
		if cached.notFound {
			return nil, scope.ErrDenied
		}
		ref = cached.ref
	} else {
		lookedUp, ver, err := rs.cfg.Lookup(ctx, tenantID, r)
		if err != nil {
			if errors.Is(err, scope.ErrDenied) {
				rs.store(ck, slugCacheEntry{notFound: true, expires: now.Add(rs.cfg.NegativeCacheTTL)}, now)
			}
			return nil, err
		}
		if lookedUp == (scope.ScopeRef{}) {
			rs.store(ck, slugCacheEntry{notFound: true, expires: now.Add(rs.cfg.NegativeCacheTTL)}, now)
			return nil, scope.ErrDenied
		}
		if err := scope.Validate(lookedUp); err != nil {
			return nil, err
		}
		if lookedUp.TenantID != tenantID {
			return nil, scope.ErrDenied
		}
		ref = lookedUp
		rs.store(ck, slugCacheEntry{ref: ref, version: ver, expires: now.Add(rs.cfg.CacheTTL)}, now)
	}

	if err := rs.checkHeaderConflict(r, ref); err != nil {
		return nil, err
	}
	return rs.cfg.Registry.Bind(ctx, ref)
}

func (rs *RouteScopeResolver) store(key string, entry slugCacheEntry, now time.Time) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if len(rs.entries) >= rs.cfg.MaxCacheEntries {
		for k, e := range rs.entries {
			if !now.Before(e.expires) {
				delete(rs.entries, k)
			}
		}
		if len(rs.entries) >= rs.cfg.MaxCacheEntries {
			// Evict one arbitrary entry to remain strictly bounded.
			for k := range rs.entries {
				delete(rs.entries, k)
				break
			}
		}
	}
	rs.entries[key] = entry
}
