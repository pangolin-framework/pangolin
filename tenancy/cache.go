package tenancy

import (
	"context"
	"errors"
	"strings"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	defaultAuthorityCacheTTL    = 30 * time.Second
	defaultAuthorityNegativeTTL = 5 * time.Second
)

// TenantMembershipVersionKey returns the canonical version-stamp key shared by
// tenancy.CachedAuthority, modules/organization, and security/scope/hierarchy
// to invalidate tenant membership across nodes in O(1).
func TenantMembershipVersionKey(tenantID string, p scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("tenancy", tenantID, "memver", p.Kind, p.ID)
}

func authorityMemoKey(tenantID string, p scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("tenancy", tenantID, "mem", p.Kind, p.ID)
}

// InvalidateTenantMembership clears per-request memoization for (tenantID, p)
// and deletes its distributed version stamp after the active UOW commits.
// Call this whenever external projections mutate pangolin_security.tenant_memberships.
func InvalidateTenantMembership(ctx context.Context, store kcache.Store, tenantID string, p scope.PrincipalRef) error {
	if mk, err := authorityMemoKey(tenantID, p); err == nil {
		kcache.MemoDelete(ctx, mk)
	}
	vk, err := TenantMembershipVersionKey(tenantID, p)
	if err != nil {
		return err
	}
	return uow.CacheInvalidateAfterCommit(ctx, kcache.Effective(store), vk)
}

// CachedAuthority wraps an Authority with per-request ambient memoization and
// an optional version-stamped distributed kernel/cache.Store. Only
// scope.ErrDenied is negatively cached; scope.ErrAuthorityUnavailable and
// backend outages are never cached.
type CachedAuthority struct {
	inner    Authority
	store    kcache.Store
	posTTL   time.Duration
	negTTL   time.Duration
	epochTTL time.Duration
	clock    clock.Clock
}

// CachedAuthorityOption customizes CachedAuthority.
type CachedAuthorityOption func(*CachedAuthority) error

// WithAuthorityCacheTTL sets the positive cache TTL (default 30s).
func WithAuthorityCacheTTL(d time.Duration) CachedAuthorityOption {
	return func(a *CachedAuthority) error {
		if d <= 0 {
			return scope.ErrInvalid
		}
		a.posTTL = d
		return nil
	}
}

// WithAuthorityNegativeTTL sets the negative cache TTL for ErrDenied (default 5s).
func WithAuthorityNegativeTTL(d time.Duration) CachedAuthorityOption {
	return func(a *CachedAuthority) error {
		if d <= 0 {
			return scope.ErrInvalid
		}
		a.negTTL = d
		return nil
	}
}

// WithAuthorityEpochTTL overrides the version-stamp epoch key TTL (default
// max(posTTL*4, 5m)).
func WithAuthorityEpochTTL(d time.Duration) CachedAuthorityOption {
	return func(a *CachedAuthority) error {
		if d <= 0 {
			return scope.ErrInvalid
		}
		a.epochTTL = d
		return nil
	}
}

// WithAuthorityClock injects a deterministic clock on CachedAuthority.
func WithAuthorityClock(clk clock.Clock) CachedAuthorityOption {
	return func(a *CachedAuthority) error {
		if clk == nil {
			return scope.ErrInvalid
		}
		a.clock = clk
		return nil
	}
}

// NewCachedAuthority creates a CachedAuthority delegating to inner and storing
// version-stamped entries in store (nil/typed-nil store normalizes to Nop
// while keeping per-request memoization active when installed via
// cache.WithRequestMemo).
func NewCachedAuthority(inner Authority, store kcache.Store, opts ...CachedAuthorityOption) (*CachedAuthority, error) {
	if inner == nil {
		return nil, scope.ErrInvalid
	}
	eff := kcache.Effective(store)
	a := &CachedAuthority{
		inner:  inner,
		store:  eff,
		posTTL: defaultAuthorityCacheTTL,
		negTTL: defaultAuthorityNegativeTTL,
	}
	for _, opt := range opts {
		if opt == nil {
			return nil, scope.ErrInvalid
		}
		if err := opt(a); err != nil {
			return nil, err
		}
	}
	a.clock = clock.Effective(a.clock)
	return a, nil
}

// Invalidate clears the memo entry and schedules post-commit version-stamp
// eviction in store.
func (a *CachedAuthority) Invalidate(ctx context.Context, tenantID string, p scope.PrincipalRef) error {
	if a == nil {
		return scope.ErrInvalid
	}
	return InvalidateTenantMembership(ctx, a.store, tenantID, p)
}

// Check implements Authority with per-request memoization and version-stamped
// distributed caching (immune to slow-reader post-commit poisoning).
func (a *CachedAuthority) Check(ctx context.Context, p scope.PrincipalRef, tenantID string) (string, error) {
	if a == nil || a.inner == nil {
		return "", scope.ErrAuthorityUnavailable
	}
	if uow.InWriteTransaction(ctx) || scope.RequiresLiveAuthority(ctx) {
		return a.inner.Check(ctx, p, tenantID)
	}
	mk, mErr := authorityMemoKey(tenantID, p)
	if mErr == nil {
		if entry, ok := kcache.MemoGet[kcache.Entry[string]](ctx, mk); ok {
			if entry.Found {
				return entry.Value, nil
			}
			return "", scope.ErrDenied
		}
	}
	vk, vErr := TenantMembershipVersionKey(tenantID, p)
	if vErr != nil || kcache.BackendOf(a.store) == "nop" {
		rev, err := a.inner.Check(ctx, p, tenantID)
		if err == nil && strings.TrimSpace(rev) != "" && mErr == nil {
			kcache.MemoSet(ctx, mk, kcache.Entry[string]{Found: true, Value: rev})
			return rev, nil
		}
		if errors.Is(err, scope.ErrDenied) && !errors.Is(err, scope.ErrAuthorityUnavailable) && mErr == nil {
			kcache.MemoSet(ctx, mk, kcache.Entry[string]{Found: false})
		}
		return rev, err
	}

	var deniedErr error
	entry, err := uow.CacheReadStamped(ctx, a.store, vk, func(ver string) (kcache.Key, error) {
		return kcache.NewKey("tenancy", tenantID, "mem", p.Kind, p.ID, ver)
	}, a.posTTL, a.negTTL, func(lctx context.Context) (kcache.Entry[string], error) {
		rev, cerr := a.inner.Check(lctx, p, tenantID)
		if cerr == nil && strings.TrimSpace(rev) != "" {
			return kcache.Entry[string]{Found: true, Value: rev}, nil
		}
		if errors.Is(cerr, scope.ErrDenied) && !errors.Is(cerr, scope.ErrAuthorityUnavailable) {
			deniedErr = cerr
			return kcache.Entry[string]{Found: false}, nil
		}
		// ErrAuthorityUnavailable or transient backend failures are NEVER cached.
		if cerr == nil {
			return kcache.Entry[string]{}, scope.ErrAuthorityUnavailable
		}
		return kcache.Entry[string]{}, cerr
	}, uow.WithEpochTTL(kcache.EffectiveEpochTTL(a.posTTL, a.epochTTL)))
	if err != nil {
		return "", err
	}
	if mErr == nil {
		kcache.MemoSet(ctx, mk, entry)
	}
	if entry.Found {
		return entry.Value, nil
	}
	if deniedErr != nil {
		return "", deniedErr
	}
	return "", scope.ErrDenied
}

var _ Authority = (*CachedAuthority)(nil)
