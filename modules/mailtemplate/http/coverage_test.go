package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	mthttp "github.com/pangolin-framework/pangolin/modules/mailtemplate/http"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type denyAll struct{}

func (denyAll) Authorize(context.Context, string) error { return scope.ErrDenied }

func TestMailTemplateHTTPHandlerErrorBranches(t *testing.T) {
	reg, _ := pmt.NewRegistry(pmt.Definition{Name: "w", Layout: pmt.StandardLayoutName, DefaultSubject: "S", DefaultText: "T"})
	svc, _ := mmt.NewService(mmt.Config{Registry: reg, Store: mmt.NewMemoryStore(), Clock: clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	h, _ := mthttp.NewHandler(mthttp.Options{
		Service: svc, Authorizer: allowAll{}, MaxBodyBytes: 128,
		ResolveContext: func(r *http.Request) (context.Context, error) {
			switch r.Header.Get("X-Mode") {
			case "autherr":
				return nil, scope.ErrDenied
			case "anon":
				return context.Background(), nil
			default:
				return aCtx, nil
			}
		},
	})
	// Auth failure -> 401; missing scope -> 403.
	req := httptest.NewRequest(http.MethodGet, "/mail-templates", nil)
	req.Header.Set("X-Mode", "autherr")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("autherr=%d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/mail-templates", nil)
	req.Header.Set("X-Mode", "anon")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("anon=%d", rec.Code)
	}
	// Query param errors -> 400.
	for _, p := range []string{"/mail-templates?has_override=nope", "/mail-templates?limit=x", "/mail-templates?offset=x"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s=%d", p, rec.Code)
		}
	}
	// Empty / oversized / malformed JSON -> 400 / 413 / 400.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mail-templates/w/preview", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty=%d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mail-templates/w/preview", strings.NewReader(`{"subject":"`+strings.Repeat("a", 200)+`"}`)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized=%d", rec.Code)
	}
	// 404 unknown template, 503 missing sender.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mail-templates/missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("404=%d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mail-templates/w/test-send", strings.NewReader(`{"to":"a@b.com"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("503=%d", rec.Code)
	}
	// 403 denied authorizer, 502 sender failure.
	hDeny, _ := mthttp.NewHandler(mthttp.Options{
		Service: svc, Authorizer: denyAll{},
		ResolveContext: func(*http.Request) (context.Context, error) { return aCtx, nil },
	})
	rec = httptest.NewRecorder()
	hDeny.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mail-templates", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("deny=%d", rec.Code)
	}
	failSvc, _ := mmt.NewService(mmt.Config{Registry: reg, Sender: badSender{}, DefaultFrom: "a@example.com", Clock: clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))})
	h502, _ := mthttp.NewHandler(mthttp.Options{
		Service: failSvc, Authorizer: allowAll{},
		ResolveContext: func(*http.Request) (context.Context, error) { return aCtx, nil },
	})
	rec = httptest.NewRecorder()
	h502.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mail-templates/w/test-send", strings.NewReader(`{"to":"a@b.com"}`)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("502=%d", rec.Code)
	}
}

type badSender struct{}

func (badSender) Send(context.Context, pmail.Message) error { return pmail.ErrSendFailed }
