package apikey

import (
	"context"
	"errors"
	"slices"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	defaultAPIKeyCacheTTL      = 30 * time.Second
	defaultAPIKeyNegativeTTL   = 5 * time.Second
	defaultLastUsedTouchWindow = 30 * time.Second
)

// cachedAPIKey preserves SecretHash and PrevSecretHash (which carry json:"-" on
// APIKey) so constant-time hash comparison works on cache hits. Plaintext API
// key secrets are NEVER stored in cache.
type cachedAPIKey struct {
	ID               string               `json:"id"`
	Scope            scope.ScopeRef       `json:"scope"`
	Name             string               `json:"name"`
	Prefix           string               `json:"prefix"`
	SecretHash       string               `json:"secret_hash"`
	PrevSecretHash   string               `json:"prev_secret_hash,omitempty"`
	PrevExpiresAt    *time.Time           `json:"prev_expires_at,omitempty"`
	Creator          scope.PrincipalRef   `json:"creator"`
	AuthorityMode    AuthorityMode        `json:"authority_mode"`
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
	IDVer            string               `json:"idv,omitempty"`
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

func apiKeyIDVerKey(target scope.ScopeRef, keyID string) (kcache.Key, error) {
	return kcache.NewKey("apikey", target.TenantID, "idver", target.Kind, target.ID, keyID)
}

func apiKeyHashVerKey(secretHash string) (kcache.Key, error) {
	return kcache.HostKey("apikey", "hashver", secretHash)
}

func (s *Service) cacheActive() bool {
	return s.cfg.Cache != nil && kcache.BackendOf(s.cfg.Cache) != "nop"
}

func (s *Service) negCacheTTL() time.Duration {
	if s.cfg.NegativeCacheTTL > 0 {
		return s.cfg.NegativeCacheTTL
	}
	if s.cfg.CacheTTL > 0 && s.cfg.CacheTTL < defaultAPIKeyNegativeTTL {
		return s.cfg.CacheTTL
	}
	return defaultAPIKeyNegativeTTL
}

// KeySnapshotValidator lets shared stores reject stale key generations.
type KeySnapshotValidator interface {
	KeySnapshotCurrent(ctx context.Context, target scope.ScopeRef, id, hash string) (bool, error)
}

func (s *Service) currentKey(ctx context.Context, k cachedAPIKey) (bool, error) {
	if v, ok := s.cfg.Store.(KeySnapshotValidator); ok && k.RevokedAt == nil {
		return v.KeySnapshotCurrent(ctx, k.Scope, k.ID, k.SecretHash)
	}
	return true, nil
}

func (s *Service) readAPIKeyStamped(
	ctx context.Context,
	verKey kcache.Key,
	dataKey func(ver string) (kcache.Key, error),
	load func(context.Context) (APIKey, error),
) (APIKey, error) {
	loaded := false
	entry, err := uow.CacheReadStamped(ctx, s.cfg.Cache, verKey, dataKey, s.cfg.CacheTTL, s.negCacheTTL(), func(lctx context.Context) (kcache.Entry[cachedAPIKey], error) {
		loaded = true
		found, lerr := load(lctx)
		if errors.Is(lerr, ErrNotFound) {
			return kcache.Entry[cachedAPIKey]{Found: false}, nil
		}
		if lerr != nil {
			return kcache.Entry[cachedAPIKey]{}, lerr
		}
		return kcache.Entry[cachedAPIKey]{Found: true, Value: toCachedAPIKey(found)}, nil
	}, uow.WithEpochTTL(kcache.EffectiveEpochTTL(s.cfg.CacheTTL, s.cfg.CacheEpochTTL)))
	if err != nil {
		return APIKey{}, err
	}
	if !entry.Found {
		return APIKey{}, ErrNotFound
	}
	if !loaded {
		current, err := s.currentKey(ctx, entry.Value)
		if err != nil {
			return APIKey{}, err
		}
		if !current {
			return load(ctx)
		}
	}
	return entry.Value.toAPIKey(), nil
}

func (s *Service) findBySecretHashCached(ctx context.Context, secretHash string) (APIKey, error) {
	if _, ok := s.cfg.Store.(KeySnapshotValidator); !ok || s.cacheGuard.BypassOrRecover(ctx, s.cfg.Cache) || !s.cacheActive() || s.cfg.CacheTTL <= 0 || uow.InWriteTransaction(ctx) {
		return s.cfg.Store.FindBySecretHash(ctx, secretHash)
	}
	hvk, err := apiKeyHashVerKey(secretHash)
	if err != nil {
		return s.cfg.Store.FindBySecretHash(ctx, secretHash)
	}
	epochTTL := kcache.EffectiveEpochTTL(s.cfg.CacheTTL, s.cfg.CacheEpochTTL)
	hashVer, err := kcache.LoadEpoch(ctx, s.cfg.Cache, hvk, epochTTL)
	if err != nil || hashVer == "" {
		return s.cfg.Store.FindBySecretHash(ctx, secretHash)
	}
	dk, err := kcache.HostKey("apikey", "hash", secretHash, hashVer)
	if err != nil {
		return s.cfg.Store.FindBySecretHash(ctx, secretHash)
	}
	typed, err := kcache.NewTyped[kcache.Entry[cachedAPIKey]](s.cfg.Cache)
	if err != nil {
		return s.cfg.Store.FindBySecretHash(ctx, secretHash)
	}
	if entry, hit, gerr := typed.Get(ctx, dk); gerr == nil && hit {
		if !entry.Found {
			return APIKey{}, ErrNotFound
		}
		snap := entry.Value
		if snap.IDVer != "" && snap.ID != "" {
			if ivk, ierr := apiKeyIDVerKey(snap.Scope, snap.ID); ierr == nil {
				if raw, rhit, rerr := s.cfg.Cache.Get(ctx, ivk); rerr == nil && rhit && string(raw) == snap.IDVer {
					current, err := s.currentKey(ctx, snap)
					if err != nil {
						return APIKey{}, err
					}
					if current {
						return snap.toAPIKey(), nil
					}
				}
			}
		}
	}

	found, lerr := s.cfg.Store.FindBySecretHash(ctx, secretHash)
	if errors.Is(lerr, ErrNotFound) {
		_ = typed.Set(ctx, dk, kcache.Entry[cachedAPIKey]{Found: false}, s.negCacheTTL())
		return APIKey{}, ErrNotFound
	}
	if lerr != nil {
		return APIKey{}, lerr
	}

	// Slow-reader fence: if hashver changed during the DB read, return without
	// confirming or caching so we never poison the cache with a pre-revoke row.
	if curH, hHit, hErr := s.cfg.Cache.Get(ctx, hvk); hErr != nil || !hHit || string(curH) != hashVer {
		return found, nil
	}
	ivk, ierr := apiKeyIDVerKey(found.Scope, found.ID)
	if ierr != nil {
		return found, nil
	}
	idVer, verr := kcache.LoadEpoch(ctx, s.cfg.Cache, ivk, epochTTL)
	if verr != nil || idVer == "" {
		return found, nil
	}
	// Re-read after idVer is established so the snapshot cannot predate idVer.
	confirm, cerr := s.cfg.Store.FindBySecretHash(ctx, secretHash)
	if cerr != nil {
		if errors.Is(cerr, ErrNotFound) {
			return APIKey{}, ErrNotFound
		}
		return found, nil
	}
	if confirm.ID != found.ID || confirm.Scope != found.Scope {
		return found, nil
	}
	check, merr := s.cfg.Cache.GetMany(ctx, []kcache.Key{hvk, ivk})
	if merr != nil || string(check[hvk]) != hashVer || string(check[ivk]) != idVer {
		return confirm, nil
	}
	snap := toCachedAPIKey(confirm)
	snap.IDVer = idVer
	_ = typed.Set(ctx, dk, kcache.Entry[cachedAPIKey]{Found: true, Value: snap}, s.cfg.CacheTTL)
	return confirm, nil
}

func (s *Service) getCached(ctx context.Context, target scope.ScopeRef, keyID string) (APIKey, error) {
	if _, ok := s.cfg.Store.(KeySnapshotValidator); !ok || s.cacheGuard.BypassOrRecover(ctx, s.cfg.Cache) || !s.cacheActive() {
		return s.cfg.Store.Get(ctx, target, keyID)
	}
	vk, err := apiKeyIDVerKey(target, keyID)
	if err != nil {
		return s.cfg.Store.Get(ctx, target, keyID)
	}
	return s.readAPIKeyStamped(ctx, vk, func(ver string) (kcache.Key, error) {
		return kcache.NewKey("apikey", target.TenantID, "id", target.Kind, target.ID, keyID, ver)
	}, func(lctx context.Context) (APIKey, error) {
		return s.cfg.Store.Get(lctx, target, keyID)
	})
}

func (s *Service) invalidateKey(ctx context.Context, target scope.ScopeRef, keyID string, hashes ...string) {
	if !s.cacheActive() {
		return
	}
	var keys []kcache.Key
	if keyID != "" {
		if k, err := apiKeyIDVerKey(target, keyID); err == nil {
			keys = append(keys, k)
		}
	}
	seen := make(map[string]bool, len(hashes))
	for _, h := range hashes {
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		if k, err := apiKeyHashVerKey(h); err == nil {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		s.cacheGuard.Invalidate(ctx, s.cfg.Cache, kcache.EffectiveEpochTTL(s.cfg.CacheTTL, s.cfg.CacheEpochTTL), keys...)
	}
}
