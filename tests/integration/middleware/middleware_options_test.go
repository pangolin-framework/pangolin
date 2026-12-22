package middleware_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
	rt "github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
	_ "modernc.org/sqlite"
)

type apiConfig struct {
	MaxBurst int
	Tags     []string
}

func cloneAPIConfig(c apiConfig) apiConfig {
	c.Tags = append([]string(nil), c.Tags...)
	return c
}

type headerStamp struct {
	opts options.Options[apiConfig]
}

func (s *headerStamp) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := s.opts.Value()
		w.Header().Set("X-Burst", fmt.Sprint(v.MaxBurst))
		if _, ok := scope.Current(r.Context()); ok {
			panic("outer middleware must not observe inner scope binding")
		}
		next.ServeHTTP(w, r)
	})
}

type noteHandler struct {
	mgr uow.UnitOfWorkManager
	h   http.Handler
}

func (h *noteHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.h.ServeHTTP(w, r)
}

type staticVerifier struct{}

func (staticVerifier) Kind() string { return identity.BearerKind }
func (staticVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{ID: "u1", Kind: "user"},
		Tenant:    "t1",
		Method:    identity.MethodJWT,
	}, nil
}

type integrationModule struct {
	db      *sql.DB
	mgr     uow.UnitOfWorkManager
	useMw   func(*pghttp.Application) error
	handle  func(*pghttp.Application, string, ...pghttp.Middleware) error
	handler http.Handler
	ready   chan struct{}
}

func (m *integrationModule) Configure(b module.RootBuilder) error {
	if err := options.Add(b, options.Spec[apiConfig]{
		Defaults: func() apiConfig { return apiConfig{MaxBurst: 10, Tags: []string{"default"}} },
		Clone:    cloneAPIConfig,
		Bind: func(r config.Reader, c *apiConfig) error {
			if raw, ok := r.Lookup("api.max_burst"); ok {
				if raw == "42" {
					c.MaxBurst = 42
				} else {
					return options.NewFieldError("api.max_burst", "invalid")
				}
			}
			return nil
		},
		Validate: func(c apiConfig) error {
			if c.MaxBurst <= 0 {
				return options.NewFieldError("api.max_burst", "non_positive")
			}
			return nil
		},
	}); err != nil {
		return err
	}
	if err := module.AddOperation(b.Services(), func(o options.Options[apiConfig]) *headerStamp {
		return &headerStamp{opts: o}
	}); err != nil {
		return err
	}
	if err := module.AddOperation(b.Services(), func() (*noteHandler, error) {
		pipe, err := identity.NewPipeline(staticVerifier{})
		if err != nil {
			return nil, err
		}
		sr := scope.NewTenantResolver(func(ctx context.Context) (scope.PrincipalRef, string, bool) {
			return identity.Identity(ctx)
		})
		ep, err := pghttp.NewEndpoints(pghttp.EndpointConfig{
			Timeout:                5 * time.Second,
			MaxBodyBytes:           256,
			Manager:                m.mgr,
			AuthenticateCredential: pipe.AuthenticateCredential,
			ResolveTenant:          func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
			ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
				return sr.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
			},
			Authorize: func(context.Context, string) error { return nil },
		})
		if err != nil {
			return nil, err
		}
		cmd, err := pghttp.CommandEndpoint(ep, func(ctx context.Context, in pghttp.Input[struct {
			ID   string `json:"id"`
			Fail bool   `json:"fail"`
		}]) (map[string]string, error) {
			ex, err := database.Current(ctx)
			if err != nil {
				return nil, err
			}
			if _, err := ex.Exec(ctx, "INSERT INTO notes (id, tenant_id) VALUES (?, ?)", in.Body.ID, "t1"); err != nil {
				return nil, err
			}
			if in.Body.Fail {
				return nil, errors.New("rollback-me")
			}
			return map[string]string{"id": in.Body.ID}, nil
		}, pghttp.WithPermission("notes.write"))
		if err != nil {
			return nil, err
		}
		return &noteHandler{mgr: m.mgr, h: cmd}, nil
	}); err != nil {
		return err
	}
	var err error
	m.useMw, err = pghttp.BindService[integrationModule, *headerStamp](b)
	if err != nil {
		return err
	}
	m.handle, err = pghttp.BindHandler[integrationModule, *noteHandler](b)
	return err
}

func (m *integrationModule) Start(ctx context.Context, r module.Runtime) error {
	p := pghttp.NewServerParticipant(nil)
	if err := rt.RegisterParticipant(r, p); err != nil {
		return err
	}
	a, err := pghttp.NewApplicationWithRuntime(r)
	if err != nil {
		return err
	}
	proxy, err := pghttp.NewClientResolver([]string{"10.0.0.0/8"})
	if err != nil {
		return err
	}
	if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil {
		return err
	}
	if err := m.useMw(a); err != nil {
		return err
	}
	g := a.Group()
	if err := g.Use(pghttp.SecurityHeaders(pghttp.DefaultSecurityHeadersConfig())); err != nil {
		return err
	}
	if err := m.handle(g, "POST /notes"); err != nil {
		return err
	}
	h, err := a.Build()
	if err != nil {
		return err
	}
	m.handler = p.Wrap(h)
	return nil
}

func TestEndToEndSQLiteMiddlewareAndOptions(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "mw.sqlite")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath, MaxOpen: 1, Key: "sqlite-mw-test"})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE notes (id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL)`); err != nil {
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

	mod := &integrationModule{db: db, mgr: mgr, ready: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- app.Run(ctx, mod,
			app.Sources(config.Source{Name: "cli", Values: map[string]string{"api.max_burst": "42"}}),
			app.OnReady(func() { close(mod.ready) }),
		)
	}()
	<-mod.ready

	// Commit persists row and targeted group adds security headers.
	req := httptest.NewRequest("POST", "/notes", strings.NewReader(`{"id":"ok-1","fail":false}`))
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	mod.handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("X-Burst") != "42" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("commit code=%d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
	}

	// Rollback leaves row absent.
	req = httptest.NewRequest("POST", "/notes", strings.NewReader(`{"id":"rb-1","fail":true}`))
	req.Header.Set("Authorization", "Bearer tok")
	w = httptest.NewRecorder()
	mod.handler.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("rollback code=%d body=%s", w.Code, w.Body.String())
	}

	// 32 concurrent commits against SQLite MaxOpen(1) serialize safely through UOW.
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := range 32 {
		wg.Go(func() {
			r := httptest.NewRequest("POST", "/notes", strings.NewReader(fmt.Sprintf(`{"id":"c-%d","fail":false}`, i)))
			r.Header.Set("Authorization", "Bearer tok")
			rw := httptest.NewRecorder()
			mod.handler.ServeHTTP(rw, r)
			if rw.Code != http.StatusOK || rw.Header().Get("X-Burst") != "42" {
				errs <- fmt.Errorf("id=c-%d code=%d body=%s", i, rw.Code, rw.Body.String())
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	cancel()
	if err := <-runDone; err != nil {
		t.Fatal(err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM notes").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 33 {
		t.Fatalf("expected 33 committed rows (1 + 32), got %d", count)
	}
}

func TestOfficialMiddlewareCompositionSemantics(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC))

	// 1. ClientMiddleware + IP rate limit (ordered vs reversed).
	proxy, err := pghttp.NewClientResolver([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ordered := range []bool{true, false} {
		store := ratelimit.NewMemoryStore()
		eng, err := ratelimit.NewEngine(store, []ratelimit.Rule{{
			Name: "ip", Dimension: ratelimit.DimensionIP, Algorithm: ratelimit.SlidingWindow, Limit: 1, Window: time.Minute,
		}}, ratelimit.WithClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		a := pghttp.NewApplication()
		if ordered {
			_ = a.Use(pghttp.ClientMiddleware(proxy))
			_ = a.Use(ratelimit.Middleware(eng))
		} else {
			_ = a.Use(ratelimit.Middleware(eng))
			_ = a.Use(pghttp.ClientMiddleware(proxy))
		}
		h, err := a.BuildAround(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		if err != nil {
			t.Fatal(err)
		}
		send := func() int {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = "10.0.0.2:1234"
			r.Header.Set("X-Forwarded-For", "203.0.113.9")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w.Code
		}
		first, second := send(), send()
		if ordered && (first != 204 || second != 429) {
			t.Fatalf("ordered expected 204,429 got %d,%d", first, second)
		}
		if !ordered && (first != 204 || second != 204) {
			t.Fatalf("reversed expected IP rule skipped (204,204) got %d,%d", first, second)
		}
	}

	// 2. propagation.Middleware + RequireFeatureMiddleware (ordered vs reversed).
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	keyStore, err := keyring.NewMemoryStore(keyring.Key{
		ID:        "k1",
		Purpose:   propagation.PurposePropagation,
		Algorithm: keyring.AlgHS256,
		State:     keyring.StateActive,
		Material:  keyring.NewSecretBytes(secret),
	})
	if err != nil {
		t.Fatal(err)
	}
	ring, err := keyring.NewManager(keyStore, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := propagation.NewSigner(ring, "gateway", propagation.WithAllowedCallers("gateway"), propagation.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	sr := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "u1", Kind: "user"}, "t1", true
	})
	tok, err := signer.Sign(t.Context(), propagation.Claims{
		CallerService: "gateway",
		IssuedAt:      clk.Now().Unix(),
		ExpiresAt:     clk.Now().Add(time.Minute).Unix(),
		Principal:     scope.PrincipalRef{ID: "u1", Kind: "user"},
		TenantID:      "t1",
		Scope:         scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	fb := features.NewDefinitionBuilder()
	fb.AddGroup(features.Group{Name: "core"})
	fb.Add(features.FeatureDefinition{Name: "beta", Group: "core", Kind: features.Toggle, DefaultValue: "true"})
	freg, err := fb.Build()
	if err != nil {
		t.Fatal(err)
	}
	eval, err := features.NewPlanEvaluator(freg, features.NewMemoryEditionStore(), nil)
	if err != nil {
		t.Fatal(err)
	}
	pmw, err := propagation.Middleware(propagation.MiddlewareConfig{Signer: signer, ScopeResolver: sr})
	if err != nil {
		t.Fatal(err)
	}
	for _, ordered := range []bool{true, false} {
		a := pghttp.NewApplication()
		if ordered {
			_ = a.Use(pmw)
			_ = a.Use(features.RequireFeatureMiddleware(eval, "beta"))
		} else {
			_ = a.Use(features.RequireFeatureMiddleware(eval, "beta"))
			_ = a.Use(pmw)
		}
		h, err := a.BuildAround(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/internal", nil)
		r.Header.Set(propagation.HeaderContext, tok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if ordered && w.Code != http.StatusNoContent {
			t.Fatalf("ordered propagation+feature expected 204, got %d %s", w.Code, w.Body.String())
		}
		if !ordered && w.Code != http.StatusForbidden {
			t.Fatalf("reversed feature+propagation expected 403, got %d %s", w.Code, w.Body.String())
		}
	}

	// 3. i18n outer locale negotiation works without binding.
	vb := vfs.NewBuilder()
	if err := vb.Mount("locales/app", fstest.MapFS{
		"en.json":    {Data: []byte(`{"hello":"Hello"}`)},
		"zh-TW.json": {Data: []byte(`{"hello":"你好"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	mgr, err := i18n.NewManager(vb.Build(), "en", []string{"en", "zh-TW"}, []i18n.Resource{
		{Name: "app", VirtualPath: "locales/app"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := pghttp.NewApplication()
	_ = a.Use(i18n.Middleware(mgr))
	h, err := a.BuildAround(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc, _ := i18n.LocaleFromContext(r.Context())
		w.Header().Set("X-Locale", loc)
		w.WriteHeader(http.StatusNoContent)
	}))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Language", "zh-TW")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || w.Header().Get("X-Locale") != "zh-TW" {
		t.Fatalf("i18n code=%d locale=%q", w.Code, w.Header().Get("X-Locale"))
	}

	// 4. Default BuildAround preserves existing handler with zero injected security headers.
	plain := pghttp.NewApplication()
	existing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.WriteHeader(http.StatusNoContent)
	})
	wrapped, err := plain.BuildAround(existing)
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	wrapped.ServeHTTP(w, httptest.NewRequest("GET", "/oidc/authorize", nil))
	if w.Header().Get("Content-Security-Policy") != "default-src 'none'" || w.Header().Get("X-Frame-Options") != "" {
		t.Fatalf("default BuildAround altered headers: %v", w.Header())
	}
}
