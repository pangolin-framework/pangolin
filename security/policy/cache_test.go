package policy_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyGrantStore struct {
	policy.GrantStore
	listGrants atomic.Int32
	proles     atomic.Int32
	getRole    atomic.Int32
}

func (s *spyGrantStore) ListGrants(ctx context.Context, target scope.ScopeRef, prov policy.ProviderKind, pk string) ([]policy.Grant, error) {
	s.listGrants.Add(1)
	return s.GrantStore.ListGrants(ctx, target, prov, pk)
}
func (s *spyGrantStore) PrincipalRoleIDs(ctx context.Context, target scope.ScopeRef, p scope.PrincipalRef) ([]string, error) {
	s.proles.Add(1)
	return s.GrantStore.PrincipalRoleIDs(ctx, target, p)
}
func (s *spyGrantStore) GetRole(ctx context.Context, target scope.ScopeRef, rid string) (policy.Role, error) {
	s.getRole.Add(1)
	return s.GrantStore.GetRole(ctx, target, rid)
}

func TestCachedGrantStoreEpochCascadeAndConcurrency(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	inner := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	spy := &spyGrantStore{GrantStore: inner}
	cacheStore, _ := kcache.NewMemory(128, clk)

	cached, err := policy.NewCachedGrantStore(spy, cacheStore,
		policy.WithGrantCacheTTL(time.Minute),
		policy.WithGrantCacheNegativeTTL(5*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}
	target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	if _, err := cached.CreateRole(ctx, policy.Role{Scope: target, ID: "editor", Name: "Editor"}); err != nil {
		t.Fatal(err)
	}
	if err := cached.AssignRole(ctx, policy.RoleAssignment{Scope: target, Principal: alice, RoleID: "editor"}); err != nil {
		t.Fatal(err)
	}
	if err := cached.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderRole, ProviderKey: "editor", Permission: "doc.write", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}

	authz := &policy.GrantAuthorizer{Store: cached}
	if err := authz.AuthorizePrincipal(ctx, target, alice, "doc.write"); err != nil {
		t.Fatalf("expected allow: %v", err)
	}
	lg1, pr1 := spy.listGrants.Load(), spy.proles.Load()
	if err := authz.AuthorizePrincipal(ctx, target, alice, "doc.write"); err != nil {
		t.Fatalf("expected cached allow: %v", err)
	}
	if spy.listGrants.Load() != lg1 || spy.proles.Load() != pr1 {
		t.Fatalf("expected cache hits: listGrants %d->%d proles %d->%d", lg1, spy.listGrants.Load(), pr1, spy.proles.Load())
	}

	// Revoking the role grant immediately blocks cached allow via gver invalidation.
	if err := cached.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderRole, ProviderKey: "editor", Permission: "doc.write", Decision: policy.Deny}); err != nil {
		t.Fatal(err)
	}
	if err := authz.AuthorizePrincipal(ctx, target, alice, "doc.write"); err == nil {
		t.Fatal("role deny must immediately block cached allow")
	}
	// Restore role allow, then test DeleteRoleCascade O(1) invalidates all holders.
	_ = cached.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderRole, ProviderKey: "editor", Permission: "doc.write", Decision: policy.Allow})
	if err := authz.AuthorizePrincipal(ctx, target, alice, "doc.write"); err != nil {
		t.Fatalf("expected allow after restoring role grant: %v", err)
	}
	// System grant change immediately updates cached evaluation via sys_gver when no higher layer overrides.
	if err := cached.SetGrant(ctx, policy.Grant{Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "sys.only", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}
	if err := authz.AuthorizePrincipal(ctx, target, alice, "sys.only"); err != nil {
		t.Fatalf("expected system allow: %v", err)
	}
	if err := cached.SetGrant(ctx, policy.Grant{Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "sys.only", Decision: policy.Deny}); err != nil {
		t.Fatal(err)
	}
	if err := authz.AuthorizePrincipal(ctx, target, alice, "sys.only"); err == nil {
		t.Fatal("system deny must immediately take effect via sys_gver")
	}
	if err := cached.DeleteRoleCascade(ctx, target, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := authz.AuthorizePrincipal(ctx, target, alice, "doc.write"); err == nil {
		t.Fatal("deleted role must immediately deny via rver/gver invalidation")
	}

	// Concurrent SetGrant + Authorize race smoke.
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			dec := policy.Allow
			if i%2 == 0 {
				dec = policy.Deny
			}
			_ = cached.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "doc.read", Decision: dec})
			_ = authz.AuthorizePrincipal(ctx, target, alice, "doc.read")
		}(i)
	}
	wg.Wait()
}
