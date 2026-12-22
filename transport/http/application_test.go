package http_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

func TestApplicationOrderingGroupsAndShortCircuit(t *testing.T) {
	var trace []string
	mark := func(name string, short int) pghttp.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				trace = append(trace, name)
				if short > 0 {
					w.WriteHeader(short)
				} else {
					next.ServeHTTP(w, r)
				}
				trace = append(trace, "-"+name)
			})
		}
	}

	app := pghttp.NewApplication()
	outer := app.Group()
	inner := outer.Group()
	// Register group middleware BEFORE app.Use to verify execution follows wrapping order.
	if err := inner.Use(mark("inner", 0)); err != nil {
		t.Fatal(err)
	}
	if err := outer.Use(mark("outer", 0)); err != nil {
		t.Fatal(err)
	}
	if err := inner.Handle("GET /books/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trace = append(trace, "handler:"+r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	}), mark("local", 0)); err != nil {
		t.Fatal(err)
	}
	if err := outer.Handle("GET /short", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trace = append(trace, "unreachable")
		w.WriteHeader(http.StatusOK)
	}), mark("short", http.StatusTooManyRequests)); err != nil {
		t.Fatal(err)
	}
	sibling := app.Group()
	if err := sibling.Use(mark("sibling", 0)); err != nil {
		t.Fatal(err)
	}
	if err := sibling.Handle("GET /sib", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trace = append(trace, "sib")
		w.WriteHeader(http.StatusNoContent)
	})); err != nil {
		t.Fatal(err)
	}
	if err := app.Use(mark("global", 0)); err != nil {
		t.Fatal(err)
	}

	h, err := app.Build()
	if err != nil {
		t.Fatal(err)
	}

	// Nested route
	trace = nil
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/books/7", nil))
	if w.Code != http.StatusNoContent || strings.Join(trace, " ") != "global outer inner local handler:7 -local -inner -outer -global" {
		t.Fatalf("code=%d trace=%v", w.Code, trace)
	}
	// Verify default Application adds zero security headers.
	for _, hdr := range []string{"Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options", "X-Frame-Options"} {
		if w.Header().Get(hdr) != "" {
			t.Fatalf("unexpected default header %s=%q", hdr, w.Header().Get(hdr))
		}
	}

	// Short-circuit
	trace = nil
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/short", nil))
	if w.Code != http.StatusTooManyRequests || strings.Join(trace, " ") != "global outer short -short -outer -global" {
		t.Fatalf("short code=%d trace=%v", w.Code, trace)
	}

	// Sibling isolation
	trace = nil
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/sib", nil))
	if w.Code != http.StatusNoContent || strings.Join(trace, " ") != "global sibling sib -sibling -global" {
		t.Fatalf("sibling code=%d trace=%v", w.Code, trace)
	}

	// Global sees 404 and 405; groups do not run.
	trace = nil
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/missing", nil))
	if w.Code != http.StatusNotFound || strings.Join(trace, " ") != "global -global" {
		t.Fatalf("404 code=%d trace=%v", w.Code, trace)
	}
	trace = nil
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("DELETE", "/books/7", nil))
	if w.Code != http.StatusMethodNotAllowed || strings.Join(trace, " ") != "global -global" {
		t.Fatalf("405 code=%d trace=%v", w.Code, trace)
	}
}

func TestApplicationBuildAroundPreservesExistingRouter(t *testing.T) {
	vr := pghttp.NewVersionedRouter()
	sunset := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	v1, err := vr.Group(pghttp.APIVersion{Name: "v1", Prefix: "/v1", Deprecated: true, SunsetAt: &sunset})
	if err != nil {
		t.Fatal(err)
	}
	if err := v1.Handle("GET", "/ping", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), pghttp.RouteMeta{OperationID: "pingV1"}); err != nil {
		t.Fatal(err)
	}

	a := pghttp.NewApplication()
	seen := false
	if err := a.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = true
			next.ServeHTTP(w, r)
		})
	}); err != nil {
		t.Fatal(err)
	}
	h, err := a.BuildAround(vr)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/v1/ping", nil))
	if !seen || w.Code != http.StatusNoContent || w.Header().Get("Deprecation") == "" || w.Header().Get("Sunset") == "" {
		t.Fatalf("seen=%v code=%d headers=%v", seen, w.Code, w.Header())
	}
	// Default BuildAround adds zero security headers.
	if w.Header().Get("X-Content-Type-Options") != "" {
		t.Fatalf("unexpected header: %v", w.Header())
	}
}

func TestApplicationValidationErrors(t *testing.T) {
	var nilApp *pghttp.Application
	if err := nilApp.Use(func(n http.Handler) http.Handler { return n }); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("nil use: %v", err)
	}
	if err := nilApp.Handle("GET /a", http.NotFoundHandler()); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("nil handle: %v", err)
	}
	if _, err := nilApp.Build(); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("nil build: %v", err)
	}
	if nilApp.Group() != nil {
		t.Fatal("nil Group must return nil")
	}

	var nilErr *pghttp.ApplicationError
	if nilErr.Error() == "" || nilErr.Unwrap() != nil {
		t.Fatal("nil ApplicationError")
	}

	a := pghttp.NewApplication()
	if err := a.Use(nil); !errors.Is(err, pghttp.ErrInvalidMiddleware) {
		t.Fatalf("nil mw: %v", err)
	}
	if err := a.Handle("", http.NotFoundHandler()); !errors.Is(err, pghttp.ErrInvalidRoute) {
		t.Fatalf("empty pattern: %v", err)
	}
	var typedNil http.Handler = (*http.ServeMux)(nil)
	if err := a.Handle("GET /a", typedNil); !errors.Is(err, pghttp.ErrInvalidRoute) {
		t.Fatalf("typed nil handler: %v", err)
	}
	if err := a.Handle("GET /a", http.NotFoundHandler(), nil); !errors.Is(err, pghttp.ErrInvalidMiddleware) {
		t.Fatalf("nil local mw: %v", err)
	}

	g := a.Group()
	if _, err := g.Build(); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("group build: %v", err)
	}
	if _, err := a.BuildAround(nil); !errors.Is(err, pghttp.ErrInvalidRoute) {
		t.Fatalf("BuildAround nil: %v", err)
	}

	// BuildAround rejects groups.
	a2 := pghttp.NewApplication()
	_ = a2.Group()
	if _, err := a2.BuildAround(http.NotFoundHandler()); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("BuildAround with group: %v", err)
	}

	// BuildAround rejects routes.
	a3 := pghttp.NewApplication()
	_ = a3.Handle("GET /x", http.NotFoundHandler())
	if _, err := a3.BuildAround(http.NotFoundHandler()); !errors.Is(err, pghttp.ErrInvalidApplication) {
		t.Fatalf("BuildAround with route: %v", err)
	}

	// Double Build and post-seal mutations.
	a4 := pghttp.NewApplication()
	_ = a4.Handle("GET /ok", http.NotFoundHandler())
	if _, err := a4.Build(); err != nil {
		t.Fatal(err)
	}
	if _, err := a4.Build(); !errors.Is(err, pghttp.ErrApplicationSealed) {
		t.Fatalf("double build: %v", err)
	}
	if err := a4.Use(func(n http.Handler) http.Handler { return n }); !errors.Is(err, pghttp.ErrApplicationSealed) {
		t.Fatalf("post-seal use: %v", err)
	}
	if err := a4.Handle("GET /late", http.NotFoundHandler()); !errors.Is(err, pghttp.ErrApplicationSealed) {
		t.Fatalf("post-seal handle: %v", err)
	}

	// Middleware returning nil / panicking.
	a5 := pghttp.NewApplication()
	_ = a5.Use(func(http.Handler) http.Handler { return nil })
	if h, err := a5.BuildAround(http.NotFoundHandler()); h != nil || !errors.Is(err, pghttp.ErrInvalidMiddleware) {
		t.Fatalf("mw nil return: h=%v err=%v", h, err)
	}
	a6 := pghttp.NewApplication()
	_ = a6.Use(func(http.Handler) http.Handler { panic("boom") })
	if h, err := a6.BuildAround(http.NotFoundHandler()); h != nil || !errors.Is(err, pghttp.ErrInvalidMiddleware) {
		t.Fatalf("mw panic: h=%v err=%v", h, err)
	}

	// Local middleware error during Build.
	a7 := pghttp.NewApplication()
	_ = a7.Handle("GET /bad-local", http.NotFoundHandler(), func(http.Handler) http.Handler { return nil })
	if h, err := a7.Build(); h != nil || !errors.Is(err, pghttp.ErrInvalidMiddleware) {
		t.Fatalf("local mw nil return: h=%v err=%v", h, err)
	}

	// Group middleware error during Build.
	a8 := pghttp.NewApplication()
	g8 := a8.Group()
	_ = g8.Use(func(http.Handler) http.Handler { return nil })
	_ = g8.Handle("GET /bad-group", http.NotFoundHandler())
	if h, err := a8.Build(); h != nil || !errors.Is(err, pghttp.ErrInvalidMiddleware) {
		t.Fatalf("group mw nil return: h=%v err=%v", h, err)
	}

	// Duplicate and invalid patterns.
	a9 := pghttp.NewApplication()
	_ = a9.Handle("GET /dup", http.NotFoundHandler())
	_ = a9.Handle("GET /dup", http.NotFoundHandler())
	if h, err := a9.Build(); h != nil || !errors.Is(err, pghttp.ErrDuplicateRoute) {
		t.Fatalf("dup route: h=%v err=%v", h, err)
	}
	a10 := pghttp.NewApplication()
	_ = a10.Handle("GET /{bad", http.NotFoundHandler())
	if h, err := a10.Build(); h != nil || !errors.Is(err, pghttp.ErrInvalidRoute) {
		t.Fatalf("invalid route: h=%v err=%v", h, err)
	}
}

type obsTx struct {
	log     func(string)
	unknown bool
}

func (x *obsTx) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	x.log("begin")
	return ctx, x, nil
}
func (x *obsTx) Commit(context.Context) error {
	x.log("commit")
	if x.unknown {
		return errors.New("sensitive-marker")
	}
	return nil
}
func (x *obsTx) Rollback(context.Context) error {
	x.log("rollback")
	return nil
}

type envReq struct{ N int }
type envRes struct{ log func(string) }

func (r envRes) MarshalJSON() ([]byte, error) { r.log("encode"); return []byte("{}"), nil }

type obsWriter struct {
	*httptest.ResponseRecorder
	log func(string)
}

func (w obsWriter) WriteHeader(code int) {
	w.log(fmt.Sprint(code))
	w.ResponseRecorder.WriteHeader(code)
}
func (w obsWriter) Write(p []byte) (int, error) { w.log("body"); return w.ResponseRecorder.Write(p) }

type obsReader struct {
	*strings.Reader
	log  func(string)
	seen bool
}

func (r *obsReader) Read(p []byte) (int, error) {
	if !r.seen {
		r.seen = true
		r.log("decode")
	}
	return r.Reader.Read(p)
}

func TestApplicationPipelineAndEndpointEnvelopes(t *testing.T) {
	for _, kind := range []string{"endpoint", "pipeline"} {
		for _, tc := range []struct {
			stage string
			code  int
			path  string
		}{
			{"short", 429, ""},
			{"auth", 401, "auth"},
			{"entry", 403, "auth tenant scope permission entry"},
			{"decode", 400, "auth tenant scope permission entry decode"},
			{"policy", 403, "auth tenant scope permission entry decode begin policy rollback"},
			{"work", 500, "auth tenant scope permission entry decode begin policy work rollback"},
			{"unknown", 503, "auth tenant scope permission entry decode begin policy work commit rollback"},
			{"ok", 200, "auth tenant scope permission entry decode begin policy work commit encode"},
		} {
			t.Run(kind+"/"+tc.stage, func(t *testing.T) {
				var trace []string
				log := func(s string) { trace = append(trace, s) }
				mgr, err := uow.NewManager(&obsTx{log: log, unknown: tc.stage == "unknown"}, uow.DefaultOptions{
					DefaultTimeout:      time.Second,
					CleanupTimeout:      time.Second,
					HookTimeout:         time.Second,
					MaxRequiresNewDepth: 2,
				})
				if err != nil {
					t.Fatal(err)
				}
				sr := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
					return scope.PrincipalRef{ID: "u1", Kind: "user"}, "t1", true
				})
				auth := func(ctx context.Context, _ string) (context.Context, error) {
					log("auth")
					if tc.stage == "auth" {
						return nil, identity.ErrUnauthenticated
					}
					return ctx, nil
				}
				tenant := func(ctx context.Context, _ *http.Request) (context.Context, error) { log("tenant"); return ctx, nil }
				bind := func(ctx context.Context, _ *http.Request) (context.Context, error) {
					log("scope")
					return sr.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
				}
				check := func(ctx context.Context, k string) error {
					log("permission")
					if _, ok := scope.Current(ctx); !ok || k != "edit" {
						t.Error("missing binding")
					}
					return nil
				}
				entry := func(ctx context.Context) error {
					log("entry")
					if _, ok := scope.Current(ctx); !ok {
						t.Error("scope lost")
					}
					if tc.stage == "entry" {
						return scope.ErrDenied
					}
					return nil
				}
				policyFn := func(ctx context.Context, p envReq) error {
					log("policy")
					if _, ok := mgr.Current(ctx); !ok || p.N != 1 {
						t.Error("missing tx or DTO")
					}
					if tc.stage == "policy" {
						return scope.ErrDenied
					}
					return nil
				}
				workFn := func(ctx context.Context, _ pghttp.Input[envReq]) (envRes, error) {
					log("work")
					if tc.stage == "work" {
						return envRes{}, errors.New("sensitive-marker")
					}
					return envRes{log: log}, nil
				}
				var h http.Handler
				if kind == "endpoint" {
					ep, err := pghttp.NewEndpoints(pghttp.EndpointConfig{
						Timeout: time.Second, MaxBodyBytes: 64, Manager: mgr,
						Authenticate: auth, ResolveTenant: tenant, ResolveScope: bind, Authorize: check,
					})
					if err != nil {
						t.Fatal(err)
					}
					h, err = pghttp.CommandEndpoint(ep, workFn, pghttp.WithPermission("edit"), pghttp.WithEntry(entry), pghttp.WithResourcePolicy(policyFn))
					if err != nil {
						t.Fatal(err)
					}
				} else {
					h, err = pghttp.NewPipeline(pghttp.PipelineOptions{
						Timeout: time.Second, MaxBodyBytes: 64, Manager: mgr,
						Authenticate: auth, ResolveTenant: tenant, ResolveScope: bind,
						Entry: func(ctx context.Context) error {
							if err := check(ctx, "edit"); err != nil {
								return err
							}
							return entry(ctx)
						},
						Decode: func([]byte) (any, error) {
							if tc.stage == "decode" {
								return nil, pghttp.ErrValidation
							}
							return envReq{N: 1}, nil
						},
						ResourcePolicy: func(ctx context.Context, v any) error { return policyFn(ctx, v.(envReq)) },
						Work: func(ctx context.Context, v any) (any, error) {
							return workFn(ctx, pghttp.Input[envReq]{Body: v.(envReq)})
						},
					})
					if err != nil {
						t.Fatal(err)
					}
				}

				a := pghttp.NewApplication()
				proxy, err := pghttp.NewClientResolver(nil)
				if err != nil {
					t.Fatal(err)
				}
				mark := func(name string) pghttp.Middleware {
					return func(next http.Handler) http.Handler {
						return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							log(name)
							if _, ok := scope.Current(r.Context()); ok {
								t.Error("outer scope visible")
							}
							if name == "route" && tc.stage == "short" {
								w.WriteHeader(http.StatusTooManyRequests)
							} else {
								next.ServeHTTP(w, r)
							}
							if _, ok := scope.Current(r.Context()); ok {
								t.Error("scope leaked outward")
							}
							log("-" + name)
						})
					}
				}
				g := a.Group()
				if err := g.Use(pghttp.SecurityHeaders(pghttp.DefaultSecurityHeadersConfig())); err != nil {
					t.Fatal(err)
				}
				if err := g.Use(mark("group")); err != nil {
					t.Fatal(err)
				}
				if err := g.Handle("POST /item/{id}", h, mark("route")); err != nil {
					t.Fatal(err)
				}
				if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil {
					t.Fatal(err)
				}
				if err := a.Use(mark("global")); err != nil {
					t.Fatal(err)
				}
				root, err := a.Build()
				if err != nil {
					t.Fatal(err)
				}
				body := `{"N":1}`
				if tc.stage == "decode" {
					body = "bad"
				}
				req := httptest.NewRequest("POST", "/item/2", &obsReader{Reader: strings.NewReader(body), log: log})
				req.Header.Set("Authorization", "Bearer test")
				w := obsWriter{ResponseRecorder: httptest.NewRecorder(), log: log}
				root.ServeHTTP(w, req)

				got := strings.Join(trace, " ")
				want := strings.TrimSpace("global group route "+tc.path) + " " + fmt.Sprint(tc.code)
				if w.Code != tc.code || !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "-route -group -global") ||
					w.Header().Get("X-Content-Type-Options") != "nosniff" ||
					strings.Contains(w.Body.String(), "sensitive-marker") ||
					(tc.stage == "unknown" && !strings.Contains(w.Body.String(), "UOW_COMMIT_UNKNOWN")) {
					t.Fatalf("got=%s code=%d body=%s wantPrefix=%s", got, w.Code, w.Body.String(), want)
				}
			})
		}
	}
}

func ExampleNewApplication() {
	a := pghttp.NewApplication()
	_ = a.Handle("GET /health", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	h, err := a.Build()
	if err != nil {
		panic(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/health", nil))
	fmt.Println(w.Code)
	// Output: 204
}
