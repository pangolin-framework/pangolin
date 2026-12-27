package settings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const defaultSettingsDistCacheTTL = 30 * time.Second

// ConfigDigester is implemented by providers that layer pure in-memory startup
// configuration (such as ConfigurationProvider) so Service.Resolve can verify
// config changes without querying the underlying database on cache hits.
type ConfigDigester interface {
	ConfigDigest(key string) (digest string, locked bool, err error)
}

type distCacheConfig struct {
	ttl      time.Duration
	epochTTL time.Duration
}

// DistributedCacheOption customizes WithDistributedCache.
type DistributedCacheOption func(*distCacheConfig) error

// WithDistributedCacheTTL sets the TTL for distributed settings version stamps
// and resolved value entries (default 30s).
func WithDistributedCacheTTL(d time.Duration) DistributedCacheOption {
	return func(c *distCacheConfig) error {
		if d <= 0 {
			return fmt.Errorf("%w: distributed cache TTL must be positive", ErrInvalid)
		}
		c.ttl = d
		return nil
	}
}

// WithDistributedCacheEpochTTL overrides the TTL for the global distributed
// settings version-stamp epoch key (default max(ttl*4, 5m)).
func WithDistributedCacheEpochTTL(d time.Duration) DistributedCacheOption {
	return func(c *distCacheConfig) error {
		if d <= 0 {
			return fmt.Errorf("%w: distributed cache epoch TTL must be positive", ErrInvalid)
		}
		c.epochTTL = d
		return nil
	}
}

// WithDistributedCache enables true zero-DB-read resolution caching backed by a
// shared kernel/cache.Store and a global random-token epoch key. Encrypted
// settings and ReadWrite UOW transactions always bypass the external cache.
func WithDistributedCache(store kcache.Store, opts ...DistributedCacheOption) ServiceOption {
	return func(s *Service) error {
		if kcache.IsNilStore(store) {
			return fmt.Errorf("%w: nil distributed cache store", ErrInvalid)
		}
		cfg := distCacheConfig{ttl: defaultSettingsDistCacheTTL}
		for _, opt := range opts {
			if opt == nil {
				return fmt.Errorf("%w: nil distributed cache option", ErrInvalid)
			}
			if err := opt(&cfg); err != nil {
				return err
			}
		}
		s.distCache = store
		s.distTTL = cfg.ttl
		s.distEpochTTL = cfg.epochTTL
		return nil
	}
}

func settingsGlobalVerKey() (kcache.Key, error) {
	return kcache.HostKey("settings", "ver", "global")
}

func (s *Service) distCacheActive() bool {
	return s.distCache != nil && kcache.BackendOf(s.distCache) != "nop"
}

func (s *Service) invalidateDistCache(ctx context.Context) error {
	if !s.distCacheActive() {
		return nil
	}
	vk, err := settingsGlobalVerKey()
	if err != nil {
		return err
	}
	return uow.CacheInvalidateAfterCommit(ctx, s.distCache, vk)
}

func (s *Service) resolveDistCacheKey(ctx context.Context, b scope.ScopeBinding, layers []Layer, key string) (kcache.Key, bool) {
	vk, err := settingsGlobalVerKey()
	if err != nil {
		return kcache.Key{}, false
	}
	epochTTL := kcache.EffectiveEpochTTL(s.distTTL, s.distEpochTTL)
	ver, err := kcache.LoadEpoch(ctx, s.distCache, vk, epochTTL)
	if err != nil || ver == "" {
		if err != nil {
			slog.WarnContext(ctx, "settings distributed cache epoch lookup degraded", "error", err)
		}
		return kcache.Key{}, false
	}
	cfgDigest := "none"
	cfgLocked := s.lockedKeys[key]
	if cd, ok := s.provider.(ConfigDigester); ok {
		d, locked, derr := cd.ConfigDigest(key)
		if derr != nil {
			return kcache.Key{}, false
		}
		cfgDigest = d
		if locked {
			cfgLocked = true
		}
	} else if s.isLocked(key) {
		cfgLocked = true
	}
	layersRaw, _ := json.Marshal(layers)
	lSum := sha256.Sum256(layersRaw)
	layersDigest := hex.EncodeToString(lSum[:8])
	lockedFlag := "false"
	if cfgLocked {
		lockedFlag = "true"
	}
	ck, err := kcache.NewKey(
		"settings", b.Ref.TenantID, "val",
		b.Ref.Kind, b.Ref.ID,
		b.Principal.Kind, b.Principal.ID,
		ver, cfgDigest, lockedFlag, layersDigest, key,
	)
	if err != nil {
		return kcache.Key{}, false
	}
	return ck, true
}

func (s *Service) readDistCached(ctx context.Context, ck kcache.Key) (Result, bool) {
	raw, hit, err := s.distCache.Get(ctx, ck)
	if err != nil {
		slog.WarnContext(ctx, "settings distributed cache read degraded", "error", err)
		return Result{}, false
	}
	if !hit {
		return Result{}, false
	}
	var res Result
	if json.Unmarshal(raw, &res) != nil {
		return Result{}, false
	}
	return res, true
}

func (s *Service) writeDistCached(ctx context.Context, ck kcache.Key, res Result) {
	encoded, err := json.Marshal(res)
	if err != nil {
		return
	}
	if err := s.distCache.Set(ctx, ck, encoded, s.distTTL); err != nil {
		slog.WarnContext(ctx, "settings distributed cache write skipped", "error", err)
	}
}
