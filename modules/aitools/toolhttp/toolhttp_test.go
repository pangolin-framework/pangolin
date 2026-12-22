package toolhttp_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/toolhttp"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	web "github.com/pangolin-framework/pangolin/transport/http"
)

type testUOWScope struct{ opts uow.EffectiveOptions }

func (s testUOWScope) ID() string                                          { return "uow-1" }
func (s testUOWScope) Options() uow.EffectiveOptions                       { return s.opts }
func (s testUOWScope) SaveChanges(context.Context) error                   { return nil }
func (s testUOWScope) SetRollbackOnly(error) error                         { return nil }
func (s testUOWScope) OnCompleted(func(context.Context, uow.Completion) error) error { return nil }
func (s testUOWScope) OnFailed(func(context.Context, uow.Completion) error) error    { return nil }
func (s testUOWScope) OnDisposed(func(context.Context, uow.Completion) error) error  { return nil }

type testUOWMgr struct {
	key    struct{}
	opens  atomic.Int32
}

func (m *testUOWMgr) Within(ctx context.Context, opts uow.Options, fn func(context.Context) error) error {
	m.opens.Add(1)
	next := context.WithValue(ctx, m.key, testUOWScope{opts: uow.EffectiveOptions{Mode: opts.Mode, Transactional: opts.Mode == uow.ReadWrite}})
	return fn(next)
}

func (m *testUOWMgr) Current(ctx context.Context) (uow.Scope, bool) {
	sc, ok := ctx.Value(m.key).(uow.Scope)
	return sc, ok
}

type authzAllow struct{ perm string }

func (a authzAllow) Authorize(_ context.Context, p string) error {
	if a.perm == "*" || a.perm == p {
		return nil
	}
	return scope.ErrDenied
}

type searchReq struct {
	Keyword string `json:"keyword" jsonschema:"required,minLength=1"`
}

func (r searchReq) Validate() error {
	if strings.TrimSpace(r.Keyword) == "" {
		return errors.New("blank keyword")
	}
	return nil
}

type searchRes struct {
	Echo string `json:"echo"`
}

func TestSingleDefinitionProjectsToHTTPAndExecutor(t *testing.T) {
	uowMgr := &testUOWMgr{}
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, "t1", true
	})
	ep, err := web.NewEndpoints(web.EndpointConfig{
		Timeout:       2 * time.Second,
		MaxBodyBytes:  4096,
		Manager:       uowMgr,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			return resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		},
		Authorize: func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewEndpoints: %v", err)
	}

	qDef := aitools.QueryDef[searchReq, searchRes]{
		Name:          "item.search",
		Version:       "1.0.0",
		Description:   "Search",
		Permission:    "item.read",
		ExecutionMode: aitools.ExecutionManaged,
		RiskLevel:     aitools.RiskReadOnly,
		Exposure:      aitools.ExposeAgent,
		Handler:       func(_ context.Context, in searchReq) (searchRes, error) { return searchRes{Echo: in.Keyword}, nil },
	}
	cDef := aitools.CommandDef[searchReq, searchRes]{
		Name:          "item.echo",
		Version:       "1.0.0",
		Description:   "Echo command",
		Permission:    "item.write",
		ExecutionMode: aitools.ExecutionManaged,
		RiskLevel:     aitools.RiskLowWrite,
		AllowAutoApprove: true,
		Exposure:      aitools.ExposeAgent,
		ResourcePolicy: func(_ context.Context, in searchReq) error {
			if in.Keyword == "forbidden" {
				return scope.ErrDenied
			}
			return nil
		},
		Handler: func(_ context.Context, in searchReq) (searchRes, error) { return searchRes{Echo: in.Keyword}, nil },
	}

	qh, err := toolhttp.QueryHandler(ep, qDef, func(_ context.Context, in web.QueryInput) (searchReq, error) {
		return searchReq{Keyword: in.Request.URL.Query().Get("keyword")}, nil
	})
	if err != nil {
		t.Fatalf("QueryHandler: %v", err)
	}
	ch, err := toolhttp.CommandHandler(ep, cDef)
	if err != nil {
		t.Fatalf("CommandHandler: %v", err)
	}

	// Query succeeds without body and rejects non-empty body.
	req := httptest.NewRequest(http.MethodGet, "/items?keyword=hi", nil)
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	qh.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"echo":"hi"`) {
		t.Fatalf("unexpected query response: %d %s", rec.Code, rec.Body.String())
	}

	badQ := httptest.NewRequest(http.MethodGet, "/items?keyword=hi", strings.NewReader(`{"x":1}`))
	badQ.Header.Set("Authorization", "Bearer tok")
	badQRec := httptest.NewRecorder()
	qh.ServeHTTP(badQRec, badQ)
	if badQRec.Code != http.StatusBadRequest {
		t.Fatalf("query with body must fail 400, got %d", badQRec.Code)
	}

	// Command resource policy enforced via HTTP projection.
	badC := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"keyword":"forbidden"}`))
	badC.Header.Set("Authorization", "Bearer tok")
	badCRec := httptest.NewRecorder()
	ch.ServeHTTP(badCRec, badC)
	if badCRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 from ResourcePolicy, got %d", badCRec.Code)
	}

	// Same query definition executes directly through aitools.Executor.
	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, qDef); err != nil {
		t.Fatalf("RegisterQuery: %v", err)
	}
	cat, err := reg.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	runner, _ := application.NewRunner(uowMgr, authzAllow{perm: "*"}, nil)
	exec, _ := aitools.NewExecutor(aitools.ExecutorConfig{Catalog: cat, Runner: runner, Manager: uowMgr, Authorizer: authzAllow{perm: "*"}})
	ctx, _ := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	res, err := exec.Execute(ctx, aitools.CallRequest{ToolName: "item.search", Args: []byte(`{"keyword":"hi"}`), Surface: aitools.ExposeAgent})
	if err != nil || string(res.Output) != `{"echo":"hi"}` {
		t.Fatalf("executor query mismatch: %+v err=%v", res, err)
	}

	// Self-managed command opens zero outer UOW.
	beforeOpens := uowMgr.opens.Load()
	selfCfg := toolhttp.SelfManagedConfig{
		Timeout:       2 * time.Second,
		MaxBodyBytes:  4096,
		Authenticate:  func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil },
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			return resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		},
		Authorize: func(context.Context, string) error { return nil },
	}
	selfCmd := cDef
	selfCmd.ExecutionMode = aitools.ExecutionSelfManaged
	if _, err := toolhttp.CommandHandler(ep, selfCmd); !errors.Is(err, aitools.ErrInvalid) {
		t.Fatalf("expected ErrInvalid when passing SelfManaged to CommandHandler, got %v", err)
	}
	sch, err := toolhttp.SelfManagedCommandHandler(selfCfg, selfCmd)
	if err != nil {
		t.Fatalf("SelfManagedCommandHandler: %v", err)
	}
	sr := httptest.NewRequest(http.MethodPost, "/self", strings.NewReader(`{"keyword":"direct"}`))
	sr.Header.Set("Authorization", "Bearer tok")
	srec := httptest.NewRecorder()
	sch.ServeHTTP(srec, sr)
	if srec.Code != http.StatusOK || uowMgr.opens.Load() != beforeOpens {
		t.Fatalf("self-managed failed or opened outer UOW: code=%d opens %d->%d", srec.Code, beforeOpens, uowMgr.opens.Load())
	}
}
