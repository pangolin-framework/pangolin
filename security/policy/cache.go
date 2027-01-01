package policy

import (
	"context"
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

// PermissionGrantLister is optionally implemented by GrantStore backends (such
// as MemoryGrantStore and security/policy/database.Store) so CachedGrantStore
// can fetch target-scope and system grants for a single permission in one query
// instead of pulling all grants for the entire scope twice.
type PermissionGrantLister interface {
	ListGrantsForPermission(ctx context.Context, target scope.ScopeRef, permission string) ([]Grant, error)
}

// CachedGrantStore wraps a GrantStore with atomic-entity version-stamped
// caching and O(1) random-token Epoch stamps (gver, sys_gver, rver, prver,
// rolever). It NEVER caches final boolean authorization decisions and NEVER
// scans Redis keys.
type CachedGrantStore struct {
	inner       GrantStore
	store       kcache.Store
	posTTL      time.Duration
	negTTL      time.Duration
	explicitTTL time.Duration
}

// CachedGrantStoreOption customizes CachedGrantStore.
type CachedGrantStoreOption func(*CachedGrantStore) error

// WithGrantCacheTTL sets the cache TTL for roles, principal roles, and raw
// grant lists (default 30s).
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

// WithGrantCacheEpochTTL overrides the TTL for policy epoch stamp keys
// (default max(posTTL*4, 5m)).
func WithGrantCacheEpochTTL(d time.Duration) CachedGrantStoreOption {
	return func(c *CachedGrantStore) error {
		if d <= 0 {
			return ErrInvalid
		}
		c.explicitTTL = d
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

func (c *CachedGrantStore) epochTTL() time.Duration {
	return kcache.EffectiveEpochTTL(c.posTTL, c.explicitTTL)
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

func policyPrverKey(target scope.ScopeRef, p scope.PrincipalRef) (kcache.Key, error) {
	return kcache.NewKey("policy", target.TenantID, "prver", target.Kind, target.ID, p.Kind, p.ID)
}

func policyRoleVerKey(target scope.ScopeRef, roleID string) (kcache.Key, error) {
	return kcache.NewKey("policy", target.TenantID, "rolever", target.Kind, target.ID, roleID)
}

func (c *CachedGrantStore) loadEpoch(ctx context.Context, k kcache.Key) (string, bool) {
	ver, err := kcache.LoadEpoch(ctx, c.store, k, c.epochTTL())
	if err != nil || ver == "" {
		if err != nil {
			slog.WarnContext(ctx, "policy cache epoch lookup degraded", "kind", k.Kind, "error", err)
		}
		return "", false
	}
	return ver, true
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
	if pk, err := policyPrverKey(target, p); err == nil {
		c.invalidateKeys(ctx, pk)
	}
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

func (c *CachedGrantStore) ListGrantsForPermission(ctx context.Context, target scope.ScopeRef, permission string) ([]Grant, error) {
	if ctx == nil || scope.Validate(target) != nil || permission == "" {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !c.cacheActive(ctx) {
		return c.loadGrantsForPermission(ctx, target, permission)
	}
	gk, err1 := policyGverKey(target)
	sk, err2 := policySysGverKey()
	if err1 != nil || err2 != nil {
		return c.loadGrantsForPermission(ctx, target, permission)
	}
	gver, ok1 := c.loadEpoch(ctx, gk)
	sysGver, ok2 := c.loadEpoch(ctx, sk)
	if !ok1 || !ok2 {
		return c.loadGrantsForPermission(ctx, target, permission)
	}
	grantsKey, err := kcache.NewKey("policy", target.TenantID, "grants", target.Kind, target.ID, gver, sysGver, permission)
	if err != nil {
		return c.loadGrantsForPermission(ctx, target, permission)
	}
	grants, err := uow.CacheReadThrough(ctx, c.store, grantsKey, c.posTTL, func(lctx context.Context) ([]Grant, error) {
		return c.loadGrantsForPermission(lctx, target, permission)
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(grants), nil
}

func (c *CachedGrantStore) loadGrantsForPermission(lctx context.Context, target scope.ScopeRef, permission string) ([]Grant, error) {
	if lister, ok := c.inner.(PermissionGrantLister); ok {
		return lister.ListGrantsForPermission(lctx, target, permission)
	}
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
		if lister, ok := c.inner.(PermissionGrantLister); ok {
			return lister.ListGrantsForPermission(lctx, target, permission)
		}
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
	if k, kerr := policyRoleVerKey(created.Scope, created.ID); kerr == nil {
		c.invalidateKeys(ctx, k)
	}
	return created, nil
}

func (c *CachedGrantStore) UpdateRole(ctx context.Context, role Role, expectedVersion int64) (Role, error) {
	updated, err := c.inner.UpdateRole(ctx, role, expectedVersion)
	if err != nil {
		return Role{}, err
	}
	if k, kerr := policyRoleVerKey(updated.Scope, updated.ID); kerr == nil {
		c.invalidateKeys(ctx, k)
	}
	return updated, nil
}

func (c *CachedGrantStore) DeleteRole(ctx context.Context, target scope.ScopeRef, roleID string) error {
	if err := c.inner.DeleteRole(ctx, target, roleID); err != nil {
		return err
	}
	var keys []kcache.Key
	if k, err := policyRoleVerKey(target, roleID); err == nil {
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
	if k, err := policyRoleVerKey(target, roleID); err == nil {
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
	vk, err := policyRoleVerKey(target, roleID)
	if err != nil {
		return c.inner.GetRole(ctx, target, roleID)
	}
	entry, err := uow.CacheReadStamped(ctx, c.store, vk, func(ver string) (kcache.Key, error) {
		return kcache.NewKey("policy", target.TenantID, "role", target.Kind, target.ID, roleID, ver)
	}, c.posTTL, c.negTTL, func(lctx context.Context) (kcache.Entry[Role], error) {
		role, gerr := c.inner.GetRole(lctx, target, roleID)
		if errors.Is(gerr, ErrNotFound) {
			return kcache.Entry[Role]{Found: false}, nil
		}
		if gerr != nil {
			return kcache.Entry[Role]{}, gerr
		}
		return kcache.Entry[Role]{Found: true, Value: role}, nil
	}, uow.WithEpochTTL(c.epochTTL()))
	if err != nil {
		return Role{}, err
	}
	if !entry.Found {
		return Role{}, ErrNotFound
	}
	return entry.Value, nil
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
	rk, err1 := policyRverKey(target)
	prk, err2 := policyPrverKey(target, principal)
	if err1 != nil || err2 != nil {
		return c.inner.PrincipalRoleIDs(ctx, target, principal)
	}
	rver, ok := c.loadEpoch(ctx, rk)
	if !ok {
		return c.inner.PrincipalRoleIDs(ctx, target, principal)
	}
	entry, err := uow.CacheReadStamped(ctx, c.store, prk, func(prver string) (kcache.Key, error) {
		return kcache.NewKey("policy", target.TenantID, "proles", target.Kind, target.ID, rver, prver, principal.Kind, principal.ID)
	}, c.posTTL, c.posTTL, func(lctx context.Context) (kcache.Entry[[]string], error) {
		ids, gerr := c.inner.PrincipalRoleIDs(lctx, target, principal)
		if gerr != nil {
			return kcache.Entry[[]string]{}, gerr
		}
		return kcache.Entry[[]string]{Found: true, Value: ids}, nil
	}, uow.WithEpochTTL(c.epochTTL()))
	if err != nil {
		return nil, err
	}
	return slices.Clone(entry.Value), nil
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

func (c *CachedGrantStore) ListRolesPage(ctx context.Context, q RolePageQuery) ([]Role, int64, error) {
	if ps, ok := c.inner.(PagedGrantStore); ok {
		return ps.ListRolesPage(ctx, q)
	}
	if q.Limit <= 0 || q.Offset < 0 || scope.Validate(q.Target) != nil {
		return nil, 0, ErrInvalid
	}
	all, err := c.inner.ListRoles(ctx, q.Target)
	if err != nil {
		return nil, 0, err
	}
	total := int64(len(all))
	var out []Role
	switch {
	case q.After != nil:
		for _, r := range all {
			if r.Name > q.After.Name || (r.Name == q.After.Name && r.ID > q.After.ID) {
				out = append(out, r)
				if len(out) >= q.Limit {
					break
				}
			}
		}
	case q.Offset < len(all):
		end := min(len(all), q.Offset+q.Limit)
		out = append([]Role(nil), all[q.Offset:end]...)
	}
	return out, total, nil
}

func (c *CachedGrantStore) ListRoleAssignmentsPage(ctx context.Context, q RoleAssignmentPageQuery) ([]RoleAssignment, int64, error) {
	if ps, ok := c.inner.(PagedGrantStore); ok {
		return ps.ListRoleAssignmentsPage(ctx, q)
	}
	if q.Limit <= 0 || q.Offset < 0 || scope.Validate(q.Target) != nil {
		return nil, 0, ErrInvalid
	}
	all, err := c.inner.ListRoleAssignments(ctx, q.Target)
	if err != nil {
		return nil, 0, err
	}
	total := int64(len(all))
	var out []RoleAssignment
	switch {
	case q.After != nil:
		for _, a := range all {
			if compareAssignmentAfter(a, *q.After) {
				out = append(out, a)
				if len(out) >= q.Limit {
					break
				}
			}
		}
	case q.Offset < len(all):
		end := min(len(all), q.Offset+q.Limit)
		out = append([]RoleAssignment(nil), all[q.Offset:end]...)
	}
	return out, total, nil
}

var (
	_ GrantStore            = (*CachedGrantStore)(nil)
	_ PermissionGrantLister = (*CachedGrantStore)(nil)
	_ PagedGrantStore       = (*CachedGrantStore)(nil)
	_ RoleTemplateStore     = (*CachedGrantStore)(nil)
)

func policyTplVerKey(tenantID, targetScopeKind string) (kcache.Key, error) {
	if tenantID == "" {
		return kcache.HostKey("policy", "systplver", targetScopeKind)
	}
	return kcache.NewKey("policy", tenantID, "tplver", targetScopeKind)
}

func (c *CachedGrantStore) SupportsRoleTemplates() bool {
	if c == nil || c.inner == nil {
		return false
	}
	if capCheck, ok := c.inner.(interface{ SupportsRoleTemplates() bool }); ok {
		return capCheck.SupportsRoleTemplates()
	}
	_, ok := c.inner.(RoleTemplateStore)
	return ok
}

func (c *CachedGrantStore) innerTemplateStore() (RoleTemplateStore, error) {
	if c == nil || c.inner == nil {
		return nil, ErrInvalid
	}
	ts, ok := c.inner.(RoleTemplateStore)
	if !ok {
		return nil, ErrInvalid
	}
	return ts, nil
}

func (c *CachedGrantStore) invalidateTemplateEpoch(ctx context.Context, tenantID, targetScopeKind string) {
	if kcache.BackendOf(c.store) == "nop" {
		return
	}
	if k, err := policyTplVerKey(tenantID, targetScopeKind); err == nil {
		c.invalidateKeys(ctx, k)
	}
}

func (c *CachedGrantStore) CreateRoleTemplate(ctx context.Context, tpl RoleTemplate) (RoleTemplate, error) {
	if err := CheckTemplateAccess(ctx, tpl.TenantID, true); err != nil {
		return RoleTemplate{}, err
	}
	ts, err := c.innerTemplateStore()
	if err != nil {
		return RoleTemplate{}, err
	}
	created, err := ts.CreateRoleTemplate(ctx, tpl)
	if err != nil {
		return RoleTemplate{}, err
	}
	c.invalidateTemplateEpoch(ctx, created.TenantID, created.TargetScopeKind)
	return created, nil
}

func (c *CachedGrantStore) UpdateRoleTemplate(ctx context.Context, tpl RoleTemplate, expectedVersion int64) (RoleTemplate, error) {
	if err := CheckTemplateAccess(ctx, tpl.TenantID, true); err != nil {
		return RoleTemplate{}, err
	}
	ts, err := c.innerTemplateStore()
	if err != nil {
		return RoleTemplate{}, err
	}
	updated, err := ts.UpdateRoleTemplate(ctx, tpl, expectedVersion)
	if err != nil {
		return RoleTemplate{}, err
	}
	c.invalidateTemplateEpoch(ctx, updated.TenantID, updated.TargetScopeKind)
	return updated, nil
}

func (c *CachedGrantStore) DeleteRoleTemplate(ctx context.Context, tenantID, targetScopeKind, roleID string) error {
	if err := CheckTemplateAccess(ctx, tenantID, true); err != nil {
		return err
	}
	ts, err := c.innerTemplateStore()
	if err != nil {
		return err
	}
	if err := ts.DeleteRoleTemplate(ctx, tenantID, targetScopeKind, roleID); err != nil {
		return err
	}
	c.invalidateTemplateEpoch(ctx, tenantID, targetScopeKind)
	return nil
}

func (c *CachedGrantStore) GetRoleTemplate(ctx context.Context, tenantID, targetScopeKind, roleID string) (RoleTemplate, error) {
	if err := CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return RoleTemplate{}, err
	}
	ts, err := c.innerTemplateStore()
	if err != nil {
		return RoleTemplate{}, err
	}
	return ts.GetRoleTemplate(ctx, tenantID, targetScopeKind, roleID)
}

func (c *CachedGrantStore) ListRoleTemplates(ctx context.Context, tenantID, targetScopeKind string) ([]RoleTemplate, error) {
	if err := CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	ts, err := c.innerTemplateStore()
	if err != nil {
		return nil, err
	}
	return ts.ListRoleTemplates(ctx, tenantID, targetScopeKind)
}

func (c *CachedGrantStore) SetTemplateGrant(ctx context.Context, g RoleTemplateGrant) error {
	if err := CheckTemplateAccess(ctx, g.TenantID, true); err != nil {
		return err
	}
	ts, err := c.innerTemplateStore()
	if err != nil {
		return err
	}
	if err := ts.SetTemplateGrant(ctx, g); err != nil {
		return err
	}
	c.invalidateTemplateEpoch(ctx, g.TenantID, g.TargetScopeKind)
	return nil
}

func (c *CachedGrantStore) ListTemplateGrants(ctx context.Context, tenantID, targetScopeKind, roleID string) ([]RoleTemplateGrant, error) {
	if err := CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	ts, err := c.innerTemplateStore()
	if err != nil {
		return nil, err
	}
	return ts.ListTemplateGrants(ctx, tenantID, targetScopeKind, roleID)
}

func (c *CachedGrantStore) SnapshotTemplateRules(ctx context.Context, tenantID, targetScopeKind string, roleIDs []string, permission string) (map[string]Decision, error) {
	if err := CheckTemplateAccess(ctx, tenantID, false); err != nil {
		return nil, err
	}
	ts, err := c.innerTemplateStore()
	if err != nil {
		return nil, err
	}
	if ValidateTemplateTenant(tenantID) != nil || ValidateScopeKind(targetScopeKind) != nil || permission == "" {
		return nil, ErrInvalid
	}
	if len(roleIDs) == 0 {
		return nil, nil
	}
	if !c.cacheActive(ctx) {
		return ts.SnapshotTemplateRules(ctx, tenantID, targetScopeKind, roleIDs, permission)
	}
	sysKey, err1 := policyTplVerKey("", targetScopeKind)
	if err1 != nil {
		return ts.SnapshotTemplateRules(ctx, tenantID, targetScopeKind, roleIDs, permission)
	}
	sysVer, ok1 := c.loadEpoch(ctx, sysKey)
	if !ok1 {
		return ts.SnapshotTemplateRules(ctx, tenantID, targetScopeKind, roleIDs, permission)
	}
	tenantVer := "none"
	var cacheKey kcache.Key
	if tenantID != "" {
		tk, terr := policyTplVerKey(tenantID, targetScopeKind)
		if terr != nil {
			return ts.SnapshotTemplateRules(ctx, tenantID, targetScopeKind, roleIDs, permission)
		}
		tv, tok := c.loadEpoch(ctx, tk)
		if !tok {
			return ts.SnapshotTemplateRules(ctx, tenantID, targetScopeKind, roleIDs, permission)
		}
		tenantVer = tv
		cacheKey, err = kcache.NewKey("policy", tenantID, "tplgrants", targetScopeKind, tenantVer, sysVer, permission)
	} else {
		cacheKey, err = kcache.HostKey("policy", "systplgrants", targetScopeKind, sysVer, permission)
	}
	if err != nil {
		return ts.SnapshotTemplateRules(ctx, tenantID, targetScopeKind, roleIDs, permission)
	}
	type tplSnapshotPayload struct {
		Tenant map[string]Decision `json:"t,omitempty"`
		System map[string]Decision `json:"s,omitempty"`
	}
	payload, err := uow.CacheReadThrough(ctx, c.store, cacheKey, c.posTTL, func(lctx context.Context) (tplSnapshotPayload, error) {
		res := tplSnapshotPayload{System: map[string]Decision{}}
		sysGrants, serr := ts.ListTemplateGrants(lctx, "", targetScopeKind, "")
		if serr != nil {
			return tplSnapshotPayload{}, serr
		}
		for _, g := range sysGrants {
			if g.Permission == permission && g.Decision != Abstain {
				res.System[g.RoleID] = g.Decision
			}
		}
		if tenantID != "" {
			res.Tenant = map[string]Decision{}
			tGrants, terr := ts.ListTemplateGrants(lctx, tenantID, targetScopeKind, "")
			if terr != nil {
				return tplSnapshotPayload{}, terr
			}
			for _, g := range tGrants {
				if g.Permission == permission && g.Decision != Abstain {
					res.Tenant[g.RoleID] = g.Decision
				}
			}
		}
		return res, nil
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]Decision, len(roleIDs))
	for _, rid := range roleIDs {
		if d, ok := payload.Tenant[rid]; ok {
			out[rid] = d
		} else if d, ok := payload.System[rid]; ok {
			out[rid] = d
		}
	}
	return out, nil
}
