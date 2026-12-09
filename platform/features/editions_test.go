package features

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubAuthz struct{ err error }

func (s stubAuthz) Authorize(context.Context, string) error { return s.err }

type stubScopeProv struct{}

func (stubScopeProv) Kinds() []string { return []string{"tenant"} }
func (stubScopeProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func tenantCtx(t *testing.T, tid string) context.Context {
	t.Helper()
	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
	}, stubScopeProv{})
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestEditionsLayeredResolutionAndGuards(t *testing.T) {
	minZero := int64(0)
	maxGB := int64(1000)
	pb := policy.NewDefinitionBuilder()
	if err := RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}

	reg, err := NewDefinitionBuilder().
		AddGroup(Group{Name: "storage", DisplayNameKey: "features:storage"}).
		Add(FeatureDefinition{
			Name: "storage.export", Group: "storage", Kind: Toggle, DefaultValue: "false",
			Permission: "storage.export.use",
		}).
		Add(FeatureDefinition{
			Name: "storage.max_mb", Group: "storage", Kind: Numeric, DefaultValue: "100",
			Min: &minZero, Max: &maxGB,
		}).
		Add(FeatureDefinition{
			Name: "storage.tier", Group: "storage", Kind: Selection, DefaultValue: "standard",
			Options: []string{"standard", "fast", "archive"},
		}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Groups()) != 1 || len(reg.Definitions()) != 3 {
		t.Fatalf("unexpected registry counts: %d %d", len(reg.Groups()), len(reg.Definitions()))
	}

	store := NewMemoryEditionStore()
	store.Clock = clock.NewSentinelFake()
	if err := store.UpsertEdition(context.Background(), Edition{
		ID: "pro", Code: "pro", DisplayName: "Pro Plan",
		Features: map[string]string{
			"storage.export": "true",
			"storage.max_mb": "500",
			"storage.tier":   "fast",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if ed, ok, err := store.GetEdition(context.Background(), "pro"); err != nil || !ok || !ed.UpdatedAt.Equal(clock.SentinelTime) {
		t.Fatalf("UpsertEdition with sentinel clock: ed=%+v ok=%v err=%v", ed, ok, err)
	}

	eval, err := NewPlanEvaluator(reg, store, stubAuthz{})
	if err != nil {
		t.Fatal(err)
	}
	ctxT1 := tenantCtx(t, "t1")

	// Default layer: export disabled, max_mb=100, tier=standard.
	if err := eval.RequireFeature(ctxT1, "storage.export"); !errors.Is(err, ErrFeatureDisabled) {
		t.Fatalf("expected ErrFeatureDisabled at default layer, got %v", err)
	}
	if err := eval.RequireQuota(ctxT1, "storage.max_mb", 120); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded at default layer, got %v", err)
	}
	if tier, err := eval.GetSelection(ctxT1, "storage.tier"); err != nil || tier != "standard" {
		t.Fatalf("expected standard tier, got %q err=%v", tier, err)
	}

	// Edition layer: assign Pro -> export enabled, max_mb=500, tier=fast.
	if err := store.AssignTenantEdition(ctxT1, "t1", "pro"); err != nil {
		t.Fatal(err)
	}
	if err := eval.RequireFeature(ctxT1, "storage.export"); err != nil {
		t.Fatalf("expected export enabled on Pro edition, got %v", err)
	}
	if err := eval.RequireQuota(ctxT1, "storage.max_mb", 450); err != nil {
		t.Fatalf("expected 450 <= 500 on Pro edition, got %v", err)
	}
	if tier, _ := eval.GetSelection(ctxT1, "storage.tier"); tier != "fast" {
		t.Fatalf("expected fast tier on Pro edition, got %q", tier)
	}

	// Tenant override layer: beats Edition.
	if err := store.SetTenantOverride(ctxT1, "t1", "storage.max_mb", "800"); err != nil {
		t.Fatal(err)
	}
	rf, err := eval.Resolve(ctxT1, "storage.max_mb")
	if err != nil || rf.Value != "800" || rf.Source != "tenant" || rf.EditionID != "pro" {
		t.Fatalf("expected tenant override 800, got %+v err=%v", rf, err)
	}
	if err := eval.RequireQuota(ctxT1, "storage.max_mb", 750); err != nil {
		t.Fatalf("expected 750 <= 800 with tenant override, got %v", err)
	}

	// Permission ALWAYS runs before feature check (features never grant permissions!).
	deniedEval, _ := NewPlanEvaluator(reg, store, stubAuthz{err: scope.ErrDenied})
	if err := deniedEval.RequireFeature(ctxT1, "storage.export"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected permission denial before feature evaluation, got %v", err)
	}

	// HTTP RequireFeatureMiddleware.
	h := RequireFeatureMiddleware(eval, "storage.export")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, httptest.NewRequest(http.MethodGet, "/export", nil).WithContext(ctxT1))
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on enabled feature, got %d", recOK.Code)
	}
	recDeny := httptest.NewRecorder()
	h.ServeHTTP(recDeny, httptest.NewRequest(http.MethodGet, "/export", nil).WithContext(tenantCtx(t, "free-tenant")))
	if recDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on disabled feature, got %d", recDeny.Code)
	}
}
