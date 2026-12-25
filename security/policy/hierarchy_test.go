package policy_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type polHierarchyProv struct {
	kinds   []string
	parents map[scope.ScopeRef][]scope.ParentLink
}

func (p *polHierarchyProv) Kinds() []string { return p.kinds }
func (p *polHierarchyProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "r1"}, nil
}
func (p *polHierarchyProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
func (p *polHierarchyProv) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	return p.parents[b.Ref], nil
}

func TestExtendScopeKindsAndHierarchyAuthorizer(t *testing.T) {
	b := policy.NewDefinitionBuilder()
	b.AddGroup(policy.PermissionGroup{Name: "artifacts"})
	b.Add(policy.PermissionDefinition{Code: "artifacts.read", Group: "artifacts", AllowedScopeKinds: []string{"org.organization"}})
	b.Add(policy.PermissionDefinition{Code: "artifacts.push", Group: "artifacts", Parent: "artifacts.read", AllowedScopeKinds: []string{"org.organization"}})
	b.ExtendScopeKinds("harbor.project", "artifacts")
	b.ExtendScopeKinds("workspace.env", "artifacts.read", "artifacts.push")
	pReg, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if err := pReg.ValidateForScope("artifacts.push", "workspace.env"); err != nil {
		t.Fatalf("expected extended scope kind allowed: %v", err)
	}
	if len(pReg.ScopeKindExtensions()) != 4 {
		t.Fatalf("expected 4 extension records, got %+v", pReg.ScopeKindExtensions())
	}

	// Build 4-layer hierarchy: Enterprise --(GovernanceOnly)--> Org --(InheritPermissions)--> Project --(InheritPermissions)--> Env
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	ent := scope.ScopeRef{TenantID: "t1", Kind: "org.enterprise", ID: "ent-1"}
	org := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-1"}
	proj := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-1"}
	env := scope.ScopeRef{TenantID: "t1", Kind: "workspace.env", ID: "prod"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	hp := &polHierarchyProv{
		kinds: []string{"tenant", "org.enterprise", "org.organization", "harbor.project", "workspace.env"},
		parents: map[scope.ScopeRef][]scope.ParentLink{
			env:  {{Ref: proj, EdgeMode: scope.InheritPermissions}},
			proj: {{Ref: org, EdgeMode: scope.InheritPermissions}},
			org:  {{Ref: ent, EdgeMode: scope.GovernanceOnly}},
			ent:  {{Ref: t1, EdgeMode: scope.GovernanceOnly}},
		},
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "t1", true }
	sb, _ := scope.NewRegistryBuilder(idFn)
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: hp})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "org.enterprise", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}}})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "org.enterprise", Mode: scope.GovernanceOnly}}})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}}})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "workspace.env", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "harbor.project", Mode: scope.InheritPermissions}}})
	sReg, err := sb.Build()
	if err != nil {
		t.Fatalf("scope Build: %v", err)
	}

	store := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: store, Registry: pReg, Ancestry: sReg}
	ctxEnv, _ := sReg.Bind(context.Background(), env)

	// 1. Enterprise GovernanceOnly Allow MUST NOT cascade into Project/Env (A77 invariant).
	entRole, err := store.CreateRole(context.Background(), policy.Role{Scope: ent, ID: "r-ent-owner", Name: "ent_owner", Inheritable: true})
	if err != nil {
		t.Fatalf("CreateRole entRole: %v", err)
	}
	_ = store.AssignRole(context.Background(), policy.RoleAssignment{Scope: ent, Principal: alice, RoleID: entRole.ID})
	_ = store.SetGrant(context.Background(), policy.Grant{Scope: ent, Provider: policy.ProviderRole, ProviderKey: entRole.ID, Permission: "artifacts.read", Decision: policy.Allow})
	if err := authz.Authorize(ctxEnv, "artifacts.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Enterprise Allow must NOT cascade through GovernanceOnly edge, got %v", err)
	}

	// 2. Org Inheritable role cascades into Env; non-inheritable role stays local.
	orgLocal, err := store.CreateRole(context.Background(), policy.Role{Scope: org, ID: "r-org-billing", Name: "billing_only", Inheritable: false})
	if err != nil {
		t.Fatalf("CreateRole orgLocal: %v", err)
	}
	_ = store.AssignRole(context.Background(), policy.RoleAssignment{Scope: org, Principal: alice, RoleID: orgLocal.ID})
	_ = store.SetGrant(context.Background(), policy.Grant{Scope: org, Provider: policy.ProviderRole, ProviderKey: orgLocal.ID, Permission: "artifacts.push", Decision: policy.Allow})
	if err := authz.Authorize(ctxEnv, "artifacts.push"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("non-inheritable role must NOT cascade, got %v", err)
	}

	orgOwner, err := store.CreateRole(context.Background(), policy.Role{Scope: org, ID: "r-org-owner", Name: "org_owner", Inheritable: true})
	if err != nil {
		t.Fatalf("CreateRole orgOwner: %v", err)
	}
	_ = store.AssignRole(context.Background(), policy.RoleAssignment{Scope: org, Principal: alice, RoleID: orgOwner.ID})
	_ = store.SetGrant(context.Background(), policy.Grant{Scope: org, Provider: policy.ProviderRole, ProviderKey: orgOwner.ID, Permission: "artifacts.read", Decision: policy.Allow})
	if err := authz.Authorize(ctxEnv, "artifacts.read"); err != nil {
		t.Fatalf("expected inheritable org role to allow artifacts.read on env, got %v", err)
	}
	eff, err := authz.EffectivePermissions(ctxEnv)
	if err != nil || !reflect.DeepEqual(eff, []string{"artifacts.read"}) {
		t.Fatalf("EffectivePermissions = %v, %v; want [artifacts.read]", eff, err)
	}

	// 3. Enterprise Explicit Deny vetoes even if Env grants Allow directly.
	_ = store.SetGrant(context.Background(), policy.Grant{Scope: env, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "artifacts.read", Decision: policy.Allow})
	_ = store.SetGrant(context.Background(), policy.Grant{Scope: ent, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "artifacts.read", Decision: policy.Deny})
	if err := authz.Authorize(ctxEnv, "artifacts.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Enterprise Deny must veto Env Allow, got %v", err)
	}
	if err := authz.CheckRestrictions(ctxEnv, env, alice, "artifacts.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("CheckRestrictions must surface ancestor Deny, got %v", err)
	}
}

func TestParallelConflictModesAndHardRestriction(t *testing.T) {
	s1 := scope.ScopeRef{TenantID: "t1", Kind: "deploy.service", ID: "s1"}
	tf := scope.ScopeRef{TenantID: "t1", Kind: "taskforce", ID: "tf-1"}
	dept := scope.ScopeRef{TenantID: "t1", Kind: "org.department", ID: "dept-a"}
	pci := scope.ScopeRef{TenantID: "t1", Kind: "compliance.zone", ID: "pci"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	build := func(mode scope.ParallelConflictMode) (*scope.Registry, *policy.GrantAuthorizer, *policy.MemoryGrantStore) {
		hp := &polHierarchyProv{
			kinds: []string{"tenant", "taskforce", "org.department", "compliance.zone", "deploy.service"},
			parents: map[scope.ScopeRef][]scope.ParentLink{
				s1: {
					{Ref: tf, EdgeMode: scope.InheritPermissions},
					{Ref: dept, EdgeMode: scope.InheritPermissions},
					{Ref: pci, EdgeMode: scope.GovernanceOnly},
				},
			},
		}
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "t1", true }
		sb, _ := scope.NewRegistryBuilder(idFn)
		_ = sb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: hp})
		_ = sb.RegisterKind(scope.KindRegistration{Kind: "taskforce", Provider: hp})
		_ = sb.RegisterKind(scope.KindRegistration{Kind: "org.department", Provider: hp})
		_ = sb.RegisterKind(scope.KindRegistration{Kind: "compliance.zone", Provider: hp})
		_ = sb.RegisterKind(scope.KindRegistration{
			Kind:                 "deploy.service",
			Provider:             hp,
			AllowMultipleParents: true,
			ParallelConflict:     mode,
			Parents: []scope.ParentEdge{
				{ParentKind: "taskforce", Mode: scope.InheritPermissions, Priority: 300},
				{ParentKind: "org.department", Mode: scope.InheritPermissions, Priority: 100},
				{ParentKind: "compliance.zone", Mode: scope.GovernanceOnly, Priority: 50, HardRestriction: true},
			},
		})
		sReg, err := sb.Build()
		if err != nil {
			t.Fatal(err)
		}
		pb := policy.NewDefinitionBuilder()
		pb.AddGroup(policy.PermissionGroup{Name: "deploy"})
		pb.Add(policy.PermissionDefinition{Code: "deploy.run", Group: "deploy"})
		pReg, _ := pb.Build()
		st := policy.NewMemoryGrantStore()
		return sReg, &policy.GrantAuthorizer{Store: st, Registry: pReg, Ancestry: sReg}, st
	}

	// ParallelDenyWins: dept-a Deny vetoes tf-1 Allow.
	sReg1, authz1, st1 := build(scope.ParallelDenyWins)
	_ = st1.SetGrant(context.Background(), policy.Grant{Scope: tf, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.run", Decision: policy.Allow})
	_ = st1.SetGrant(context.Background(), policy.Grant{Scope: dept, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.run", Decision: policy.Deny})
	ctx1, _ := sReg1.Bind(context.Background(), s1)
	if err := authz1.Authorize(ctx1, "deploy.run"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ParallelDenyWins expected Deny, got %v", err)
	}

	// ParallelPrecedenceOverride: tf-1(P300) Allow overrides dept-a(P100) Deny,
	// UNTIL HardRestriction compliance.zone(P50) denies!
	sReg2, authz2, st2 := build(scope.ParallelPrecedenceOverride)
	_ = st2.SetGrant(context.Background(), policy.Grant{Scope: tf, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.run", Decision: policy.Allow})
	_ = st2.SetGrant(context.Background(), policy.Grant{Scope: dept, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.run", Decision: policy.Deny})
	ctx2, _ := sReg2.Bind(context.Background(), s1)
	if err := authz2.Authorize(ctx2, "deploy.run"); err != nil {
		t.Fatalf("ParallelPrecedenceOverride expected tf-1 Allow to win, got %v", err)
	}
	_ = st2.SetGrant(context.Background(), policy.Grant{Scope: pci, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.run", Decision: policy.Deny})
	if err := authz2.Authorize(ctx2, "deploy.run"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("HardRestriction pci Deny must override even ParallelPrecedenceOverride, got %v", err)
	}
}
