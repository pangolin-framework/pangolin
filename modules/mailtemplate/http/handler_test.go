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
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

func TestMailTemplateHTTPHandlerEndpoints(t *testing.T) {
	if _, err := mthttp.NewHandler(mthttp.Options{}); err == nil {
		t.Fatal("expected error for nil deps")
	}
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
	reg, err := pmt.NewRegistry(pmt.Definition{
		Name:           "welcome",
		DisplayName:    "Welcome",
		Layout:         pmt.StandardLayoutName,
		DefaultSubject: "Welcome {{.Name}}",
		DefaultHTML:    "<p>Hi {{.Name}}</p>",
		DefaultText:    "Hi {{.Name}}",
		SampleData:     map[string]any{"Name": "Alice"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mailer := pmail.NewMemoryMailer()
	svc, err := mmt.NewService(mmt.Config{
		Registry:    reg,
		Store:       mmt.NewMemoryStore(),
		Sender:      mailer,
		DefaultFrom: "noreply@example.com",
		Clock:       clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)),
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	h, err := mthttp.NewHandler(mthttp.Options{
		Service:    svc,
		Authorizer: allowAll{},
		UOW:        mgr,
		ResolveContext: func(*http.Request) (context.Context, error) {
			return aCtx, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// List templates & layouts & get detail.
	for _, path := range []string{"/mail-templates", "/mail-templates/layouts", "/mail-templates/welcome?locale=en"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}

	// PUT template override.
	recPut := httptest.NewRecorder()
	h.ServeHTTP(recPut, httptest.NewRequest(http.MethodPut, "/mail-templates/welcome/overrides/en",
		strings.NewReader(`{"subject":"Hi {{.Name}}!","html_body":"<p>Custom {{.Name}}</p>","text_body":"Custom {{.Name}}"}`)))
	if recPut.Code != http.StatusOK {
		t.Fatalf("PUT override = %d %s", recPut.Code, recPut.Body.String())
	}

	// Unsafe directive returns 400.
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, httptest.NewRequest(http.MethodPut, "/mail-templates/welcome/overrides/en",
		strings.NewReader(`{"subject":"Bad","html_body":"{{template \"x\"}}"}`)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("unsafe PUT = %d %s", recBad.Code, recBad.Body.String())
	}

	// PUT layout override.
	recLay := httptest.NewRecorder()
	h.ServeHTTP(recLay, httptest.NewRequest(http.MethodPut, "/mail-templates/layouts/standard.layout/overrides/en",
		strings.NewReader(`{"html_body":"<div>{{.Content}}</div>","text_body":"{{.Content}}"}`)))
	if recLay.Code != http.StatusOK {
		t.Fatalf("PUT layout override = %d %s", recLay.Code, recLay.Body.String())
	}

	// POST preview & test-send.
	recPrev := httptest.NewRecorder()
	h.ServeHTTP(recPrev, httptest.NewRequest(http.MethodPost, "/mail-templates/welcome/preview",
		strings.NewReader(`{"locale":"en","data":{"Name":"Bob"}}`)))
	if recPrev.Code != http.StatusOK || !strings.Contains(recPrev.Body.String(), "Custom Bob") {
		t.Fatalf("POST preview = %d %s", recPrev.Code, recPrev.Body.String())
	}
	recSend := httptest.NewRecorder()
	h.ServeHTTP(recSend, httptest.NewRequest(http.MethodPost, "/mail-templates/welcome/test-send",
		strings.NewReader(`{"to":"qa@example.com","locale":"en"}`)))
	if recSend.Code != http.StatusOK || len(mailer.Sent()) != 1 {
		t.Fatalf("POST test-send = %d %s sent=%d", recSend.Code, recSend.Body.String(), len(mailer.Sent()))
	}

	// DELETE template & layout overrides.
	recDel := httptest.NewRecorder()
	h.ServeHTTP(recDel, httptest.NewRequest(http.MethodDelete, "/mail-templates/welcome/overrides/en", nil))
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("DELETE override = %d", recDel.Code)
	}
	recDelLay := httptest.NewRecorder()
	h.ServeHTTP(recDelLay, httptest.NewRequest(http.MethodDelete, "/mail-templates/layouts/standard.layout/overrides/en", nil))
	if recDelLay.Code != http.StatusNoContent {
		t.Fatalf("DELETE layout override = %d", recDelLay.Code)
	}
}
