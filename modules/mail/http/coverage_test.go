package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	mailhttp "github.com/pangolin-framework/pangolin/modules/mail/http"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type denyAll struct{}

func (denyAll) Authorize(context.Context, string) error { return scope.ErrDenied }

func TestMailHTTPHandlerErrorMappingsAndUOW(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	// Unconfigured transport -> 503 (using settings with default_from_address so Validate passes).
	setSvc503 := makeTestSettings(t)
	noTransportSvc, _ := mmail.NewService(mmail.Config{Store: mmail.NewMemoryStore(), Settings: setSvc503, Clock: clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))})
	from503 := "ops@example.com"
	_, _ = noTransportSvc.UpdateSettings(aCtx, allowAll{}, mmail.UpdateSettingsInput{DefaultFromAddress: &from503})
	h503, _ := mailhttp.NewHandler(mailhttp.Options{
		Service: noTransportSvc, Authorizer: allowAll{}, UOW: mgr, BasePath: "/custom-mail",
		MaxBodyBytes: 64,
		ResolveContext: func(r *http.Request) (context.Context, error) {
			if r.Header.Get("X-Fail-Auth") == "1" {
				return nil, scope.ErrDenied
			}
			return aCtx, nil
		},
	})

	reqAuthErr := httptest.NewRequest(http.MethodGet, "/custom-mail/settings", nil)
	reqAuthErr.Header.Set("X-Fail-Auth", "1")
	rec := httptest.NewRecorder()
	h503.ServeHTTP(rec, reqAuthErr)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("auth err=%d", rec.Code)
	}

	// Oversized body -> 413.
	rec = httptest.NewRecorder()
	h503.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/custom-mail/test", strings.NewReader(`{"to":"a@b.com","text_body":"`+strings.Repeat("x", 100)+`"}`)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized=%d", rec.Code)
	}
	// Empty body -> 400.
	rec = httptest.NewRecorder()
	h503.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/custom-mail/test", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty body=%d", rec.Code)
	}
	// Unconfigured transport -> 503 (using larger handler).
	hBig, _ := mailhttp.NewHandler(mailhttp.Options{
		Service: noTransportSvc, Authorizer: allowAll{}, UOW: mgr,
		ResolveContext: func(*http.Request) (context.Context, error) { return aCtx, nil },
	})
	rec = httptest.NewRecorder()
	hBig.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mail/test", strings.NewReader(`{"to":"a@b.com"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no transport=%d %s", rec.Code, rec.Body.String())
	}
	// Bad query params -> 400.
	for _, p := range []string{"/mail/deliveries?limit=abc", "/mail/deliveries?offset=xyz"} {
		rec = httptest.NewRecorder()
		hBig.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s=%d", p, rec.Code)
		}
	}
	// Valid GET settings & GET deliveries with offset.
	rec = httptest.NewRecorder()
	hBig.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mail/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("settings=%d", rec.Code)
	}
	rec = httptest.NewRecorder()
	hBig.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mail/deliveries?limit=5&offset=0", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("deliveries=%d", rec.Code)
	}
	// Denied authorizer -> 403.
	hDeny, _ := mailhttp.NewHandler(mailhttp.Options{
		Service: noTransportSvc, Authorizer: denyAll{},
		ResolveContext: func(*http.Request) (context.Context, error) { return aCtx, nil },
	})
	rec = httptest.NewRecorder()
	hDeny.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mail/settings", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("deny=%d", rec.Code)
	}
	// Send failure -> 502.
	failSvc, _ := mmail.NewService(mmail.Config{Store: mmail.NewMemoryStore(), Settings: setSvc503, StaticMailer: badMailer{}, Clock: clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))})
	h502, _ := mailhttp.NewHandler(mailhttp.Options{
		Service: failSvc, Authorizer: policy.Authorizer(allowAll{}),
		ResolveContext: func(*http.Request) (context.Context, error) { return aCtx, nil },
	})
	rec = httptest.NewRecorder()
	h502.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mail/test", strings.NewReader(`{"to":"a@b.com"}`)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("send failed=%d %s", rec.Code, rec.Body.String())
	}
	// Error status mappings: ErrTooLarge -> 413, ErrConflict -> 409, ErrHeaderInjection -> 400.
	for _, tc := range []struct {
		err  error
		want int
	}{
		{pmail.ErrTooLarge, http.StatusRequestEntityTooLarge},
		{mmail.ErrConflict, http.StatusConflict},
		{pmail.ErrHeaderInjection, http.StatusBadRequest},
	} {
		esvc, _ := mmail.NewService(mmail.Config{Store: mmail.NewMemoryStore(), Settings: setSvc503, StaticMailer: errMailer{err: tc.err}, Clock: clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))})
		eh, _ := mailhttp.NewHandler(mailhttp.Options{Service: esvc, Authorizer: allowAll{}, ResolveContext: func(*http.Request) (context.Context, error) { return aCtx, nil }})
		rec = httptest.NewRecorder()
		eh.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mail/test", strings.NewReader(`{"to":"a@b.com"}`)))
		if rec.Code != tc.want {
			t.Fatalf("err %v: got %d, want %d", tc.err, rec.Code, tc.want)
		}
	}
	// Malformed trailing JSON token -> 400.
	rec = httptest.NewRecorder()
	hBig.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mail/test", strings.NewReader(`{"to":"a@b.com"}{"extra":1}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing json=%d", rec.Code)
	}
}

type badMailer struct{}

func (badMailer) Send(context.Context, pmail.Message) error { return pmail.ErrSendFailed }

type errMailer struct{ err error }

func (e errMailer) Send(context.Context, pmail.Message) error { return e.err }

func makeTestSettings(t *testing.T) *settings.Service {
	t.Helper()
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
	sc, err := cache.NewMemory("mail-http-cov", "0.12.0-dev", 1024)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := settings.NewWithOptions(settings.NewMemoryProvider(nil), sc, nil, time.Minute,
		settings.WithDefinitions(mmail.SettingDefinitions()...),
		settings.WithEncryptor(enc, keyring.PurposeSettingsEncryption),
	)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}
