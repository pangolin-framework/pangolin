package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const defaultScopedPrivateVersionTTL = 10 * time.Minute

// Scoped adapts a backend-neutral kernel/cache.Store to platform/cache.Store
// while preserving strict application/version/tenant/scope/principal/revision
// key derivation and host-global namespace isolation.
//
// AuthorityRevision is hashed with SHA-256 so large HMAC payloads never bloat
// external Redis keys. Private resources carry a resource-level version stamp
// so Delete invalidates all principal and revision variants in O(1).
type Scoped struct {
	backend     kcache.Store
	application string
	version     string
}

var (
	_ Store                   = (*Scoped)(nil)
	_ kcache.BackendDescriber = (*Scoped)(nil)
)

// NewScoped creates a platform/cache.Store backed by backend.
func NewScoped(backend kcache.Store, application, version string) (*Scoped, error) {
	if kcache.IsNilStore(backend) ||
		strings.TrimSpace(application) != application || application == "" ||
		strings.TrimSpace(version) != version || version == "" {
		return nil, ErrInvalid
	}
	return &Scoped{
		backend:     backend,
		application: application,
		version:     version,
	}, nil
}

// Backend reports the underlying kernel/cache.Store backend name.
func (s *Scoped) Backend() string { return kcache.BackendOf(s.backend) }

func digestAuthorityRevision(rev string) string {
	sum := sha256.Sum256([]byte(rev))
	return hex.EncodeToString(sum[:])
}

func (s *Scoped) privateVersionKey(b scope.ScopeBinding, r Resource) (kcache.Key, error) {
	return kcache.NewKey("platform_cache", b.Ref.TenantID, "pver", s.application, s.version, b.Ref.Kind, b.Ref.ID, r.Module, r.Kind, r.ID)
}

func (s *Scoped) toKernelKey(ctx context.Context, r Resource, loadPrivVer bool) (kcache.Key, error) {
	// Validate via the canonical Key function first so error semantics match Memory.
	if _, err := Key(ctx, s.application, s.version, r); err != nil {
		return kcache.Key{}, err
	}
	if r.Host {
		k, err := kcache.HostKey("platform_cache", r.Module, s.application, s.version, r.Kind, r.ID)
		if err != nil {
			return kcache.Key{}, ErrInvalid
		}
		return k, nil
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return kcache.Key{}, scope.ErrDenied
	}
	parts := []string{s.application, s.version, b.Ref.Kind, b.Ref.ID, r.Kind, r.ID}
	if r.Private {
		pver := "0"
		if loadPrivVer {
			vk, err := s.privateVersionKey(b, r)
			if err != nil {
				return kcache.Key{}, ErrInvalid
			}
			v, err := kcache.LoadEpoch(ctx, s.backend, vk, defaultScopedPrivateVersionTTL)
			if err != nil {
				return kcache.Key{}, err
			}
			pver = v
		}
		parts = append(parts, pver, b.Principal.Kind, b.Principal.ID, digestAuthorityRevision(b.AuthorityRevision))
	}
	k, err := kcache.NewKey("platform_cache", b.Ref.TenantID, r.Module, parts...)
	if err != nil {
		return kcache.Key{}, ErrInvalid
	}
	return k, nil
}

func (s *Scoped) Get(ctx context.Context, r Resource) ([]byte, bool, error) {
	if ctx == nil {
		return nil, false, ErrInvalid
	}
	k, err := s.toKernelKey(ctx, r, r.Private)
	if err != nil {
		return nil, false, err
	}
	return s.backend.Get(ctx, k)
}

func (s *Scoped) Set(ctx context.Context, r Resource, value []byte, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	k, err := s.toKernelKey(ctx, r, r.Private)
	if err != nil {
		return err
	}
	return s.backend.Set(ctx, k, value, ttl)
}

func (s *Scoped) Delete(ctx context.Context, r Resource) error {
	if ctx == nil {
		return ErrInvalid
	}
	if _, err := Key(ctx, s.application, s.version, r); err != nil {
		return err
	}
	if r.Private && !r.Host {
		b, ok := scope.Current(ctx)
		if !ok {
			return scope.ErrDenied
		}
		vk, err := s.privateVersionKey(b, r)
		if err != nil {
			return ErrInvalid
		}
		return s.backend.Delete(ctx, vk)
	}
	k, err := s.toKernelKey(ctx, r, false)
	if err != nil {
		return err
	}
	return s.backend.Delete(ctx, k)
}

func (s *Scoped) GetMany(ctx context.Context, resources []Resource) (map[Resource][]byte, error) {
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(resources) == 0 {
		return map[Resource][]byte{}, nil
	}
	keys := make([]kcache.Key, len(resources))
	byKey := make(map[kcache.Key]Resource, len(resources))
	for i, r := range resources {
		k, err := s.toKernelKey(ctx, r, r.Private)
		if err != nil {
			return nil, err
		}
		keys[i] = k
		byKey[k] = r
	}
	raw, err := s.backend.GetMany(ctx, keys)
	if err != nil {
		return nil, err
	}
	out := make(map[Resource][]byte, len(raw))
	for k, v := range raw {
		if r, ok := byKey[k]; ok {
			out[r] = v
		}
	}
	return out, nil
}

func (s *Scoped) SetMany(ctx context.Context, items []Item, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	kitems := make([]kcache.Item, len(items))
	for i, it := range items {
		k, err := s.toKernelKey(ctx, it.Resource, it.Resource.Private)
		if err != nil {
			return err
		}
		kitems[i] = kcache.Item{Key: k, Value: it.Value}
	}
	return s.backend.SetMany(ctx, kitems, ttl)
}

func (s *Scoped) Load(ctx context.Context, r Resource, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if ctx == nil || ttl <= 0 || load == nil {
		return nil, ErrInvalid
	}
	k, err := s.toKernelKey(ctx, r, r.Private)
	if err != nil {
		return nil, err
	}
	return s.backend.Load(ctx, k, ttl, load)
}
