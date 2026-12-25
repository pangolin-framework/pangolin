package apikey_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type akMemStore struct {
	mu   sync.RWMutex
	keys map[string]apikey.APIKey
}

func newAKMemStore() *akMemStore { return &akMemStore{keys: map[string]apikey.APIKey{}} }

func (m *akMemStore) Create(_ context.Context, k apikey.APIKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k.Permissions = slices.Clone(k.Permissions)
	k.AllowedScopes = slices.Clone(k.AllowedScopes)
	m.keys[k.ID] = k
	return nil
}
func (m *akMemStore) Get(_ context.Context, target scope.ScopeRef, id string) (apikey.APIKey, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k, ok := m.keys[id]
	if !ok || k.Scope != target {
		return apikey.APIKey{}, apikey.ErrNotFound
	}
	return k, nil
}
func (m *akMemStore) GetForShare(ctx context.Context, target scope.ScopeRef, id string) (apikey.APIKey, error) {
	return m.Get(ctx, target, id)
}
func (m *akMemStore) FindBySecretHash(_ context.Context, hash string) (apikey.APIKey, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, k := range m.keys {
		if k.SecretHash == hash || (k.PrevSecretHash != "" && k.PrevSecretHash == hash) {
			return k, nil
		}
	}
	return apikey.APIKey{}, apikey.ErrNotFound
}
func (m *akMemStore) List(context.Context, scope.ScopeRef) ([]apikey.APIKey, error) {
	return nil, nil
}
func (m *akMemStore) ListByCreator(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]apikey.APIKey, error) {
	return nil, nil
}
func (m *akMemStore) ListPage(context.Context, scope.ScopeRef, apikey.PageQuery) ([]apikey.APIKey, int64, error) {
	return nil, 0, nil
}
func (m *akMemStore) Rotate(context.Context, scope.ScopeRef, string, string, string, string, string, *time.Time, time.Time) (apikey.APIKey, error) {
	return apikey.APIKey{}, apikey.ErrNotFound
}
func (m *akMemStore) Revoke(context.Context, scope.ScopeRef, string, time.Time) error { return nil }
func (m *akMemStore) RevokeWithReason(context.Context, scope.ScopeRef, string, string, time.Time) error {
	return nil
}
func (m *akMemStore) TouchLastUsed(context.Context, scope.ScopeRef, string, time.Time) error {
	return nil
}
func (m *akMemStore) ListExpiringUnnotified(context.Context, scope.ScopeRef, time.Time, time.Time) ([]apikey.APIKey, error) {
	return nil, nil
}
func (m *akMemStore) MarkExpiryNotified(context.Context, scope.ScopeRef, string, time.Time) error {
	return nil
}

type akHierarchyProv struct {
	kinds   []string
	parents map[scope.ScopeRef][]scope.ParentLink
}

func (p *akHierarchyProv) Kinds() []string { return p.kinds }
func (p *akHierarchyProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "r1"}, nil
}
func (p *akHierarchyProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
func (p *akHierarchyProv) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	return p.parents[b.Ref], nil
}

func TestAPIKeySubtreeAllowlistAndReparentRevocation(t *testing.T) {
	orgA := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-a"}
	orgB := scope.ScopeRef{TenantID: "t1", Kind: "org.organization", ID: "org-b"}
	proj1 := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-1"}
	proj2 := scope.ScopeRef{TenantID: "t1", Kind: "harbor.project", ID: "proj-2"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	hp := &akHierarchyProv{
		kinds: []string{"tenant", "org.organization", "harbor.project"},
		parents: map[scope.ScopeRef][]scope.ParentLink{
			proj1: {{Ref: orgA, EdgeMode: scope.InheritPermissions}},
			proj2: {{Ref: orgA, EdgeMode: scope.InheritPermissions}},
		},
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "t1", true }
	sb, _ := scope.NewRegistryBuilder(idFn)
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: hp})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: hp})
	_ = sb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}}})
	sReg, err := sb.Build()
	if err != nil {
		t.Fatal(err)
	}

	clk := clock.NewFake(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	store := newAKMemStore()
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		Clock:       clk,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Ancestry:    sReg,
	})
	if err != nil {
		t.Fatal(err)
	}
	authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{})
	if err != nil {
		t.Fatal(err)
	}

	allowAll := fixedAuthz{allowed: []string{apikey.PermissionManage, "artifacts.pull"}}
	ctxOrgA, _ := sReg.Bind(context.Background(), orgA)
	subtreeKey, err := svc.Create(ctxOrgA, allowAll, apikey.CreateRequest{
		Name:        "org-subtree-robot",
		Permissions: []string{"artifacts.pull"},
		ScopePolicy: secid.ScopePolicySubtree,
	})
	if err != nil {
		t.Fatalf("create subtree key: %v", err)
	}
	allowlistKey, err := svc.Create(ctxOrgA, allowAll, apikey.CreateRequest{
		Name:          "org-allowlist-robot",
		Permissions:   []string{"artifacts.pull"},
		ScopePolicy:   secid.ScopePolicyAllowlist,
		AllowedScopes: []scope.ScopeRef{proj1},
	})
	if err != nil {
		t.Fatalf("create allowlist key: %v", err)
	}

	if _, err := svc.Create(ctxOrgA, allowAll, apikey.CreateRequest{
		Name:          "bad-exact",
		Permissions:   []string{"artifacts.pull"},
		ScopePolicy:   secid.ScopePolicyExact,
		AllowedScopes: []scope.ScopeRef{proj1},
	}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for exact with allowed_scopes, got %v", err)
	}

	checkAccess := func(secret string, target scope.ScopeRef) error {
		pipe, err := secid.NewPipeline(svc)
		if err != nil {
			return err
		}
		idCtx, err := pipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: secret})
		if err != nil {
			return err
		}
		childReg, err := scope.NewRegistryBuilder(secid.Identity)
		if err != nil {
			return err
		}
		_ = childReg.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: hp})
		_ = childReg.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: hp, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}}})
		cr, _ := childReg.Build()
		boundCtx, err := cr.Bind(idCtx, target)
		if err != nil {
			return err
		}
		return authz.Authorize(boundCtx, "artifacts.pull")
	}

	if err := checkAccess(subtreeKey.Secret, proj1); err != nil {
		t.Fatalf("subtree key should access proj1: %v", err)
	}
	if err := checkAccess(subtreeKey.Secret, proj2); err != nil {
		t.Fatalf("subtree key should access proj2: %v", err)
	}
	if err := checkAccess(allowlistKey.Secret, proj1); err != nil {
		t.Fatalf("allowlist key should access proj1: %v", err)
	}
	if err := checkAccess(allowlistKey.Secret, proj2); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("allowlist key must deny proj2, got %v", err)
	}

	hp.parents[proj1] = []scope.ParentLink{{Ref: orgB, EdgeMode: scope.InheritPermissions}}
	if err := checkAccess(subtreeKey.Secret, proj1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("re-parented proj1 must deny org-a subtree key, got %v", err)
	}
	if err := checkAccess(allowlistKey.Secret, proj1); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("re-parented proj1 must deny org-a allowlist key, got %v", err)
	}
}
