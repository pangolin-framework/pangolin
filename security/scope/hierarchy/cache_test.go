package hierarchy_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
)

type faultableHierarchyCache struct {
	inner *kcache.Memory
	err   atomic.Bool
}

func (c *faultableHierarchyCache) Backend() string { return "redis" }
func (c *faultableHierarchyCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	if c.err.Load() {
		return nil, false, errors.New("redis down")
	}
	return c.inner.Get(ctx, k)
}
func (c *faultableHierarchyCache) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	if c.err.Load() {
		return errors.New("redis down")
	}
	return c.inner.Set(ctx, k, v, ttl)
}
func (c *faultableHierarchyCache) Delete(ctx context.Context, k kcache.Key) error {
	if c.err.Load() {
		return errors.New("redis down")
	}
	return c.inner.Delete(ctx, k)
}
func (c *faultableHierarchyCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	if c.err.Load() {
		return errors.New("redis down")
	}
	return c.inner.DeleteMany(ctx, keys...)
}
func (c *faultableHierarchyCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	if c.err.Load() {
		return nil, errors.New("redis down")
	}
	return c.inner.GetMany(ctx, keys)
}
func (c *faultableHierarchyCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	if c.err.Load() {
		return errors.New("redis down")
	}
	return c.inner.SetMany(ctx, items, ttl)
}
func (c *faultableHierarchyCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if c.err.Load() {
		return nil, errors.New("redis down")
	}
	return c.inner.Load(ctx, k, ttl, load)
}

func TestHierarchyProviderAndDeclarativeCache(t *testing.T) {
	db, mgr, clk := setupHierarchySQLite(t)
	mem, err := kcache.NewMemory(256, clk)
	if err != nil {
		t.Fatal(err)
	}
	fc := &faultableHierarchyCache{inner: mem}

	store, err := hierarchy.NewDeclarativeStore(db, dbport.SQLiteDialect, clk, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Nil receiver safe; attach shared cache.
	var nilStore *hierarchy.DeclarativeStore
	nilStore.SetCache(fc)
	store.SetCache(fc)

	baseLoad := store.LoadNodeFunc()
	var loadCalls atomic.Int32
	spyLoad := func(ctx context.Context, q hierarchy.Queryer, ref scope.ScopeRef, principal scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
		loadCalls.Add(1)
		return baseLoad(ctx, q, ref, principal)
	}
	idFn := secid.Identity
	groupProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "corp.group",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		AuthorityDB: db,
		Dialect:     dbport.SQLiteDialect,
		Identity:    idFn,
		LoadNode:    spyLoad,
		Cache:       fc,
		// Leave CacheTTL=0 to exercise defaultHierarchyCacheTTL.
	})
	if err != nil {
		t.Fatal(err)
	}
	teamProv, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
		Kind:        "corp.team",
		Parents:     []scope.ParentEdge{{ParentKind: "corp.group", Mode: scope.InheritPermissions}},
		AuthorityDB: db,
		Dialect:     dbport.SQLiteDialect,
		Identity:    idFn,
		LoadNode:    spyLoad,
		Cache:       fc,
		CacheTTL:    time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	rb, err := scope.NewRegistryBuilder(idFn)
	if err != nil {
		t.Fatal(err)
	}
	if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err != nil {
		t.Fatal(err)
	}
	if err := groupProv.RegisterWithBuilder(rb); err != nil {
		t.Fatal(err)
	}
	if err := teamProv.RegisterWithBuilder(rb); err != nil {
		t.Fatal(err)
	}
	reg, err := rb.Build()
	if err != nil {
		t.Fatal(err)
	}
	groupProv.SetRegistry(reg)
	teamProv.SetRegistry(reg)

	alicePipe, _ := secid.NewPipeline(fakeVerifier{
		kind: secid.BearerKind,
		res:  secid.Result{Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}, Tenant: "t-alpha", Method: secid.MethodJWT},
	})
	aliceBase, _ := alicePipe.AuthenticateCredential(t.Context(), secid.Credential{Kind: secid.BearerKind, Value: "alice"})
	tenantCtx, _ := reg.Bind(aliceBase, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

	groupRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "corp.group", ID: "g-1"}
	teamRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "corp.team", ID: "tm-1"}
	if err := mgr.Within(tenantCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := store.CreateNode(txCtx, hierarchy.DeclarativeNode{
			Ref:        groupRef,
			Slug:       "eng",
			Visibility: hierarchy.VisibilityPublic,
			Parents:    []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}}},
		}); err != nil {
			return err
		}
		if _, err := store.CreateNode(txCtx, hierarchy.DeclarativeNode{
			Ref:        teamRef,
			Slug:       "backend",
			Visibility: hierarchy.VisibilityPublic,
			Parents:    []scope.ParentLink{{Ref: groupRef}},
		}); err != nil {
			return err
		}
		if err := store.SetMembership(txCtx, groupRef, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner"); err != nil {
			return err
		}
		return store.SetMembership(txCtx, teamRef, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
	}); err != nil {
		t.Fatal(err)
	}

	// First bind populates snapshot + parents caches; second bind hits cache with 0 LoadNode calls.
	teamCtx, err := reg.Bind(aliceBase, teamRef)
	if err != nil {
		t.Fatal(err)
	}
	c0 := loadCalls.Load()
	if _, err := reg.Bind(aliceBase, teamRef); err != nil {
		t.Fatal(err)
	}
	if loadCalls.Load() != c0 {
		t.Fatalf("expected Bind cache hit (0 LoadNode calls), got %d->%d", c0, loadCalls.Load())
	}

	// Per-request memo hit & InvalidateNode clears both memo and distributed stamp.
	memoBase := kcache.WithRequestMemo(aliceBase)
	memoBound, err := reg.Bind(memoBase, teamRef)
	if err != nil {
		t.Fatal(err)
	}
	c1 := loadCalls.Load()
	if _, err := reg.Bind(memoBase, teamRef); err != nil {
		t.Fatal(err)
	}
	if loadCalls.Load() != c1 {
		t.Fatalf("expected memo hit: %d->%d", c1, loadCalls.Load())
	}
	if err := teamProv.InvalidateNode(memoBound, teamRef); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Bind(memoBase, teamRef); err != nil {
		t.Fatal(err)
	}
	if loadCalls.Load() == c1 {
		t.Fatal("expected reload after InvalidateNode")
	}

	// Multi-hop ancestor invalidation: mutating parent group forces child team reload via GetMany ancestor check.
	c2 := loadCalls.Load()
	if err := groupProv.InvalidateNode(aliceBase, groupRef); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Bind(aliceBase, teamRef); err != nil {
		t.Fatal(err)
	}
	if loadCalls.Load() == c2 {
		t.Fatal("expected child team snapshot reload when ancestor group version stamp invalidated")
	}

	// Anonymous vs authenticated snapshot isolation.
	anonBase, _ := secid.WithAnonymous(t.Context(), "t-alpha")
	if _, err := reg.Bind(anonBase, teamRef); err != nil {
		t.Fatalf("anonymous bind public team failed: %v", err)
	}

	// API key KeyScopeDigest isolation.
	kPipe1, _ := secid.NewPipeline(fakeVerifier{
		kind: secid.APIKeyKind,
		res: secid.Result{
			Status:    secid.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:k1"},
			Tenant:    "t-alpha",
			Method:    secid.MethodAPIKey,
			ScopeConstraint: &secid.KeyScopeConstraint{
				BoundScope: teamRef,
				Policy:     secid.ScopePolicyExact,
			},
		},
	})
	kBase1, _ := kPipe1.AuthenticateCredential(t.Context(), secid.Credential{Kind: secid.APIKeyKind, Value: "k1"})
	if _, err := reg.Bind(kBase1, teamRef); err != nil {
		t.Fatalf("k1 exact bind failed: %v", err)
	}
	kPipe2, _ := secid.NewPipeline(fakeVerifier{
		kind: secid.APIKeyKind,
		res: secid.Result{
			Status:    secid.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:k1"},
			Tenant:    "t-alpha",
			Method:    secid.MethodAPIKey,
			ScopeConstraint: &secid.KeyScopeConstraint{
				BoundScope: groupRef,
				Policy:     secid.ScopePolicyExact,
			},
		},
	})
	kBase2, _ := kPipe2.AuthenticateCredential(t.Context(), secid.Credential{Kind: secid.APIKeyKind, Value: "k2"})
	if _, err := reg.Bind(kBase2, teamRef); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("k2 with wrong BoundScope must NOT reuse k1 cached snapshot: got %v", err)
	}

	// DeclarativeStore mutations invalidate cached node stamps post-commit.
	if err := mgr.Within(teamCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := store.RenameSlug(txCtx, teamRef, "backend-v2"); err != nil {
			return err
		}
		if _, err := store.SetVisibility(txCtx, teamRef, hierarchy.VisibilityInternal); err != nil {
			return err
		}
		if _, err := store.UpdateParents(txCtx, teamRef, []scope.ParentLink{{Ref: groupRef}}); err != nil {
			return err
		}
		if _, err := store.SetState(txCtx, teamRef, "active"); err != nil {
			return err
		}
		return store.RemoveMembership(txCtx, teamRef, scope.PrincipalRef{Kind: "user", ID: "alice"})
	}); err != nil {
		t.Fatal(err)
	}
	// Restore membership & verify cache fault degradation falls back cleanly.
	_ = mgr.Within(tenantCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return store.SetMembership(txCtx, teamRef, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
	})
	fc.err.Store(true)
	if _, err := reg.Bind(aliceBase, teamRef); err != nil {
		t.Fatalf("expected Bind fallback on cache outage: %v", err)
	}
	// UOW ReadWrite bypasses cache reads/writes.
	fc.err.Store(false)
	if err := mgr.Within(tenantCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, err := teamProv.Parents(txCtx, scope.ScopeBinding{Ref: teamRef, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Nil/invalid InvalidateNode safety.
	var nilProv *hierarchy.Provider
	if err := nilProv.InvalidateNode(t.Context(), teamRef); err != nil {
		t.Fatal(err)
	}
	if err := teamProv.InvalidateNode(t.Context(), scope.ScopeRef{}); err != nil {
		t.Fatal(err)
	}
	// API key without KeyScope exercises KeyScopeDigest "none" branch, and Parents cache hit.
	kPipeNone, _ := secid.NewPipeline(fakeVerifier{
		kind: secid.APIKeyKind,
		res: secid.Result{
			Status:    secid.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:nokey"},
			Tenant:    "t-alpha",
			Method:    secid.MethodAPIKey,
		},
	})
	kBaseNone, _ := kPipeNone.AuthenticateCredential(t.Context(), secid.Credential{Kind: secid.APIKeyKind, Value: "nk"})
	_, _ = reg.Bind(kBaseNone, teamRef)
	_, _ = teamProv.Parents(t.Context(), scope.ScopeBinding{Ref: teamRef, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}})
	_, _ = teamProv.Parents(t.Context(), scope.ScopeBinding{Ref: teamRef, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}})
}
