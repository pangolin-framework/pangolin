package policy_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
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

	// Concurrent SetGrant + Authorize with start barrier and strict error/invariant checks.
	start := make(chan struct{})
	errCh := make(chan error, 16)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			dec := policy.Allow
			if i%2 == 0 {
				dec = policy.Deny
			}
			if serr := cached.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "doc.read", Decision: dec}); serr != nil {
				errCh <- serr
				return
			}
			_ = authz.AuthorizePrincipal(ctx, target, alice, "doc.read")
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent SetGrant failed: %v", err)
	}
	// After all concurrent writers finish, cached SnapshotRules MUST match inner SnapshotRules exactly.
	gotRules, err := cached.SnapshotRules(ctx, target, alice, nil, "doc.read")
	if err != nil {
		t.Fatal(err)
	}
	wantRules, err := inner.SnapshotRules(ctx, target, alice, nil, "doc.read")
	if err != nil {
		t.Fatal(err)
	}
	if policy.Allowed(gotRules) != policy.Allowed(wantRules) {
		t.Fatalf("cached decision diverged from inner after concurrency: got=%+v want=%+v", gotRules, wantRules)
	}
}

type failingPolicyCache struct{ err error }

func (f failingPolicyCache) Backend() string                                   { return "redis" }
func (f failingPolicyCache) Get(context.Context, kcache.Key) ([]byte, bool, error) { return nil, false, f.err }
func (f failingPolicyCache) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return f.err
}
func (f failingPolicyCache) Delete(context.Context, kcache.Key) error        { return f.err }
func (f failingPolicyCache) DeleteMany(context.Context, ...kcache.Key) error { return f.err }
func (f failingPolicyCache) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, f.err
}
func (f failingPolicyCache) SetMany(context.Context, []kcache.Item, time.Duration) error { return f.err }
func (f failingPolicyCache) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, f.err
}

type policyTestTx struct{}

func (policyTestTx) Commit(context.Context) error   { return nil }
func (policyTestTx) Rollback(context.Context) error { return nil }

type policyTestRes struct{}

func (policyTestRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, policyTestTx{}, nil
}

func TestCachedGrantStoreRolesAssignmentsFaultsAndUOW(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	inner := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	spy := &spyGrantStore{GrantStore: inner}
	cacheStore, _ := kcache.NewMemory(128, clk)

	// Option validation.
	if _, err := policy.NewCachedGrantStore(nil, cacheStore); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil inner")
	}
	if _, err := policy.NewCachedGrantStore(spy, cacheStore, nil); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil option")
	}
	if _, err := policy.NewCachedGrantStore(spy, cacheStore, policy.WithGrantCacheTTL(0)); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("zero ttl")
	}
	if _, err := policy.NewCachedGrantStore(spy, cacheStore, policy.WithGrantCacheNegativeTTL(0)); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("zero neg ttl")
	}

	cached, err := policy.NewCachedGrantStore(spy, cacheStore,
		policy.WithGrantCacheTTL(time.Minute),
		policy.WithGrantCacheNegativeTTL(5*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}
	target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// Negative cache for missing role expires after negTTL.
	if _, err := cached.GetRole(ctx, target, "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := cached.GetRole(ctx, target, "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("expected cached ErrNotFound, got %v", err)
	}
	if spy.getRole.Load() != 1 {
		t.Fatalf("expected negative cache hit (1 read), got %d", spy.getRole.Load())
	}
	clk.Advance(6 * time.Second)
	if _, err := cached.GetRole(ctx, target, "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after expiry, got %v", err)
	}
	if spy.getRole.Load() != 2 {
		t.Fatalf("expected reload after negTTL expiry, got %d", spy.getRole.Load())
	}

	// CreateRole / GetRole hit / UpdateRole / GetRoleByName / ListRoles / DeleteRole.
	role, err := cached.CreateRole(ctx, policy.Role{Scope: target, ID: "viewer", Name: "Viewer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cached.GetRole(ctx, target, "viewer"); err != nil {
		t.Fatal(err)
	}
	rReads := spy.getRole.Load()
	if _, err := cached.GetRole(ctx, target, "viewer"); err != nil {
		t.Fatal(err)
	}
	if spy.getRole.Load() != rReads {
		t.Fatal("expected GetRole cache hit")
	}
	role.Name = "Viewer2"
	if _, err := cached.UpdateRole(ctx, role, role.Version); err != nil {
		t.Fatal(err)
	}
	if got, err := cached.GetRole(ctx, target, "viewer"); err != nil || got.Name != "Viewer2" {
		t.Fatalf("expected updated role, got %+v %v", got, err)
	}
	if _, err := cached.GetRoleByName(ctx, target, "Viewer2"); err != nil {
		t.Fatal(err)
	}
	if roles, err := cached.ListRoles(ctx, target); err != nil || len(roles) != 1 {
		t.Fatalf("ListRoles: %+v %v", roles, err)
	}

	// AssignRole / PrincipalRoleIDs hit / UnassignRole / UnassignRoleByOrigin / SyncOriginRoles / pass-throughs.
	if err := cached.AssignRole(ctx, policy.RoleAssignment{Scope: target, Principal: alice, RoleID: "viewer"}); err != nil {
		t.Fatal(err)
	}
	if ids, err := cached.PrincipalRoleIDs(ctx, target, alice); err != nil || len(ids) != 1 {
		t.Fatalf("PrincipalRoleIDs: %+v %v", ids, err)
	}
	prReads := spy.proles.Load()
	if ids, err := cached.PrincipalRoleIDs(ctx, target, alice); err != nil || len(ids) != 1 || spy.proles.Load() != prReads {
		t.Fatalf("expected PrincipalRoleIDs cache hit: %+v %v reads=%d->%d", ids, err, prReads, spy.proles.Load())
	}
	if counts, err := cached.RoleHolderCounts(ctx, target); err != nil || counts["viewer"] != 1 {
		t.Fatalf("RoleHolderCounts: %+v %v", counts, err)
	}
	if holders, err := cached.RoleHolders(ctx, target, "viewer"); err != nil || len(holders) != 1 {
		t.Fatalf("RoleHolders: %+v %v", holders, err)
	}
	if assigns, err := cached.ListRoleAssignments(ctx, target); err != nil || len(assigns) != 1 {
		t.Fatalf("ListRoleAssignments: %+v %v", assigns, err)
	}
	if err := cached.UnassignRole(ctx, target, alice, "viewer"); err != nil {
		t.Fatal(err)
	}
	if ids, err := cached.PrincipalRoleIDs(ctx, target, alice); err != nil || len(ids) != 0 {
		t.Fatalf("expected empty roles after UnassignRole, got %+v %v", ids, err)
	}
	if err := cached.AssignRole(ctx, policy.RoleAssignment{Scope: target, Principal: alice, RoleID: "viewer", Origin: "org:1"}); err != nil {
		t.Fatal(err)
	}
	if err := cached.UnassignRoleByOrigin(ctx, target, alice, "viewer", "org:1"); err != nil {
		t.Fatal(err)
	}
	if err := cached.SyncOriginRoles(ctx, target, alice, "org:1", []string{"viewer"}); err != nil {
		t.Fatalf("SyncOriginRoles failed: %v", err)
	}
	if ids, err := cached.PrincipalRoleIDs(ctx, target, alice); err != nil || len(ids) != 1 || ids[0] != "viewer" {
		t.Fatalf("expected [viewer] after SyncOriginRoles, got %+v err=%v", ids, err)
	}
	if _, err := cached.ListGrants(ctx, target, policy.ProviderRole, "viewer"); err != nil {
		t.Fatal(err)
	}
	_ = cached.UnassignRoleByOrigin(ctx, target, alice, "viewer", "org:1")
	if err := cached.DeleteRole(ctx, target, "viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := cached.GetRole(ctx, target, "viewer"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteRole, got %v", err)
	}

	// SnapshotRules invalid inputs & UOW ReadWrite bypass.
	if _, err := cached.SnapshotRules(ctx, target, alice, nil, ""); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("empty permission")
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "t1", true }
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	bCtx, _ := sReg.Bind(ctx, target)
	mgr, _ := uow.NewManager(policyTestRes{}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 1,
		DefaultIsolation:    uow.ReadCommitted,
	})
	if err := mgr.Within(bCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, _ = cached.SnapshotRules(txCtx, target, alice, nil, "doc.read")
		_, _ = cached.GetRole(txCtx, target, "missing")
		_, _ = cached.PrincipalRoleIDs(txCtx, target, alice)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Cache fault degradation falls back to authoritative inner store.
	bad, err := policy.NewCachedGrantStore(spy, failingPolicyCache{err: errors.New("redis down")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bad.CreateRole(ctx, policy.Role{Scope: target, ID: "r2", Name: "R2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := bad.GetRole(ctx, target, "r2"); err != nil {
		t.Fatalf("expected GetRole fallback on cache outage: %v", err)
	}
	if err := bad.AssignRole(ctx, policy.RoleAssignment{Scope: target, Principal: alice, RoleID: "r2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := bad.PrincipalRoleIDs(ctx, target, alice); err != nil {
		t.Fatalf("expected PrincipalRoleIDs fallback on cache outage: %v", err)
	}
	if _, err := bad.SnapshotRules(ctx, target, alice, []string{"r2"}, "doc.read"); err != nil {
		t.Fatalf("expected SnapshotRules fallback on cache outage: %v", err)
	}
	if _, err := bad.SnapshotRules(ctx, target, alice, []string{"r2"}, "doc.read"); err != nil {
		t.Fatal(err)
	}
	// Trigger UpdateRole / DeleteRole error branch and invalidator when rver absent.
	if _, err := bad.UpdateRole(ctx, policy.Role{Scope: target, ID: "nope", Name: "Nope"}, 1); err == nil {
		t.Fatal("expected UpdateRole error")
	}
	if err := bad.DeleteRole(ctx, target, "nope"); err == nil {
		t.Fatal("expected DeleteRole error")
	}
	if err := bad.UnassignRole(ctx, target, alice, "r2"); err != nil {
		t.Fatal(err)
	}
}

func FuzzCachedGrantStoreMatchesInner(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8})
	f.Add([]byte{0, 10, 20, 30, 40, 50, 60})
	f.Fuzz(func(t *testing.T, ops []byte) {
		ctx := t.Context()
		clk := clock.NewSentinelFake()
		inner := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
		store, err := kcache.NewMemory(256, clk)
		if err != nil {
			t.Fatal(err)
		}
		cached, err := policy.NewCachedGrantStore(inner, store, policy.WithGrantCacheTTL(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		roleIDs := []string{"r0", "r1"}
		perms := []string{"p0", "p1"}
		decisions := []policy.Decision{policy.Abstain, policy.Allow, policy.Deny}
		for _, rid := range roleIDs {
			if _, err := cached.CreateRole(ctx, policy.Role{Scope: target, ID: rid, Name: rid}); err != nil {
				t.Fatal(err)
			}
		}
		for _, b := range ops {
			rid := roleIDs[int(b)%len(roleIDs)]
			perm := perms[int(b>>1)%len(perms)]
			dec := decisions[int(b>>2)%len(decisions)]
			switch b % 6 {
			case 0:
				if err := cached.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: perm, Decision: dec}); err != nil {
					t.Fatal(err)
				}
			case 1:
				if err := cached.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderRole, ProviderKey: rid, Permission: perm, Decision: dec}); err != nil {
					t.Fatal(err)
				}
			case 2:
				if err := cached.SetGrant(ctx, policy.Grant{Provider: policy.ProviderSystem, ProviderKey: "system", Permission: perm, Decision: dec}); err != nil {
					t.Fatal(err)
				}
			case 3:
				if err := cached.AssignRole(ctx, policy.RoleAssignment{Scope: target, Principal: alice, RoleID: rid}); err != nil {
					t.Fatal(err)
				}
			case 4:
				if err := cached.UnassignRole(ctx, target, alice, rid); err != nil {
					t.Fatal(err)
				}
			case 5:
				if err := cached.SetGrant(ctx, policy.Grant{Scope: target, Provider: policy.ProviderTenant, ProviderKey: target.TenantID, Permission: perm, Decision: dec}); err != nil {
					t.Fatal(err)
				}
			}
			gotRoles, err := cached.PrincipalRoleIDs(ctx, target, alice)
			if err != nil {
				t.Fatal(err)
			}
			wantRoles, err := inner.PrincipalRoleIDs(ctx, target, alice)
			if err != nil {
				t.Fatal(err)
			}
			if len(gotRoles) != len(wantRoles) {
				t.Fatalf("role count mismatch: got=%v want=%v", gotRoles, wantRoles)
			}
			for _, p := range perms {
				gotRules, err := cached.SnapshotRules(ctx, target, alice, gotRoles, p)
				if err != nil {
					t.Fatal(err)
				}
				wantRules, err := inner.SnapshotRules(ctx, target, alice, wantRoles, p)
				if err != nil {
					t.Fatal(err)
				}
				if policy.Allowed(gotRules) != policy.Allowed(wantRules) {
					t.Fatalf("decision mismatch perm=%s got=%+v want=%+v", p, gotRules, wantRules)
				}
			}
		}
	})
}

func TestCachedGrantStoreEpochTTLOption(t *testing.T) {
	inner := policy.NewMemoryGrantStore()
	if _, err := policy.NewCachedGrantStore(inner, kcache.Nop(), policy.WithGrantCacheEpochTTL(0)); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("zero WithGrantCacheEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := policy.NewCachedGrantStore(inner, kcache.Nop(), policy.WithGrantCacheEpochTTL(10*time.Minute)); err != nil {
		t.Fatalf("positive WithGrantCacheEpochTTL failed: %v", err)
	}
}
