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

const (
	defaultMinScopedPrivateVersionTTL = 24 * time.Hour
	maxDuration                       = time.Duration(1<<63 - 1)
)

// ScopedOption customizes Scoped created by NewScoped.
type ScopedOption func(*Scoped) error

// WithMinPrivateVersionTTL overrides the minimum TTL floor for Private resource
// version stamps (pver, default 24h).
func WithMinPrivateVersionTTL(d time.Duration) ScopedOption {
	return func(s *Scoped) error {
		if d <= 0 {
			return ErrInvalid
		}
		s.minPrivateVersionTTL = d
		return nil
	}
}

func (s *Scoped) privateVersionTTL(dataTTL time.Duration) time.Duration {
	floor := s.minPrivateVersionTTL
	if floor <= 0 {
		floor = defaultMinScopedPrivateVersionTTL
	}
	if dataTTL <= 0 {
		return floor
	}
	var doubled time.Duration
	if dataTTL > maxDuration/2 {
		doubled = maxDuration
	} else {
		doubled = dataTTL * 2
	}
	if doubled < floor {
		return floor
	}
	return doubled
}

// Scoped adapts a backend-neutral kernel/cache.Store to platform/cache.Store
// while preserving strict application/version/tenant/scope/principal/revision
// key derivation and host-global namespace isolation.
//
// AuthorityRevision is hashed with SHA-256 so large HMAC payloads never bloat
// external Redis keys. Private resources carry a resource-level version stamp
// (pver) seeded only on writes so cold reads perform zero writes and Delete
// invalidates all principal and revision variants in O(1).
type Scoped struct {
	backend              kcache.Store
	application          string
	version              string
	minPrivateVersionTTL time.Duration
}

var (
	_ Store                   = (*Scoped)(nil)
	_ kcache.BackendDescriber = (*Scoped)(nil)
)

// NewScoped creates a platform/cache.Store backed by backend.
func NewScoped(backend kcache.Store, application, version string, opts ...ScopedOption) (*Scoped, error) {
	if kcache.IsNilStore(backend) ||
		strings.TrimSpace(application) != application || application == "" ||
		strings.TrimSpace(version) != version || version == "" {
		return nil, ErrInvalid
	}
	s := &Scoped{
		backend:              backend,
		application:          application,
		version:              version,
		minPrivateVersionTTL: defaultMinScopedPrivateVersionTTL,
	}
	for _, opt := range opts {
		if opt == nil {
			return nil, ErrInvalid
		}
		if err := opt(s); err != nil {
			return nil, err
		}
	}
	return s, nil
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

func (s *Scoped) buildDataKey(b scope.ScopeBinding, r Resource, pver string) (kcache.Key, error) {
	parts := []string{s.application, s.version, b.Ref.Kind, b.Ref.ID, r.Kind, r.ID}
	if r.Private {
		parts = append(parts, pver, b.Principal.Kind, b.Principal.ID, digestAuthorityRevision(b.AuthorityRevision))
	}
	k, err := kcache.NewKey("platform_cache", b.Ref.TenantID, r.Module, parts...)
	if err != nil {
		return kcache.Key{}, ErrInvalid
	}
	return k, nil
}

func (s *Scoped) toKernelKeyForRead(ctx context.Context, r Resource) (kcache.Key, bool, error) {
	if _, err := Key(ctx, s.application, s.version, r); err != nil {
		return kcache.Key{}, false, err
	}
	if r.Host {
		k, err := kcache.HostKey("platform_cache", r.Module, s.application, s.version, r.Kind, r.ID)
		if err != nil {
			return kcache.Key{}, false, ErrInvalid
		}
		return k, true, nil
	}
	b, ok := scope.Current(ctx)
	if !ok {
		return kcache.Key{}, false, scope.ErrDenied
	}
	pver := ""
	if r.Private {
		vk, err := s.privateVersionKey(b, r)
		if err != nil {
			return kcache.Key{}, false, ErrInvalid
		}
		raw, hit, err := s.backend.Get(ctx, vk)
		if err != nil {
			return kcache.Key{}, false, err
		}
		if !hit || len(raw) == 0 {
			return kcache.Key{}, false, nil
		}
		pver = string(raw)
	}
	k, err := s.buildDataKey(b, r, pver)
	if err != nil {
		return kcache.Key{}, false, err
	}
	return k, true, nil
}

func (s *Scoped) toKernelKeyForWrite(ctx context.Context, r Resource, ttl time.Duration) (kcache.Key, error) {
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
	pver := ""
	if r.Private {
		vk, err := s.privateVersionKey(b, r)
		if err != nil {
			return kcache.Key{}, ErrInvalid
		}
		v, err := kcache.LoadEpoch(ctx, s.backend, vk, s.privateVersionTTL(ttl))
		if err != nil {
			return kcache.Key{}, err
		}
		pver = v
	}
	return s.buildDataKey(b, r, pver)
}

func (s *Scoped) Get(ctx context.Context, r Resource) ([]byte, bool, error) {
	if ctx == nil {
		return nil, false, ErrInvalid
	}
	k, ok, err := s.toKernelKeyForRead(ctx, r)
	if err != nil || !ok {
		return nil, false, err
	}
	return s.backend.Get(ctx, k)
}

func (s *Scoped) Set(ctx context.Context, r Resource, value []byte, ttl time.Duration) error {
	if ctx == nil || ttl <= 0 {
		return ErrInvalid
	}
	k, err := s.toKernelKeyForWrite(ctx, r, ttl)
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
	k, err := s.toKernelKeyForWrite(ctx, r, 0)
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
	type pendingPriv struct {
		res Resource
		b   scope.ScopeBinding
		vk  kcache.Key
	}
	keys := make([]kcache.Key, 0, len(resources))
	byKey := make(map[kcache.Key]Resource, len(resources))
	var privs []pendingPriv
	var pverKeys []kcache.Key
	seenPver := make(map[kcache.Key]struct{})
	for _, r := range resources {
		if _, err := Key(ctx, s.application, s.version, r); err != nil {
			return nil, err
		}
		if r.Host {
			k, err := kcache.HostKey("platform_cache", r.Module, s.application, s.version, r.Kind, r.ID)
			if err != nil {
				return nil, ErrInvalid
			}
			keys = append(keys, k)
			byKey[k] = r
			continue
		}
		b, ok := scope.Current(ctx)
		if !ok {
			return nil, scope.ErrDenied
		}
		if r.Private {
			vk, err := s.privateVersionKey(b, r)
			if err != nil {
				return nil, ErrInvalid
			}
			privs = append(privs, pendingPriv{res: r, b: b, vk: vk})
			if _, exists := seenPver[vk]; !exists {
				seenPver[vk] = struct{}{}
				pverKeys = append(pverKeys, vk)
			}
			continue
		}
		k, err := s.buildDataKey(b, r, "")
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
		byKey[k] = r
	}
	if len(pverKeys) > 0 {
		pvers, err := s.backend.GetMany(ctx, pverKeys)
		if err != nil {
			return nil, err
		}
		for _, pp := range privs {
			raw, hit := pvers[pp.vk]
			if !hit || len(raw) == 0 {
				continue
			}
			k, err := s.buildDataKey(pp.b, pp.res, string(raw))
			if err != nil {
				return nil, err
			}
			keys = append(keys, k)
			byKey[k] = pp.res
		}
	}
	if len(keys) == 0 {
		return map[Resource][]byte{}, nil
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
		k, err := s.toKernelKeyForWrite(ctx, it.Resource, ttl)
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
	k, err := s.toKernelKeyForWrite(ctx, r, ttl)
	if err != nil {
		return nil, err
	}
	return s.backend.Load(ctx, k, ttl, load)
}
