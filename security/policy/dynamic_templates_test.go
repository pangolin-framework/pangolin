package policy_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type staticTestProvider struct{ kind string }

func (p staticTestProvider) Kinds() []string { return []string{p.kind} }
func (p staticTestProvider) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "rev-1"}, nil
}
func (p staticTestProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindTestScope(t *testing.T, pr scope.PrincipalRef, ref scope.ScopeRef) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return pr, ref.TenantID, true
	}, staticTestProvider{kind: ref.Kind})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type countingBatchEvaluator struct {
	batchCalls  atomic.Int64
	singleCalls atomic.Int64
	decisions   map[string]policy.Decision
	err         error
}

func (c *countingBatchEvaluator) Evaluate(_ context.Context, _ scope.ScopeRef, _ scope.PrincipalRef, permission string) (policy.Decision, error) {
	c.singleCalls.Add(1)
	if c.err != nil {
		return policy.Abstain, c.err
	}
	return c.decisions[permission], nil
}

func (c *countingBatchEvaluator) EvaluateBatch(_ context.Context, _ scope.ScopeRef, _ scope.PrincipalRef, permissions []string) (map[string]policy.Decision, error) {
	c.batchCalls.Add(1)
	if c.err != nil {
		return nil, c.err
	}
	out := make(map[string]policy.Decision, len(permissions))
	for _, p := range permissions {
		if d, ok := c.decisions[p]; ok {
			out[p] = d
		}
	}
	return out, nil
}

func TestRoleTemplateCRUDAndThreeLayerOverride(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	store := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "ci.repo.read", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
			b.Add(policy.PermissionDefinition{Code: "ci.build.trigger", Group: "ci", Parent: "ci.repo.read", AllowedScopeKinds: []string{"git.repo"}})
			b.Add(policy.PermissionDefinition{Code: "ci.deploy.prod", Group: "ci", Parent: "ci.build.trigger", AllowedScopeKinds: []string{"git.repo"}})
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	// System default templates (tenant_id = "").
	sysWriter, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Git Writer", IsStatic: true,
	})
	if err != nil || sysWriter.Version != 1 {
		t.Fatalf("CreateRoleTemplate(system) = (%+v, %v)", sysWriter, err)
	}
	if _, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "", TargetScopeKind: "git.repo", ID: "git.writer2", Name: "git writer",
	}); !errors.Is(err, policy.ErrConflict) {
		t.Fatalf("duplicate name = %v, want ErrConflict", err)
	}
	if err := store.DeleteRoleTemplate(ctx, "", "git.repo", "git.writer"); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("delete static template = %v, want ErrStaticRole", err)
	}
	if _, err := store.UpdateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Renamed",
	}, 1); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("rename static template = %v, want ErrStaticRole", err)
	}
	for _, perm := range []string{"ci.repo.read", "ci.build.trigger", "ci.deploy.prod"} {
		if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
			TenantID: "", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: perm, Decision: policy.Allow,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Tenant template overrides ci.deploy.prod -> Deny.
	if _, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "t1", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Git Writer",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
		TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.deploy.prod", Decision: policy.Deny,
	}); err != nil {
		t.Fatal(err)
	}
	// Extra tenant guard role denies ci.build.trigger across multi-role.
	if _, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "t1", TargetScopeKind: "git.repo", ID: "git.freeze", Name: "Freeze Guard",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
		TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "git.freeze", Permission: "ci.build.trigger", Decision: policy.Deny,
	}); err != nil {
		t.Fatal(err)
	}

	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "repo-1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	dynRoles := []string{"git.writer"}
	authz := &policy.GrantAuthorizer{
		Store:    store,
		Registry: reg,
		RoleResolvers: []policy.RoleResolver{
			policy.RoleResolverFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
				return dynRoles, nil
			}),
		},
	}

	// System allows read & build; Tenant overrides deploy -> Deny.
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.repo.read"); err != nil {
		t.Fatalf("ci.repo.read should be allowed via system template: %v", err)
	}
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.build.trigger"); err != nil {
		t.Fatalf("ci.build.trigger should be allowed via system template: %v", err)
	}
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ci.deploy.prod should be denied by tenant template override: %v", err)
	}

	// Instance override beats tenant template for the SAME role_id.
	if err := store.SetGrant(ctx, policy.Grant{
		Scope: repo, Provider: policy.ProviderRole, ProviderKey: "git.writer", Permission: "ci.deploy.prod", Decision: policy.Allow,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.deploy.prod"); err != nil {
		t.Fatalf("instance role grant must override tenant template for same role_id: %v", err)
	}

	// Cross-role deny wins even if git.writer allows.
	dynRoles = []string{"git.writer", "git.freeze"}
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.build.trigger"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-role deny must win: %v", err)
	}
	// Parent permission deny also blocks child ci.deploy.prod.
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("parent permission deny must block child: %v", err)
	}

	// User explicit deny beats everything.
	dynRoles = []string{"git.writer"}
	if err := store.SetGrant(ctx, policy.Grant{
		Scope: repo, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "ci.repo.read", Decision: policy.Deny,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("user deny must win: %v", err)
	}
}

func TestDynamicRuleEvaluatorBatchingAndRestrictions(t *testing.T) {
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.Add(policy.PermissionDefinition{Code: "ci.read", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
		b.Add(policy.PermissionDefinition{Code: "ci.write", Group: "ci", Parent: "ci.read", AllowedScopeKinds: []string{"git.repo"}})
		b.Add(policy.PermissionDefinition{Code: "ci.deploy", Group: "ci", Parent: "ci.write", AllowedScopeKinds: []string{"git.repo"}})
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewMemoryGrantStore()
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	ctx := bindTestScope(t, alice, repo)

	ev := &countingBatchEvaluator{
		decisions: map[string]policy.Decision{
			"ci.read":   policy.Allow,
			"ci.write":  policy.Allow,
			"ci.deploy": policy.Deny,
		},
	}
	authz := &policy.GrantAuthorizer{
		Store:          store,
		Registry:       reg,
		RuleEvaluators: []policy.RuleEvaluator{ev},
	}

	// EffectivePermissions uses EvaluateBatch once (no N+1).
	perms, err := authz.EffectivePermissions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(perms, []string{"ci.read", "ci.write"}) {
		t.Fatalf("EffectivePermissions = %v, want [ci.read ci.write]", perms)
	}
	if ev.batchCalls.Load() != 1 || ev.singleCalls.Load() != 0 {
		t.Fatalf("expected 1 batch call and 0 single calls, got batch=%d single=%d", ev.batchCalls.Load(), ev.singleCalls.Load())
	}

	// CheckRestrictions strictly ignores dynamic Allow and enforces dynamic Deny.
	if err := authz.CheckRestrictions(ctx, repo, alice, "ci.read"); err != nil {
		t.Fatalf("CheckRestrictions(ci.read) = %v, want nil", err)
	}
	if err := authz.CheckRestrictions(ctx, repo, alice, "ci.deploy"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CheckRestrictions(ci.deploy) = %v, want ErrDenied", err)
	}

	// Dynamic Allow cannot override local User Deny.
	if err := store.SetGrant(ctx, policy.Grant{
		Scope: repo, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "ci.read", Decision: policy.Deny,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("dynamic allow must not override local user deny: %v", err)
	}
	// Clear local deny before verifying evaluator errors fail closed.
	if err := store.SetGrant(ctx, policy.Grant{
		Scope: repo, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "ci.read", Decision: policy.Abstain,
	}); err != nil {
		t.Fatal(err)
	}

	// Dynamic evaluator error fails closed in Authorize and EffectivePermissions.
	ev.err = scope.ErrAuthorityUnavailable
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.write"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("expected ErrAuthorityUnavailable, got %v", err)
	}
	if _, err := authz.EffectivePermissions(ctx); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("EffectivePermissions must fail closed on evaluator error, got %v", err)
	}
}

func TestCachedGrantStoreTemplateEpochsAndManagerTenantCheck(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	mem := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	cacheStore, err := kcache.NewMemory(1024, clk)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := policy.NewCachedGrantStore(mem, cacheStore)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "ci.deploy.prod", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	admin := scope.PrincipalRef{Kind: "user", ID: "admin"}
	for _, p := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage} {
		_ = cached.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(admin), Permission: p, Decision: policy.Allow})
	}
	mgr, err := policy.NewManager(cached, reg, nil)
	if err != nil {
		t.Fatal(err)
	}

	adminTenantCtx := bindTestScope(t, admin, t1)
	if _, err := mgr.CreateRoleTemplate(adminTenantCtx, "git.repo", "writer", "Writer", "desc"); err != nil {
		t.Fatal(err)
	}
	// Manager validates targetScopeKind ("git.repo"), NOT tenant!
	if err := mgr.SetTemplateGrant(adminTenantCtx, "git.repo", "writer", "ci.deploy.prod", policy.Allow); err != nil {
		t.Fatalf("SetTemplateGrant with git.repo-only permission failed: %v", err)
	}
	// Snapshot warms cache.
	got, err := cached.SnapshotTemplateRules(ctx, "t1", "git.repo", []string{"writer"}, "ci.deploy.prod")
	if err != nil || got["writer"] != policy.Allow {
		t.Fatalf("SnapshotTemplateRules = (%v, %v), want Allow", got, err)
	}
	foreign := bindTestScope(t, admin, scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"})
	for _, templates := range []policy.RoleTemplateStore{mem, cached} {
		tpl := policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "writer", Name: "Override"}
		_, createErr := templates.CreateRoleTemplate(foreign, tpl)
		_, updateErr := templates.UpdateRoleTemplate(foreign, tpl, 1)
		deleteErr := templates.DeleteRoleTemplate(foreign, "t1", "git.repo", "writer")
		_, listErr := templates.ListRoleTemplates(foreign, "t1", "git.repo")
		_, grantsErr := templates.ListTemplateGrants(foreign, "t1", "git.repo", "writer")
		for op, err := range map[string]error{"create": createErr, "update": updateErr, "delete": deleteErr, "list": listErr, "grants": grantsErr} {
			if !errors.Is(err, scope.ErrDenied) {
				t.Errorf("foreign %s: %v", op, err)
			}
		}
		if _, err := templates.SnapshotTemplateRules(foreign, "t1", "git.repo", []string{"writer"}, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("foreign warmed snapshot: %v", err)
		}
		if _, err := templates.GetRoleTemplate(foreign, "t1", "git.repo", "writer"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("foreign read: %v", err)
		}
		for _, tenant := range []string{"", "t1"} {
			if err := templates.SetTemplateGrant(foreign, policy.RoleTemplateGrant{TenantID: tenant, RoleID: "writer", TargetScopeKind: "git.repo", Permission: "ci.deploy.prod", Decision: policy.Deny}); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("foreign grant: %v", err)
			}
		}
	}
	// Updating template grant invalidates tplver epoch immediately.
	if err := mgr.SetTemplateGrant(adminTenantCtx, "git.repo", "writer", "ci.deploy.prod", policy.Deny); err != nil {
		t.Fatal(err)
	}
	got, err = cached.SnapshotTemplateRules(ctx, "t1", "git.repo", []string{"writer"}, "ci.deploy.prod")
	if err != nil || got["writer"] != policy.Deny {
		t.Fatalf("SnapshotTemplateRules after update = (%v, %v), want Deny", got, err)
	}

	// Non-tenant scope cannot manage templates.
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	adminRepoCtx := bindTestScope(t, admin, repo)
	if _, err := mgr.CreateRoleTemplate(adminRepoCtx, "git.repo", "x", "X", ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("non-tenant CreateRoleTemplate = %v, want ErrDenied", err)
	}

	// Cover Manager and CachedGrantStore template lifecycle methods + WithRoleTemplateStore.
	mgrExplicit, err := policy.NewManager(mem, reg, nil, policy.WithRoleTemplateStore(cached))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgrExplicit.UpdateRoleTemplate(adminTenantCtx, "git.repo", "writer", "Repo Writer", "d2", 1); err != nil {
		t.Fatal(err)
	}
	if tpl, err := mgrExplicit.GetRoleTemplate(adminTenantCtx, "git.repo", "writer"); err != nil || tpl.Version != 2 {
		t.Fatalf("GetRoleTemplate = (%+v, %v)", tpl, err)
	}
	if list, err := mgrExplicit.ListRoleTemplates(adminTenantCtx, "git.repo"); err != nil || len(list) != 1 {
		t.Fatalf("ListRoleTemplates = (%+v, %v)", list, err)
	}
	if grants, err := mgrExplicit.ListTemplateGrants(adminTenantCtx, "git.repo", "writer"); err != nil || len(grants) != 1 {
		t.Fatalf("ListTemplateGrants = (%+v, %v)", grants, err)
	}
	if err := mgrExplicit.DeleteRoleTemplate(adminTenantCtx, "git.repo", "writer"); err != nil {
		t.Fatal(err)
	}
	// MemoryGrantStore direct template error/update/list coverage.
	if _, err := mem.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "r1", Name: "R1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.UpdateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "r1", Name: "R1b"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.ListRoleTemplates(ctx, "t1", "git.repo"); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.GetRoleTemplate(ctx, "t1", "git.repo", "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("missing template = %v", err)
	}
	if err := mem.DeleteRoleTemplate(ctx, "t1", "git.repo", "r1"); err != nil {
		t.Fatal(err)
	}
	// Cover CachedGrantStore ListGrantsForPermission + single RuleEvaluatorFunc.
	if err := cached.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderTenant, ProviderKey: "t1", Permission: "ci.deploy.prod", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}
	if _, err := cached.ListGrantsForPermission(ctx, repo, "ci.deploy.prod"); err != nil {
		t.Fatal(err)
	}
	evalFn := policy.RuleEvaluatorFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef, string) (policy.Decision, error) {
		return policy.Allow, nil
	})
	if d, err := evalFn.Evaluate(ctx, repo, admin, "ci.deploy.prod"); err != nil || d != policy.Allow {
		t.Fatalf("RuleEvaluatorFunc.Evaluate = (%v, %v)", d, err)
	}
	gaWithCached := &policy.GrantAuthorizer{Store: cached, Registry: reg, RuleEvaluators: []policy.RuleEvaluator{evalFn}}
	if err := gaWithCached.AuthorizePrincipal(ctx, repo, admin, "ci.deploy.prod"); err != nil {
		t.Fatalf("gaWithCached.AuthorizePrincipal = %v", err)
	}
}

type plainGrantStoreWrapper struct {
	inner policy.GrantStore
}

func (w plainGrantStoreWrapper) SetGrant(ctx context.Context, g policy.Grant) error {
	return w.inner.SetGrant(ctx, g)
}
func (w plainGrantStoreWrapper) ListGrants(ctx context.Context, target scope.ScopeRef, provider policy.ProviderKind, providerKey string) ([]policy.Grant, error) {
	return w.inner.ListGrants(ctx, target, provider, providerKey)
}
func (w plainGrantStoreWrapper) SnapshotRules(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleIDs []string, permission string) (policy.Rules, error) {
	return w.inner.SnapshotRules(ctx, target, principal, roleIDs, permission)
}
func (w plainGrantStoreWrapper) CreateRole(ctx context.Context, role policy.Role) (policy.Role, error) {
	return w.inner.CreateRole(ctx, role)
}
func (w plainGrantStoreWrapper) UpdateRole(ctx context.Context, role policy.Role, expectedVersion int64) (policy.Role, error) {
	return w.inner.UpdateRole(ctx, role, expectedVersion)
}
func (w plainGrantStoreWrapper) DeleteRole(ctx context.Context, target scope.ScopeRef, roleID string) error {
	return w.inner.DeleteRole(ctx, target, roleID)
}
func (w plainGrantStoreWrapper) DeleteRoleCascade(ctx context.Context, target scope.ScopeRef, roleID string) error {
	return w.inner.DeleteRoleCascade(ctx, target, roleID)
}
func (w plainGrantStoreWrapper) GetRole(ctx context.Context, target scope.ScopeRef, roleID string) (policy.Role, error) {
	return w.inner.GetRole(ctx, target, roleID)
}
func (w plainGrantStoreWrapper) GetRoleByName(ctx context.Context, target scope.ScopeRef, name string) (policy.Role, error) {
	return w.inner.GetRoleByName(ctx, target, name)
}
func (w plainGrantStoreWrapper) ListRoles(ctx context.Context, target scope.ScopeRef) ([]policy.Role, error) {
	return w.inner.ListRoles(ctx, target)
}
func (w plainGrantStoreWrapper) AssignRole(ctx context.Context, a policy.RoleAssignment) error {
	return w.inner.AssignRole(ctx, a)
}
func (w plainGrantStoreWrapper) UnassignRole(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID string) error {
	return w.inner.UnassignRole(ctx, target, principal, roleID)
}
func (w plainGrantStoreWrapper) UnassignRoleByOrigin(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, roleID, origin string) error {
	return w.inner.UnassignRoleByOrigin(ctx, target, principal, roleID, origin)
}
func (w plainGrantStoreWrapper) SyncOriginRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, origin string, desiredRoleIDs []string) error {
	return w.inner.SyncOriginRoles(ctx, target, principal, origin, desiredRoleIDs)
}
func (w plainGrantStoreWrapper) PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error) {
	return w.inner.PrincipalRoleIDs(ctx, target, principal)
}
func (w plainGrantStoreWrapper) RoleHolderCounts(ctx context.Context, target scope.ScopeRef) (map[string]int, error) {
	return w.inner.RoleHolderCounts(ctx, target)
}
func (w plainGrantStoreWrapper) RoleHolders(ctx context.Context, target scope.ScopeRef, roleID string) ([]scope.PrincipalRef, error) {
	return w.inner.RoleHolders(ctx, target, roleID)
}
func (w plainGrantStoreWrapper) ListRoleAssignments(ctx context.Context, target scope.ScopeRef) ([]policy.RoleAssignment, error) {
	return w.inner.ListRoleAssignments(ctx, target)
}

type staticAncestry struct {
	ancestors []scope.AncestorNode
	mode      scope.ParallelConflictMode
	err       error
}

func (a staticAncestry) Ancestors(context.Context, scope.ScopeBinding) ([]scope.AncestorNode, error) {
	if a.err != nil {
		return nil, a.err
	}
	return a.ancestors, nil
}
func (a staticAncestry) ParallelConflict(string) scope.ParallelConflictMode { return a.mode }

func TestDynamicTemplatesEdgeCasesCacheFallbackAndAncestry(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	clk := clock.NewSentinelFake()
	mem := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	cacheStore, err := kcache.NewMemory(1024, clk)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "ci.read", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
			b.Add(policy.PermissionDefinition{Code: "ci.deploy", Group: "ci", Parent: "ci.read", AllowedScopeKinds: []string{"git.repo"}})
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	// MemoryGrantStore validation and error paths.
	for _, tpl := range []policy.RoleTemplate{
		{TenantID: "*", TargetScopeKind: "git.repo", ID: "x", Name: "X"},
		{TenantID: "t1", TargetScopeKind: " git.repo ", ID: "x", Name: "X"},
		{TenantID: "t1", TargetScopeKind: "git.repo", ID: "", Name: "X"},
		{TenantID: "t1", TargetScopeKind: "git.repo", ID: "x", Name: ""},
	} {
		if _, err := mem.CreateRoleTemplate(ctx, tpl); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("CreateRoleTemplate(%+v) = %v, want ErrInvalid", tpl, err)
		}
	}
	if _, err := mem.CreateRoleTemplate(nil, policy.RoleTemplate{}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil ctx create must fail")
	}
	if _, err := mem.CreateRoleTemplate(canceled, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "a", Name: "A"}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled ctx create must fail")
	}
	if _, err := mem.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "r1", Name: "One"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "r1", Name: "Two"}); !errors.Is(err, policy.ErrConflict) {
		t.Fatal("duplicate id must conflict")
	}
	if _, err := mem.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "r2", Name: "Two"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.UpdateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "r2", Name: "one"}, 1); !errors.Is(err, policy.ErrConflict) {
		t.Fatal("update duplicate name must conflict")
	}
	if _, err := mem.UpdateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "r2", Name: "Two2"}, 99); !errors.Is(err, policy.ErrConflict) {
		t.Fatal("update stale version must conflict")
	}
	if _, err := mem.UpdateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "missing", Name: "M"}, 1); !errors.Is(err, policy.ErrNotFound) {
		t.Fatal("update missing must fail")
	}
	if _, err := mem.UpdateRoleTemplate(nil, policy.RoleTemplate{}, 0); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("invalid update args must fail")
	}
	if _, err := mem.UpdateRoleTemplate(canceled, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "r1", Name: "One"}, 1); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled update must fail")
	}
	if err := mem.DeleteRoleTemplate(ctx, "t1", "git.repo", "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatal("delete missing must fail")
	}
	if err := mem.DeleteRoleTemplate(canceled, "t1", "git.repo", "r1"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled delete must fail")
	}
	if err := mem.DeleteRoleTemplate(nil, "t1", "git.repo", "r1"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil delete must fail")
	}
	if _, err := mem.GetRoleTemplate(nil, "t1", "git.repo", "r1"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil get must fail")
	}
	if _, err := mem.GetRoleTemplate(canceled, "t1", "git.repo", "r1"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled get must fail")
	}
	if _, err := mem.ListRoleTemplates(nil, "t1", "git.repo"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil list must fail")
	}
	if _, err := mem.ListRoleTemplates(canceled, "t1", "git.repo"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled list must fail")
	}
	if err := mem.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "r1", Permission: "ci.read", Decision: policy.Decision(99)}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("invalid decision must fail")
	}
	if err := mem.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "missing", Permission: "ci.read", Decision: policy.Allow}); !errors.Is(err, policy.ErrNotFound) {
		t.Fatal("grant on missing template must fail")
	}
	if err := mem.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "", Permission: "ci.read", Decision: policy.Allow}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("blank role grant must fail")
	}
	if err := mem.SetTemplateGrant(nil, policy.RoleTemplateGrant{}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil grant must fail")
	}
	if err := mem.SetTemplateGrant(canceled, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "r1", Permission: "ci.read", Decision: policy.Allow}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled grant must fail")
	}
	_ = mem.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "r1", Permission: "ci.read", Decision: policy.Allow})
	_ = mem.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "r2", Permission: "ci.deploy", Decision: policy.Deny})
	if all, err := mem.ListTemplateGrants(ctx, "t1", "git.repo", ""); err != nil || len(all) != 2 {
		t.Fatalf("ListTemplateGrants all = (%+v, %v)", all, err)
	}
	if err := mem.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "r1", Permission: "ci.read", Decision: policy.Abstain}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.ListTemplateGrants(nil, "t1", "git.repo", ""); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil list grants must fail")
	}
	if _, err := mem.ListTemplateGrants(canceled, "t1", "git.repo", ""); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled list grants must fail")
	}
	if got, err := mem.SnapshotTemplateRules(ctx, "t1", "git.repo", nil, "ci.read"); err != nil || got != nil {
		t.Fatalf("empty roleIDs snapshot = (%v, %v)", got, err)
	}
	if _, err := mem.SnapshotTemplateRules(nil, "t1", "git.repo", []string{"r1"}, "ci.read"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil snapshot must fail")
	}
	if _, err := mem.SnapshotTemplateRules(canceled, "t1", "git.repo", []string{"r1"}, "ci.read"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled snapshot must fail")
	}

	// Plain GrantStore wrapped by CachedGrantStore: SupportsRoleTemplates == false & fallback loadGrantsForPermission.
	plain := plainGrantStoreWrapper{inner: mem}
	cachedPlain, err := policy.NewCachedGrantStore(plain, cacheStore)
	if err != nil {
		t.Fatal(err)
	}
	if cachedPlain.SupportsRoleTemplates() {
		t.Fatal("plain wrapper must not report role template support")
	}
	if _, err := cachedPlain.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "x", Name: "X"}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid on non-template inner")
	}
	if _, err := cachedPlain.UpdateRoleTemplate(ctx, policy.RoleTemplate{}, 1); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}
	if err := cachedPlain.DeleteRoleTemplate(ctx, "t1", "git.repo", "x"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}
	if _, err := cachedPlain.GetRoleTemplate(ctx, "t1", "git.repo", "x"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}
	if _, err := cachedPlain.ListRoleTemplates(ctx, "t1", "git.repo"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}
	if err := cachedPlain.SetTemplateGrant(ctx, policy.RoleTemplateGrant{}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}
	if _, err := cachedPlain.ListTemplateGrants(ctx, "t1", "git.repo", ""); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}
	if _, err := cachedPlain.SnapshotTemplateRules(ctx, "t1", "git.repo", []string{"r1"}, "ci.read"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}

	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	_ = mem.SetGrant(ctx, policy.Grant{Scope: repo, Provider: policy.ProviderRole, ProviderKey: "r1", Permission: "ci.read", Decision: policy.Allow})
	_ = mem.SetGrant(ctx, policy.Grant{Scope: scope.ScopeRef{}, Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "ci.read", Decision: policy.Allow})
	// Hits fallback loadGrantsForPermission on plain inner.
	if gs, err := cachedPlain.ListGrantsForPermission(ctx, repo, "ci.read"); err != nil || len(gs) < 2 {
		t.Fatalf("ListGrantsForPermission fallback = (%+v, %v)", gs, err)
	}
	// Warm hit.
	if gs, err := cachedPlain.ListGrantsForPermission(ctx, repo, "ci.read"); err != nil || len(gs) < 2 {
		t.Fatalf("ListGrantsForPermission hit = (%+v, %v)", gs, err)
	}
	// Plain inner with TemplateStore on GrantAuthorizer hits snapshotCombinedRules fallback branch.
	gaFallback := &policy.GrantAuthorizer{
		Store:         plain,
		TemplateStore: mem,
		Registry:      reg,
		RoleResolvers: []policy.RoleResolver{
			policy.RoleResolverFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
				return []string{"r1", "r2", " ", "r1"}, nil
			}),
		},
	}
	if err := gaFallback.AuthorizePrincipal(ctx, repo, alice, "ci.read"); err != nil {
		t.Fatalf("snapshotCombinedRules fallback allow = %v", err)
	}
	if err := gaFallback.AuthorizePrincipal(ctx, repo, alice, "ci.deploy"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("snapshotCombinedRules fallback deny = %v", err)
	}

	// CachedGrantStore with MemoryGrantStore: system-only SnapshotTemplateRules + invalid/empty args.
	cachedMem, _ := policy.NewCachedGrantStore(mem, cacheStore)
	_, _ = cachedMem.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "", TargetScopeKind: "git.repo", ID: "sysr", Name: "SysR"})
	_ = cachedMem.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "", TargetScopeKind: "git.repo", RoleID: "sysr", Permission: "ci.read", Decision: policy.Allow})
	if res, err := cachedMem.SnapshotTemplateRules(ctx, "", "git.repo", []string{"sysr"}, "ci.read"); err != nil || res["sysr"] != policy.Allow {
		t.Fatalf("system SnapshotTemplateRules = (%v, %v)", res, err)
	}
	if _, err := cachedMem.SnapshotTemplateRules(ctx, "", "git.repo", nil, "ci.read"); err != nil {
		t.Fatal(err)
	}
	if _, err := cachedMem.SnapshotTemplateRules(nil, "", "git.repo", []string{"sysr"}, "ci.read"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("expected ErrInvalid")
	}

	// Ancestry + dynamic RuleEvaluator + RoleResolver error + invalid dynamic decision.
	parent := scope.ScopeRef{TenantID: "t1", Kind: "org.project", ID: "p1"}
	ancAllow := staticAncestry{ancestors: []scope.AncestorNode{{Ref: parent, PositiveReachable: true}}, mode: scope.ParallelDenyWins}
	ev := &countingBatchEvaluator{decisions: map[string]policy.Decision{"ci.read": policy.Allow, "ci.deploy": policy.Allow}}
	gaAnc := &policy.GrantAuthorizer{
		Store:          mem,
		Registry:       reg,
		Ancestry:       ancAllow,
		RuleEvaluators: []policy.RuleEvaluator{ev},
	}
	boundCtx := bindTestScope(t, alice, repo)
	if err := gaAnc.AuthorizePrincipal(boundCtx, repo, alice, "ci.deploy"); err != nil {
		t.Fatalf("ancestry dynamic allow = %v", err)
	}
	if perms, err := gaAnc.EffectivePermissions(boundCtx); err != nil || len(perms) != 2 {
		t.Fatalf("ancestry EffectivePermissions = (%v, %v)", perms, err)
	}
	if err := gaAnc.CheckRestrictions(boundCtx, repo, alice, "ci.deploy"); err != nil {
		t.Fatalf("ancestry CheckRestrictions allow ignored = %v", err)
	}
	// Dynamic parent deny blocks child in ancestry & CheckRestrictions.
	ev.decisions["ci.read"] = policy.Deny
	if err := gaAnc.AuthorizePrincipal(boundCtx, repo, alice, "ci.deploy"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ancestry dynamic parent deny = %v", err)
	}
	if err := gaAnc.CheckRestrictions(boundCtx, repo, alice, "ci.deploy"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CheckRestrictions dynamic parent deny = %v", err)
	}
	// ParallelPrecedenceOverride branch.
	gaAnc.Ancestry = staticAncestry{ancestors: []scope.AncestorNode{{Ref: parent, PositiveReachable: true}}, mode: scope.ParallelPrecedenceOverride}
	ev.decisions["ci.read"] = policy.Allow
	ev.decisions["ci.deploy"] = policy.Deny
	if err := gaAnc.AuthorizePrincipal(boundCtx, repo, alice, "ci.deploy"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("override dynamic deny = %v", err)
	}
	ev.decisions["ci.deploy"] = policy.Allow
	if err := gaAnc.AuthorizePrincipal(boundCtx, repo, alice, "ci.deploy"); err != nil {
		t.Fatalf("override dynamic allow = %v", err)
	}
	// Invalid dynamic decision fails closed.
	gaBad := &policy.GrantAuthorizer{
		Store:    mem,
		Registry: reg,
		RuleEvaluators: []policy.RuleEvaluator{policy.RuleEvaluatorFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef, string) (policy.Decision, error) {
			return policy.Decision(7), nil
		})},
	}
	if err := gaBad.AuthorizePrincipal(ctx, repo, alice, "ci.read"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("invalid dynamic decision = %v, want ErrInvalid", err)
	}
	// RoleResolver error propagates.
	gaErr := &policy.GrantAuthorizer{
		Store:    mem,
		Registry: reg,
		RoleResolvers: []policy.RoleResolver{policy.RoleResolverFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
			return nil, scope.ErrAuthorityUnavailable
		})},
	}
	if err := gaErr.AuthorizePrincipal(ctx, repo, alice, "ci.read"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("RoleResolver error = %v", err)
	}
	// Manager nil templateStore error.
	mgrNoTpl, _ := policy.NewManager(plain, reg, nil)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	adminCtx := bindTestScope(t, alice, t1)
	if _, err := mgrNoTpl.CreateRoleTemplate(adminCtx, "git.repo", "x", "X", ""); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("nil templateStore manager = %v", err)
	}
}

func FuzzRoleTemplateValidationAndEval(f *testing.F) {
	f.Add("t1", "git.repo", "writer", "Writer", "ci.read", int(policy.Allow))
	f.Add("", "git.repo", "reader", "Reader", "ci.read", int(policy.Deny))
	f.Add("*", "git.repo", "bad", "Bad", "ci.read", 1)
	f.Add("t1", "*", "bad", "Bad", "ci.read", 1)
	f.Add("t1", " git.repo ", "bad", "Bad", "ci.read", 99)
	f.Fuzz(func(t *testing.T, tenantID, scopeKind, roleID, name, perm string, dec int) {
		tpl := policy.RoleTemplate{
			TenantID:        tenantID,
			TargetScopeKind: scopeKind,
			ID:              roleID,
			Name:            name,
		}
		err := policy.ValidateRoleTemplate(tpl)
		if tenantID == "*" || scopeKind == "*" || scopeKind == "" {
			if err == nil {
				t.Fatalf("expected validation error for tenant=%q kind=%q", tenantID, scopeKind)
			}
		}
		_ = policy.ValidateRoleTemplateGrant(policy.RoleTemplateGrant{
			TenantID:        tenantID,
			TargetScopeKind: scopeKind,
			RoleID:          roleID,
			Permission:      perm,
			Decision:        policy.Decision(dec % 5),
		})
	})
}

func BenchmarkGrantAuthorizerWithTemplatesAndDynamic(b *testing.B) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	mem := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	cacheStore, _ := kcache.NewMemory(1024, clk)
	cached, _ := policy.NewCachedGrantStore(mem, cacheStore)
	reg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(func(db *policy.DefinitionBuilder) error {
		db.Add(policy.PermissionDefinition{Code: "ci.build.trigger", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
		return nil
	}))
	_, _ = cached.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "writer", Name: "Writer"})
	_ = cached.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "writer", Permission: "ci.build.trigger", Decision: policy.Allow})
	authz := &policy.GrantAuthorizer{
		Store:    cached,
		Registry: reg,
		RoleResolvers: []policy.RoleResolver{
			policy.RoleResolverFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
				return []string{"writer"}, nil
			}),
		},
	}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	for b.Loop() {
		if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.build.trigger"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDynamicTemplateCannotOverrideHardDeny(t *testing.T) {
	ref := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	pr := scope.PrincipalRef{Kind: "user", ID: "alice"}
	ctx := bindTestScope(t, pr, ref)
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.Add(policy.PermissionDefinition{Code: "repo.read", Group: "repo"})
		b.Add(policy.PermissionDefinition{Code: "repo.edit", Group: "repo", Parent: "repo.read"})
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, deny := range []policy.Grant{
		{Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "repo.read", Decision: policy.Deny},
		{Scope: ref, Provider: policy.ProviderTenant, ProviderKey: "t1", Permission: "repo.read", Decision: policy.Deny},
	} {
		store := policy.NewMemoryGrantStore()
		if _, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: ref.Kind, ID: "editor", Name: "editor"}); err != nil {
			t.Fatal(err)
		}
		for _, perm := range []string{"repo.read", "repo.edit"} {
			if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: ref.Kind, RoleID: "editor", Permission: perm, Decision: policy.Allow}); err != nil {
				t.Fatal(err)
			}
		}
		a := &policy.GrantAuthorizer{Store: store, Registry: reg, RoleResolvers: []policy.RoleResolver{policy.RoleResolverFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
			return []string{"editor"}, nil
		})}}
		if err := a.Authorize(ctx, "repo.edit"); err != nil {
			t.Fatal(err)
		}
		if err := store.SetGrant(ctx, deny); err != nil {
			t.Fatal(err)
		}
		for _, perm := range []string{"repo.read", "repo.edit"} {
			if err := a.AuthorizePrincipal(ctx, ref, pr, perm); !errors.Is(err, scope.ErrDenied) {
				t.Errorf("%s deny overridden for %s: %v", deny.Provider, perm, err)
			}
		}
		if got, err := a.EffectivePermissions(ctx); err != nil || len(got) != 0 {
			t.Errorf("effective %v, %v", got, err)
		}
	}
}
