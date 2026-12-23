package toolhttp_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/toolhttp"
	"github.com/pangolin-framework/pangolin/security/scope"
	web "github.com/pangolin-framework/pangolin/transport/http"
)

func TestSelfManagedHandlersAndValidationErrors(t *testing.T) {
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	var rejected int
	cfg := toolhttp.SelfManagedConfig{
		Timeout:       2 * time.Second,
		MaxBodyBytes:  64,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			return resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		},
		Authorize: func(context.Context, string) error { return nil },
		Rejected:  func(context.Context, error) { rejected++ },
	}
	qDef := aitools.QueryDef[searchReq, searchRes]{
		Name:          "self.q",
		Version:       "1.0.0",
		Description:   "Self query",
		Permission:    "item.read",
		ExecutionMode: aitools.ExecutionSelfManaged,
		Exposure:      aitools.ExposeAgent,
		EntryCheck:    func(context.Context) error { return nil },
		ResourcePolicy: func(_ context.Context, in searchReq) error {
			if in.Keyword == "deny" {
				return scope.ErrDenied
			}
			return nil
		},
		Handler: func(_ context.Context, in searchReq) (searchRes, error) {
			if in.Keyword == "boom" {
				return searchRes{}, errors.New("boom")
			}
			return searchRes{Echo: in.Keyword}, nil
		},
	}
	qh, err := toolhttp.SelfManagedQueryHandler(cfg, qDef, func(_ context.Context, in web.QueryInput) (searchReq, error) {
		if in.Request.URL.Query().Get("baddecode") == "1" {
			return searchReq{}, web.NewProblemError(http.StatusBadRequest, "BAD", errors.New("bad"))
		}
		return searchReq{Keyword: in.Request.URL.Query().Get("keyword")}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Wrong execution mode rejected.
	badQ := qDef
	badQ.ExecutionMode = aitools.ExecutionManaged
	if _, err := toolhttp.SelfManagedQueryHandler(cfg, badQ, func(context.Context, web.QueryInput) (searchReq, error) { return searchReq{}, nil }); err == nil {
		t.Fatal("expected mode mismatch")
	}
	// Unauthenticated.
	rec := httptest.NewRecorder()
	qh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/q?keyword=ok", nil))
	if rec.Code != http.StatusUnauthorized || rejected == 0 {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	// Non-empty query body rejected.
	req := httptest.NewRequest(http.MethodGet, "/q?keyword=ok", strings.NewReader("x"))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	qh.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on body, got %d", rec.Code)
	}
	// Validation error (blank keyword).
	req = httptest.NewRequest(http.MethodGet, "/q?keyword=", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	qh.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}
	// Decode error.
	req = httptest.NewRequest(http.MethodGet, "/q?baddecode=1", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	qh.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 decode err, got %d", rec.Code)
	}
	// ResourcePolicy denied.
	req = httptest.NewRequest(http.MethodGet, "/q?keyword=deny", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	qh.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
	// Handler error.
	req = httptest.NewRequest(http.MethodGet, "/q?keyword=boom", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	qh.ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatalf("expected >=400, got %d", rec.Code)
	}
	// Happy query.
	req = httptest.NewRequest(http.MethodGet, "/q?keyword=ok", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	qh.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"echo":"ok"`) {
		t.Fatalf("expected 200 ok, got %d %s", rec.Code, rec.Body.String())
	}

	// SelfManagedCommandHandler paths.
	cDef := aitools.CommandDef[searchReq, searchRes]{
		Name:          "self.c",
		Version:       "1.0.0",
		Description:   "Self cmd",
		Permission:    "item.write",
		ExecutionMode: aitools.ExecutionSelfManaged,
		Exposure:      aitools.ExposeAgent,
		ResourcePolicy: func(_ context.Context, in searchReq) error {
			if in.Keyword == "deny" {
				return scope.ErrDenied
			}
			return nil
		},
		Handler: func(_ context.Context, in searchReq) (searchRes, error) {
			if in.Keyword == "boom" {
				return searchRes{}, errors.New("boom")
			}
			return searchRes{Echo: in.Keyword}, nil
		},
	}
	ch, err := toolhttp.SelfManagedCommandHandler(cfg, cDef)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"keyword":"ok"}`, http.StatusOK},
		{`{"keyword":""}`, http.StatusUnprocessableEntity},
		{`{"keyword":"deny"}`, http.StatusForbidden},
		{`{"keyword":"boom"}`, http.StatusInternalServerError},
		{`{bad`, http.StatusBadRequest},
		{`{"keyword":"` + strings.Repeat("a", 80) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		req := httptest.NewRequest(http.MethodPost, "/c", strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		ch.ServeHTTP(rec, req)
		if rec.Code != tc.code {
			t.Fatalf("body=%s expected %d got %d (%s)", tc.body, tc.code, rec.Code, rec.Body.String())
		}
	}
	// Invalid nil config / nil body.
	req = httptest.NewRequest(http.MethodPost, "/c", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	ch.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 nil body, got %d", rec.Code)
	}
	badC := cDef
	badC.ExecutionMode = aitools.ExecutionManaged
	if _, err := toolhttp.SelfManagedCommandHandler(cfg, badC); err == nil {
		t.Fatal("expected mode mismatch")
	}
	if _, err := toolhttp.QueryHandler(nil, qDef, nil); err == nil {
		t.Fatal("expected error for nil ep")
	}
	if _, err := toolhttp.CommandHandler(nil, cDef); err == nil {
		t.Fatal("expected error for nil ep")
	}
	// Admit failure stages on SelfManagedConfig: tenant, scope, authz, entry, AuthenticateCredential.
	badTenant := cfg
	badTenant.ResolveTenant = func(context.Context, *http.Request) (context.Context, error) { return nil, scope.ErrDenied }
	th, _ := toolhttp.SelfManagedCommandHandler(badTenant, cDef)
	r := httptest.NewRequest(http.MethodPost, "/c", strings.NewReader(`{"keyword":"ok"}`))
	r.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	th.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 tenant, got %d", w.Code)
	}
	badScope := cfg
	badScope.ResolveScope = func(context.Context, *http.Request) (context.Context, error) { return nil, scope.ErrDenied }
	sh, _ := toolhttp.SelfManagedCommandHandler(badScope, cDef)
	r = httptest.NewRequest(http.MethodPost, "/c", strings.NewReader(`{"keyword":"ok"}`))
	r.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	sh.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 scope, got %d", w.Code)
	}
	badAuthz := cfg
	badAuthz.Authorize = func(context.Context, string) error { return scope.ErrDenied }
	ah, _ := toolhttp.SelfManagedCommandHandler(badAuthz, cDef)
	r = httptest.NewRequest(http.MethodPost, "/c", strings.NewReader(`{"keyword":"ok"}`))
	r.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	ah.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 authz, got %d", w.Code)
	}
	badEntryDef := cDef
	badEntryDef.EntryCheck = func(context.Context) error { return scope.ErrDenied }
	eh, _ := toolhttp.SelfManagedCommandHandler(cfg, badEntryDef)
	r = httptest.NewRequest(http.MethodPost, "/c", strings.NewReader(`{"keyword":"ok"}`))
	r.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	eh.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 entry, got %d", w.Code)
	}
	badAuth := cfg
	badAuth.Authenticate = func(context.Context, string) (context.Context, error) { return nil, errors.New("bad") }
	bh, _ := toolhttp.SelfManagedCommandHandler(badAuth, cDef)
	r = httptest.NewRequest(http.MethodPost, "/c", strings.NewReader(`{"keyword":"ok"}`))
	r.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	bh.ServeHTTP(w, r)
	if w.Code < 400 {
		t.Fatalf("expected error auth, got %d", w.Code)
	}
	// Managed QueryHandler & CommandHandler validation rejections.
	resolver = scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	ep, err := web.NewEndpoints(web.EndpointConfig{
		Timeout:       2 * time.Second,
		MaxBodyBytes:  4096,
		Manager:       &testUOWMgr{},
		Authenticate:  func(c context.Context, _ string) (context.Context, error) { return c, nil },
		ResolveTenant: func(c context.Context, _ *http.Request) (context.Context, error) { return c, nil },
		ResolveScope: func(c context.Context, _ *http.Request) (context.Context, error) {
			return resolver.Bind(c, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		},
		Authorize: func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	mqDef := qDef
	mqDef.ExecutionMode = aitools.ExecutionManaged
	mqh, err := toolhttp.QueryHandler(ep, mqDef, func(_ context.Context, in web.QueryInput) (searchReq, error) {
		return searchReq{Keyword: in.Request.URL.Query().Get("keyword")}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest(http.MethodGet, "/mq?keyword=", nil)
	r.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	mqh.ServeHTTP(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 managed query validate, got %d", w.Code)
	}
	mcDef := cDef
	mcDef.ExecutionMode = aitools.ExecutionManaged
	mch, err := toolhttp.CommandHandler(ep, mcDef)
	if err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest(http.MethodPost, "/mc", strings.NewReader(`{"keyword":""}`))
	r.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	mch.ServeHTTP(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 managed command validate, got %d", w.Code)
	}
	if _, err := toolhttp.QueryHandler(ep, qDef, func(context.Context, web.QueryInput) (searchReq, error) { return searchReq{}, nil }); err == nil {
		t.Fatal("expected mode mismatch on QueryHandler")
	}
	if _, err := toolhttp.CommandHandler(ep, cDef); err == nil {
		t.Fatal("expected mode mismatch on CommandHandler")
	}
	// Pointer-receiver Validate + ResourcePolicy denial on managed CommandHandler + unvalidated struct.
	type plainIn struct {
		V string `json:"v"`
	}
	plainQ := aitools.QueryDef[plainIn, searchRes]{
		Name: "plain.q", Version: "1.0.0", Description: "Plain", Permission: "item.read",
		ExecutionMode: aitools.ExecutionSelfManaged, Exposure: aitools.ExposeAgent,
		Handler: func(_ context.Context, in plainIn) (searchRes, error) { return searchRes{Echo: in.V}, nil },
	}
	pqh, err := toolhttp.SelfManagedQueryHandler(cfg, plainQ, func(_ context.Context, _ web.QueryInput) (plainIn, error) {
		return plainIn{V: "ok"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest(http.MethodGet, "/pq", nil)
	r.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	pqh.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 plain query, got %d", w.Code)
	}
	r = httptest.NewRequest(http.MethodPost, "/mc", strings.NewReader(`{"keyword":"deny"}`))
	r.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	mch.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 managed command policy, got %d", w.Code)
	}
	if _, err := toolhttp.SelfManagedCommandHandler(toolhttp.SelfManagedConfig{}, cDef); err == nil {
		t.Fatal("expected invalid self-managed cfg")
	}
	if _, err := toolhttp.SelfManagedQueryHandler(toolhttp.SelfManagedConfig{}, qDef, nil); err == nil {
		t.Fatal("expected invalid self-managed query cfg")
	}
}
