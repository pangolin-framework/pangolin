package features_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type featHierarchyProv struct {
	kinds   []string
	parents map[scope.ScopeRef][]scope.ParentLink
}

func (p *featHierarchyProv) Kinds() []string { return p.kinds }
func (p *featHierarchyProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "v1"}, nil
}
func (p *featHierarchyProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
func (p *featHierarchyProv) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	return p.parents[b.Ref], nil
}

type featAllowAll struct{}

func (featAllowAll) Authorize(context.Context, string) error { return nil }

func TestParallelAxisCeilingIntersectionAndRequireScopedQuota(t *testing.T) {
	s1 := scope.ScopeRef{TenantID: "t1", Kind: "deploy.service", ID: "s1"}
	dept := scope.ScopeRef{TenantID: "t1", Kind: "org.department", ID: "dept-a"}
	zone := scope.ScopeRef{TenantID: "t1", Kind: "compliance.zone", ID: "pci"}

	hp := &featHierarchyProv{
		kinds: []string{"tenant", "org.department", "compliance.zone", "deploy.service"},
		parents: map[scope.ScopeRef][]scope.ParentLink{
			s1: {
				{Ref: dept, EdgeMode: scope.InheritPermissions},
				{Ref: zone, EdgeMode: scope.GovernanceOnly},
			},
		},
	}
	sb, _ := scope.NewRegistryBuilder(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: hp})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "org.department", Provider: hp})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "compliance.zone", Provider: hp})
	_ = sb.RegisterKind(scope.KindRegistration{
		Kind:                 "deploy.service",
		Provider:             hp,
		AllowMultipleParents: true,
		Parents: []scope.ParentEdge{
			{ParentKind: "org.department", Mode: scope.InheritPermissions, Priority: 300},
			{ParentKind: "compliance.zone", Mode: scope.GovernanceOnly, Priority: 50},
		},
	})
	sReg, err := sb.Build()
	if err != nil {
		t.Fatal(err)
	}

	sp := settings.NewMemoryProvider(nil)
	mc, _ := cache.NewMemory("app", "v1", 100)
	setSvc, err := settings.New(sp, mc, nil, time.Minute, settings.Definition{
		Key:     "storage.gib",
		Default: json.RawMessage(`1000`),
		Inherit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	setSvc.WithScopeAncestry(sReg)

	featSvc, err := features.New(setSvc, featAllowAll{}, map[string]features.Definition{
		"storage.cap": {
			Setting:    "storage.gib",
			Permission: "storage.read",
			Kind:       features.Quota,
			Ceiling:    true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, _ := sReg.Bind(context.Background(), s1)
	// Even though dept-a has higher priority (300) with 40 GiB, compliance.zone (50) caps at 15 GiB!
	_, _ = sp.Put(ctx, settings.Layer{Ref: dept}, "storage.gib", json.RawMessage(`40`))
	_, _ = sp.Put(ctx, settings.Layer{Ref: zone}, "storage.gib", json.RawMessage(`15`))
	_, _ = sp.Put(ctx, settings.Layer{Ref: s1}, "storage.gib", json.RawMessage(`80`))

	val, err := featSvc.Evaluate(ctx, "storage.cap")
	if err != nil || val.Quota != 15 {
		t.Fatalf("expected strict parallel ceiling min 15, got %+v err=%v", val, err)
	}
	if err := features.RequireScopedQuota(ctx, nil, "", featSvc, "storage.cap", 15); err != nil {
		t.Fatalf("projected usage equal to cap should pass: %v", err)
	}
	if err := features.RequireScopedQuota(ctx, nil, "", featSvc, "storage.cap", 16); !errors.Is(err, features.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded, got %v", err)
	}
	if err := features.RequireScopedQuota(ctx, nil, "", featSvc, "storage.cap", -1); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for negative usage, got %v", err)
	}
}
