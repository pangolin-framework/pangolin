package policy

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"slices"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	defaultGrantCacheTTL    = 30 * time.Second
	defaultGrantNegativeTTL = 5 * time.Second
)

// CachedGrantStore wraps a GrantStore with atomic-entity caching and O(1)
// random-token Epoch stamps (gver, sys_gver, rver). It NEVER caches final
// boolean authorization decisions and NEVER scans Redis keys.
type CachedGrantStore struct {
	inner  GrantStore
	store  kcache.Store
	posTTL time.Duration
	negTTL time.Duration
}

// CachedGrantStoreOption customizes CachedGrantStore.
type CachedGrantStoreOption func(*CachedGrantStore) error

// WithGrantCacheTTL sets the cache TTL for roles, epochs, principal roles, and
// raw grant lists (default 30s).
func WithGrantCacheTTL(d time.Duration) CachedGrantStoreOption {
	return func(c *CachedGrantStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.posTTL = d
		return nil
	}
}

// WithGrantCacheNegativeTTL sets the negative cache TTL for missing roles (default 5s).
func WithGrantCacheNegativeTTL(d time.Duration) CachedGrantStoreOption {
	return func(c *CachedGrantStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.negTTL = d
		return nil
	}
}

// NewCachedGrantStore creates a CachedGrantStore backed by inner and store.
func NewCachedGrantStore(inner GrantStore, store kcache.Store, opts ...CachedGrantStoreOption) (*CachedGrantStore, error) {
	if inner == nil {
		return nil, ErrInvalid
	}
	c := &CachedGrantStore{
		inner:  inner,
		store:  kcache.Effective(store),
		posTTL: defaultGrantCacheTTL,
		negTTL: defaultGrantNegativeTTL,
	}
	for _, opt := range opts {
		if opt == nil {
			return nil, ErrInvalid
		}
		if err := opt(c); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (c *CachedGrantStore) cacheActive(ctx context.Context) bool {
	return c != nil && kcache.BackendOf(c.store) != "nop" && !uow.InWriteTransaction(ctx)
}

func policyGverKey(target scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("policy", target.TenantID, "gver", target.Kind, target.ID)
}

func policySysGverKey() (kcache.Key, error) {
	return kcache.HostKey("policy", "sys_gver", "system")
}

func policyRverKey(target scope.ScopeRef) (kcache.Key, error) {
	return kcache.NewKey("policy", target.TenantID, "rver", target.Kind, target.ID)
}

func policyRoleKey(target scope.ScopeRef, roleID string) (kcache.Key, error) {
	return kcache.NewKey("policy", target.TenantID, "role", target.Kind, target.ID, roleID)
}

func policyProlesKey(target scope.ScopeRef, rver string, p scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("policy", target.TenantID, "proles", target.Kind, target.ID, rver, p.Kind, p.ID)
}

func (c *CachedGrantStore) loadEpoch(ctx context.Context, k kcache.Key) (string, bool) {
	raw, err := c.store.Load(ctx, k, c.posTTL, func(context.Context) ([]byte, error) {
		return []byte(rand.Text()), nil
	})
	if err != nil || len(raw) == 0 {
		if err != nil {
			slog.WarnContext(ctx, "policy cache epoch lookup degraded", "kind", k.Kind, "error", err)
		}
		return "", false
	}
	return string(raw), true
}

func (c *CachedGrantStore) invalidateKeys(ctx context.Context, keys ...kcache.Key) {
	if kcache.BackendOf(c.store) == "nop" || len(keys) == 0 {
		return
	}
	_ = uow.CacheInvalidateAfterCommit(ctx, c.store, keys...)
}

func (c *CachedGrantStore) invalidatePrincipalRoles(ctx context.Context, target scope.ScopeRef, p scope.PrincipalRef) {
	if kcache.BackendOf(c.store) == "nop" {
		return
	}
	rk, err := policyRverKey(target)
	if err != nil {
		return
	}
	_ = uow.AfterCommit(ctx, func(hctx context.Context) error {
		raw, hit, gerr := c.store.Get(hctx, rk)
		if gerr != nil {
			return c.store.Delete(hctx, rk)
		}
		if !hit || len(raw) == 0 {
			return nil
		}
		pk, perr := policyProlesKey(target, string(raw), p)
		if perr != nil {
			return c.store.Delete(hctx, rk)
		}
		return c.store.Delete(hctx, pk)
	})
}

func (c *CachedGrantStore) SetGrant(ctx context.Context, g Grant) error {
	if err := c.inner.SetGrant(ctx, g); err != nil {
		return err
	}
	if g.Provider == ProviderSystem {
		if k, err := policySysGverKey(); err == nil {
			c.invalidateKeys(ctx, k)
		}
	} else {
		if k, err := policyGverKey(g.Scope); err == nil {
			c.invalidateKeys(ctx, k)
		}
	}
	return nil
}

func (c *CachedGrantStore) ListGrants(ctx context.Context, target scope.ScopeRef, provider ProviderKind, providerKey string) ([]Grant, error) {
	return c.inner.ListGrants(ctx, target, provider, providerKey)
}

func (c *CachedGrantStore) SnapshotRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (Rules, error) {
	if ctx == nil || permission == "" || scope.Validate(target) != nil || principal.ID == "" || (principal.Kind != "user" && principal.Kind != "service") {
		return Rules{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Rules{}, err
	}
	if !c.cacheActive(ctx) {
		return c.inner.SnapshotRules(ctx, target, principal, roleIDs, permission)
	}
	gk, err1 := policyGverKey(target)
	sk, err2 := policySysGverKey()
	if err1 != nil || err2 != nil {
		return c.inner.SnapshotRules(ctx, target, principal, roleIDs, permission)
	}
	gver, ok1 := c.loadEpoch(ctx, gk)
	sysGver, ok2 := c.loadEpoch(ctx, sk)
	if !ok1 || !ok2 {
		return c.inner.SnapshotRules(ctx, target, principal, roleIDs, permission)
	}
	grantsKey, err := kcache.NewKey("policy", target.TenantID, "grants", target.Kind, target.ID, gver, sysGver, permission)
	if err != nil {
		return c.inner.SnapshotRules(ctx, target, principal, roleIDs, permission)
	}
	grants, err := uow.CacheReadThrough(ctx, c.store, grantsKey, c.posTTL, func(lctx context.Context) ([]Grant, error) {
		scopedGrants, gerr := c.inner.ListGrants(lctx, target, "", "")
		if gerr != nil {
			return nil, gerr
		}
		sysGrants, serr := c.inner.ListGrants(lctx, scope.ScopeRef{}, ProviderSystem, "system")
		if serr != nil {
			return nil, serr
		}
		out := make([]Grant, 0, 8)
		for _, g := range scopedGrants {
			if g.Permission == permission {
				out = append(out, g)
			}
		}
		for _, g := range sysGrants {
			if g.Permission == permission {
				out = append(out, g)
			}
		}
		return out, nil
	})
	if err != nil {
		return Rules{}, err
	}
	return evalRulesFromGrants(grants, target, principal, roleIDs, permission), nil
}

func evalRulesFromGrants(grants []Grant, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) Rules {
	roleSet := make(map[string]bool, len(roleIDs))
	for _, rid := range roleIDs {
		roleSet[rid] = true
	}
	canonicalPrincipal := PrincipalKey(principal)
	var rules Rules
	for _, g := range grants {
		if g.Permission != permission {
			continue
		}
		switch g.Provider {
		case ProviderUser:
			if g.Scope != target {
				continue
			}
			if g.ProviderKey == canonicalPrincipal || (principal.Kind == "user" && g.ProviderKey == principal.ID) {
				rules.User = mergeUserDecision(rules.User, g.Decision)
			}
		case ProviderRole:
			if g.Scope != target {
				continue
			}
			if roleSet[g.ProviderKey] {
				rules.Roles = append(rules.Roles, g.Decision)
			}
		case ProviderTenant:
			if g.Scope == target && g.ProviderKey == target.TenantID {
				rules.Tenant = g.Decision
			}
		case ProviderSystem:
			if g.Scope == (scope.ScopeRef{}) && g.ProviderKey == "system" {
				rules.System = g.Decision
			}
		}
	}
	return rules
}

func (c *CachedGrantStore) CreateRole(ctx context.Context, role Role) (Role, error) {
	created, err := c.inner.CreateRole(ctx, role)
	if err != nil {
		return Role{}, err
	}
	if k, kerr := policyRoleKey(created.Scope, created.ID); kerr == nil {
		c.invalidateKeys(ctx, k)
	}
	return created, nil
}

func (c *CachedGrantStore) UpdateRole(ctx context.Context, role Role, expectedVersion int64) (Role, error) {
	updated, err := c.inner.UpdateRole(ctx, role, expectedVersion)
	if err != nil {
		return Role{}, err
	}
	if k, kerr := policyRoleKey(updated.Scope, updated.ID); kerr == nil {
		c.invalidateKeys(ctx, k)
	}
	return updated, nil
}

func (c *CachedGrantStore) DeleteRole(ctx context.Context, target scope.ScopeRef, roleID string) error {
	if err := c.inner.DeleteRole(ctx, target, roleID); err != nil {
		return err
	}
	var keys []kcache.Key
	if k, err := policyRoleKey(target, roleID); err == nil {
		keys = append(keys, k)
	}
	if gk, err := policyGverKey(target); err == nil {
		keys = append(keys, gk)
	}
	c.invalidateKeys(ctx, keys...)
	return nil
}

func (c *CachedGrantStore) DeleteRoleCascade(ctx context.Context, target scope.ScopeRef, roleID string) error {
	if err := c.inner.DeleteRoleCascade(ctx, target, roleID); err != nil {
		return err
	}
	var keys []kcache.Key
	if k, err := policyRoleKey(target, roleID); err == nil {
		keys = append(keys, k)
	}
	if gk, err := policyGverKey(target); err == nil {
		keys = append(keys, gk)
	}
	if rk, err := policyRverKey(target); err == nil {
		keys = append(keys, rk)
	}
	c.invalidateKeys(ctx, keys...)
	return nil
}

func (c *CachedGrantStore) GetRole(ctx context.Context, target scope.ScopeRef, roleID string) (Role, error) {
	if !c.cacheActive(ctx) {
		return c.inner.GetRole(ctx, target, roleID)
	}
	k, err := policyRoleKey(target, roleID)
	if err != nil {
		return c.inner.GetRole(ctx, target, roleID)
	}
	typed, err := kcache.NewTyped[kcache.Entry[Role]](c.store)
	if err != nil {
		return c.inner.GetRole(ctx, target, roleID)
	}
	if entry, hit, gerr := typed.Get(ctx, k); gerr == nil && hit {
		if !entry.Found {
			return Role{}, ErrNotFound
		}
		return entry.Value, nil
	} else if gerr != nil {
		slog.WarnContext(ctx, "policy role cache read degraded", "error", gerr)
	}
	role, err := c.inner.GetRole(ctx, target, roleID)
	if errors.Is(err, ErrNotFound) {
		_ = typed.Set(ctx, k, kcache.Entry[Role]{Found: false}, c.negTTL)
		return Role{}, err
	}
	if err != nil {
		return Role{}, err
	}
	_ = typed.Set(ctx, k, kcache.Entry[Role]{Found: true, Value: role}, c.posTTL)
	return role, nil
}

func (c *CachedGrantStore) GetRoleByName(ctx context.Context, target scope.ScopeRef, name string) (Role, error) {
	return c.inner.GetRoleByName(ctx, target, name)
}

func (c *CachedGrantStore) ListRoles(ctx context.Context, target scope.ScopeRef) ([]Role, error) {
	return c.inner.ListRoles(ctx, target)
}

func (c *CachedGrantStore) AssignRole(ctx context.Context, assignment RoleAssignment) error {
	if err := c.inner.AssignRole(ctx, assignment); err != nil {
		return err
	}
	c.invalidatePrincipalRoles(ctx, assignment.Scope, assignment.Principal)
	return nil
}

func (c *CachedGrantStore) UnassignRole(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID string) error {
	if err := c.inner.UnassignRole(ctx, target, principal, roleID); err != nil {
		return err
	}
	c.invalidatePrincipalRoles(ctx, target, principal)
	return nil
}

func (c *CachedGrantStore) UnassignRoleByOrigin(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID, origin string) error {
	if err := c.inner.UnassignRoleByOrigin(ctx, target, principal, roleID, origin); err != nil {
		return err
	}
	c.invalidatePrincipalRoles(ctx, target, principal)
	return nil
}

func (c *CachedGrantStore) SyncOriginRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, origin string, desiredRoleIDs []string) error {
	if err := c.inner.SyncOriginRoles(ctx, target, principal, origin, desiredRoleIDs); err != nil {
		return err
	}
	c.invalidatePrincipalRoles(ctx, target, principal)
	return nil
}

func (c *CachedGrantStore) PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	if !c.cacheActive(ctx) {
		return c.inner.PrincipalRoleIDs(ctx, target, principal)
	}
	rk, err := policyRverKey(target)
	if err != nil {
		return c.inner.PrincipalRoleIDs(ctx, target, principal)
	}
	rver, ok := c.loadEpoch(ctx, rk)
	if !ok {
		return c.inner.PrincipalRoleIDs(ctx, target, principal)
	}
	pk, err := policyProlesKey(target, rver, principal)
	if err != nil {
		return c.inner.PrincipalRoleIDs(ctx, target, principal)
	}
	ids, err := uow.CacheReadThrough(ctx, c.store, pk, c.posTTL, func(lctx context.Context) ([]string, error) {
		return c.inner.PrincipalRoleIDs(lctx, target, principal)
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(ids), nil
}

func (c *CachedGrantStore) RoleHolderCounts(ctx context.Context, target scope.ScopeRef) (map[string]int, error) {
	return c.inner.RoleHolderCounts(ctx, target)
}

func (c *CachedGrantStore) RoleHolders(ctx context.Context, target scope.ScopeRef, roleID string) ([]scope.PrincipalRef, error) {
	return c.inner.RoleHolders(ctx, target, roleID)
}

func (c *CachedGrantStore) ListRoleAssignments(ctx context.Context, target scope.ScopeRef) ([]RoleAssignment, error) {
	return c.inner.ListRoleAssignments(ctx, target)
}

var _ GrantStore = (*CachedGrantStore)(nil)
