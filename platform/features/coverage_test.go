package features

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestEditionsCoverageEdges(t *testing.T) {
	// Error interface methods.
	if ErrNotFound.Error() != "EDITION_NOT_FOUND" || ErrFeatureDisabled.Error() != "FEATURE_DISABLED" || ErrQuotaExceeded.Error() != "FEATURE_QUOTA_EXCEEDED" {
		t.Fatal("unexpected error strings")
	}
	type httpErr interface {
		Code() string
		HTTPStatus() int
	}
	if he, ok := ErrFeatureDisabled.(httpErr); !ok || he.Code() != "FEATURE_DISABLED" || he.HTTPStatus() != http.StatusForbidden {
		t.Fatal("featureError methods mismatch")
	}
	if err := RegisterPermissions(nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	// ValidateValue branches: toggle, numeric min/max/non-int, selection, custom validator, unknown kind.
	minV, maxV := int64(10), int64(20)
	if err := (FeatureDefinition{Name: "t", Kind: Toggle}).ValidateValue("yes"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := (FeatureDefinition{Name: "n", Kind: Numeric}).ValidateValue("abc"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := (FeatureDefinition{Name: "n", Kind: Numeric, Min: &minV, Max: &maxV}).ValidateValue("5"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := (FeatureDefinition{Name: "n", Kind: Numeric, Min: &minV, Max: &maxV}).ValidateValue("25"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := (FeatureDefinition{Name: "s", Kind: Selection, Options: []string{"a"}}).ValidateValue("b"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := (FeatureDefinition{Name: "x", Kind: "bad"}).ValidateValue("1"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	customErr := errors.New("custom fail")
	if err := (FeatureDefinition{Name: "t", Kind: Toggle, Validator: func(string) error { return customErr }}).ValidateValue("true"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	// DefinitionBuilder.Build error branches.
	if _, err := NewDefinitionBuilder().AddGroup(Group{Name: ""}).Build(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewDefinitionBuilder().AddGroup(Group{Name: "g"}).AddGroup(Group{Name: "g"}).Build(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewDefinitionBuilder().AddGroup(Group{Name: "g"}).Add(FeatureDefinition{Name: ""}).Build(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewDefinitionBuilder().AddGroup(Group{Name: "g"}).Add(FeatureDefinition{Name: "f", Group: ""}).Build(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewDefinitionBuilder().AddGroup(Group{Name: "g"}).Add(FeatureDefinition{Name: "f", Group: "missing"}).Build(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewDefinitionBuilder().AddGroup(Group{Name: "g"}).
		Add(FeatureDefinition{Name: "f", Group: "g", Kind: Toggle, DefaultValue: "true"}).
		Add(FeatureDefinition{Name: "f", Group: "g", Kind: Toggle, DefaultValue: "true"}).Build(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewDefinitionBuilder().AddGroup(Group{Name: "g"}).Add(FeatureDefinition{Name: "s", Group: "g", Kind: Selection}).Build(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewDefinitionBuilder().AddGroup(Group{Name: "g"}).Add(FeatureDefinition{Name: "t", Group: "g", Kind: Toggle, DefaultValue: "bad"}).Build(); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	// PlanEvaluator & MemoryEditionStore complete lifecycle + error branches.
	reg, _ := NewDefinitionBuilder().
		AddGroup(Group{Name: "g"}).
		Add(FeatureDefinition{Name: "flag", Group: "g", Kind: Toggle, DefaultValue: "true", Permission: "p.use"}).
		Add(FeatureDefinition{Name: "num", Group: "g", Kind: Numeric, DefaultValue: "10"}).
		Add(FeatureDefinition{Name: "sel", Group: "g", Kind: Selection, DefaultValue: "a", Options: []string{"a", "b"}}).
		Build()
	if _, err := NewPlanEvaluator(nil, NewMemoryEditionStore(), nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	store := NewMemoryEditionStore()
	if err := store.UpsertEdition(context.Background(), Edition{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	_ = store.UpsertEdition(context.Background(), Edition{ID: "e1", Code: "e1", Features: map[string]string{"num": "50"}})
	_ = store.UpsertEdition(context.Background(), Edition{ID: "e2", Code: "e2"})
	if list, _ := store.ListEditions(context.Background()); len(list) != 2 {
		t.Fatalf("expected 2 editions, got %d", len(list))
	}
	if err := store.AssignTenantEdition(context.Background(), "", "e1"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := store.AssignTenantEdition(context.Background(), "t1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	_ = store.AssignTenantEdition(context.Background(), "t1", "e1")
	if err := store.SetTenantOverride(context.Background(), "", "num", "1"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	_ = store.SetTenantOverride(context.Background(), "t1", "num", "99")
	_ = store.DeleteTenantOverride(context.Background(), "t1", "num")

	eval, _ := NewPlanEvaluator(reg, store, nil)
	if eval.Registry() != reg {
		t.Fatal("Registry mismatch")
	}
	if _, err := eval.Resolve(nil, "num"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eval.Resolve(context.Background(), "num"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := eval.ResolveForTenant(context.Background(), "", "num"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if v, err := eval.GetNumericForTenant(context.Background(), "t1", "num"); err != nil || v != 50 {
		t.Fatalf("GetNumericForTenant: %d %v", v, err)
	}
	if _, err := eval.GetNumericForTenant(context.Background(), "t1", "sel"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	ctxT1 := tenantCtx(t, "t1")
	// Missing authorizer on permission-guarded feature denies fail-closed.
	if _, err := eval.Resolve(ctxT1, "flag"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected ErrDenied without authorizer, got %v", err)
	}
	if _, err := eval.IsEnabled(ctxT1, "num"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eval.GetNumeric(ctxT1, "sel"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eval.GetSelection(ctxT1, "num"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eval.Resolve(ctxT1, "unknown"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	// RequireQuota rejects negative projected usage even when limit is negative (unlimited).
	regUnlim, err := NewDefinitionBuilder().
		AddGroup(Group{Name: "g"}).
		Add(FeatureDefinition{Name: "q", Group: "g", Kind: Numeric, DefaultValue: "-1"}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	evalUnlim, _ := NewPlanEvaluator(regUnlim, store, nil)
	if err := evalUnlim.RequireQuota(ctxT1, "q", -1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for negative projectedUsage, got %v", err)
	}
	if err := evalUnlim.RequireQuota(ctxT1, "q", 0); err != nil {
		t.Fatalf("expected nil for zero projectedUsage on unlimited quota, got %v", err)
	}
	// Duplicate code rejection and trimmed IDs in MemoryEditionStore.
	if err := store.UpsertEdition(context.Background(), Edition{ID: "  e-trim  ", Code: "  code-trim  "}); err != nil {
		t.Fatal(err)
	}
	if ed, ok, err := store.GetEdition(context.Background(), "e-trim"); err != nil || !ok || ed.Code != "code-trim" {
		t.Fatalf("trimmed GetEdition: %+v ok=%v err=%v", ed, ok, err)
	}
	if err := store.UpsertEdition(context.Background(), Edition{ID: "e-other", Code: "code-trim"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on duplicate code in memory store, got %v", err)
	}

	// DeleteEdition removes tenant binding too.
	_ = store.DeleteEdition(context.Background(), "e1")
	if _, ok, _ := store.GetEdition(context.Background(), "e1"); ok {
		t.Fatal("edition e1 should be deleted")
	}

	// RequireFeatureMiddleware nil evaluator & unbound scope.
	recNil := httptest.NewRecorder()
	RequireFeatureMiddleware(nil, "flag")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).
		ServeHTTP(recNil, httptest.NewRequest(http.MethodGet, "/", nil))
	if recNil.Code != http.StatusForbidden {
		t.Fatal(recNil.Code)
	}
	recUnbound := httptest.NewRecorder()
	RequireFeatureMiddleware(eval, "flag")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).
		ServeHTTP(recUnbound, httptest.NewRequest(http.MethodGet, "/", nil))
	if recUnbound.Code != http.StatusForbidden {
		t.Fatal(recUnbound.Code)
	}
}
