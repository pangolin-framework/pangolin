package pages_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
	"github.com/pangolin-framework/pangolin/transport/http/pages"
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

type demoPage struct{ tag string }

func (p *demoPage) OnGet(v string) string { return p.tag + ":" + v }

type pageReq struct {
	Title string `json:"title"`
}

func newEndpoints(t *testing.T) *pghttp.Endpoints {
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
		Authenticate: func(ctx context.Context, _ string) (context.Context, error) {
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

func TestPagesDispatch405AndMountWithoutFallbackShadow(t *testing.T) {
	ep := newEndpoints(t)
	render := func(_ context.Context, v string) ([]byte, error) { return []byte("<h1>" + v + "</h1>"), nil }

	getH, err := pages.Get(ep, func(_ context.Context, _ pghttp.QueryInput) (string, error) {
		return "index", nil
	}, render, pghttp.WithPermission("page.read"))
	if err != nil {
		t.Fatal(err)
	}
	postH, err := pages.Post(ep, func(_ context.Context, in pghttp.Input[pageReq]) (string, error) {
		return in.Body.Title, nil
	}, render, pghttp.WithPermission("page.write"))
	if err != nil {
		t.Fatal(err)
	}
	sgetH, err := pages.ScopedGet(ep, func(context.Context) (di.Scope, error) {
		return stubScope{val: &demoPage{tag: "pg"}}, nil
	}, func(_ context.Context, pg *demoPage, in pghttp.QueryInput) (string, error) {
		return pg.OnGet(in.Request.PathValue("id")), nil
	}, render, pghttp.WithPermission("page.read"))
	if err != nil {
		t.Fatal(err)
	}
	spostH, err := pages.ScopedPost(ep, func(context.Context) (di.Scope, error) {
		return stubScope{val: &demoPage{tag: "sv"}}, nil
	}, func(_ context.Context, pg *demoPage, in pghttp.Input[pageReq]) (string, error) {
		return pg.OnGet(in.Body.Title), nil
	}, render, pghttp.WithPermission("page.write"))
	if err != nil {
		t.Fatal(err)
	}

	router, err := pages.NewRouter("/api", "/livez")
	if err != nil {
		t.Fatal(err)
	}
	okH := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	if err := router.Add(pages.Page{Owner: "alpha", Pattern: "/pages/index", Source: "alpha.Index", Get: getH, Post: postH, Put: okH, Patch: okH, Delete: okH}); err != nil {
		t.Fatal(err)
	}
	if err := router.Add(pages.Page{Owner: "alpha", Pattern: "/pages/{id}", Source: "alpha.Detail", Get: sgetH}); err != nil {
		t.Fatal(err)
	}
	if err := router.Add(pages.Page{Owner: "alpha", Pattern: "/pages/save", Source: "alpha.Save", Post: spostH}); err != nil {
		t.Fatal(err)
	}

	if len(router.Routes()) != 3 {
		t.Fatalf("expected 3 routes, got %d", len(router.Routes()))
	}

	// Standalone Build.
	standalone, err := router.Build()
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"PUT", "PATCH", "DELETE"} {
		w := httptest.NewRecorder()
		standalone.ServeHTTP(w, httptest.NewRequest(verb, "/pages/index", nil))
		if w.Code != 204 {
			t.Fatalf("%s expected 204, got %d", verb, w.Code)
		}
	}

	// Mount onto Application alongside a "/" catch-all handler:
	// POST /pages/42 MUST return 405 with Allow: GET, HEAD (never fall through to "/").
	app := pghttp.NewApplication()
	grp := app.Group()
	if err := grp.Use(pghttp.SecurityHeaders(pghttp.AdminSecurityHeadersConfig())); err != nil {
		t.Fatal(err)
	}
	if err := router.Mount(grp); err != nil {
		t.Fatal(err)
	}
	if err := app.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})); err != nil {
		t.Fatal(err)
	}
	h, err := app.Build()
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/pages/42", nil)
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "<h1>pg:42</h1>" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /pages/42 got %d hdr=%v body=%q", w.Code, w.Header(), w.Body.String())
	}

	w405 := httptest.NewRecorder()
	h.ServeHTTP(w405, httptest.NewRequest("POST", "/pages/42", nil))
	if w405.Code != http.StatusMethodNotAllowed || w405.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST /pages/42 got %d Allow=%q", w405.Code, w405.Header().Get("Allow"))
	}

	postReq := httptest.NewRequest("POST", "/pages/save", strings.NewReader(`{"title":"ok"}`))
	postReq.Header.Set("Authorization", "Bearer tok")
	wPost := httptest.NewRecorder()
	h.ServeHTTP(wPost, postReq)
	if wPost.Code != 200 || wPost.Body.String() != "<h1>sv:ok</h1>" {
		t.Fatalf("POST /pages/save got %d body=%q", wPost.Code, wPost.Body.String())
	}
}

func TestPagesRouterValidationAndConflicts(t *testing.T) {
	okH := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if _, err := pages.NewRouter("bad"); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatalf("expected ErrInvalidPage, got %v", err)
	}
	if _, err := pages.New(pages.Page{Owner: "a", Pattern: "/x"}); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatalf("expected ErrInvalidPage for empty page, got %v", err)
	}
	var typedNil http.HandlerFunc
	if _, err := pages.New(pages.Page{Owner: "a", Pattern: "/x", Get: typedNil}); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatalf("expected ErrInvalidPage for typed-nil handler, got %v", err)
	}

	r, err := pages.NewRouter("/api")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		page pages.Page
		want error
	}{
		{"empty-owner", pages.Page{Pattern: "/x", Get: okH}, pages.ErrInvalidPage},
		{"empty-pattern", pages.Page{Owner: "a", Get: okH}, pages.ErrInvalidPage},
		{"bad-pattern", pages.Page{Owner: "a", Pattern: "/x?a=1", Get: okH}, pages.ErrInvalidPage},
		{"nil-local", pages.Page{Owner: "a", Pattern: "/x", Get: okH, Local: []pghttp.Middleware{nil}}, pages.ErrInvalidPage},
		{"reserved", pages.Page{Owner: "a", Pattern: "/api/x", Get: okH}, pages.ErrReservedPrefix},
		{"no-handlers", pages.Page{Owner: "a", Pattern: "/empty"}, pages.ErrInvalidPage},
	} {
		if err := r.Add(tc.page); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, err, tc.want)
		}
	}
	if err := r.Add(pages.Page{Owner: "a", Pattern: "/pages/{id}", Get: okH}); err != nil {
		t.Fatal(err)
	}
	if err := r.Add(pages.Page{Owner: "b", Pattern: "/pages/{id}", Get: okH}); !errors.Is(err, pages.ErrDuplicatePage) {
		t.Fatalf("expected ErrDuplicatePage, got %v", err)
	}
	if err := r.Add(pages.Page{Owner: "b", Pattern: "/pages/{name}", Get: okH}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Build(); !errors.Is(err, pages.ErrDuplicatePage) {
		t.Fatalf("expected ErrDuplicatePage on ServeMux conflict, got %v", err)
	}

	var nilR *pages.Router
	if nilR.Routes() != nil {
		t.Fatal("nil Routes must return nil")
	}
	if err := nilR.Add(pages.Page{}); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatal("expected error on nil router Add")
	}
	if err := nilR.Mount(pghttp.NewApplication()); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatal("expected error on nil router Mount")
	}
	if _, err := nilR.Build(); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatal("expected error on nil router Build")
	}
	if err := r.Mount(nil); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatal("expected error on nil app Mount")
	}
	if err := r.Mount(pghttp.NewApplication(), nil); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatal("expected error on nil group middleware")
	}
	var nilErr *pages.PageError
	if nilErr.Error() == "" || nilErr.Unwrap() != nil {
		t.Fatal("expected safe nil PageError")
	}
	cause := errors.New("boom")
	pe := &pages.PageError{Kind: pages.ErrInvalidPage, Owner: "a", Pattern: "/x", Source: "s", Detail: "d", Cause: cause}
	if pe.Error() == "" || !errors.Is(pe, pages.ErrInvalidPage) || !errors.Is(pe, cause) {
		t.Fatalf("unexpected PageError formatting/unwrap: %v", pe)
	}
	allRes, err := pages.NewRouter("/")
	if err != nil {
		t.Fatal(err)
	}
	if err := allRes.Add(pages.Page{Owner: "a", Pattern: "/anything", Get: okH}); !errors.Is(err, pages.ErrReservedPrefix) {
		t.Fatalf("expected ErrReservedPrefix for '/', got %v", err)
	}
	sealed := pghttp.NewApplication()
	if _, err := sealed.Build(); err != nil {
		t.Fatal(err)
	}
	if err := r.Mount(sealed); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatalf("expected ErrInvalidPage mounting onto sealed app, got %v", err)
	}
	badMux, _ := pages.NewRouter()
	if err := badMux.Add(pages.Page{Owner: "a", Pattern: "/pages/{unclosed", Get: okH}); err != nil {
		t.Fatal(err)
	}
	if _, err := badMux.Build(); !errors.Is(err, pages.ErrInvalidPage) {
		t.Fatalf("expected ErrInvalidPage on invalid ServeMux pattern, got %v", err)
	}
}
