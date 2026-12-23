package webresources_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/internal/scaffold"
	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
	rt "github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/idempotency"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
	"github.com/pangolin-framework/pangolin/transport/http/mvc"
	"github.com/pangolin-framework/pangolin/transport/http/pages"
	"github.com/pangolin-framework/pangolin/transport/http/staticfiles"
	"github.com/pangolin-framework/pangolin/transport/http/views"
	"github.com/pangolin-framework/pangolin/transport/http/webassets"
	_ "modernc.org/sqlite"
)

type pageAction interface {
	Label(context.Context) string
}

type privateHelper struct{}

type defaultAction struct{ helper *privateHelper }

func (*defaultAction) Label(context.Context) string { return "default" }

type customAction struct {
	banner string
}

func (a *customAction) Label(context.Context) string { return a.banner }

type noteReq struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Owner string `json:"owner,omitempty"`
}

func (r noteReq) Validate() error {
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Title) == "" {
		return errors.New("id and title required")
	}
	return nil
}

type noteVM struct {
	Title  string
	Banner string
}

type alphaModule struct{}

func (*alphaModule) ModuleMetadata() module.Metadata { return module.Metadata{Name: "alpha"} }
func (*alphaModule) Resources() (string, fs.FS, error) {
	return "alpha", fstest.MapFS{
		"wwwroot/css/site.css":     {Data: []byte("alpha-css")},
		"Views/Shared/Layout.html": {Data: []byte(`[{{template "body" .}}]`)},
		"Views/Shared/Part.html":   {Data: []byte(`alpha-part:{{.Banner}}`)},
		"Views/Home/Index.html":    {Data: []byte(`mvc {{.Title}} {{template "part" .}}`)},
		"Pages/Index.html":         {Data: []byte(`page {{.Title}} {{template "part" .}}`)},
	}, nil
}
func (*alphaModule) Configure(b module.RootBuilder) error {
	if err := module.AddOperation(b.Services(), func() *privateHelper { return &privateHelper{} }); err != nil {
		return err
	}
	return module.AddAndExportOperation[pageAction](b.Services(), func(h *privateHelper) *defaultAction {
		return &defaultAction{helper: h}
	})
}

type betaModule struct{}

func (*betaModule) ModuleMetadata() module.Metadata { return module.Metadata{Name: "beta"} }
func (*betaModule) DependsOn() []module.Ref         { return []module.Ref{module.Of[alphaModule]()} }
func (*betaModule) Resources() (string, fs.FS, error) {
	return "beta", fstest.MapFS{
		"wwwroot/css/site.css":     {Data: []byte("beta-css")},
		"Views/Shared/Layout.html": {Data: []byte(`({{template "body" .}})`)},
		"Views/Home/Index.html":    {Data: []byte(`beta {{.Title}}`)},
	}, nil
}

type indirectModule struct {
	rejected bool
}

func (*indirectModule) ModuleMetadata() module.Metadata { return module.Metadata{Name: "indirect"} }
func (*indirectModule) DependsOn() []module.Ref         { return []module.Ref{module.Of[betaModule]()} }
func (m *indirectModule) Start(ctx context.Context, r module.Runtime) error {
	sc, err := module.OpenScope(ctx, r.Services())
	if err != nil {
		return err
	}
	defer sc.Close(ctx)
	_, err = module.Resolve[pageAction](ctx, sc)
	m.rejected = err != nil
	return nil
}

type traceHeaderMW struct {
	sfOpts options.Options[staticfiles.Settings]
}

func (m *traceHeaderMW) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Static-Prefix", m.sfOpts.Value().Prefix)
		next.ServeHTTP(w, r)
	})
}

type staticAuth struct{}

func (staticAuth) Kind() string { return identity.BearerKind }
func (staticAuth) Verify(_ context.Context, c identity.Credential) (identity.Result, error) {
	if c.Value != "good" {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{ID: "u1", Kind: "user"},
		Tenant:    "t1",
		Method:    identity.MethodJWT,
	}, nil
}

type webHostModule struct {
	db          *sql.DB
	mgr         uow.UnitOfWorkManager
	idem        *idempotency.Store
	authzFn     func(context.Context, string) error
	collector   *webassets.Collector
	devRoots    *webassets.DevRoots
	bundle      *webassets.Bundle
	viewEngine  *views.Engine
	useHeader   func(*pghttp.Application) error
	participant *pghttp.ServerParticipant
	handler     http.Handler
	ready       chan struct{}
}

func (*webHostModule) ModuleMetadata() module.Metadata { return module.Metadata{Name: "webhost"} }
func (*webHostModule) DependsOn() []module.Ref {
	return []module.Ref{module.Of[alphaModule](), module.Of[betaModule](), module.Of[indirectModule]()}
}
func (m *webHostModule) Configure(b module.RootBuilder) error {
	if err := options.Add(b, options.Spec[staticfiles.Settings]{
		Defaults: staticfiles.DefaultSettings,
		Bind: func(r config.Reader, s *staticfiles.Settings) error {
			if raw, ok := r.Lookup("web.static.prefix"); ok {
				s.Prefix = raw
			}
			return nil
		},
		Validate: func(s staticfiles.Settings) error { return s.Validate() },
		Clone:    func(s staticfiles.Settings) staticfiles.Settings { return s.Clone() },
	}); err != nil {
		return err
	}
	if err := options.Add(b, options.Spec[views.Settings]{
		Defaults: views.DefaultSettings,
		Bind: func(r config.Reader, s *views.Settings) error {
			if raw, ok := r.Lookup("web.views.reload"); ok && raw == "true" {
				s.ReloadOnRender = true
			}
			return nil
		},
		Validate: func(s views.Settings) error { return s.Validate() },
		Clone:    func(s views.Settings) views.Settings { return s.Clone() },
	}); err != nil {
		return err
	}
	if err := options.Add(b, options.Spec[webassets.DevRootsConfig]{
		Defaults: func() webassets.DevRootsConfig { return webassets.DevRootsConfig{} },
		Bind: func(r config.Reader, c *webassets.DevRootsConfig) error {
			if raw, ok := r.Lookup("web.dev.public"); ok {
				c.PublicDir = raw
			}
			if raw, ok := r.Lookup("web.dev.views"); ok {
				c.ViewsDir = raw
			}
			return nil
		},
		Validate: func(c webassets.DevRootsConfig) error { return c.Validate() },
		Clone:    func(c webassets.DevRootsConfig) webassets.DevRootsConfig { return c.Clone() },
	}); err != nil {
		return err
	}
	if err := b.Services().ReplaceContract(
		module.Contract[pageAction](),
		func() *customAction { return &customAction{banner: "replaced"} },
		"host custom page action",
		module.Operation(),
	); err != nil {
		return err
	}
	if err := module.AddOperation(b.Services(), func(o options.Options[staticfiles.Settings]) *traceHeaderMW {
		return &traceHeaderMW{sfOpts: o}
	}); err != nil {
		return err
	}
	var err error
	m.useHeader, err = pghttp.BindService[webHostModule, *traceHeaderMW](b)
	return err
}

func (m *webHostModule) Start(ctx context.Context, r module.Runtime) error {
	m.participant = pghttp.NewServerParticipant(nil)
	if err := rt.RegisterParticipant(r, m.participant); err != nil {
		return err
	}
	sfOpts, err := module.Resolve[options.Options[staticfiles.Settings]](ctx, r.Services())
	if err != nil {
		return err
	}
	vOpts, err := module.Resolve[options.Options[views.Settings]](ctx, r.Services())
	if err != nil {
		return err
	}
	devOpts, err := module.Resolve[options.Options[webassets.DevRootsConfig]](ctx, r.Services())
	if err != nil {
		return err
	}
	devCfg := devOpts.Value()
	if devCfg.PublicDir != "" || devCfg.ViewsDir != "" {
		m.devRoots, err = webassets.OpenDevRoots(devCfg)
		if err != nil {
			return err
		}
	}
	buildOpts := []webassets.BuildOption{
		webassets.WithTheme("theme", fstest.MapFS{
			"wwwroot/modules/alpha/css/site.css": {Data: []byte("theme-css")},
		}),
		webassets.WithHost("host", fstest.MapFS{
			"Views/alpha/Shared/Part.html": {Data: []byte(`host-part:{{.Banner}}`)},
		}),
	}
	if m.devRoots != nil {
		buildOpts = append(buildOpts, webassets.WithDevRoots(m.devRoots))
	}
	m.bundle, err = m.collector.Build(buildOpts...)
	if err != nil {
		return err
	}

	entries := []views.Entry{
		{
			Name:       "alpha.mvc",
			ResourceID: "alpha",
			Layout:     "Views/alpha/Shared/Layout.html",
			Body:       "Views/alpha/Home/Index.html",
			Partials:   map[string]string{"part": "Views/alpha/Shared/Part.html"},
			Sample:     noteVM{Title: "t", Banner: "b"},
		},
		{
			Name:       "alpha.page",
			ResourceID: "alpha",
			Layout:     "Views/alpha/Shared/Layout.html",
			Body:       "Pages/alpha/Index.html",
			Partials:   map[string]string{"part": "Views/alpha/Shared/Part.html"},
			Sample:     noteVM{Title: "t", Banner: "b"},
		},
	}
	m.viewEngine, err = views.New(vOpts.Value().Config(m.bundle.Templates(), entries, template.FuncMap{}))
	if err != nil {
		return err
	}
	mvcRender, err := views.Renderer[noteVM](m.viewEngine, "alpha.mvc")
	if err != nil {
		return err
	}
	pageRender, err := views.Renderer[noteVM](m.viewEngine, "alpha.page")
	if err != nil {
		return err
	}

	authPipe, err := identity.NewPipeline(staticAuth{})
	if err != nil {
		return err
	}
	sr := scope.NewTenantResolver(func(ctx context.Context) (scope.PrincipalRef, string, bool) {
		return identity.Identity(ctx)
	})
	runner, err := application.NewRunner(m.mgr, authorizerFunc(m.authzFn), m.idem)
	if err != nil {
		return err
	}
	ep, err := pghttp.NewEndpoints(pghttp.EndpointConfig{
		Timeout:                5 * time.Second,
		MaxBodyBytes:           1024,
		Manager:                m.mgr,
		AuthenticateCredential: authPipe.AuthenticateCredential,
		ResolveTenant:          func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope: func(ctx context.Context, req *http.Request) (context.Context, error) {
			_, tenant, _ := identity.Identity(ctx)
			var hdr scope.ScopeRef
			if k := req.Header.Get("X-Scope-Kind"); k != "" {
				hdr = scope.ScopeRef{TenantID: tenant, Kind: k, ID: req.Header.Get("X-Scope-ID")}
			}
			ref, err := scope.Select(tenant, scope.ScopeRef{}, hdr, false)
			if err != nil {
				return nil, err
			}
			return sr.Bind(ctx, ref)
		},
		Authorize: m.authzFn,
	})
	if err != nil {
		return err
	}

	mvcHome, err := mvc.ScopedQuery(ep, r.OpenScope, func(ctx context.Context, act pageAction, _ pghttp.QueryInput) (noteVM, error) {
		sc, openErr := r.OpenScope(ctx)
		if openErr != nil {
			return noteVM{}, openErr
		}
		defer sc.Close(context.WithoutCancel(ctx))
		if _, err := module.Resolve[*privateHelper](ctx, sc); err == nil {
			return noteVM{}, errors.New("private helper leaked to host")
		}
		return noteVM{Title: "home", Banner: act.Label(ctx)}, nil
	}, mvcRender, pghttp.WithPermission("notes.read"))
	if err != nil {
		return err
	}

	pageGet, err := pages.ScopedGet(ep, r.OpenScope, func(ctx context.Context, act pageAction, in pghttp.QueryInput) (noteVM, error) {
		id := in.Request.URL.Query().Get("id")
		if id == "" {
			return noteVM{Title: "empty", Banner: act.Label(ctx)}, nil
		}
		ex, err := database.Current(ctx)
		if err != nil {
			return noteVM{}, err
		}
		var title string
		if err := ex.QueryRow(ctx, "SELECT title FROM web_notes WHERE id = ?", id).Scan(&title); err != nil {
			return noteVM{}, pghttp.NewProblemError(http.StatusNotFound, "NOT_FOUND", err)
		}
		return noteVM{Title: title, Banner: act.Label(ctx)}, nil
	}, pageRender, pghttp.WithPermission("notes.read"))
	if err != nil {
		return err
	}

	pagePost, err := pages.ScopedPost(ep, r.OpenScope, func(ctx context.Context, act pageAction, in pghttp.Input[noteReq]) (noteVM, error) {
		if in.Body.Owner != "" {
			if err := scope.MatchOwner(ctx, scope.ScopeRef{TenantID: in.Body.Owner, Kind: "tenant", ID: in.Body.Owner}); err != nil {
				return noteVM{}, err
			}
		}
		fp := []byte(fmt.Sprintf(`{"id":%q,"title":%q}`, in.Body.ID, in.Body.Title))
		vm, err := application.RunCommand(ctx, runner, application.CommandSpec{
			Permission:     "notes.write",
			IdempotencyOp:  "web.note.save",
			IdempotencyKey: in.IdempotencyKey,
			Fingerprint:    fp,
		}, func(c context.Context) (noteVM, error) {
			ex, err := database.Current(c)
			if err != nil {
				return noteVM{}, err
			}
			if _, err := ex.Exec(c, "INSERT INTO web_notes (id, tenant_id, title) VALUES (?, ?, ?)", in.Body.ID, "t1", in.Body.Title); err != nil {
				return noteVM{}, err
			}
			return noteVM{Title: in.Body.Title, Banner: act.Label(c)}, nil
		})
		if err != nil {
			if errors.Is(err, idempotency.ErrConflict) {
				return noteVM{}, pghttp.NewProblemError(http.StatusConflict, "IDEMPOTENCY_CONFLICT", err)
			}
			return noteVM{}, err
		}
		return vm, nil
	}, pageRender, pghttp.WithPermission("notes.write"), pghttp.WithIdempotencyHeader("Idempotency-Key", true))
	if err != nil {
		return err
	}

	// Host reserves API, OIDC, health, and SPA prefixes.
	reserved := []string{"/api", "/livez", "/readyz", "/.well-known", "/app"}
	mvcRouter, err := mvc.NewRouter(reserved...)
	if err != nil {
		return err
	}
	if err := mvcRouter.Add(mvc.Route{Owner: "alpha", Method: "GET", Pattern: "/mvc", Source: "alpha.Home", Handler: mvcHome}); err != nil {
		return err
	}
	pagesRouter, err := pages.NewRouter(reserved...)
	if err != nil {
		return err
	}
	if err := pagesRouter.Add(pages.Page{Owner: "alpha", Pattern: "/pages/index", Source: "alpha.Index", Get: pageGet, Post: pagePost}); err != nil {
		return err
	}

	apiRouter := pghttp.NewVersionedRouter()
	v1, err := apiRouter.Group(pghttp.APIVersion{Name: "v1"})
	if err != nil {
		return err
	}
	if err := v1.Handle("GET", "/ping", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})); err != nil {
		return err
	}
	apiRouter.HandleUnversioned("GET /livez", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))

	spa, err := pghttp.NewSPAHandler(pghttp.SPAConfig{
		FS:          fstest.MapFS{"index.html": {Data: []byte("SPA-HOME")}, "assets/app.js": {Data: []byte("js")}},
		APIPrefixes: []string{"/api/"},
	})
	if err != nil {
		return err
	}

	sfCfg := sfOpts.Value().Config(m.bundle.Public())
	sfCfg.DevMode = m.bundle.HasDevOverrides()
	staticMW, err := staticfiles.New(sfCfg)
	if err != nil {
		return err
	}

	proxy, err := pghttp.NewClientResolver([]string{"10.0.0.0/8"})
	if err != nil {
		return err
	}

	httpApp, err := pghttp.NewApplicationWithRuntime(r)
	if err != nil {
		return err
	}
	if err := httpApp.Use(pghttp.ClientMiddleware(proxy)); err != nil {
		return err
	}
	if err := m.useHeader(httpApp); err != nil {
		return err
	}
	if err := httpApp.Handle("/api/", apiRouter); err != nil {
		return err
	}
	if err := httpApp.Handle("GET /livez", apiRouter); err != nil {
		return err
	}
	if err := httpApp.Handle("GET /.well-known/openid-configuration", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issuer":"https://example.test"}`))
	})); err != nil {
		return err
	}
	if err := httpApp.Handle("/app/", http.StripPrefix("/app", spa)); err != nil {
		return err
	}

	pagesGroup := httpApp.Group()
	if err := pagesGroup.Use(pghttp.SecurityHeaders(pghttp.AdminSecurityHeadersConfig())); err != nil {
		return err
	}
	if err := mvcRouter.Mount(pagesGroup); err != nil {
		return err
	}
	if err := pagesRouter.Mount(pagesGroup); err != nil {
		return err
	}
	if err := httpApp.Handle("/", staticMW(http.NotFoundHandler())); err != nil {
		return err
	}

	built, err := httpApp.Build()
	if err != nil {
		return err
	}
	m.handler = m.participant.Wrap(built)
	return nil
}

func (m *webHostModule) Stop(context.Context, module.Runtime) error {
	if m.devRoots != nil {
		return m.devRoots.Close()
	}
	return nil
}

type authorizerFunc func(context.Context, string) error

func (f authorizerFunc) Authorize(ctx context.Context, perm string) error { return f(ctx, perm) }

func TestFullStackWebResourcesMVCPagesSQLite(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "web.sqlite")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath, MaxOpen: 1, Key: "sqlite-web-test"})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE web_notes (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, title TEXT NOT NULL);`); err != nil {
		t.Fatal(err)
	}
	// Apply the real framework SQLite idempotency migration.
	migSQL, err := fs.ReadFile(idempotency.MigrationsFor(database.EngineSQLite), "3300001_idempotency.sql")
	if err != nil {
		t.Fatal(err)
	}
	upSQL, _, _ := strings.Cut(string(migSQL), "-- +goose Down")
	upSQL = strings.TrimPrefix(strings.TrimSpace(upSQL), "-- +goose Up")
	if _, err := db.Exec(upSQL); err != nil {
		t.Fatal(err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultIsolation:    uow.Serializable,
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	revokedSet := map[string]bool{}
	authzFn := func(ctx context.Context, _ string) error {
		p, _, ok := identity.Identity(ctx)
		if !ok {
			return scope.ErrDenied
		}
		mu.Lock()
		revoked := revokedSet[p.ID]
		mu.Unlock()
		if revoked {
			return scope.ErrDenied
		}
		return nil
	}
	clk := clock.NewFake(time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC))
	idemStore, err := idempotency.New(idempotency.Config{
		MaxKeyBytes:  128,
		MaxBodyBytes: 4096,
		RetryWindow:  time.Minute,
		Retention:    time.Hour,
		Protect:      func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil },
		Unprotect:    func(b []byte) ([]byte, error) { return append([]byte(nil), b...), nil },
		Dialect:      database.SQLiteDialect,
		Clock:        clk,
	}, authzFn)
	if err != nil {
		t.Fatal(err)
	}

	devPub := t.TempDir()
	devViews := t.TempDir()
	devCSS := filepath.Join(devPub, "modules", "alpha", "css")
	if err := os.MkdirAll(devCSS, 0o755); err != nil {
		t.Fatal(err)
	}
	devCSSFile := filepath.Join(devCSS, "site.css")
	if err := os.WriteFile(devCSSFile, []byte("dev-css"), 0o600); err != nil {
		t.Fatal(err)
	}
	collector := webassets.NewCollector()
	indirect := &indirectModule{}
	hostMod := &webHostModule{
		db:        db,
		mgr:       mgr,
		idem:      idemStore,
		authzFn:   authzFn,
		collector: collector,
		ready:     make(chan struct{}),
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- app.Run(ctx, hostMod,
			app.Roots(indirect),
			app.WithClock(clk),
			app.WithRootVisitor(collector.Visit),
			app.Sources(config.Source{Name: "cli", Values: map[string]string{
				"web.static.prefix": "/",
				"web.views.reload":  "true",
				"web.dev.public":    devPub,
				"web.dev.views":     devViews,
			}}),
			app.OnReady(func() { close(hostMod.ready) }),
		)
	}()
	select {
	case <-hostMod.ready:
	case err := <-runDone:
		t.Fatalf("app.Run failed early: %v", err)
	}

	if !indirect.rejected {
		t.Fatal("indirect module must not resolve action without direct dependency")
	}

	srv := httptest.NewUnstartedServer(hostMod.handler)
	hostMod.participant.Attach(srv.Config)
	srv.Start()
	defer srv.Close()

	req := func(method, path, token, key, body string) *http.Response {
		r, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	readBody := func(resp *http.Response) string {
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}

	// Dev static override + fallback to theme on delete.
	rCSS := req("GET", "/modules/alpha/css/site.css", "", "", "")
	if rCSS.StatusCode != 200 || readBody(rCSS) != "dev-css" || rCSS.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("dev css failed: %d", rCSS.StatusCode)
	}
	if err := os.Remove(devCSSFile); err != nil {
		t.Fatal(err)
	}
	rCSS2 := req("GET", "/modules/alpha/css/site.css", "", "", "")
	if rCSS2.StatusCode != 200 || readBody(rCSS2) != "theme-css" {
		t.Fatalf("fallback theme css failed: %d", rCSS2.StatusCode)
	}

	// Private template MUST NOT be downloadable from static middleware or SPA.
	if resp := req("GET", "/Views/alpha/Shared/Part.html", "", "", ""); resp.StatusCode != 404 {
		t.Fatalf("static leaked template: %d", resp.StatusCode)
	}
	// API, health, OIDC discovery, SPA coexist cleanly without Admin security headers.
	if resp := req("GET", "/api/v1/ping", "", "", ""); resp.StatusCode != 200 || resp.Header.Get("API-Version") != "v1" || resp.Header.Get("X-Frame-Options") != "" {
		t.Fatalf("API coexistence failed: %d hdr=%v", resp.StatusCode, resp.Header)
	}
	if resp := req("GET", "/livez", "", "", ""); resp.StatusCode != 204 {
		t.Fatalf("livez failed: %d", resp.StatusCode)
	}
	if resp := req("GET", "/.well-known/openid-configuration", "", "", ""); resp.StatusCode != 200 || resp.Header.Get("X-Frame-Options") != "" {
		t.Fatalf("OIDC discovery failed: %d", resp.StatusCode)
	}
	if resp := req("GET", "/app/history", "", "", ""); resp.StatusCode != 200 || readBody(resp) != "SPA-HOME" {
		t.Fatalf("SPA failed: %d", resp.StatusCode)
	}
	if resp := req("GET", "/app/assets/missing.js", "", "", ""); resp.StatusCode != 404 {
		t.Fatalf("SPA missing immutable asset must return 404, got %d", resp.StatusCode)
	}

	// MVC Query runs with replaced action, host partial override, AdminSecurityHeadersConfig, and BindService header.
	rMVC := req("GET", "/mvc", "good", "", "")
	body := readBody(rMVC)
	if rMVC.StatusCode != 200 || body != "[mvc home host-part:replaced]" || rMVC.Header.Get("Cache-Control") != "no-store" || rMVC.Header.Get("X-Static-Prefix") != "/" {
		t.Fatalf("MVC failed: %d hdr=%v body=%q", rMVC.StatusCode, rMVC.Header, body)
	}

	// Pages method dispatch returns 405 on unsupported DELETE.
	if resp := req("DELETE", "/pages/index", "good", "", ""); resp.StatusCode != 405 {
		t.Fatalf("expected 405 on unsupported DELETE, got %d", resp.StatusCode)
	}
	// Cross-tenant owner in DTO rejected.
	if resp := req("POST", "/pages/index", "good", "k-owner", `{"id":"n-x","title":"bad","owner":"t2"}`); resp.StatusCode != 403 {
		t.Fatalf("expected 403 on DTO owner mismatch, got %d", resp.StatusCode)
	}
	// Unauthenticated request rejected.
	if resp := req("GET", "/pages/index", "", "", ""); resp.StatusCode != 401 {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// 32 concurrent POSTs commit cleanly via SQLite MaxOpen(1) UOW + real idempotency.Store.
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := range 32 {
		wg.Go(func() {
			resp := req("POST", "/pages/index", "good", fmt.Sprintf("k-%d", i), fmt.Sprintf(`{"id":"n-%d","title":"<b>%d</b>"}`, i, i))
			b := readBody(resp)
			if resp.StatusCode != 200 || !strings.Contains(b, "&lt;b&gt;") || !strings.Contains(b, "host-part:replaced") {
				errs <- fmt.Errorf("i=%d code=%d body=%q", i, resp.StatusCode, b)
			}
		})
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}

	// Read back committed row via GET /pages/index?id=n-0.
	rGet := req("GET", "/pages/index?id=n-0", "good", "", "")
	if got := readBody(rGet); rGet.StatusCode != 200 || !strings.Contains(got, "&lt;b&gt;0&lt;/b&gt;") {
		t.Fatalf("GET saved page failed: %d %q", rGet.StatusCode, got)
	}

	// Real SQLite idempotency replay succeeds with same fingerprint, rejects conflict with 409,
	// and rejects revoked principal replay with 403 before returning stored result.
	rReplay := req("POST", "/pages/index", "good", "k-0", `{"id":"n-0","title":"<b>0</b>"}`)
	if got := readBody(rReplay); rReplay.StatusCode != 200 || !strings.Contains(got, "&lt;b&gt;0&lt;/b&gt;") {
		t.Fatalf("idempotency replay failed: %d %q", rReplay.StatusCode, got)
	}
	if resp := req("POST", "/pages/index", "good", "k-0", `{"id":"n-0","title":"changed"}`); resp.StatusCode != 409 {
		t.Fatalf("idempotency conflict expected 409, got %d", resp.StatusCode)
	}
	mu.Lock()
	revokedSet["u1"] = true
	mu.Unlock()
	if resp := req("POST", "/pages/index", "good", "k-0", `{"id":"n-0","title":"<b>0</b>"}`); resp.StatusCode != 403 {
		t.Fatalf("revoked principal replay expected 403, got %d", resp.StatusCode)
	}
	mu.Lock()
	revokedSet["u1"] = false
	mu.Unlock()

	// Graceful drain returns 503 SERVICE_DRAINING + Retry-After: 1.
	if err := hostMod.participant.Quiesce(t.Context()); err != nil {
		t.Fatal(err)
	}
	rDrain := req("GET", "/modules/alpha/css/site.css", "", "", "")
	if rDrain.StatusCode != 503 || rDrain.Header.Get("Retry-After") != "1" {
		t.Fatalf("drain expected 503 Retry-After:1, got %d %v", rDrain.StatusCode, rDrain.Header)
	}
	var prob pghttp.Problem
	_ = json.NewDecoder(rDrain.Body).Decode(&prob)
	rDrain.Body.Close()
	if prob.Code != "SERVICE_DRAINING" {
		t.Fatalf("expected SERVICE_DRAINING, got %q", prob.Code)
	}

	cancel()
	if err := <-runDone; err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM web_notes").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 32 {
		t.Fatalf("expected 32 committed notes, got %d", count)
	}
	var idemCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM pangolin_idempotency_results WHERE completed = 1").Scan(&idemCount); err != nil {
		t.Fatal(err)
	}
	if idemCount != 32 {
		t.Fatalf("expected 32 completed idempotency records, got %d", idemCount)
	}
}

func TestStandaloneOptInMatrix(t *testing.T) {
	// 1. Pure API: untouched VersionedRouter with zero Web packages.
	api := pghttp.NewVersionedRouter()
	v1, err := api.Group(pghttp.APIVersion{Name: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := v1.Handle("GET", "/items", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/items", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("X-Frame-Options") != "" {
		t.Fatalf("pure API altered: %d %v", w.Code, w.Header())
	}

	// 2. Static-only: standalone net/http without modules, DI, or UOW.
	mw, err := staticfiles.New(staticfiles.Config{FS: fstest.MapFS{"hello.txt": {Data: []byte("hi")}}, Prefix: "/static/"})
	if err != nil {
		t.Fatal(err)
	}
	ws := httptest.NewRecorder()
	mw(http.NotFoundHandler()).ServeHTTP(ws, httptest.NewRequest("GET", "/static/hello.txt", nil))
	if ws.Code != 200 || ws.Body.String() != "hi" {
		t.Fatalf("static-only failed: %d %q", ws.Code, ws.Body.String())
	}

	// 3. Views-only: standalone html/template rendering without HTTP/DI/UOW.
	eng, err := views.New(views.Config{
		FS:      fstest.MapFS{"only.html": {Data: []byte("hi {{.}}")}},
		Entries: []views.Entry{{Name: "only", Body: "only.html", Sample: "<b>"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := eng.Render("only", "<world>")
	if err != nil || string(out) != "hi &lt;world&gt;" {
		t.Fatalf("views-only failed: %q %v", out, err)
	}

	// 4. Pages-only: single module carrying only Pages/, no Controller or Layout.
	b, err := webassets.BuildOrdered([]webassets.ModuleSource{{
		Owner: "solo",
		ID:    "solo",
		FS:    fstest.MapFS{"Pages/One.html": {Data: []byte("solo-page")}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	pr, err := pages.NewRouter()
	if err != nil {
		t.Fatal(err)
	}
	if err := pr.Add(pages.Page{Owner: "solo", Pattern: "/solo", Get: http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		raw, _ := fs.ReadFile(b.Templates(), "Pages/solo/One.html")
		_, _ = rw.Write(raw)
	})}); err != nil {
		t.Fatal(err)
	}
	ph, err := pr.Build()
	if err != nil {
		t.Fatal(err)
	}
	wp := httptest.NewRecorder()
	ph.ServeHTTP(wp, httptest.NewRequest("GET", "/solo", nil))
	if wp.Code != 200 || wp.Body.String() != "solo-page" {
		t.Fatalf("pages-only failed: %d %q", wp.Code, wp.Body.String())
	}

	// 5. MVC-only: standalone mvc.Router.
	mr, err := mvc.NewRouter()
	if err != nil {
		t.Fatal(err)
	}
	if err := mr.Add(mvc.Route{Owner: "mvc", Method: "GET", Pattern: "/mvc-only", Handler: http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write([]byte("mvc-ok"))
	})}); err != nil {
		t.Fatal(err)
	}
	mh, err := mr.Build()
	if err != nil {
		t.Fatal(err)
	}
	wm := httptest.NewRecorder()
	mh.ServeHTTP(wm, httptest.NewRequest("GET", "/mvc-only", nil))
	if wm.Code != 200 || wm.Body.String() != "mvc-ok" {
		t.Fatalf("mvc-only failed: %d %q", wm.Code, wm.Body.String())
	}
}

func TestGeneratedScaffoldCompatibility(t *testing.T) {
	// Generate both tenant-only and organization-enabled profiles and verify
	// they contain the sealed readiness window and actually build and pass tests.
	for _, args := range [][]string{
		{"new", "web-tenant"},
		{"new", "web-org", "--with", "organization"},
	} {
		root := t.TempDir()
		var out strings.Builder
		cli := scaffold.CLI{Dir: root, Out: &out, Err: &out}
		if code := cli.Run(t.Context(), args); code != 0 {
			t.Fatalf("scaffold %v failed (%d): %s", args, code, out.String())
		}
		proj := filepath.Join(root, args[1])
		raw, err := os.ReadFile(filepath.Join(proj, "internal", "app", "app.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "root.serving = true") {
			t.Fatalf("generated app.go missing sealed readiness window")
		}
		for _, goArgs := range [][]string{
			{"-C", proj, "build", "./..."},
			{"-C", proj, "test", "-count=1", "./..."},
		} {
			cmd := exec.Command("go", goArgs...)
			if combined, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("scaffold %s go %v failed: %v\n%s", args[1], goArgs, err, combined)
			}
		}
	}
}
