package ucharness

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/internal/testkit/idp"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/authn"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

// HTTPApp wires a real test IdP, authn.Validator, tenancy.Resolver, scope.Registry,
// and transport/http.Endpoints + Pipeline for end-to-end HTTP tests.
type HTTPApp struct {
	IdP        *idp.Server
	IdPURL     string
	IdPClient  *http.Client
	JWKSFetches atomic.Int64
	Validator  *authn.Validator
	Resolver   *tenancy.Resolver
	Registry   *scope.Registry
	Endpoints  *phttp.Endpoints
	Config     phttp.EndpointConfig
	Audience   string
	Actors     *Actors
}

type handlerTransport struct {
	h          http.Handler
	onJWKS     func()
}

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/jwks.json" && t.onJWKS != nil {
		t.onJWKS()
	}
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

// HTTPAppOptions customizes HTTPApp assembly.
type HTTPAppOptions struct {
	Audience       string
	KeyPolicy      *authn.KeyPolicy
	MaxBodyBytes   int64
	Timeout        time.Duration
	Authorize      func(context.Context, string) error
	Rejected       func(context.Context, error)
	ScopeProviders []scope.ScopeProvider
	TenantHeader   string
}

// NewHTTPApp constructs a complete HTTP test stack backed by env (or memory authority if env is nil).
func NewHTTPApp(t *testing.T, env *Env, manager uow.UnitOfWorkManager, opts ...HTTPAppOptions) *HTTPApp {
	t.Helper()
	var opt HTTPAppOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.Audience == "" {
		opt.Audience = "pangolin-bookstore"
	}
	if opt.MaxBodyBytes <= 0 {
		opt.MaxBodyBytes = 1 << 20
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 5 * time.Second
	}
	if opt.TenantHeader == "" {
		opt.TenantHeader = "X-Tenant-ID"
	}

	idpURL := "http://test-idp.local"
	idpFixture, err := idp.New(idpURL)
	if err != nil {
		t.Fatalf("idp.New: %v", err)
	}

	app := &HTTPApp{
		IdP:      idpFixture,
		IdPURL:   idpURL,
		Audience: opt.Audience,
	}
	idpClient := &http.Client{
		Transport: handlerTransport{
			h: idpFixture.Handler(),
			onJWKS: func() {
				app.JWKSFetches.Add(1)
			},
		},
	}
	app.IdPClient = idpClient

	policy := authn.DefaultKeyPolicy()
	if opt.KeyPolicy != nil {
		policy = *opt.KeyPolicy
	}
	validator := authn.NewValidatorWithPolicy(idpURL, opt.Audience, idpURL+"/jwks.json", idpClient, policy)

	var actorsOpts []ActorsOption
	if len(opt.ScopeProviders) > 0 {
		actorsOpts = append(actorsOpts, WithScopeProviders(opt.ScopeProviders...))
	}
	actors := NewActors(t, env, actorsOpts...)

	authorizeFn := opt.Authorize
	if authorizeFn == nil {
		authorizeFn = func(ctx context.Context, perm string) error {
			return actors.Registry.Authorize(ctx, perm)
		}
	}

	epCfg := phttp.EndpointConfig{
		Timeout:      opt.Timeout,
		MaxBodyBytes: opt.MaxBodyBytes,
		Manager:      manager,
		Authenticate: validator.Authenticate,
		ResolveTenant: func(ctx context.Context, r *http.Request) (context.Context, error) {
			routeTenant := r.PathValue("tenant")
			headerTenant := r.Header.Get(opt.TenantHeader)
			return actors.Resolver.Resolve(ctx, routeTenant, headerTenant)
		},
		ResolveScope: func(ctx context.Context, r *http.Request) (context.Context, error) {
			_, tenant, ok := tenancy.Identity(ctx)
			if !ok {
				return ctx, scope.ErrRequired
			}
			kind := r.Header.Get("X-Scope-Kind")
			id := r.Header.Get("X-Scope-ID")
			ref := scope.ScopeRef{TenantID: tenant, Kind: kind, ID: id}
			if kind == "" && id == "" {
				ref = scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant}
			}
			return actors.Registry.Bind(ctx, ref)
		},
		Authorize: authorizeFn,
		Rejected:  opt.Rejected,
	}

	ep, err := phttp.NewEndpoints(epCfg)
	if err != nil {
		t.Fatalf("phttp.NewEndpoints: %v", err)
	}

	app.Validator = validator
	app.Resolver = actors.Resolver
	app.Registry = actors.Registry
	app.Endpoints = ep
	app.Config = epCfg
	app.Actors = actors
	return app
}

// IssueToken mints a real RS256 JWT from the test IdP and ensures tenant membership if active.
func (a *HTTPApp) IssueToken(t *testing.T, subject, tenantID string) string {
	t.Helper()
	a.Actors.ensureActive(t, tenantID, scope.PrincipalRef{ID: subject, Kind: "user"})
	return a.IssueRawToken(t, subject, tenantID)
}

// IssueRawToken mints a real RS256 JWT from the test IdP without seeding tenant membership.
func (a *HTTPApp) IssueRawToken(t *testing.T, subject, tenantID string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{
		"subject":   subject,
		"tenant_id": tenantID,
	})
	resp, err := a.IdPClient.Post(a.IdPURL+"/token", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /token: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /token status %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode /token: %v", err)
	}
	return out.AccessToken
}

// RotateKey triggers key rotation on the test IdP.
func (a *HTTPApp) RotateKey(t *testing.T) {
	t.Helper()
	resp, err := a.IdPClient.Post(a.IdPURL+"/rotate", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /rotate: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("POST /rotate status %d", resp.StatusCode)
	}
}
