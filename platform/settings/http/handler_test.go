package http_test

import (
	"bytes"
	"context"
	"encoding/json"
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
