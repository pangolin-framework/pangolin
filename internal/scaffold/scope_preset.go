package scaffold

import (
	"fmt"
	"path/filepath"
	"strings"
)

func (c CLI) writeScopeModule(target, name string, p Project, scopeKind, parentKind string) error {
	modulePath := "example.com/" + p.Name
	scopeKind = strings.TrimSpace(scopeKind)
	if scopeKind == "" {
		scopeKind = name + ".item"
	}
	parentKind = strings.TrimSpace(parentKind)
	if parentKind == "" {
		parentKind = "tenant"
	}
	parentEdge := fmt.Sprintf(`{ParentKind: %q, Mode: scope.GovernanceOnly}`, parentKind)
	if parentKind != "tenant" {
		parentEdge = fmt.Sprintf(`{ParentKind: %q, Mode: scope.InheritPermissions, Optional: true},
		{ParentKind: "tenant", Mode: scope.GovernanceOnly}`, parentKind)
	}

	files := map[string]string{
		"module.go": fmt.Sprintf(`package %s

import (
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	"%s/foundation"
)

// ScopeKind identifies the custom scope hierarchy owned by modules/%s.
const ScopeKind = %q

// Module declares the %s custom scope hierarchy module.
type Module struct{}

func (m *Module) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: %q, Version: %q, RequiredScopeKinds: []string{ScopeKind}}
}

func (m *Module) DependsOn() []module.Ref {
	return []module.Ref{module.Of[foundation.Module]()}
}

// DeclarativeSpec returns the static parent-edge declaration for this scope kind.
func DeclarativeSpec() hierarchy.DeclarativeSpec {
	return hierarchy.DeclarativeSpec{
		Kind: ScopeKind,
		Parents: []scope.ParentEdge{
			%s,
		},
	}
}

func (m *Module) Configure(b module.RootBuilder) error {
	return module.Register(b.Services()).
		Singleton(DeclarativeSpec).
		Err()
}
`, name, modulePath, name, scopeKind, name, name, Version, parentEdge),

		name + "_test.go": fmt.Sprintf(`package %s_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	mod %q
)

func TestScopeModuleSpecValid(t *testing.T) {
	spec := mod.DeclarativeSpec()
	if spec.Kind != mod.ScopeKind {
		t.Fatalf("Kind = %%q, want %%q", spec.Kind, mod.ScopeKind)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-1", true
	}
	prov, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:    spec.Kind,
		Parents: spec.Parents,
		LoadNode: func(context.Context, hierarchy.Queryer, scope.ScopeRef, scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
			return hierarchy.NodeSnapshot{}, scope.ErrDenied
		},
	})
	if err != nil {
		t.Fatalf("NewProvider: %%v", err)
	}
	rb, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		t.Fatalf("NewRegistryBuilder: %%v", err)
	}
	if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		t.Fatalf("Register tenant: %%v", err)
	}
	if err := prov.RegisterWithBuilder(rb); err != nil {
		t.Fatalf("RegisterWithBuilder: %%v", err)
	}
	if _, err := rb.Build(); err != nil {
		t.Fatalf("Build: %%v", err)
	}
}
`, name, modulePath+"/modules/"+name),

		"README.md": fmt.Sprintf(`# modules/%s

Custom permission-isolation scope module for `+"`%s`"+` (parent: `+"`%s`"+`).
Uses `+"`security/scope/hierarchy`"+` and `+"`persistence/scopecatalog`"+` without modifying existing business tables (`+"`CHECK(scope_kind='tenant')`"+`-free).
`, name, scopeKind, parentKind),
	}

	for rel, raw := range files {
		formatted, err := formatGeneratedGo(rel, []byte(raw))
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(target, filepath.FromSlash(rel)), formatted); err != nil {
			return err
		}
	}
	return nil
}

func (c CLI) writeExternalScopeModule(target, name string, p Project, scopeKind, parentKind string) error {
	modulePath := "example.com/" + p.Name
	scopeKind = strings.TrimSpace(scopeKind)
	if scopeKind == "" {
		scopeKind = name + ".item"
	}
	parentKind = strings.TrimSpace(parentKind)
	if parentKind == "" {
		parentKind = "tenant"
	}
	permPrefix := scopeKind

	files := map[string]string{
		"module.go": fmt.Sprintf(`package %s

import (
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
	"%s/foundation"
)

// ScopeKind identifies the external-authority scope owned by modules/%s.
const ScopeKind = %q

// Default permission codes scoped strictly to ScopeKind.
const (
	PermissionRead   = %q
	PermissionWrite  = %q
	PermissionManage = %q
)

// Module declares the %s Mode C external-authority scope module.
type Module struct{}

func (m *Module) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: %q, Version: %q, RequiredScopeKinds: []string{ScopeKind}}
}

func (m *Module) DependsOn() []module.Ref {
	return []module.Ref{module.Of[foundation.Module]()}
}

func init() {
	foundation.RegisterModulePermissions(
		policy.PermissionDefinition{Code: PermissionRead, Group: ScopeKind, AllowedScopeKinds: []string{ScopeKind}},
		policy.PermissionDefinition{Code: PermissionWrite, Group: ScopeKind, Parent: PermissionRead, AllowedScopeKinds: []string{ScopeKind}},
		policy.PermissionDefinition{Code: PermissionManage, Group: ScopeKind, Parent: PermissionWrite, AllowedScopeKinds: []string{ScopeKind}},
	)
	foundation.RegisterModuleScopes(func(rb *scope.RegistryBuilder, id scope.IdentityReader, ga *policy.GrantAuthorizer) error {
		provider, err := NewExternalProvider(id, ga, nil, nil)
		if err != nil {
			return err
		}
		return provider.RegisterWithBuilder(rb)
	})
}


// DefaultRoleTemplates returns starter role templates mapped from external roles
// (reader, writer, admin). Seed them into policy.RoleTemplateStore at startup.
func DefaultRoleTemplates(tenantID string) []policy.RoleTemplate {
	return []policy.RoleTemplate{
		{TenantID: tenantID, TargetScopeKind: ScopeKind, ID: ScopeKind + ".reader", Name: "Reader", IsStatic: true},
		{TenantID: tenantID, TargetScopeKind: ScopeKind, ID: ScopeKind + ".writer", Name: "Writer", IsStatic: true},
		{TenantID: tenantID, TargetScopeKind: ScopeKind, ID: ScopeKind + ".admin", Name: "Admin", IsStatic: true},
	}
}

// NewExternalProvider constructs a Mode C external-authority ScopeProvider wired
// directly to *policy.GrantAuthorizer via RoleResolver and BatchRuleEvaluator.
func NewExternalProvider(
	id scope.IdentityReader,
	ga *policy.GrantAuthorizer,
	fetch external.FetchAuthorityFunc,
	clk clock.Clock,
) (*external.Provider, error) {
	if fetch == nil {
		fetch = FetchAuthority
	}
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind: ScopeKind,
		Parents: []scope.ParentEdge{
			{ParentKind: %q, Mode: scope.GovernanceOnly},
		},
		Identity:       id,
		Permissions:    ga,
		FetchAuthority: fetch,
		Clock:          clk,
	})
	if err != nil {
		return nil, err
	}
	if ga != nil {
		ga.RoleResolvers = append(ga.RoleResolvers, prov)
		ga.RuleEvaluators = append(ga.RuleEvaluators, prov)
	}
	return prov, nil
}

func (m *Module) Configure(b module.RootBuilder) error {
	return nil
}
`, name, modulePath, name, scopeKind,
			permPrefix+".read", permPrefix+".write", permPrefix+".manage",
			name, name, Version, parentKind),

		"authority.go": fmt.Sprintf(`package %s

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
)

// FetchAuthority queries the external system (for example a Git Forge, K8s
// API, or IAM endpoint) using platform/httpclient before any UOW transaction.
// Map upstream HTTP statuses via external.ClassifyUpstreamError(resp.StatusCode, err)
// so 401/403/404 become scope.ErrDenied and 429/5xx/timeouts become
// scope.ErrAuthorityUnavailable.
func FetchAuthority(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
	_ = ctx
	_ = principal
	_ = ref
	return external.ExternalSnapshot{}, scope.ErrAuthorityUnavailable
}
`, name),

		name + "_test.go": fmt.Sprintf(`package %s_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
	mod %q
	"%s/foundation"
)

// The module fixture declares the configured parent without starting its backend.
type parentFixture struct{ scope.TenantScopeProvider }
func (parentFixture) Kinds() []string { return []string{%q} }

func TestExternalScopeModulePitOfSuccess(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	ref := scope.ScopeRef{TenantID: "t1", Kind: mod.ScopeKind, ID: "r1"}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return alice, "t1", true
	}

	store := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	for _, tpl := range mod.DefaultRoleTemplates("t1") {
		if _, err := store.CreateRoleTemplate(ctx, tpl); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
		TenantID: "t1", TargetScopeKind: mod.ScopeKind, RoleID: mod.ScopeKind + ".writer",
		Permission: mod.PermissionWrite, Decision: policy.Allow,
	}); err != nil {
		t.Fatal(err)
	}
	polReg, err := foundation.RegisteredPermissionRegistry()
	if err != nil {
		t.Fatal(err)
	}
	ga := &policy.GrantAuthorizer{Store: store, Registry: polReg}

	var outage bool
	prov, err := mod.NewExternalProvider(idFn, ga, func(_ context.Context, _ scope.PrincipalRef, target scope.ScopeRef) (external.ExternalSnapshot, error) {
		if outage {
			return external.ExternalSnapshot{}, external.HTTPStatusError{StatusCode: http.StatusServiceUnavailable}
		}
		return external.ExternalSnapshot{
			Ref:   target,
			State: "active",
			Roles: []string{mod.ScopeKind + ".writer"},
		}, nil
	}, clk)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		t.Fatal(err)
	}
	if err := rb.Register(parentFixture{scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		t.Fatal(err)
	}
	if err := prov.RegisterWithBuilder(rb); err != nil {
		t.Fatal(err)
	}
	sreg, err := rb.Build()
	if err != nil {
		t.Fatal(err)
	}

	ga.Ancestry = sreg

	// 1. Dynamic external role resolves through RoleTemplateStore -> Allow.
	bound, err := sreg.Bind(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := sreg.Authorize(bound, mod.PermissionWrite); err != nil {
		t.Fatalf("expected allow via role template: %%v", err)
	}

	// 2. Local User Deny overrides external Allow.
	if err := store.SetGrant(ctx, policy.Grant{
		Scope: ref, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice),
		Permission: mod.PermissionWrite, Decision: policy.Deny,
	}); err != nil {
		t.Fatal(err)
	}
	if err := sreg.Authorize(bound, mod.PermissionWrite); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("local User Deny must override external Allow: %%v", err)
	}

	// 3. Upstream 503 fails closed with ErrAuthorityUnavailable.
	outage = true
	if _, err := sreg.Bind(ctx, ref); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("expected ErrAuthorityUnavailable on 503, got %%v", err)
	}
}
`, name, modulePath+"/modules/"+name, modulePath, parentKind),

		"README.md": fmt.Sprintf(`# modules/%s

Mode C external-authority scope module for `+"`%s`"+` (parent: `+"`%s`"+`).

- Foundation registers this kind, its governance parent, and the read/write/manage permissions before sealing each registry. No grants are seeded automatically.
- Seed role templates and grants per tenant. Return their exact IDs in the authority snapshot.
- Implement `+"`FetchAuthority`"+` in `+"`authority.go`"+` using `+"`platform/httpclient`"+` and `+"`external.ClassifyUpstreamError`"+`.
- Do NOT write a custom `+"`ScopeProvider.Authorize`"+` or `+"`AuthorizeFunc`"+`; map external roles to `+"`policy.RoleTemplateStore`"+` templates and let `+"`*policy.GrantAuthorizer`"+` enforce local Deny overrides, parent permissions, and API key delegation ceilings.
`, name, scopeKind, parentKind),
	}

	for rel, raw := range files {
		formatted, err := formatGeneratedGo(rel, []byte(raw))
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(target, filepath.FromSlash(rel)), formatted); err != nil {
			return err
		}
	}
	return nil
}
