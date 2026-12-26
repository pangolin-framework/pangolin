package tenancy

import (
	"context"
	"errors"
	"log/slog"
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

// CachedAuthority wraps an Authority with per-request ambient memoization and
// an optional distributed kernel/cache.Store. Only scope.ErrDenied is
// negatively cached; scope.ErrAuthorityUnavailable and backend outages are
// never cached.
type CachedAuthority struct {
	inner  Authority
	store  kcache.Store
	typed  *kcache.Typed[kcache.Entry[string]]
	posTTL time.Duration
	negTTL time.Duration
	clock  clock.Clock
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
// entries in store (nil/typed-nil store normalizes to Nop while keeping
// per-request memoization active when installed via cache.WithRequestMemo).
func NewCachedAuthority(inner Authority, store kcache.Store, opts ...CachedAuthorityOption) (*CachedAuthority, error) {
	if inner == nil {
		return nil, scope.ErrInvalid
	}
	eff := kcache.Effective(store)
	typed, err := kcache.NewTyped[kcache.Entry[string]](eff)
	if err != nil {
		return nil, err
	}
	a := &CachedAuthority{
		inner:  inner,
		store:  eff,
		typed:  typed,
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

func authorityCacheKey(tenantID string, p scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("tenancy", tenantID, "mem", p.Kind, p.ID)
}

// Invalidate clears the memo entry and schedules post-commit eviction in store.
func (a *CachedAuthority) Invalidate(ctx context.Context, tenantID string, p scope.PrincipalRef) error {
	if a == nil {
		return scope.ErrInvalid
	}
	k, err := authorityCacheKey(tenantID, p)
	if err != nil {
		return err
	}
	kcache.MemoDelete(ctx, k)
	return uow.CacheInvalidateAfterCommit(ctx, a.store, k)
}

// Check implements Authority with per-request memoization and distributed caching.
func (a *CachedAuthority) Check(ctx context.Context, p scope.PrincipalRef, tenantID string) (string, error) {
	if a == nil || a.inner == nil {
		return "", scope.ErrAuthorityUnavailable
	}
	if uow.InWriteTransaction(ctx) {
		return a.inner.Check(ctx, p, tenantID)
	}
	k, kerr := authorityCacheKey(tenantID, p)
	if kerr != nil {
		return a.inner.Check(ctx, p, tenantID)
	}
	if entry, ok := kcache.MemoGet[kcache.Entry[string]](ctx, k); ok {
		if entry.Found {
			return entry.Value, nil
		}
		return "", scope.ErrDenied
	}
	distActive := kcache.BackendOf(a.store) != "nop"
	if distActive {
		entry, hit, err := a.typed.Get(ctx, k)
		if err == nil && hit {
			kcache.MemoSet(ctx, k, entry)
			if entry.Found {
				return entry.Value, nil
			}
			return "", scope.ErrDenied
		}
		if err != nil {
			slog.WarnContext(ctx, "tenancy authority cache read degraded", "error", err)
		}
	}
	rev, err := a.inner.Check(ctx, p, tenantID)
	if err == nil && strings.TrimSpace(rev) != "" {
		entry := kcache.Entry[string]{Found: true, Value: rev}
		kcache.MemoSet(ctx, k, entry)
		if distActive {
			if serr := a.typed.Set(ctx, k, entry, a.posTTL); serr != nil {
				slog.WarnContext(ctx, "tenancy authority cache write skipped", "error", serr)
			}
		}
		return rev, nil
	}
	if errors.Is(err, scope.ErrDenied) && !errors.Is(err, scope.ErrAuthorityUnavailable) {
		entry := kcache.Entry[string]{Found: false}
		kcache.MemoSet(ctx, k, entry)
		if distActive {
			if serr := a.typed.Set(ctx, k, entry, a.negTTL); serr != nil {
				slog.WarnContext(ctx, "tenancy authority negative cache write skipped", "error", serr)
			}
		}
		return "", err
	}
	// ErrAuthorityUnavailable or transient backend failures are NEVER cached.
	return "", err
}

var _ Authority = (*CachedAuthority)(nil)
