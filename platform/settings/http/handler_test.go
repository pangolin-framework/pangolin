package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingshttp "github.com/pangolin-framework/pangolin/platform/settings/http"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type denyAll struct{}

func (denyAll) Authorize(context.Context, string) error { return scope.ErrDenied }

type funcAuthorizer func(context.Context, string) error

func (f funcAuthorizer) Authorize(ctx context.Context, perm string) error { return f(ctx, perm) }

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom read") }
func (errReader) Close() error             { return nil }

type failingProvider struct {
	err error
}

func (f failingProvider) Read(context.Context, []settings.Layer, string) (settings.Snapshot, error) {
	return settings.Snapshot{}, f.err
}

func (f failingProvider) Put(context.Context, settings.Layer, string, json.RawMessage) (uint64, error) {
	return 0, f.err
}

type staticTenant struct{}

func (staticTenant) Kinds() []string { return []string{"tenant"} }
func (staticTenant) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (staticTenant) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestSettingsManagementHTTP(t *testing.T) {
	krStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatal(err)
	}
	cfgReader, _ := config.ParseJSON([]byte(`{"Settings":{"locked.key":"from-env"}}`))
	prov, _ := settings.WithLockedConfiguration(settings.NewMemoryProvider(nil), cfgReader, nil, "locked.key")
	c, _ := cache.NewMemory("app", "v", 32)
	svc, err := settings.NewWithOptions(prov, c, nil, time.Minute,
		settings.WithEncryptor(enc, ""),
		settings.WithDefinitions(
			settings.Definition{Key: "locked.key", Default: json.RawMessage(`"def"`), Inherit: true},
			settings.Definition{Key: "api.token", Default: json.RawMessage(`""`), Inherit: true, Encrypted: true},
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	h, err := settingshttp.NewHandler(settingshttp.Options{Service: svc, Authorizer: allowAll{}})
	if err != nil {
		t.Fatal(err)
	}

	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}, staticTenant{})
	ctx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	// Update encrypted key.
	req := httptest.NewRequest(http.MethodPut, "/settings/api.token", bytes.NewBufferString(`{"value":"s3cr3t"}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /settings/api.token = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}

	// GET /settings/api.token returns redacted value + full resolution chain.
	req = httptest.NewRequest(http.MethodGet, "/settings/api.token", nil).WithContext(ctx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings/api.token = %d", rec.Code)
	}
	var ins settings.Inspection
	if err := json.Unmarshal(rec.Body.Bytes(), &ins); err != nil {
		t.Fatal(err)
	}
	if string(ins.Effective) != `"[REDACTED]"` || !ins.Encrypted || len(ins.Chain) != 5 {
		t.Fatalf("unexpected inspection: %+v", ins)
	}

	// Updating locked key returns 423 Locked.
	req = httptest.NewRequest(http.MethodPut, "/settings/locked.key", bytes.NewBufferString(`{"value":"nope"}`)).WithContext(ctx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusLocked {
		t.Fatalf("PUT locked key = %d, want 423", rec.Code)
	}

	// POST /settings/reload succeeds.
	req = httptest.NewRequest(http.MethodPost, "/settings/reload", nil).WithContext(ctx)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /settings/reload = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSettingsManagementHTTPComprehensive(t *testing.T) {
	// NewHandler validation errors.
	if _, err := settingshttp.NewHandler(settingshttp.Options{}); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("NewHandler empty = %v, want ErrInvalid", err)
	}

	c, _ := cache.NewMemory("app", "v", 32)
	mem := settings.NewMemoryProvider(nil)
	var reloadedKeys []string
	svc, err := settings.NewWithOptions(mem, c, nil, time.Minute,
		settings.WithReloadListener(func(_ context.Context, ch settings.Change) {
			reloadedKeys = append(reloadedKeys, ch.Key)
		}),
		settings.WithDefinitions(
			settings.Definition{
				Key:     "theme",
				Default: json.RawMessage(`"light"`),
				Inherit: true,
			},
			settings.Definition{
				Key:     "protected.key",
				Default: json.RawMessage(`"init"`),
				Inherit: true,
				BeforeDelete: func(context.Context, settings.Layer, json.RawMessage) error {
					return settings.ErrDeleteProtected
				},
			},
			settings.Definition{
				Key:       "secret.noenc",
				Default:   json.RawMessage(`""`),
				Inherit:   true,
				Encrypted: true,
			},
			settings.Definition{
				Key:     "items",
				Default: json.RawMessage(`[]`),
				Inherit: true,
				ListItemKey: func(raw json.RawMessage) (string, error) {
					var m map[string]string
					if err := json.Unmarshal(raw, &m); err != nil {
						return "", err
					}
					return m["id"], nil
				},
				BeforeItemRemove: func(_ context.Context, _ settings.Layer, id string, _ json.RawMessage) error {
					if id == "keep" {
						return settings.ErrDeleteProtected
					}
					return nil
				},
			},
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settingshttp.NewHandler(settingshttp.Options{Service: svc}); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("NewHandler nil authorizer = %v, want ErrInvalid", err)
	}

	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}, staticTenant{})
	boundCtx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	// ResolveContext error and success + custom MaxBodyBytes.
	var resolveErr error
	var resolveOut context.Context
	h, err := settingshttp.NewHandler(settingshttp.Options{
		Service:      svc,
		Authorizer:   allowAll{},
		MaxBodyBytes: 64,
		ResolveContext: func(r *http.Request) (context.Context, error) {
			if resolveErr != nil {
				return nil, resolveErr
			}
			if resolveOut != nil {
				return resolveOut, nil
			}
			return r.Context(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// ResolveContext returning error -> 500 or mapped error.
	resolveErr = errors.New("resolver failed")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("ResolveContext internal err = %d, want 500", rec.Code)
	}
	resolveErr = nil

	// Missing scope in context -> 403 Forbidden.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing scope = %d, want 403", rec.Code)
	}

	// ResolveContext injecting valid bound context -> GET /settings returns 200.
	resolveOut = boundCtx
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Settings []settings.Inspection `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp.Settings) != 4 {
		t.Fatalf("GET /settings payload = (%+v, %v)", listResp, err)
	}

	// Unknown route -> 404.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/a/b/c", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown route = %d, want 404", rec.Code)
	}

	// GET /settings/{key} for unknown key -> 400 Bad Request.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/does.not.exist", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET unknown key = %d, want 400", rec.Code)
	}

	// PUT decode errors: read error, oversized body, empty body, bad JSON, unknown field, trailing tokens.
	badBodies := []struct {
		name string
		body io.Reader
	}{
		{"read-error", errReader{}},
		{"too-large", bytes.NewBuffer(bytes.Repeat([]byte("a"), 65))},
		{"empty", bytes.NewBufferString("   ")},
		{"bad-json", bytes.NewBufferString("{bad")},
		{"unknown-field", bytes.NewBufferString(`{"value":"dark","extra":1}`)},
		{"trailing-json", bytes.NewBufferString(`{"value":"dark"}{}`)},
	}
	for _, tc := range badBodies {
		req := httptest.NewRequest(http.MethodPut, "/settings/theme", tc.body)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT %s = %d, want 400", tc.name, rec.Code)
		}
	}

	// PUT with ?layer=global query parameter and body without layer.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings/theme?layer=global", bytes.NewBufferString(`{"value":"ocean"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT ?layer=global = %d body=%s", rec.Code, rec.Body.String())
	}

	// PUT with explicit layer in body.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings/theme", bytes.NewBufferString(`{"layer":"tenant","value":"dark"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT body layer=tenant = %d body=%s", rec.Code, rec.Body.String())
	}

	// PUT encrypted key without encryptor -> 503 Service Unavailable.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings/secret.noenc", bytes.NewBufferString(`{"value":"abc"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("PUT encrypted without encryptor = %d, want 503", rec.Code)
	}

	// PUT list items then attempt to remove protected item -> 409 Conflict.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings/items", bytes.NewBufferString(`{"value":[{"id":"keep"}]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT items = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings/items", bytes.NewBufferString(`{"value":[]}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("PUT remove protected item = %d, want 409", rec.Code)
	}

	// DELETE /settings/{key} success and protected conflict.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/settings/theme?layer=tenant", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE theme = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings/protected.key", bytes.NewBufferString(`{"value":"v1"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT protected.key = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/settings/protected.key", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("DELETE protected.key = %d, want 409", rec.Code)
	}

	// POST /settings/reload with keys, invalid JSON, and unknown key error.
	reloadedKeys = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/settings/reload", bytes.NewBufferString(`{"keys":["theme"]}`)))
	if rec.Code != http.StatusOK || len(reloadedKeys) != 1 || reloadedKeys[0] != "theme" {
		t.Fatalf("POST reload with keys = %d keys=%v", rec.Code, reloadedKeys)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/settings/reload", bytes.NewBufferString(`{"bad":1}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST reload bad json = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/settings/reload", bytes.NewBufferString(`{"keys":["unknown.key"]}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST reload unknown key = %d, want 400", rec.Code)
	}

	// Authorization denials on every route.
	deniedH, err := settingshttp.NewHandler(settingshttp.Options{
		Service:    svc,
		Authorizer: denyAll{},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/settings", ""},
		{http.MethodGet, "/settings/theme", ""},
		{http.MethodPut, "/settings/theme", `{"value":"dark"}`},
		{http.MethodDelete, "/settings/theme", ""},
		{http.MethodPost, "/settings/reload", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body)).WithContext(boundCtx)
		rec = httptest.NewRecorder()
		deniedH.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("denied %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// Failing provider error on ListInspections (GET /settings) -> 500.
	failSvc, err := settings.NewWithOptions(failingProvider{err: errors.New("db down")}, c, nil, time.Minute,
		settings.WithDefinitions(settings.Definition{Key: "theme", Default: json.RawMessage(`"light"`), Inherit: true}),
	)
	if err != nil {
		t.Fatal(err)
	}
	failH, err := settingshttp.NewHandler(settingshttp.Options{Service: failSvc, Authorizer: allowAll{}})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	failH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings", nil).WithContext(boundCtx))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET /settings provider err = %d, want 500", rec.Code)
	}

	// DisallowUserLayer setting rejects PUT/DELETE at layer=user with 400 and exposes disallow_user_layer on GET.
	noUserSvc, err := settings.NewWithOptions(settings.NewMemoryProvider(nil), c, nil, time.Minute,
		settings.WithDefinitions(settings.Definition{
			Key:               "policy.prefix",
			Default:           json.RawMessage(`"pgak_"`),
			Inherit:           true,
			DisallowUserLayer: true,
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	noUserH, err := settingshttp.NewHandler(settingshttp.Options{Service: noUserSvc, Authorizer: allowAll{}})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	noUserH.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/settings/policy.prefix?layer=user", bytes.NewBufferString(`{"value":"evil_"}`)).WithContext(boundCtx))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT DisallowUserLayer layer=user = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	noUserH.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/settings/policy.prefix?layer=user", nil).WithContext(boundCtx))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE DisallowUserLayer layer=user = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	noUserH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/policy.prefix", nil).WithContext(boundCtx))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET DisallowUserLayer = %d, want 200", rec.Code)
	}
	var ins settings.Inspection
	if err := json.Unmarshal(rec.Body.Bytes(), &ins); err != nil || !ins.DisallowUserLayer {
		t.Fatalf("GET DisallowUserLayer body = (%+v, %v)", ins, err)
	}
	for _, entry := range ins.Chain {
		if entry.Layer == settings.LayerUser {
			t.Fatalf("HTTP Inspect chain included LayerUser: %+v", ins.Chain)
		}
	}
}
