package features_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyEditionStore struct {
	*features.MemoryEditionStore
	getEdReads atomic.Int32
	getTeReads atomic.Int32
	listOv     atomic.Int32
}

func (s *spyEditionStore) GetEdition(ctx context.Context, id string) (features.Edition, bool, error) {
	s.getEdReads.Add(1)
	return s.MemoryEditionStore.GetEdition(ctx, id)
}
func (s *spyEditionStore) GetTenantEdition(ctx context.Context, tid string) (string, bool, error) {
	s.getTeReads.Add(1)
	return s.MemoryEditionStore.GetTenantEdition(ctx, tid)
}
func (s *spyEditionStore) ListTenantOverrides(ctx context.Context, tid string) (map[string]string, error) {
	s.listOv.Add(1)
	return s.MemoryEditionStore.ListTenantOverrides(ctx, tid)
}

func TestCachedEditionStoreZeroDBReadsAndEpochInvalidation(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	dist, _ := kcache.NewMemory(64, clk)
	spy := &spyEditionStore{MemoryEditionStore: features.NewMemoryEditionStore()}
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "billing"}).
		Add(features.FeatureDefinition{Name: "billing.export", Group: "billing", Kind: features.Toggle, DefaultValue: "false"}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	cachedStore, err := features.NewCachedEditionStore(spy, dist, features.WithEditionCacheTTL(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	eval, err := features.NewPlanEvaluator(reg, cachedStore, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cachedStore.UpsertEdition(ctx, features.Edition{ID: "pro", Code: "pro", Features: map[string]string{"billing.export": "true"}}); err != nil {
		t.Fatal(err)
	}
	if err := cachedStore.AssignTenantEdition(ctx, "t1", "pro"); err != nil {
		t.Fatal(err)
	}

	// First resolve reads DB (3 queries); second resolve hits cache (0 DB queries!).
	r1, err := eval.ResolveForTenant(ctx, "t1", "billing.export")
	if err != nil || r1.Value != "true" || r1.Source != "edition" {
		t.Fatalf("r1: %+v %v", r1, err)
	}
	ed0, te0, ov0 := spy.getEdReads.Load(), spy.getTeReads.Load(), spy.listOv.Load()
	r2, err := eval.ResolveForTenant(ctx, "t1", "billing.export")
	if err != nil || r2.Value != "true" || spy.getEdReads.Load() != ed0 || spy.getTeReads.Load() != te0 || spy.listOv.Load() != ov0 {
		t.Fatalf("expected 0 DB reads on warm cache: ed %d->%d te %d->%d ov %d->%d", ed0, spy.getEdReads.Load(), te0, spy.getTeReads.Load(), ov0, spy.listOv.Load())
	}

	// Tenant override immediately takes effect.
	if err := cachedStore.SetTenantOverride(ctx, "t1", "billing.export", "false"); err != nil {
		t.Fatal(err)
	}
	r3, err := eval.ResolveForTenant(ctx, "t1", "billing.export")
	if err != nil || r3.Value != "false" || r3.Source != "tenant" {
		t.Fatalf("override not reflected: %+v %v", r3, err)
	}
	// DeleteTenantOverride + DeleteEdition immediately fall back to default.
	_ = cachedStore.DeleteTenantOverride(ctx, "t1", "billing.export")
	_ = cachedStore.DeleteEdition(ctx, "pro")
	r4, err := eval.ResolveForTenant(ctx, "t1", "billing.export")
	if err != nil || r4.Value != "false" || r4.Source != "default" {
		t.Fatalf("DeleteEdition not reflected via edver: %+v %v", r4, err)
	}

	// WithPlanCache option smoke.
	if _, err := features.NewPlanEvaluator(reg, spy, nil, features.WithPlanCache(dist, time.Minute)); err != nil {
		t.Fatal(err)
	}
}

type failingFeaturesCache struct{ err error }

func (f failingFeaturesCache) Backend() string { return "redis" }
func (f failingFeaturesCache) Get(context.Context, kcache.Key) ([]byte, bool, error) {
	return nil, false, f.err
}
func (f failingFeaturesCache) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return f.err
}
func (f failingFeaturesCache) Delete(context.Context, kcache.Key) error        { return f.err }
func (f failingFeaturesCache) DeleteMany(context.Context, ...kcache.Key) error { return f.err }
func (f failingFeaturesCache) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, f.err
}
func (f failingFeaturesCache) SetMany(context.Context, []kcache.Item, time.Duration) error {
	return f.err
}
func (f failingFeaturesCache) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, f.err
}

func TestCachedEditionStoreNegativeErrorsAndOptions(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	dist, _ := kcache.NewMemory(64, clk)
	spy := &spyEditionStore{MemoryEditionStore: features.NewMemoryEditionStore()}
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "billing"}).
		Add(features.FeatureDefinition{Name: "billing.seats", Group: "billing", Kind: features.Numeric, DefaultValue: "10"}).
		Add(features.FeatureDefinition{Name: "billing.tier", Group: "billing", Kind: features.Selection, DefaultValue: "basic", Options: []string{"basic", "pro"}}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := features.NewCachedEditionStore(nil, dist); !errors.Is(err, features.ErrInvalid) {
		t.Fatal("nil inner")
	}
	if _, err := features.NewCachedEditionStore(spy, dist, nil); !errors.Is(err, features.ErrInvalid) {
		t.Fatal("nil opt")
	}
	if _, err := features.NewCachedEditionStore(spy, dist, features.WithEditionCacheTTL(0)); !errors.Is(err, features.ErrInvalid) {
		t.Fatal("zero ttl")
	}
	if _, err := features.NewCachedEditionStore(spy, dist, features.WithEditionCacheNegativeTTL(0)); !errors.Is(err, features.ErrInvalid) {
		t.Fatal("zero neg ttl")
	}
	if _, err := features.NewPlanEvaluator(reg, spy, nil, features.WithPlanCache(nil, time.Minute)); !errors.Is(err, features.ErrInvalid) {
		t.Fatal("nil WithPlanCache store")
	}
	if _, err := features.NewPlanEvaluator(reg, spy, nil, features.WithPlanCache(dist, -1)); err != nil {
		t.Fatalf("unexpected error for default ttl: %v", err)
	}

	cs, err := features.NewCachedEditionStore(spy, dist,
		features.WithEditionCacheTTL(time.Minute),
		features.WithEditionCacheNegativeTTL(5*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Negative cache for missing edition and missing tenant binding.
	if _, found, err := cs.GetEdition(ctx, "nope"); err != nil || found {
		t.Fatalf("expected missing edition: %v %v", found, err)
	}
	if _, found, err := cs.GetEdition(ctx, "nope"); err != nil || found || spy.getEdReads.Load() != 1 {
		t.Fatalf("expected negative hit on GetEdition: reads=%d", spy.getEdReads.Load())
	}
	if _, found, err := cs.GetTenantEdition(ctx, "t-none"); err != nil || found {
		t.Fatalf("expected missing tenant edition: %v %v", found, err)
	}
	if _, found, err := cs.GetTenantEdition(ctx, "t-none"); err != nil || found || spy.getTeReads.Load() != 1 {
		t.Fatalf("expected negative hit on GetTenantEdition: reads=%d", spy.getTeReads.Load())
	}
	clk.Advance(6 * time.Second)
	_, _, _ = cs.GetEdition(ctx, "nope")
	if spy.getEdReads.Load() != 2 {
		t.Fatalf("expected reload after negTTL, got %d", spy.getEdReads.Load())
	}
	// ListEditions pass-through & AssignTenantEdition before/after edver exists.
	if _, err := cs.ListEditions(ctx); err != nil {
		t.Fatal(err)
	}
	if err := cs.UpsertEdition(ctx, features.Edition{ID: "free", Code: "free", Features: map[string]string{"billing.seats": "5"}}); err != nil {
		t.Fatal(err)
	}
	if err := cs.AssignTenantEdition(ctx, "t-new", "free"); err != nil {
		t.Fatal(err)
	}
	if edID, found, err := cs.GetTenantEdition(ctx, "t-new"); err != nil || !found || edID != "free" {
		t.Fatalf("unexpected tenant edition: %q %v %v", edID, found, err)
	}
	// Fault injection degrades gracefully.
	bad, err := features.NewCachedEditionStore(spy, failingFeaturesCache{err: errors.New("redis down")})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := bad.GetEdition(ctx, "free"); err != nil || !found {
		t.Fatalf("GetEdition outage fallback failed: %v %v", found, err)
	}
	if _, found, err := bad.GetTenantEdition(ctx, "t-new"); err != nil || !found {
		t.Fatalf("GetTenantEdition outage fallback failed: %v %v", found, err)
	}
	if _, err := bad.ListTenantOverrides(ctx, "t-new"); err != nil {
		t.Fatalf("ListTenantOverrides outage fallback failed: %v", err)
	}
	if err := bad.AssignTenantEdition(ctx, "t-new", "free"); err != nil {
		t.Fatalf("AssignTenantEdition should ignore cache outage gracefully or return err: %v", err)
	}
	// PlanEvaluator numeric/selection/quota/groups coverage.
	eval, err := features.NewPlanEvaluator(reg, cs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Groups()) == 0 {
		t.Fatal("expected groups")
	}
	if n, err := eval.GetNumericForTenant(ctx, "t-new", "billing.seats"); err != nil || n != 5 {
		t.Fatalf("GetNumericForTenant: %v %v", n, err)
	}
	if err := eval.RequireQuota(ctx, "billing.seats", 10); err == nil {
		t.Fatal("expected quota denial without context")
	}
	// Real bound tenant context: within quota passes, exceeding quota returns ErrQuotaExceeded.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t-new", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	boundCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-new", Kind: "tenant", ID: "t-new"})
	if err != nil {
		t.Fatal(err)
	}
	if err := eval.RequireQuota(boundCtx, "billing.seats", 5); err != nil {
		t.Fatalf("expected quota <= 5 to pass, got %v", err)
	}
	if err := eval.RequireQuota(boundCtx, "billing.seats", 6); !errors.Is(err, features.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded for 6 > 5, got %v", err)
	}
	_ = uow.InWriteTransaction(ctx)
}

type barrierEditionStore struct {
	*features.MemoryEditionStore
	entered chan struct{}
	release chan struct{}
	pause   atomic.Bool
}

func (b *barrierEditionStore) GetEdition(ctx context.Context, id string) (features.Edition, bool, error) {
	ed, found, err := b.MemoryEditionStore.GetEdition(ctx, id)
	if b.pause.CompareAndSwap(true, false) {
		close(b.entered)
		<-b.release
	}
	return ed, found, err
}

func TestCachedEditionStoreSlowReaderBarrier(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	dist, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	base := features.NewMemoryEditionStore()
	bs := &barrierEditionStore{
		MemoryEditionStore: base,
		entered:            make(chan struct{}),
		release:            make(chan struct{}),
	}
	cs, err := features.NewCachedEditionStore(bs, dist, features.WithEditionCacheTTL(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.UpsertEdition(ctx, features.Edition{ID: "pro", Code: "pro", Features: map[string]string{"export": "true"}}); err != nil {
		t.Fatal(err)
	}
	bs.pause.Store(true)
	errCh := make(chan error, 1)
	go func() {
		_, _, gerr := cs.GetEdition(ctx, "pro")
		errCh <- gerr
	}()
	<-bs.entered
	if err := cs.DeleteEdition(ctx, "pro"); err != nil {
		t.Fatal(err)
	}
	close(bs.release)
	if err := <-errCh; err != nil {
		t.Fatalf("in-flight GetEdition failed unexpectedly: %v", err)
	}
	if _, found, err := cs.GetEdition(ctx, "pro"); err != nil || found {
		t.Fatalf("slow reader poisoned edition cache after DeleteEdition: found=%v err=%v", found, err)
	}
	if _, err := features.NewCachedEditionStore(base, dist, features.WithEditionCacheEpochTTL(0)); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("zero WithEditionCacheEpochTTL expected ErrInvalid, got %v", err)
	}
	reg, err := features.NewDefinitionBuilder().Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := features.NewPlanEvaluator(reg, base, nil, features.WithPlanCache(dist, time.Minute, features.WithEditionCacheEpochTTL(0))); !errors.Is(err, features.ErrInvalid) {
		t.Fatalf("forwarded zero WithEditionCacheEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := features.NewPlanEvaluator(reg, base, nil, features.WithPlanCache(dist, time.Minute, features.WithEditionCacheEpochTTL(10*time.Minute))); err != nil {
		t.Fatalf("WithPlanCache forwarding WithEditionCacheEpochTTL failed: %v", err)
	}
}
