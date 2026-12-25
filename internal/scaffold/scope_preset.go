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
