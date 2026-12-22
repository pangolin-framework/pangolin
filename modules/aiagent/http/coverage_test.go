package http_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	ahttp "github.com/pangolin-framework/pangolin/modules/aiagent/http"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type failGen struct{}

func (failGen) Generate(context.Context, ai.GenerateRequest) (ai.GenerateResponse, error) {
	return ai.GenerateResponse{}, errors.New("provider failed")
}

func TestResumeHandlerAndAdmitErrors(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	mem := aiagent.NewMemoryStore()
	runner, err := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator:     failGen{},
		Conversations: mem.ConversationStore(),
		Runs:          mem.RunStore(),
		Clock:         clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := ahttp.HandlerConfig{
		Runner:        runner,
		Permission:    "agent.run",
		Timeout:       2 * time.Second,
		MaxBodyBytes:  128,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			return resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		},
		Authorize: func(context.Context, string) error { return nil },
	}
	if _, err := ahttp.StreamHandler(ahttp.HandlerConfig{}); err == nil {
		t.Fatal("expected invalid config error")
	}
	if _, err := ahttp.ResumeHandler(ahttp.HandlerConfig{}); err == nil {
		t.Fatal("expected invalid config error")
	}
	sh, _ := ahttp.StreamHandler(cfg)
	rh, _ := ahttp.ResumeHandler(cfg)

	// Invalid bodies on StreamHandler and ResumeHandler.
	for _, tc := range []struct {
		h    http.Handler
		body string
		code int
	}{
		{sh, `{bad`, http.StatusBadRequest},
		{sh, `{"conversation_id":"","message":""}`, http.StatusUnprocessableEntity},
		{sh, `{"conversation_id":"c1","message":"` + strings.Repeat("x", 200) + `"}`, http.StatusRequestEntityTooLarge},
		{rh, `{bad`, http.StatusBadRequest},
		{rh, `{"run_id":"r1","approval_id":"a1"}`, http.StatusOK},
		{sh, `{"conversation_id":"c1","message":"boom"}`, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/sse", strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		tc.h.ServeHTTP(rec, req)
		if rec.Code != tc.code {
			t.Fatalf("body=%s expected %d got %d", tc.body, tc.code, rec.Code)
		}
	}
	// Admit failure stages.
	badAuth := cfg
	badAuth.Authenticate = func(context.Context, string) (context.Context, error) { return nil, errors.New("bad auth") }
	bh, _ := ahttp.ResumeHandler(badAuth)
	req := httptest.NewRequest(http.MethodPost, "/sse", strings.NewReader(`{"run_id":"r1","approval_id":"a1"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	bh.ServeHTTP(rec, req)
	if rec.Code < 400 {
		t.Fatalf("expected error status, got %d", rec.Code)
	}
	badTenant := cfg
	badTenant.ResolveTenant = func(context.Context, *http.Request) (context.Context, error) { return nil, scope.ErrDenied }
	th, _ := ahttp.ResumeHandler(badTenant)
	req = httptest.NewRequest(http.MethodPost, "/sse", strings.NewReader(`{"run_id":"r1","approval_id":"a1"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	th.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
	badScope := cfg
	badScope.ResolveScope = func(context.Context, *http.Request) (context.Context, error) { return nil, scope.ErrDenied }
	sch, _ := ahttp.ResumeHandler(badScope)
	req = httptest.NewRequest(http.MethodPost, "/sse", strings.NewReader(`{"run_id":"r1","approval_id":"a1"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	sch.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
	badPerm := cfg
	badPerm.Authorize = func(context.Context, string) error { return scope.ErrDenied }
	ph, _ := ahttp.ResumeHandler(badPerm)
	req = httptest.NewRequest(http.MethodPost, "/sse", strings.NewReader(`{"run_id":"r1","approval_id":"a1"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
	// Nil body on ResumeHandler.
	req = httptest.NewRequest(http.MethodPost, "/sse", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	rh.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 nil body, got %d", rec.Code)
	}
	// Non-flusher ResponseWriter.
	nf := &nonFlushWriter{header: http.Header{}}
	req = httptest.NewRequest(http.MethodPost, "/sse", strings.NewReader(`{"run_id":"r1","approval_id":"a1"}`))
	req.Header.Set("Authorization", "Bearer tok")
	rh.ServeHTTP(nf, req)
	if nf.code != http.StatusInternalServerError {
		t.Fatalf("expected 500 non-flusher, got %d", nf.code)
	}
}

type nonFlushWriter struct {
	header http.Header
	code   int
}

func (w *nonFlushWriter) Header() http.Header         { return w.header }
func (w *nonFlushWriter) WriteHeader(statusCode int)  { w.code = statusCode }
func (w *nonFlushWriter) Write(b []byte) (int, error) { return len(b), nil }
