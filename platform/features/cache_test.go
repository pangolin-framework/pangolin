package features_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/features"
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
