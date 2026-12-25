package settings_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type settingsHierarchyProv struct {
	kinds   []string
	parents map[scope.ScopeRef][]scope.ParentLink
}

func (p *settingsHierarchyProv) Kinds() []string { return p.kinds }
func (p *settingsHierarchyProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "rev-1"}, nil
}
func (p *settingsHierarchyProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
func (p *settingsHierarchyProv) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	return p.parents[b.Ref], nil
}

func TestNLayerAndDiamondPrecedenceSettings(t *testing.T) {
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	acme := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "acme"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "pay-api"}
	prod := scope.ScopeRef{TenantID: "t1", Kind: "workspace.env", ID: "prod"}
	s1 := scope.ScopeRef{TenantID: "t1", Kind: "deploy.service", ID: "s1"}

	hp := &settingsHierarchyProv{
		kinds: []string{"tenant", "org.organization", "git.repo", "workspace.env", "deploy.service"},
		parents: map[scope.ScopeRef][]scope.ParentLink{
			s1:   {{Ref: prod, EdgeMode: scope.InheritPermissions}, {Ref: repo, EdgeMode: scope.InheritPermissions}},
			prod: {{Ref: acme, EdgeMode: scope.InheritPermissions}},
			repo: {{Ref: acme, EdgeMode: scope.InheritPermissions}},
			acme: {{Ref: t1, EdgeMode: scope.GovernanceOnly}},
		},
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	rb, _ := scope.NewRegistryBuilder(idFn)
	_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: hp})
	_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}}})
	_ = rb.RegisterKind(scope.KindRegistration{Kind: "git.repo", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}}})
	_ = rb.RegisterKind(scope.KindRegistration{Kind: "workspace.env", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}}})
	_ = rb.RegisterKind(scope.KindRegistration{
		Kind:                 "deploy.service",
		Provider:             hp,
		AllowMultipleParents: true,
		Parents: []scope.ParentEdge{
			{ParentKind: "workspace.env", Mode: scope.InheritPermissions, Priority: 200},
			{ParentKind: "git.repo", Mode: scope.InheritPermissions, Priority: 100},
		},
	})
	reg, err := rb.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	prov := settings.NewMemoryProvider(nil)
	mc, err := cache.NewMemory("app", "v1", 100)
	if err != nil {
		t.Fatalf("NewMemory cache: %v", err)
	}
	svc, err := settings.New(prov, mc, nil, time.Minute, settings.Definition{
		Key:     "deploy.timeout",
		Default: json.RawMessage(`120`),
		Inherit: true,
	})
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	svc.WithScopeAncestry(reg)

	ctx, err := reg.Bind(context.Background(), s1)
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	layers, err := svc.Layers(ctx, "deploy.timeout")
	if err != nil {
		t.Fatalf("Layers: %v", err)
	}
	wantLayers := []settings.LayerName{
		settings.LayerUser,
		settings.LayerName("deploy.service"),
		settings.LayerName("workspace.env"),
		settings.LayerName("git.repo"),
		settings.LayerOrganization,
		settings.LayerTenant,
		settings.LayerGlobal,
		settings.LayerConfig,
		settings.LayerDefault,
	}
	if !reflect.DeepEqual(layers, wantLayers) {
		t.Fatalf("Layers = %v, want %v", layers, wantLayers)
	}

	// acme sets 90, repo (P100) sets 30, prod (P200) unset -> repo MUST beat grandparent acme!
	_, _ = prov.Put(ctx, settings.Layer{Ref: acme}, "deploy.timeout", json.RawMessage(`90`))
	_, _ = prov.Put(ctx, settings.Layer{Ref: repo}, "deploy.timeout", json.RawMessage(`30`))
	res, err := svc.Resolve(ctx, "deploy.timeout")
	if err != nil || string(res.Value) != "30" {
		t.Fatalf("expected repo(30) to beat grandparent acme(90), got %s err=%v", res.Value, err)
	}

	// prod (P200) sets 10 -> higher-priority parallel parent prod wins!
	_, _ = prov.Put(ctx, settings.Layer{Ref: prod}, "deploy.timeout", json.RawMessage(`10`))
	res, err = svc.Resolve(ctx, "deploy.timeout")
	if err != nil || string(res.Value) != "10" {
		t.Fatalf("expected prod(10) to beat repo(30), got %s err=%v", res.Value, err)
	}
}
