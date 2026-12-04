package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/features"
	feathttp "github.com/pangolin-framework/pangolin/platform/features/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAuth struct{ deny bool }

func (a allowAuth) Authorize(context.Context, string) error {
	if a.deny {
		return errors.New("denied")
	}
	return nil
}

type stubProv struct{}

func (stubProv) Kinds() []string { return []string{"tenant"} }
func (stubProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func adminReq(t *testing.T, method, target string, body *bytes.Buffer) *http.Request {
	t.Helper()
	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}, stubProv{})
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})
	if err != nil {
		t.Fatal(err)
	}
	if body == nil {
		return httptest.NewRequest(method, target, nil).WithContext(ctx)
	}
	return httptest.NewRequest(method, target, body).WithContext(ctx)
}

func TestFeaturesHTTPHandler(t *testing.T) {
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "storage"}).
		Add(features.FeatureDefinition{Name: "storage.export", Group: "storage", Kind: features.Toggle, DefaultValue: "false"}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	store := features.NewMemoryEditionStore()
	eval, _ := features.NewPlanEvaluator(reg, store, allowAuth{})
	h, err := feathttp.NewHandler(reg, store, eval, allowAuth{})
	if err != nil {
		t.Fatal(err)
	}

	// Definitions
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodGet, "/editions/definitions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("definitions: %d", rec.Code)
	}

	// Upsert edition
	body := `{"code":"pro","display_name":"Pro","features":{"storage.export":"true"}}`
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodPut, "/editions/pro", bytes.NewBufferString(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("upsert edition: %d %s", rec.Code, rec.Body.String())
	}

	// List editions
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodGet, "/editions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list editions: %d", rec.Code)
	}

	// Assign tenant edition
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodPut, "/tenants/t1/edition", bytes.NewBufferString(`{"edition_id":"pro"}`)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("assign edition: %d %s", rec.Code, rec.Body.String())
	}

	// Set & delete tenant override + resolve
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodPut, "/tenants/t1/features/storage.export", bytes.NewBufferString(`{"value":"false"}`)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("set override: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodGet, "/tenants/t1/features", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve features: %d", rec.Code)
	}
	var resolved struct {
		Features []features.ResolvedFeature `json:"features"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resolved)
	if len(resolved.Features) != 1 || resolved.Features[0].Value != "false" || resolved.Features[0].Source != "tenant" {
		t.Fatalf("unexpected resolved features: %+v", resolved)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodDelete, "/tenants/t1/features/storage.export", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete override: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, adminReq(t, http.MethodDelete, "/editions/pro", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete edition: %d", rec.Code)
	}

	// Denied authorizer returns 403.
	deniedH, _ := feathttp.NewHandler(reg, store, eval, allowAuth{deny: true})
	rec = httptest.NewRecorder()
	deniedH.ServeHTTP(rec, adminReq(t, http.MethodGet, "/editions", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
}
