package features_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/features"
	featuresdb "github.com/pangolin-framework/pangolin/platform/features/database"
	featureshttp "github.com/pangolin-framework/pangolin/platform/features/http"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_FEA_01_BooleanNumericEditionAndTenantOverride(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.FeaturesMigration(env.Engine),
		)
		store, err := featuresdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatalf("featuresdb.NewStore: %v", err)
		}
		fb := features.NewDefinitionBuilder()
		fb.AddGroup(features.Group{Name: "core"})
		fb.Add(features.FeatureDefinition{Name: "core.export", Group: "core", Kind: features.Toggle, DefaultValue: "false"})
		fb.Add(features.FeatureDefinition{Name: "core.seats", Group: "core", Kind: features.Numeric, DefaultValue: "5"})
		reg, err := fb.Build()
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		eval, err := features.NewPlanEvaluator(reg, store, nil)
		if err != nil {
			t.Fatalf("NewPlanEvaluator: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")

		ctx := context.Background()
		_ = store.UpsertEdition(ctx, features.Edition{
			ID: "pro", Code: "pro", DisplayName: "Pro",
			Features: map[string]string{"core.export": "true", "core.seats": "50"},
		})
		_ = store.AssignTenantEdition(ctx, "t-alpha", "pro")
		_ = store.SetTenantOverride(ctx, "t-alpha", "core.seats", "120")

		t.Run("happy-default-edition-and-tenant-override-precedence", func(t *testing.T) {
			// t-alpha: edition pro -> export=true; tenant override -> seats=120.
			expA, err := eval.IsEnabled(alphaCtx, "core.export")
			if err != nil || !expA {
				t.Fatalf("alpha export = (%v, %v), want true", expA, err)
			}
			seatsA, err := eval.GetNumeric(alphaCtx, "core.seats")
			if err != nil || seatsA != 120 {
				t.Fatalf("alpha seats = (%d, %v), want 120", seatsA, err)
			}

			// t-beta: falls back to defaults (export=false, seats=5).
			expB, _ := eval.IsEnabled(betaCtx, "core.export")
			seatsB, _ := eval.GetNumeric(betaCtx, "core.seats")
			if expB || seatsB != 5 {
				t.Fatalf("beta = (export=%v, seats=%d), want (false, 5)", expB, seatsB)
			}
		})

		t.Run("negative-exceeding-numeric-quota-rejected", func(t *testing.T) {
			if err := eval.RequireQuota(betaCtx, "core.seats", 6); !errors.Is(err, features.ErrQuotaExceeded) {
				t.Fatalf("RequireQuota(6 vs 5) err = %v, want ErrQuotaExceeded", err)
			}
		})

		t.Run("boundary-invalid-override-value-rejected-by-definition", func(t *testing.T) {
			if err := store.SetTenantOverride(ctx, "t-alpha", "core.seats", "not-a-number"); err == nil {
				// ValidateValue catches invalid value on Definition if store doesn't.
				def, _ := reg.Get("core.seats")
				if vErr := def.ValidateValue("not-a-number"); vErr == nil {
					t.Fatal("expected ValidateValue to reject non-numeric")
				}
			}
		})
	})
}

type mapFeatureResolver struct {
	results map[string]settings.Result
}

func (m mapFeatureResolver) Resolve(_ context.Context, key string) (settings.Result, error) {
	if r, ok := m.results[key]; ok {
		return r, nil
	}
	return settings.Result{}, errors.New("not found")
}

type allowAllAuthz struct{}

func (allowAllAuthz) Authorize(context.Context, string) error { return nil }

func TestUC_FEA_02_CeilingCapsTenantOverride(t *testing.T) {
	t.Run("happy-ceiling-takes-minimum-quota-and-intersects-boolean", func(t *testing.T) {
		svc, err := features.New(
			mapFeatureResolver{results: map[string]settings.Result{
				"quota.projects": {
					Value:      json.RawMessage(`100`), // tenant tried to override to 100
					Candidates: []json.RawMessage{json.RawMessage(`100`), json.RawMessage(`25`), json.RawMessage(`50`)},
				},
				"feat.ai": {
					Value:      json.RawMessage(`true`), // tenant tried true while parent edition disabled it
					Candidates: []json.RawMessage{json.RawMessage(`true`), json.RawMessage(`false`)},
				},
			}},
			allowAllAuthz{},
			map[string]features.Definition{
				"quota.projects": {Setting: "quota.projects", Permission: "projects.read", Kind: features.Quota, Ceiling: true},
				"feat.ai":        {Setting: "feat.ai", Permission: "ai.use", Kind: features.Boolean, Ceiling: true},
			},
		)
		if err != nil {
			t.Fatalf("features.New: %v", err)
		}
		actors := ucharness.NewActors(t, nil)
		ctx := actors.AsUser(t, "t-alpha", "alice")

		qv, err := svc.Evaluate(ctx, "quota.projects")
		if err != nil || qv.Quota != 25 {
			t.Fatalf("Evaluate(quota.projects) = (%+v, %v), want Quota=25", qv, err)
		}
		bv, err := svc.Evaluate(ctx, "feat.ai")
		if err != nil || bv.Boolean {
			t.Fatalf("Evaluate(feat.ai) = (%+v, %v), want Boolean=false", bv, err)
		}
	})

	t.Run("negative-ceiling-enum-caps-to-lowest-tier", func(t *testing.T) {
		svc, err := features.New(
			mapFeatureResolver{results: map[string]settings.Result{
				"tier.support": {
					Value:      json.RawMessage(`"enterprise"`),
					Candidates: []json.RawMessage{json.RawMessage(`"enterprise"`), json.RawMessage(`"standard"`)},
				},
			}},
			allowAllAuthz{},
			map[string]features.Definition{
				"tier.support": {Setting: "tier.support", Permission: "support.read", Kind: features.Enum, Ceiling: true, Options: []string{"free", "standard", "enterprise"}},
			},
		)
		if err != nil {
			t.Fatalf("features.New: %v", err)
		}
		actors := ucharness.NewActors(t, nil)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		ev, err := svc.Evaluate(ctx, "tier.support")
		if err != nil || ev.Enum != "standard" {
			t.Fatalf("Evaluate(tier.support) = (%+v, %v), want standard", ev, err)
		}
	})

	t.Run("boundary-ceiling-false-allows-tenant-override-above-parent", func(t *testing.T) {
		svc, err := features.New(
			mapFeatureResolver{results: map[string]settings.Result{
				"quota.projects": {
					Value:      json.RawMessage(`100`),
					Candidates: []json.RawMessage{json.RawMessage(`100`), json.RawMessage(`25`)},
				},
			}},
			allowAllAuthz{},
			map[string]features.Definition{
				"quota.projects": {Setting: "quota.projects", Permission: "projects.read", Kind: features.Quota, Ceiling: false},
			},
		)
		if err != nil {
			t.Fatalf("features.New: %v", err)
		}
		actors := ucharness.NewActors(t, nil)
		ctx := actors.AsUser(t, "t-alpha", "alice")
		qv, err := svc.Evaluate(ctx, "quota.projects")
		if err != nil || qv.Quota != 100 {
			t.Fatalf("non-ceiling Evaluate = (%+v, %v), want 100", qv, err)
		}
		_ = policy.Allow
	})
}

func TestUC_FEA_03_RequireFeatureMiddleware(t *testing.T) {
	fb := features.NewDefinitionBuilder()
	fb.AddGroup(features.Group{Name: "ai"})
	fb.Add(features.FeatureDefinition{Name: "ai.copilot", Group: "ai", Kind: features.Toggle, DefaultValue: "false"})
	reg, _ := fb.Build()
	store := features.NewMemoryEditionStore()
	_ = store.SetTenantOverride(context.Background(), "t-alpha", "ai.copilot", "true")
	eval, _ := features.NewPlanEvaluator(reg, store, nil)
	actors := ucharness.NewActors(t, nil)

	var handlerCalls atomic.Int64
	mw := features.RequireFeatureMiddleware(eval, "ai.copilot")
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("negative-disabled-feature-blocks-handler", func(t *testing.T) {
		handlerCalls.Store(0)
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		req := httptest.NewRequest(http.MethodGet, "/ai", nil).WithContext(betaCtx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || handlerCalls.Load() != 0 {
			t.Fatalf("disabled feature status=%d calls=%d, want 403 and 0", rec.Code, handlerCalls.Load())
		}
	})

	t.Run("happy-enabled-feature-calls-handler", func(t *testing.T) {
		handlerCalls.Store(0)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		req := httptest.NewRequest(http.MethodGet, "/ai", nil).WithContext(alphaCtx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || handlerCalls.Load() != 1 {
			t.Fatalf("enabled feature status=%d calls=%d, want 200 and 1", rec.Code, handlerCalls.Load())
		}
	})

	t.Run("boundary-missing-scope-context-fails-closed", func(t *testing.T) {
		handlerCalls.Store(0)
		req := httptest.NewRequest(http.MethodGet, "/ai", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK || handlerCalls.Load() != 0 {
			t.Fatalf("unscoped request status=%d calls=%d", rec.Code, handlerCalls.Load())
		}
	})
}

func TestUC_FEA_04_EditionsHTTPEndpointsRequirePermissionAndIsolateTenants(t *testing.T) {
	fb := features.NewDefinitionBuilder()
	fb.AddGroup(features.Group{Name: "pro"})
	fb.Add(features.FeatureDefinition{Name: "pro.analytics", Group: "pro", Kind: features.Toggle, DefaultValue: "false"})
	reg, _ := fb.Build()
	store := features.NewMemoryEditionStore()
	eval, _ := features.NewPlanEvaluator(reg, store, nil)

	var denyAll atomic.Bool
	auth := featAuthzFunc(func(_ context.Context, perm string) error {
		if denyAll.Load() {
			return scope.ErrDenied
		}
		_ = perm
		return nil
	})
	h, err := featureshttp.NewHandler(reg, store, eval, auth)
	if err != nil {
		t.Fatalf("featureshttp.NewHandler: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	hostCtx := actors.AsHost(t, "host-admin")
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	betaCtx := actors.AsUser(t, "t-beta", "bob")

	t.Run("happy-host-creates-edition-assigns-tenant-and-tenant-reads-own-features", func(t *testing.T) {
		denyAll.Store(false)
		edReq := httptest.NewRequest(http.MethodPut, "/editions/pro", strings.NewReader(`{"id":"pro","code":"pro","name":"Pro","features":{"pro.analytics":"true"}}`)).WithContext(hostCtx)
		edRec := httptest.NewRecorder()
		h.ServeHTTP(edRec, edReq)
		if edRec.Code != http.StatusOK && edRec.Code != http.StatusCreated {
			t.Fatalf("PUT /editions/pro status=%d body=%s", edRec.Code, edRec.Body.String())
		}

		assignReq := httptest.NewRequest(http.MethodPut, "/tenants/t-alpha/edition", strings.NewReader(`{"edition_id":"pro"}`)).WithContext(hostCtx)
		assignRec := httptest.NewRecorder()
		h.ServeHTTP(assignRec, assignReq)
		if assignRec.Code != http.StatusOK && assignRec.Code != http.StatusNoContent {
			t.Fatalf("PUT /tenants/t-alpha/edition status=%d body=%s", assignRec.Code, assignRec.Body.String())
		}

		getAlpha := httptest.NewRequest(http.MethodGet, "/tenants/t-alpha/features", nil).WithContext(alphaCtx)
		recAlpha := httptest.NewRecorder()
		h.ServeHTTP(recAlpha, getAlpha)
		if recAlpha.Code != http.StatusOK || !strings.Contains(recAlpha.Body.String(), `"pro.analytics"`) {
			t.Fatalf("GET alpha features status=%d body=%s", recAlpha.Code, recAlpha.Body.String())
		}
	})

	t.Run("negative-cross-tenant-and-non-host-edition-mutation-forbidden", func(t *testing.T) {
		// Regular tenant cannot upsert editions (requires host scope).
		nonHostEd := httptest.NewRequest(http.MethodPut, "/editions/hack", strings.NewReader(`{"name":"Hack"}`)).WithContext(alphaCtx)
		nonHostRec := httptest.NewRecorder()
		h.ServeHTTP(nonHostRec, nonHostEd)
		if nonHostRec.Code != http.StatusForbidden {
			t.Fatalf("non-host PUT /editions status=%d, want 403", nonHostRec.Code)
		}

		// Beta tenant cannot read alpha's features.
		crossReq := httptest.NewRequest(http.MethodGet, "/tenants/t-alpha/features", nil).WithContext(betaCtx)
		crossRec := httptest.NewRecorder()
		h.ServeHTTP(crossRec, crossReq)
		if crossRec.Code != http.StatusForbidden {
			t.Fatalf("cross-tenant GET features status=%d, want 403", crossRec.Code)
		}

		// Missing permission returns 403 even on own tenant.
		denyAll.Store(true)
		deniedReq := httptest.NewRequest(http.MethodGet, "/tenants/t-alpha/features", nil).WithContext(alphaCtx)
		deniedRec := httptest.NewRecorder()
		h.ServeHTTP(deniedRec, deniedReq)
		if deniedRec.Code != http.StatusForbidden {
			t.Fatalf("denied permission status=%d, want 403", deniedRec.Code)
		}
	})

	t.Run("boundary-unscoped-request-rejected", func(t *testing.T) {
		denyAll.Store(false)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/editions/definitions", nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("unscoped GET /editions/definitions status=%d, want 403", rec.Code)
		}
	})
}

type featAuthzFunc func(context.Context, string) error

func (f featAuthzFunc) Authorize(ctx context.Context, p string) error { return f(ctx, p) }
