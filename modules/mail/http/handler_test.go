package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	mailhttp "github.com/pangolin-framework/pangolin/modules/mail/http"
	"github.com/pangolin-framework/pangolin/platform/cache"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

func TestMailHTTPHandlerEndpointsAndSecurity(t *testing.T) {
	if _, err := mailhttp.NewHandler(mailhttp.Options{}); err == nil {
		t.Fatal("expected error for nil deps")
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))
	k, err := keyring.GenerateKey(keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	krStore, err := keyring.NewMemoryStore(k)
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, false)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := cache.NewMemory("mail-http-test", "0.12.0-dev", 1024)
	if err != nil {
		t.Fatal(err)
	}
	setSvc, err := settings.NewWithOptions(settings.NewMemoryProvider(nil), sc, nil, time.Minute,
		settings.WithDefinitions(mmail.SettingDefinitions()...),
		settings.WithEncryptor(enc, keyring.PurposeSettingsEncryption),
	)
	if err != nil {
		t.Fatal(err)
	}
	mm := pmail.NewMemoryMailer()
	svc, err := mmail.NewService(mmail.Config{
		Store:        mmail.NewMemoryStore(),
		Settings:     setSvc,
		StaticMailer: mm,
		Clock:        clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	h, err := mailhttp.NewHandler(mailhttp.Options{
		Service:    svc,
		Authorizer: allowAll{},
		ResolveContext: func(r *http.Request) (context.Context, error) {
			if r.Header.Get("X-Test-Anon") == "1" {
				return context.Background(), nil
			}
			return aCtx, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Missing scope -> 403.
	reqAnon := httptest.NewRequest(http.MethodGet, "/mail/settings", nil)
	reqAnon.Header.Set("X-Test-Anon", "1")
	recAnon := httptest.NewRecorder()
	h.ServeHTTP(recAnon, reqAnon)
	if recAnon.Code != http.StatusForbidden {
		t.Fatalf("anon code = %d, want 403", recAnon.Code)
	}

	// PUT /mail/settings with secret password -> redacted response.
	body, _ := json.Marshal(map[string]any{"host": "smtp.example.com", "password": "secret", "default_from_address": "ops@example.com"})
	reqPut := httptest.NewRequest(http.MethodPut, "/mail/settings", bytes.NewReader(body))
	recPut := httptest.NewRecorder()
	h.ServeHTTP(recPut, reqPut)
	if recPut.Code != http.StatusOK || strings.Contains(recPut.Body.String(), "secret") || !strings.Contains(recPut.Body.String(), `"has_password":true`) {
		t.Fatalf("PUT /mail/settings = %d %s", recPut.Code, recPut.Body.String())
	}

	// Unknown JSON field rejected -> 400.
	reqBad := httptest.NewRequest(http.MethodPut, "/mail/settings", strings.NewReader(`{"unknown":1}`))
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("unknown field code = %d, want 400", recBad.Code)
	}

	// POST /mail/test.
	reqTest := httptest.NewRequest(http.MethodPost, "/mail/test", strings.NewReader(`{"to":"u@example.com","subject":"Ping"}`))
	recTest := httptest.NewRecorder()
	h.ServeHTTP(recTest, reqTest)
	if recTest.Code != http.StatusOK {
		t.Fatalf("POST /mail/test = %d %s", recTest.Code, recTest.Body.String())
	}
	var created mmail.DeliveryRecord
	_ = json.Unmarshal(recTest.Body.Bytes(), &created)

	// GET /mail/deliveries and GET /mail/deliveries/{id}.
	recList := httptest.NewRecorder()
	h.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/mail/deliveries?limit=10", nil))
	if recList.Code != http.StatusOK || !strings.Contains(recList.Body.String(), created.ID) {
		t.Fatalf("GET /mail/deliveries = %d %s", recList.Code, recList.Body.String())
	}
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/mail/deliveries/"+created.ID, nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /mail/deliveries/{id} = %d %s", recGet.Code, recGet.Body.String())
	}
	rec404 := httptest.NewRecorder()
	h.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/mail/deliveries/missing", nil))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("missing delivery code = %d, want 404", rec404.Code)
	}
	// Cache-Control: no-store enforced.
	if cc := recGet.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected Cache-Control no-store, got %q", cc)
	}
}
