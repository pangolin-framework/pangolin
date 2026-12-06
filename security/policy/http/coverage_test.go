package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/security/policy"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

type failingEffectiveStore struct {
	*policy.MemoryGrantStore
	err error
}

func (f *failingEffectiveStore) PrincipalRoleIDs(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
	return nil, f.err
}

func TestHandlerAllRoutesAndErrorMapping(t *testing.T) {
	if _, err := policyhttp.NewHandler(policyhttp.Options{}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil Manager, got %v", err)
	}

	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "books.read", Group: "books"})
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	store := policy.NewMemoryGrantStore()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	for _, perm := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage} {
		_ = store.SetGrant(context.Background(), policy.Grant{
			Scope:       t1,
			Provider:    policy.ProviderUser,
			ProviderKey: "user:admin",
			Permission:  perm,
			Decision:    policy.Allow,
		})
	}
	mgr, err := policy.NewManager(store, reg, nil)
	if err != nil {
		t.Fatal(err)
	}

	adminCtx := bindUser(t, "admin")
	aliceCtx := bindUser(t, "alice")
	bobCtx := bindUser(t, "bob")

	// Handler with ResolveContext & small MaxBodyBytes.
	resolveBoom := errors.New("resolve unexpected failure")
	h, err := policyhttp.NewHandler(policyhttp.Options{
		Manager:      mgr,
		MaxBodyBytes: 256,
		ResolveContext: func(r *http.Request) (context.Context, error) {
			switch r.Header.Get("X-Test-User") {
			case "admin":
				return adminCtx, nil
			case "alice":
				return aliceCtx, nil
			case "bob":
				return bobCtx, nil
			case "boom":
				return nil, resolveBoom
			default:
				return r.Context(), nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	doReq := func(method, target, user string, body any) *httptest.ResponseRecorder {
		var req *http.Request
		switch b := body.(type) {
		case nil:
			req = httptest.NewRequest(method, target, nil)
		case string:
			req = httptest.NewRequest(method, target, strings.NewReader(b))
		case errReader:
			req = httptest.NewRequest(method, target, b)
		default:
			raw, _ := json.Marshal(b)
			req = httptest.NewRequest(method, target, bytes.NewReader(raw))
		}
		if user != "" {
			req.Header.Set("X-Test-User", user)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// ResolveContext error -> 500 INTERNAL_ERROR.
	if rec := doReq(http.MethodGet, "/permissions/definitions", "boom", nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("ResolveContext boom: got %d want 500 body=%s", rec.Code, rec.Body.String())
	}

	// GET /permissions/definitions: 200 for admin, 403 for alice.
	if rec := doReq(http.MethodGet, "/permissions/definitions", "admin", nil); rec.Code != http.StatusOK {
		t.Fatalf("GET definitions admin: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/permissions/definitions", "alice", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("GET definitions alice: %d", rec.Code)
	}

	// GET /permissions/effective: empty slice for bob.
	if rec := doReq(http.MethodGet, "/permissions/effective", "bob", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"permissions":[]`) {
		t.Fatalf("GET effective bob: %d %s", rec.Code, rec.Body.String())
	}

	// GET /permissions/grants: empty list, invalid provider (400), denied (403).
	if rec := doReq(http.MethodGet, "/permissions/grants?provider=role&provider_key=none", "admin", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"grants":[]`) {
		t.Fatalf("GET grants empty: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/permissions/grants?provider=bogus", "admin", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("GET grants bogus provider: %d", rec.Code)
	}
	if rec := doReq(http.MethodGet, "/permissions/grants", "alice", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("GET grants alice: %d", rec.Code)
	}

	// GET /roles: empty list (200) and denied (403).
	if rec := doReq(http.MethodGet, "/roles", "admin", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"roles":[]`) {
		t.Fatalf("GET roles empty: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodGet, "/roles", "alice", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("GET roles alice: %d", rec.Code)
	}

	// Decode error branches on POST /roles: read error, empty, unknown field, trailing data.
	for name, body := range map[string]any{
		"read_err":      errReader{},
		"empty":         "   ",
		"unknown_field": `{"id":"r1","name":"R1","extra":1}`,
		"trailing":      `{"id":"r1","name":"R1"}{"id":"r2"}`,
	} {
		if rec := doReq(http.MethodPost, "/roles", "admin", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /roles %s: got %d want 400 body=%s", name, rec.Code, rec.Body.String())
		}
	}
	if rec := doReq(http.MethodPost, "/roles", "admin", `{"id":"`+strings.Repeat("a", 300)+`","name":"X"}`); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("POST /roles oversize: got %d want 413 body=%s", rec.Code, rec.Body.String())
	}

	// Create role, duplicate conflict (409), list roles (non-empty), update role (200 + 400 + 404 + 409).
	if rec := doReq(http.MethodPost, "/roles", "admin", `{"id":"editor","name":"Editor","description":"v1"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST /roles editor: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPost, "/roles", "admin", `{"id":"editor","name":"Editor","description":"v1"}`); rec.Code != http.StatusConflict {
		t.Fatalf("POST /roles dup: got %d want 409", rec.Code)
	}
	if rec := doReq(http.MethodGet, "/roles", "admin", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"editor"`) {
		t.Fatalf("GET /roles populated: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/roles/editor", "admin", `bad-json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT /roles decode err: %d", rec.Code)
	}
	if rec := doReq(http.MethodPut, "/roles/editor", "admin", `{"name":"Lead Editor","description":"v2","expected_version":1}`); rec.Code != http.StatusOK {
		t.Fatalf("PUT /roles/editor ok: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodPut, "/roles/missing", "admin", `{"name":"X","expected_version":1}`); rec.Code != http.StatusNotFound {
		t.Fatalf("PUT /roles/missing: got %d want 404", rec.Code)
	}

	// Create a static role directly in store to verify ErrStaticRole -> 409.
	_, _ = store.CreateRole(context.Background(), policy.Role{Scope: t1, ID: "builtin", Name: "BuiltIn", IsStatic: true})
	if rec := doReq(http.MethodDelete, "/roles/builtin", "admin", nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), policy.ErrStaticRole.Error()) {
		t.Fatalf("DELETE static role: %d %s", rec.Code, rec.Body.String())
	}

	// PUT /permissions/grants decode error and 404 missing role.
	if rec := doReq(http.MethodPut, "/permissions/grants", "admin", `bad-json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT grants bad json: %d", rec.Code)
	}
	if rec := doReq(http.MethodPut, "/permissions/grants", "admin", `{"provider":"role","provider_key":"missing","permission":"books.read","decision":"allow"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("PUT grants missing role: %d", rec.Code)
	}

	// POST & DELETE /roles/{id}/assignments decode errors, missing role, denied, and success + DELETE /roles/{id} success.
	if rec := doReq(http.MethodPost, "/roles/editor/assignments", "admin", `bad`); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST assignments bad json: %d", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/roles/missing/assignments", "admin", `{"principal":{"kind":"user","id":"alice"}}`); rec.Code != http.StatusNotFound {
		t.Fatalf("POST assignments missing role: %d", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/roles/editor/assignments", "admin", `{"principal":{"kind":"user","id":"alice"}}`); rec.Code != http.StatusOK {
		t.Fatalf("POST assignments ok: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/roles/editor/assignments", "admin", `bad`); rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE assignments bad json: %d", rec.Code)
	}
	if rec := doReq(http.MethodDelete, "/roles/editor/assignments", "alice", `{"principal":{"kind":"user","id":"alice"}}`); rec.Code != http.StatusForbidden {
		t.Fatalf("DELETE assignments denied: %d", rec.Code)
	}
	if rec := doReq(http.MethodDelete, "/roles/editor/assignments", "admin", `{"principal":{"kind":"user","id":"alice"}}`); rec.Code != http.StatusOK {
		t.Fatalf("DELETE assignments ok: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/roles/editor", "admin", nil); rec.Code != http.StatusOK {
		t.Fatalf("DELETE /roles/editor ok: %d %s", rec.Code, rec.Body.String())
	}

	// GET /permissions/effective backend error -> 500.
	failMgr, _ := policy.NewManager(&failingEffectiveStore{MemoryGrantStore: store, err: errors.New("db down")}, reg, nil)
	failH, _ := policyhttp.NewHandler(policyhttp.Options{Manager: failMgr})
	req := httptest.NewRequest(http.MethodGet, "/permissions/effective", nil).WithContext(adminCtx)
	rec := httptest.NewRecorder()
	failH.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET effective backend error: got %d want 500", rec.Code)
	}
}
