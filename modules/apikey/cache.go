package apikey

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	defaultAPIKeyCacheTTL       = 30 * time.Second
	defaultAPIKeyNegativeTTL    = 5 * time.Second
	defaultLastUsedTouchWindow  = 30 * time.Second
)

// cachedAPIKey preserves SecretHash and PrevSecretHash (which carry json:"-" on
// APIKey) so constant-time hash comparison works on cache hits. Plaintext API
// key secrets are NEVER stored in cache.
type cachedAPIKey struct {
	ID               string             `json:"id"`
	Scope            scope.ScopeRef     `json:"scope"`
	Name             string             `json:"name"`
	Prefix           string             `json:"prefix"`
	SecretHash       string             `json:"secret_hash"`
	PrevSecretHash   string             `json:"prev_secret_hash,omitempty"`
	PrevExpiresAt    *time.Time         `json:"prev_expires_at,omitempty"`
	Creator          scope.PrincipalRef `json:"creator"`
	AuthorityMode    AuthorityMode      `json:"authority_mode"`
	Permissions      []string             `json:"permissions"`
	ScopePolicy      secid.KeyScopePolicy `json:"scope_policy,omitempty"`
	AllowedScopes    []scope.ScopeRef     `json:"allowed_scopes,omitempty"`
	ExpiresAt        *time.Time           `json:"expires_at,omitempty"`
	ExpiryNotifiedAt *time.Time           `json:"expiry_notified_at,omitempty"`
	RevokedAt        *time.Time           `json:"revoked_at,omitempty"`
	RevokeReason     string               `json:"revoke_reason,omitempty"`
	LastUsedAt       *time.Time           `json:"last_used_at,omitempty"`
	CreatedAt        time.Time            `json:"created_at"`
	UpdatedAt        time.Time            `json:"updated_at"`
}

func toCachedAPIKey(k APIKey) cachedAPIKey {
	return cachedAPIKey{
		ID:               k.ID,
		Scope:            k.Scope,
		Name:             k.Name,
		Prefix:           k.Prefix,
		SecretHash:       k.SecretHash,
		PrevSecretHash:   k.PrevSecretHash,
		PrevExpiresAt:    k.PrevExpiresAt,
		Creator:          k.Creator,
		AuthorityMode:    k.AuthorityMode,
		Permissions:      slices.Clone(k.Permissions),
		ScopePolicy:      k.ScopePolicy,
		AllowedScopes:    slices.Clone(k.AllowedScopes),
		ExpiresAt:        k.ExpiresAt,
		ExpiryNotifiedAt: k.ExpiryNotifiedAt,
		RevokedAt:        k.RevokedAt,
		RevokeReason:     k.RevokeReason,
		LastUsedAt:       k.LastUsedAt,
		CreatedAt:        k.CreatedAt,
		UpdatedAt:        k.UpdatedAt,
	}
}

func (c cachedAPIKey) toAPIKey() APIKey {
	return APIKey{
		ID:               c.ID,
		Scope:            c.Scope,
		Name:             c.Name,
		Prefix:           c.Prefix,
		SecretHash:       c.SecretHash,
		PrevSecretHash:   c.PrevSecretHash,
		PrevExpiresAt:    c.PrevExpiresAt,
		Creator:          c.Creator,
		AuthorityMode:    c.AuthorityMode,
		Permissions:      slices.Clone(c.Permissions),
		ScopePolicy:      c.ScopePolicy,
		AllowedScopes:    slices.Clone(c.AllowedScopes),
		ExpiresAt:        c.ExpiresAt,
		ExpiryNotifiedAt: c.ExpiryNotifiedAt,
		RevokedAt:        c.RevokedAt,
		RevokeReason:     c.RevokeReason,
		LastUsedAt:       c.LastUsedAt,
		CreatedAt:        c.CreatedAt,
		UpdatedAt:        c.UpdatedAt,
	}
}

func apiKeyIDCacheKey(target scope.ScopeRef, keyID string) (kcache.Key, error) {
	return kcache.NewKey("apikey", target.TenantID, "id", target.Kind, target.ID, keyID)
}

func apiKeyHashCacheKey(secretHash string) (kcache.Key, error) {
	return kcache.HostKey("apikey", "hash", secretHash)
}

func (s *Service) cacheActive() bool {
	return s.cfg.Cache != nil && kcache.BackendOf(s.cfg.Cache) != "nop"
}

func (s *Service) negCacheTTL() time.Duration {
	if s.cfg.CacheTTL > 0 && s.cfg.CacheTTL < defaultAPIKeyNegativeTTL {
		return s.cfg.CacheTTL
	}
	return defaultAPIKeyNegativeTTL
}

func (s *Service) readAPIKeyCached(ctx context.Context, k kcache.Key, load func(context.Context) (APIKey, error)) (APIKey, error) {
	if !s.cacheActive() || s.cfg.CacheTTL <= 0 || uow.InWriteTransaction(ctx) {
		return load(ctx)
	}
	typed, err := kcache.NewTyped[kcache.Entry[cachedAPIKey]](s.cfg.Cache)
	if err != nil {
		return load(ctx)
	}
	if entry, hit, gerr := typed.Get(ctx, k); gerr == nil && hit {
		if !entry.Found {
			return APIKey{}, ErrNotFound
		}
		return entry.Value.toAPIKey(), nil
	} else if gerr != nil {
		slog.WarnContext(ctx, "apikey cache read degraded to authoritative store",
			"namespace", k.Namespace,
			"kind", k.Kind,
			"error", gerr,
		)
	}
	found, lerr := load(ctx)
	if errors.Is(lerr, ErrNotFound) {
		if negTTL := s.negCacheTTL(); negTTL > 0 {
			if serr := typed.Set(ctx, k, kcache.Entry[cachedAPIKey]{Found: false}, negTTL); serr != nil {
				slog.WarnContext(ctx, "apikey negative cache write skipped",
					"namespace", k.Namespace,
					"kind", k.Kind,
					"error", serr,
				)
			}
		}
		return APIKey{}, ErrNotFound
	}
	if lerr != nil {
		return APIKey{}, lerr
	}
	if serr := typed.Set(ctx, k, kcache.Entry[cachedAPIKey]{Found: true, Value: toCachedAPIKey(found)}, s.cfg.CacheTTL); serr != nil {
		slog.WarnContext(ctx, "apikey cache write skipped after authoritative load",
			"namespace", k.Namespace,
			"kind", k.Kind,
			"error", serr,
		)
	}
	return found, nil
}

func (s *Service) findBySecretHashCached(ctx context.Context, secretHash string) (APIKey, error) {
	if !s.cacheActive() {
		return s.cfg.Store.FindBySecretHash(ctx, secretHash)
	}
	k, err := apiKeyHashCacheKey(secretHash)
	if err != nil {
		return s.cfg.Store.FindBySecretHash(ctx, secretHash)
	}
	return s.readAPIKeyCached(ctx, k, func(lctx context.Context) (APIKey, error) {
		return s.cfg.Store.FindBySecretHash(lctx, secretHash)
	})
}

func (s *Service) getCached(ctx context.Context, target scope.ScopeRef, keyID string) (APIKey, error) {
	if !s.cacheActive() {
		return s.cfg.Store.Get(ctx, target, keyID)
	}
	k, err := apiKeyIDCacheKey(target, keyID)
	if err != nil {
		return s.cfg.Store.Get(ctx, target, keyID)
	}
	return s.readAPIKeyCached(ctx, k, func(lctx context.Context) (APIKey, error) {
		return s.cfg.Store.Get(lctx, target, keyID)
	})
}

func (s *Service) invalidateKey(ctx context.Context, target scope.ScopeRef, keyID string, hashes ...string) {
	if !s.cacheActive() {
		return
	}
	var keys []kcache.Key
	if keyID != "" {
		if k, err := apiKeyIDCacheKey(target, keyID); err == nil {
			keys = append(keys, k)
		}
	}
	seen := make(map[string]bool, len(hashes))
	for _, h := range hashes {
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		if k, err := apiKeyHashCacheKey(h); err == nil {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		_ = uow.CacheInvalidateAfterCommit(ctx, s.cfg.Cache, keys...)
	}
}
