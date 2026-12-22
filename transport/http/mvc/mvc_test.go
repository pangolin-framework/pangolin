package mvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
	"github.com/pangolin-framework/pangolin/transport/http/mvc"
)

type stubTx struct{}

func (stubTx) Begin(c context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return c, stubTx{}, nil
}
func (stubTx) Commit(context.Context) error   { return nil }
func (stubTx) Rollback(context.Context) error { return nil }

type stubScope struct {
	di.Scope
	val any
}

func (s stubScope) Resolve(context.Context, di.Token) (any, error) { return s.val, nil }
func (s stubScope) Close(context.Context) error                    { return nil }

type demoController struct{ prefix string }

func (c *demoController) Index(v string) string { return c.prefix + ":" + v }

type saveReq struct {
	Name string `json:"name"`
}

func newTestEndpoints(t *testing.T) *pghttp.Endpoints {
	t.Helper()
	mgr, err := uow.NewManager(stubTx{}, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	sr := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "u1", Kind: "user"}, "t1", true
	})
	ep, err := pghttp.NewEndpoints(pghttp.EndpointConfig{
		Timeout:      time.Second,
		MaxBodyBytes: 256,
		Manager:      mgr,
		Authenticate: func(ctx context.Context, tok string) (context.Context, error) {
			return ctx, nil
		},
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			return sr.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		},
		Authorize: func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return ep
}

func TestMVCBuildersAndMountOntoApplication(t *testing.T) {
	ep := newTestEndpoints(t)
	render := func(_ context.Context, s string) ([]byte, error) {
		return []byte("<p>" + s + "</p>"), nil
	}

	qh, err := mvc.Query(ep, func(_ context.Context, _ pghttp.QueryInput) (string, error) {
		return "home", nil
	}, render, pghttp.WithPermission("home.read"))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := mvc.Command(ep, func(_ context.Context, in pghttp.Input[saveReq]) (string, error) {
		return in.Body.Name, nil
	}, render, pghttp.WithPermission("home.write"))
	if err != nil {
		t.Fatal(err)
	}
	sqh, err := mvc.ScopedQuery(ep, func(context.Context) (di.Scope, error) {
		return stubScope{val: &demoController{prefix: "ctrl"}}, nil
	}, func(_ context.Context, ctrl *demoController, in pghttp.QueryInput) (string, error) {
		return ctrl.Index(in.Request.URL.Query().Get("v")), nil
	}, render, pghttp.WithPermission("home.read"))
	if err != nil {
		t.Fatal(err)
	}
	sch, err := mvc.ScopedCommand(ep, func(context.Context) (di.Scope, error) {
		return stubScope{val: &demoController{prefix: "cmd"}}, nil
	}, func(_ context.Context, ctrl *demoController, in pghttp.Input[saveReq]) (string, error) {
		return ctrl.Index(in.Body.Name), nil
	}, render, pghttp.WithPermission("home.write"))
	if err != nil {
		t.Fatal(err)
	}

	router, err := mvc.NewRouter("/api", "/livez")
	if err != nil {
		t.Fatal(err)
	}
	headerMW := func(name, val string) pghttp.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(name, val)
				next.ServeHTTP(w, r)
			})
		}
	}
	for _, rt := range []mvc.Route{
		{Owner: "alpha", Method: "GET", Pattern: "/mvc", Source: "alpha.Home", Handler: qh, Local: []pghttp.Middleware{headerMW("X-Local", "1")}},
		{Owner: "alpha", Method: "POST", Pattern: "/mvc", Source: "alpha.Save", Handler: ch},
		{Owner: "alpha", Method: "GET", Pattern: "/mvc/ctrl", Source: "alpha.Ctrl", Handler: sqh},
		{Owner: "alpha", Method: "POST", Pattern: "/mvc/ctrl", Source: "alpha.CtrlSave", Handler: sch},
		{Owner: "alpha", Method: "GET", Pattern: "/apiv2/ok", Source: "alpha.APIV2", Handler: qh},
	} {
		if err := router.Add(rt); err != nil {
			t.Fatal(err)
		}
	}
	if len(router.Routes()) != 5 {
		t.Fatalf("expected 5 routes, got %d", len(router.Routes()))
	}

	// Standalone Build.
	standalone, err := router.Build()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/mvc", nil)
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	standalone.ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "<p>home</p>" || w.Header().Get("X-Local") != "1" {
		t.Fatalf("standalone GET got %d hdr=%v body=%q", w.Code, w.Header(), w.Body.String())
	}

	// Mount onto transport/http.Application group with AdminSecurityHeadersConfig.
	app := pghttp.NewApplication()
	grp := app.Group()
	if err := grp.Use(pghttp.SecurityHeaders(pghttp.AdminSecurityHeadersConfig())); err != nil {
		t.Fatal(err)
	}
	if err := router.Mount(grp, headerMW("X-Group", "yes")); err != nil {
		t.Fatal(err)
	}
	h, err := app.Build()
	if err != nil {
		t.Fatal(err)
	}
	r2 := httptest.NewRequest("GET", "/mvc/ctrl?v=ok", nil)
	r2.Header.Set("Authorization", "Bearer tok")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != 200 || w2.Body.String() != "<p>ctrl:ok</p>" || w2.Header().Get("Cache-Control") != "no-store" || w2.Header().Get("X-Group") != "yes" {
		t.Fatalf("mounted GET got %d hdr=%v body=%q", w2.Code, w2.Header(), w2.Body.String())
	}
}

func TestMVCRouterValidationAndConflicts(t *testing.T) {
	okH := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if _, err := mvc.NewRouter("bad-prefix"); !errors.Is(err, mvc.ErrInvalidRoute) {
		t.Fatalf("expected ErrInvalidRoute for bad reserved prefix, got %v", err)
	}
	r, err := mvc.NewRouter("/api/")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		route mvc.Route
		want  error
	}{
		{"empty-owner", mvc.Route{Method: "GET", Pattern: "/x", Handler: okH}, mvc.ErrInvalidRoute},
		{"bad-method", mvc.Route{Owner: "a", Method: "TRACE", Pattern: "/x", Handler: okH}, mvc.ErrInvalidRoute},
		{"empty-pattern", mvc.Route{Owner: "a", Method: "GET", Pattern: "", Handler: okH}, mvc.ErrInvalidRoute},
		{"relative-pattern", mvc.Route{Owner: "a", Method: "GET", Pattern: "x", Handler: okH}, mvc.ErrInvalidRoute},
		{"query-pattern", mvc.Route{Owner: "a", Method: "GET", Pattern: "/x?y=1", Handler: okH}, mvc.ErrInvalidRoute},
		{"nil-handler", mvc.Route{Owner: "a", Method: "GET", Pattern: "/x"}, mvc.ErrInvalidRoute},
		{"nil-local-mw", mvc.Route{Owner: "a", Method: "GET", Pattern: "/x", Handler: okH, Local: []pghttp.Middleware{nil}}, mvc.ErrInvalidRoute},
		{"reserved-exact", mvc.Route{Owner: "a", Method: "GET", Pattern: "/api", Handler: okH}, mvc.ErrReservedPrefix},
		{"reserved-sub", mvc.Route{Owner: "a", Method: "GET", Pattern: "/api/v1/x", Handler: okH}, mvc.ErrReservedPrefix},
	} {
		if err := r.Add(tc.route); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, err, tc.want)
		}
	}

	if err := r.Add(mvc.Route{Owner: "a", Method: "GET", Pattern: "/items/{id}", Handler: okH}); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(mvc.Route{Owner: "b", Method: "GET", Pattern: "/items/{id}", Handler: okH}); !errors.Is(err, mvc.ErrDuplicateRoute) {
		t.Fatalf("expected ErrDuplicateRoute, got %v", err)
	}
	// ServeMux synonym wildcard conflict caught during Build.
	if err := r.Add(mvc.Route{Owner: "b", Method: "GET", Pattern: "/items/{name}", Handler: okH}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Build(); !errors.Is(err, mvc.ErrDuplicateRoute) {
		t.Fatalf("expected ErrDuplicateRoute on ServeMux conflict, got %v", err)
	}

	var nilR *mvc.Router
	if nilR.Routes() != nil {
		t.Fatal("nil Routes must return nil")
	}
	if err := nilR.Add(mvc.Route{}); !errors.Is(err, mvc.ErrInvalidRoute) {
		t.Fatal("expected error on nil router Add")
	}
	if err := nilR.Mount(pghttp.NewApplication()); !errors.Is(err, mvc.ErrInvalidRoute) {
		t.Fatal("expected error on nil router Mount")
	}
	if _, err := nilR.Build(); !errors.Is(err, mvc.ErrInvalidRoute) {
		t.Fatal("expected error on nil router Build")
	}
	if err := r.Mount(nil); !errors.Is(err, mvc.ErrInvalidRoute) {
		t.Fatal("expected error on nil app Mount")
	}
	if err := r.Mount(pghttp.NewApplication(), nil); !errors.Is(err, mvc.ErrInvalidRoute) {
		t.Fatal("expected error on nil group middleware")
	}
	var nilErr *mvc.RouteError
	if nilErr.Error() == "" || nilErr.Unwrap() != nil {
		t.Fatal("expected safe nil RouteError")
	}
	cause := errors.New("boom")
	re := &mvc.RouteError{Kind: mvc.ErrInvalidRoute, Owner: "a", Method: "GET", Pattern: "/x", Source: "s", Detail: "d", Cause: cause}
	if re.Error() == "" || !errors.Is(re, mvc.ErrInvalidRoute) || !errors.Is(re, cause) {
		t.Fatalf("unexpected RouteError formatting/unwrap: %v", re)
	}
	// Reserved "/" blocks everything; mounting onto sealed Application fails cleanly.
	allRes, err := mvc.NewRouter("/")
	if err != nil {
		t.Fatal(err)
	}
	if err := allRes.Add(mvc.Route{Owner: "a", Method: "GET", Pattern: "/anything", Handler: okH}); !errors.Is(err, mvc.ErrReservedPrefix) {
		t.Fatalf("expected ErrReservedPrefix for '/', got %v", err)
	}
	sealed := pghttp.NewApplication()
	if _, err := sealed.Build(); err != nil {
		t.Fatal(err)
	}
	if err := r.Mount(sealed); !errors.Is(err, mvc.ErrInvalidRoute) {
		t.Fatalf("expected ErrInvalidRoute mounting onto sealed app, got %v", err)
	}
	// Mount error inside Build() when pattern fails on ServeMux (non-duplicate invalid pattern).
	badMux, _ := mvc.NewRouter()
	if err := badMux.Add(mvc.Route{Owner: "a", Method: "GET", Pattern: "/items/{unclosed", Handler: okH}); err != nil {
		t.Fatal(err)
	}
	if _, err := badMux.Build(); !errors.Is(err, mvc.ErrInvalidRoute) {
		t.Fatalf("expected ErrInvalidRoute on invalid ServeMux pattern, got %v", err)
	}
}
