package organization

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/organization/contracts"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

type countingOrgCache struct {
	inner *kcache.Memory
	gets  atomic.Int32
	sets  atomic.Int32
	dels  atomic.Int32
	err   error
}

func (c *countingOrgCache) Backend() string { return "redis" }
func (c *countingOrgCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	c.gets.Add(1)
	if c.err != nil {
		return nil, false, c.err
	}
	return c.inner.Get(ctx, k)
}
func (c *countingOrgCache) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	c.sets.Add(1)
	if c.err != nil {
		return c.err
	}
	return c.inner.Set(ctx, k, v, ttl)
}
func (c *countingOrgCache) Delete(ctx context.Context, k kcache.Key) error {
	c.dels.Add(1)
	if c.err != nil {
		return c.err
	}
	return c.inner.Delete(ctx, k)
}
func (c *countingOrgCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	c.dels.Add(1)
	if c.err != nil {
		return c.err
	}
	return c.inner.DeleteMany(ctx, keys...)
}
func (c *countingOrgCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.inner.GetMany(ctx, keys)
}
func (c *countingOrgCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	if c.err != nil {
		return c.err
	}
	return c.inner.SetMany(ctx, items, ttl)
}
func (c *countingOrgCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.inner.Load(ctx, k, ttl, load)
}

func TestOrganizationScopeCacheSnapshotsParentsMemoAndFaults(t *testing.T) {
	f := newSQLiteOrgFixture(t, "org-cache")
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	mem, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
	cc := &countingOrgCache{inner: mem}
	f.store.options.Cache = cc
	// Leave CacheTTL zero first to exercise defaultScopeCacheTTL (30s).
	if f.store.cacheTTL() != 30*time.Second {
		t.Fatalf("expected default 30s cache TTL, got %v", f.store.cacheTTL())
	}
	f.store.options.CacheTTL = time.Minute

	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	f.seedTenantMember(alice)
	f.seedTenantMember(bob)
	ctx := f.tenantCtx(alice)

	ent, err := f.store.CreateEnterprise(ctx, contracts.CreateEnterprise{
		TenantID:       f.tenant,
		Slug:           "ent-one",
		IdempotencyKey: "create-ent",
	})
	if err != nil {
		t.Fatal(err)
	}
	org, err := f.store.CreateOrganization(ctx, contracts.CreateOrganization{
		TenantID:       f.tenant,
		Slug:           "org-one",
		EnterpriseID:   &ent.Ref.ID,
		IdempotencyKey: "create-org",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Snapshot populates cache and hits on second call.
	snap1, err := f.store.snapshot(ctx, alice, org.Ref)
	if err != nil || snap1.State != "active" || snap1.ParentID != ent.Ref.ID {
		t.Fatalf("snap1: %+v err=%v", snap1, err)
	}
	setsAfterFirst := cc.sets.Load()
	snap2, err := f.store.snapshot(ctx, alice, org.Ref)
	if err != nil || snap2.Version != snap1.Version || cc.sets.Load() != setsAfterFirst {
		t.Fatalf("expected cached snapshot hit: sets %d->%d err=%v", setsAfterFirst, cc.sets.Load(), err)
	}

	// Parents populates cache and hits on second call.
	orgBind := scope.ScopeBinding{Ref: org.Ref, Principal: alice}
	p1, err := f.store.Parents(ctx, orgBind)
	if err != nil || len(p1) != 1 || p1[0].Ref != ent.Ref {
		t.Fatalf("p1: %+v err=%v", p1, err)
	}
	pSets := cc.sets.Load()
	p2, err := f.store.Parents(ctx, orgBind)
	if err != nil || len(p2) != 1 || cc.sets.Load() != pSets {
		t.Fatalf("expected cached parents hit: sets %d->%d err=%v", pSets, cc.sets.Load(), err)
	}

	// Per-request memo hit avoids even external cache Get, and InvalidateScopeCache / Detach clear it.
	memoCtx := kcache.WithRequestMemo(ctx)
	getsBeforeMemo := cc.gets.Load()
	if _, err := f.store.snapshot(memoCtx, alice, org.Ref); err != nil {
		t.Fatal(err)
	}
	getsAfterPrime := cc.gets.Load()
	if _, err := f.store.snapshot(memoCtx, alice, org.Ref); err != nil {
		t.Fatal(err)
	}
	if cc.gets.Load() != getsAfterPrime {
		t.Fatalf("expected request memo hit (0 extra gets): %d->%d (before=%d)", getsAfterPrime, cc.gets.Load(), getsBeforeMemo)
	}
	if _, err := f.store.Parents(memoCtx, orgBind); err != nil {
		t.Fatal(err)
	}
	getsAfterPPrime := cc.gets.Load()
	if _, err := f.store.Parents(memoCtx, orgBind); err != nil {
		t.Fatal(err)
	}
	if cc.gets.Load() != getsAfterPPrime {
		t.Fatalf("expected parents request memo hit: %d->%d", getsAfterPPrime, cc.gets.Load())
	}
	if err := f.store.InvalidateScopeCache(memoCtx, org.Ref); err != nil {
		t.Fatal(err)
	}
	if mk, _ := orgSnapMemoKey(org.Ref, alice); func() bool { _, ok := kcache.MemoGet[Snapshot](memoCtx, mk); return ok }() {
		t.Fatal("InvalidateScopeCache must clear orgSnapMemoKey on caller ctx")
	}
	if mk, _ := orgParentsMemoKey(org.Ref); func() bool { _, ok := kcache.MemoGet[[]scope.ParentLink](memoCtx, mk); return ok }() {
		t.Fatal("InvalidateScopeCache must clear orgParentsMemoKey on caller ctx")
	}

	// Parent enterprise Suspend invalidates enterprise ver -> child org snapshot reloads and fails closed with ErrNotFound.
	if err := f.store.Suspend(ctx, contracts.Command{Target: ent.Ref, ExpectedVersion: ent.Version, IdempotencyKey: "susp-ent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.snapshot(ctx, alice, org.Ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected child snapshot to fail closed with ErrNotFound when parent suspended, got %v", err)
	}

	// Resume enterprise and verify membership mutation invalidates org snapshot.
	if err := f.store.Resume(ctx, contracts.Command{Target: ent.Ref, ExpectedVersion: ent.Version + 1, IdempotencyKey: "res-ent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetOrganizationMembership(ctx, contracts.SetMembership{
		Command:   contracts.Command{Target: org.Ref, ExpectedVersion: org.Version, IdempotencyKey: "add-bob"},
		Principal: bob,
		Role:      "member",
	}); err != nil {
		t.Fatal(err)
	}
	bobSnap, err := f.store.snapshot(f.tenantCtx(bob), bob, org.Ref)
	if err != nil || bobSnap.Role != "member" {
		t.Fatalf("expected bob member snapshot, got %+v err=%v", bobSnap, err)
	}

	// UOW ReadWrite bypasses cache read/write; rollback preserves clean state.
	rollbackErr := errors.New("rollback")
	_ = f.mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		sets0 := cc.sets.Load()
		if _, err := f.store.snapshot(txCtx, alice, org.Ref); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.Parents(txCtx, orgBind); err != nil {
			t.Fatal(err)
		}
		if cc.sets.Load() != sets0 {
			t.Fatal("ReadWrite UOW must bypass cache writes")
		}
		return rollbackErr
	})

	// Cache fault degradation falls back cleanly to authoritative DB.
	cc.err = errors.New("redis down")
	if snap, err := f.store.snapshot(ctx, alice, org.Ref); err != nil || snap.State != "active" {
		t.Fatalf("expected snapshot fallback on cache outage: %+v err=%v", snap, err)
	}
	if p, err := f.store.Parents(ctx, orgBind); err != nil || len(p) != 1 {
		t.Fatalf("expected parents fallback on cache outage: %+v err=%v", p, err)
	}
	// Nil/empty InvalidateScopeCache safety.
	var nilStore *Store
	if err := nilStore.InvalidateScopeCache(ctx, org.Ref); err != nil {
		t.Fatal(err)
	}
	if err := f.store.InvalidateScopeCache(ctx, scope.ScopeRef{}); err != nil {
		t.Fatal(err)
	}
}

type barrierOrgAuthBackend struct {
	inner   authorityBackend
	entered chan struct{}
	release chan struct{}
	pause   atomic.Bool
}

func (b *barrierOrgAuthBackend) Query(ctx context.Context, q string, args ...any) (authRows, error) {
	return b.inner.Query(ctx, q, args...)
}

func (b *barrierOrgAuthBackend) BeginReadTx(ctx context.Context) (authTx, error) {
	tx, err := b.inner.BeginReadTx(ctx)
	if err != nil {
		return nil, err
	}
	return &barrierOrgAuthTx{authTx: tx, parent: b}, nil
}

type barrierOrgAuthTx struct {
	authTx
	parent *barrierOrgAuthBackend
}

func (t *barrierOrgAuthTx) Commit(ctx context.Context) error {
	// Commit FIRST so SQLite releases locks before Suspend runs.
	err := t.authTx.Commit(ctx)
	if t.parent.pause.CompareAndSwap(true, false) {
		close(t.parent.entered)
		<-t.parent.release
	}
	return err
}

func TestOrganizationParentSuspendSeqlockCrossTenantAndAdmitOptIn(t *testing.T) {
	f := newSQLiteOrgFixture(t, "org-seqlock")
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	mem, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
	cc := &countingOrgCache{inner: mem}
	f.store.options.Cache = cc
	f.store.options.CacheTTL = time.Minute

	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	f.seedTenantMember(alice)
	ctx := f.tenantCtx(alice)

	ent, err := f.store.CreateEnterprise(ctx, contracts.CreateEnterprise{
		TenantID:       f.tenant,
		Slug:           "ent-seq",
		IdempotencyKey: "create-ent-seq",
	})
	if err != nil {
		t.Fatal(err)
	}
	org, err := f.store.CreateOrganization(ctx, contracts.CreateOrganization{
		TenantID:       f.tenant,
		Slug:           "org-seq",
		EnterpriseID:   &ent.Ref.ID,
		IdempotencyKey: "create-org-seq",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default CheckMembership bypasses cross-request cache (AllowCrossRequestAdmitCache=false).
	if _, err := f.store.CheckMembership(ctx, alice, org.Ref); err != nil {
		t.Fatal(err)
	}
	sets0 := cc.sets.Load()
	if _, err := f.store.CheckMembership(ctx, alice, org.Ref); err != nil {
		t.Fatal(err)
	}
	if cc.sets.Load() != sets0 {
		t.Fatalf("default CheckMembership must not populate cross-request cache: sets %d->%d", sets0, cc.sets.Load())
	}

	// 2. Opt-in AllowCrossRequestAdmitCache=true caches CheckMembership and respects InvalidateTenantMembership.
	f.store.options.AllowCrossRequestAdmitCache = true
	if _, err := f.store.CheckMembership(ctx, alice, org.Ref); err != nil {
		t.Fatal(err)
	}
	getsAfterPrime := cc.gets.Load()
	setsAfterPrime := cc.sets.Load()
	if _, err := f.store.CheckMembership(ctx, alice, org.Ref); err != nil {
		t.Fatal(err)
	}
	if cc.sets.Load() != setsAfterPrime || cc.gets.Load() <= getsAfterPrime {
		t.Fatalf("opt-in CheckMembership should hit cross-request cache: gets %d->%d sets %d->%d", getsAfterPrime, cc.gets.Load(), setsAfterPrime, cc.sets.Load())
	}
	if err := tenancy.InvalidateTenantMembership(ctx, mem, f.tenant, alice); err != nil {
		t.Fatal(err)
	}
	setsBeforeReload := cc.sets.Load()
	if _, err := f.store.CheckMembership(ctx, alice, org.Ref); err != nil {
		t.Fatal(err)
	}
	if cc.sets.Load() == setsBeforeReload {
		t.Fatal("InvalidateTenantMembership must invalidate opt-in organization membership cache")
	}

	// 3. Cross-tenant adversarial test: ctx bound to another tenant calling CheckMembership/Parents -> ErrDenied.
	otherIDFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "mallory"}, "other-tenant", true
	}
	otherReg, err := scope.NewRegistry(otherIDFn, scope.TenantScopeProvider{Identity: otherIDFn})
	if err != nil {
		t.Fatal(err)
	}
	otherCtx, err := otherReg.Bind(t.Context(), scope.ScopeRef{TenantID: "other-tenant", Kind: "tenant", ID: "other-tenant"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CheckMembership(otherCtx, alice, org.Ref); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant CheckMembership must fail with ErrDenied, got %v", err)
	}
	if _, err := f.store.Parents(otherCtx, scope.ScopeBinding{Ref: org.Ref, Principal: alice}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant Parents must fail with ErrDenied, got %v", err)
	}

	// 4. Parent-enterprise suspend seqlock barrier (warm hint path):
	// prime org snapshot (populating orgNodeVerKey + orgParentHintKey), then delete ONLY
	// child orgNodeVerKey directly so orgphint stays warm while the slow reader pauses.
	f.store.options.AllowCrossRequestAdmitCache = false
	if _, err := f.store.snapshot(ctx, alice, org.Ref); err != nil {
		t.Fatal(err)
	}
	nvk, err := orgNodeVerKey(org.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.Delete(ctx, nvk); err != nil {
		t.Fatal(err)
	}
	hk, err := orgParentHintKey(org.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, hit, err := mem.Get(ctx, hk); err != nil || !hit {
		t.Fatalf("expected orgphint to remain warm for seqlock barrier test: hit=%v err=%v", hit, err)
	}
	origAuth := f.store.authority
	bar := &barrierOrgAuthBackend{
		inner:   origAuth,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	f.store.authority = bar
	t.Cleanup(func() { f.store.authority = origAuth })

	bar.pause.Store(true)
	errCh := make(chan error, 1)
	go func() {
		_, serr := f.store.snapshot(ctx, alice, org.Ref)
		errCh <- serr
	}()
	<-bar.entered
	if err := f.store.Suspend(ctx, contracts.Command{Target: ent.Ref, ExpectedVersion: ent.Version, IdempotencyKey: "susp-ent-seq"}); err != nil {
		t.Fatal(err)
	}
	close(bar.release)
	if err := <-errCh; err != nil {
		t.Fatalf("in-flight snapshot before Suspend commit failed unexpectedly: %v", err)
	}
	if _, err := f.store.snapshot(ctx, alice, org.Ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("slow reader poisoned child org snapshot after parent Suspend: got %v", err)
	}
}

func TestOrganizationReadWriteAdmitBypassesRequestMemo(t *testing.T) {
	f := newSQLiteOrgFixture(t, "org-rw-memo")
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	mem, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
	f.store.options.Cache = mem
	f.store.options.CacheTTL = time.Minute
	f.store.options.AllowCrossRequestAdmitCache = true

	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	f.seedTenantMember(alice)
	tenantCtx := f.tenantCtx(alice)
	ent, err := f.store.CreateEnterprise(tenantCtx, contracts.CreateEnterprise{
		TenantID:       f.tenant,
		Slug:           "ent-rw",
		IdempotencyKey: "create-ent-rw",
	})
	if err != nil {
		t.Fatal(err)
	}
	org, err := f.store.CreateOrganization(tenantCtx, contracts.CreateOrganization{
		TenantID:       f.tenant,
		Slug:           "org-rw",
		EnterpriseID:   &ent.Ref.ID,
		IdempotencyKey: "create-org-rw",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Warm request memo AND distributed cache via Bind on org.Ref.
	memoCtx := kcache.WithRequestMemo(tenantCtx)
	orgCtx, err := f.registry.Bind(memoCtx, org.Ref)
	if err != nil {
		t.Fatal(err)
	}
	mk, err := orgSnapMemoKey(org.Ref, alice)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := kcache.MemoGet[Snapshot](orgCtx, mk); !ok {
		t.Fatal("expected orgSnapMemoKey warm after Bind")
	}

	// Suspend parent enterprise using a fresh context without memo.
	if err := f.store.Suspend(tenantCtx, contracts.Command{
		Target:          ent.Ref,
		ExpectedVersion: ent.Version,
		IdempotencyKey:  "susp-ent-rw",
	}); err != nil {
		t.Fatal(err)
	}

	// ReadWrite UOW admission MUST bypass warm request memo and reject immediately.
	err = f.mgr.Within(orgCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error {
		t.Fatal("ReadWrite UOW must NOT admit org scope after parent enterprise Suspend")
		return nil
	})
	if err == nil || (!errors.Is(err, scope.ErrDenied) && !errors.Is(err, ErrNotFound)) {
		t.Fatalf("expected ReadWrite Admit rejection after parent Suspend despite warm memo, got %v", err)
	}

	// Negative CacheEpochTTL / CacheCleanupTimeout fail closed; positive values accepted.
	baseOpts := f.store.options
	badEpoch := baseOpts
	badEpoch.CacheEpochTTL = -time.Second
	if _, err := NewStore(badEpoch); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("negative CacheEpochTTL expected ErrInvalid, got %v", err)
	}
	badTimeout := baseOpts
	badTimeout.CacheCleanupTimeout = -time.Second
	if _, err := NewStore(badTimeout); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("negative CacheCleanupTimeout expected ErrInvalid, got %v", err)
	}
	goodOpts := baseOpts
	goodOpts.CacheEpochTTL = 10 * time.Minute
	goodOpts.CacheCleanupTimeout = 2 * time.Second
	customStore, err := NewStore(goodOpts)
	if err != nil || customStore.epochTTL() != 10*time.Minute || customStore.cacheCleanupTimeout() != 2*time.Second {
		t.Fatalf("custom org cache opts failed: err=%v", err)
	}
}
