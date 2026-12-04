package http_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/features"
	feathttp "github.com/pangolin-framework/pangolin/platform/features/http"
)

type errEditionStore struct{ err error }

func (e errEditionStore) UpsertEdition(context.Context, features.Edition) error { return e.err }
func (e errEditionStore) GetEdition(context.Context, string) (features.Edition, bool, error) {
	return features.Edition{}, false, e.err
}
func (e errEditionStore) ListEditions(context.Context) ([]features.Edition, error) { return nil, e.err }
func (e errEditionStore) DeleteEdition(context.Context, string) error              { return e.err }
func (e errEditionStore) AssignTenantEdition(context.Context, string, string) error {
	return e.err
}
func (e errEditionStore) GetTenantEdition(context.Context, string) (string, bool, error) {
	return "", false, e.err
}
func (e errEditionStore) SetTenantOverride(context.Context, string, string, string) error {
	return e.err
}
func (e errEditionStore) DeleteTenantOverride(context.Context, string, string) error { return e.err }
func (e errEditionStore) ListTenantOverrides(context.Context, string) (map[string]string, error) {
	return nil, e.err
}

func TestFeaturesHTTPHandlerErrors(t *testing.T) {
	reg, _ := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "storage"}).
		Add(features.FeatureDefinition{Name: "storage.export", Group: "storage", Kind: features.Toggle, DefaultValue: "false"}).
		Build()
	if _, err := feathttp.NewHandler(nil, nil, nil, nil); !errors.Is(err, features.ErrInvalid) {
		t.Fatal(err)
	}
	store := features.NewMemoryEditionStore()
	eval, _ := features.NewPlanEvaluator(reg, store, allowAuth{})
	h, _ := feathttp.NewHandler(reg, store, eval, allowAuth{})
	deniedH, _ := feathttp.NewHandler(reg, store, eval, allowAuth{deny: true})

	boomStore := errEditionStore{err: errors.New("db err")}
	boomEval, _ := features.NewPlanEvaluator(reg, boomStore, allowAuth{})
	boomH, _ := feathttp.NewHandler(reg, boomStore, boomEval, allowAuth{})

	cases := []struct {
		handler http.Handler
		method  string
		path    string
		body    string
		want    int
	}{
		// Denied on every route
		{deniedH, http.MethodGet, "/editions/definitions", "", http.StatusForbidden},
		{deniedH, http.MethodPut, "/editions/p", `{}`, http.StatusForbidden},
		{deniedH, http.MethodDelete, "/editions/p", "", http.StatusForbidden},
		{deniedH, http.MethodPut, "/tenants/t1/edition", `{}`, http.StatusForbidden},
		{deniedH, http.MethodGet, "/tenants/t1/features", "", http.StatusForbidden},
		{deniedH, http.MethodPut, "/tenants/t1/features/storage.export", `{}`, http.StatusForbidden},
		{deniedH, http.MethodDelete, "/tenants/t1/features/storage.export", "", http.StatusForbidden},
		// Bad requests & validation
		{h, http.MethodPut, "/editions/p", `{bad`, http.StatusBadRequest},
		{h, http.MethodPut, "/editions/p", `{"code":"p","features":{"unknown":"true"}}`, http.StatusBadRequest},
		{h, http.MethodPut, "/editions/p", `{"code":"p","features":{"storage.export":"notbool"}}`, http.StatusBadRequest},
		{h, http.MethodPut, "/editions/p", `{"code":""}`, http.StatusBadRequest},
		{h, http.MethodPut, "/tenants/t1/edition", `{}`, http.StatusBadRequest},
		{h, http.MethodPut, "/tenants/t1/edition", `{"edition_id":"missing"}`, http.StatusNotFound},
		{h, http.MethodPut, "/tenants/t1/features/unknown", `{"value":"true"}`, http.StatusBadRequest},
		{h, http.MethodPut, "/tenants/t1/features/storage.export", `{bad`, http.StatusBadRequest},
		{h, http.MethodPut, "/tenants/t1/features/storage.export", `{"value":"notbool"}`, http.StatusBadRequest},
		// Store failures
		{boomH, http.MethodGet, "/editions", "", http.StatusInternalServerError},
		{boomH, http.MethodDelete, "/editions/p", "", http.StatusInternalServerError},
		{boomH, http.MethodPut, "/tenants/t1/edition", `{"edition_id":"p"}`, http.StatusBadRequest},
		{boomH, http.MethodGet, "/tenants/t1/features", "", http.StatusInternalServerError},
		{boomH, http.MethodPut, "/tenants/t1/features/storage.export", `{"value":"true"}`, http.StatusBadRequest},
		{boomH, http.MethodDelete, "/tenants/t1/features/storage.export", "", http.StatusInternalServerError},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		tc.handler.ServeHTTP(rec, adminReq(t, tc.method, tc.path, bytes.NewBufferString(tc.body)))
		if rec.Code != tc.want {
			t.Fatalf("%s %s: got %d want %d body=%s", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
}
