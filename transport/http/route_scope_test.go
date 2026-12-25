package http_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

type routeScopeProv struct {
	public map[scope.ScopeRef]bool
}

func (p *routeScopeProv) Kinds() []string { return []string{"git.repo"} }
func (p *routeScopeProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "rev-1"}, nil
}
func (p *routeScopeProv) ResolveAnonymous(_ context.Context, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	if !p.public[ref] {
		return scope.ScopeBinding{}, scope.ErrDenied
	}
	return scope.ScopeBinding{
		Ref:               ref,
		Principal:         scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous},
		AuthorityRevision: "anon-v1",
	}, nil
}
func (p *routeScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type routeNoopRes struct{}

func (routeNoopRes) DatabaseKey() string       { return "route-noop" }
func (routeNoopRes) RequiresTransaction() bool { return false }
func (routeNoopRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, routeNoopTx{}, nil
}

type routeNoopTx struct{}

func (routeNoopTx) Commit(context.Context) error   { return nil }
func (routeNoopTx) Rollback(context.Context) error { return nil }

type routeBearerVerifier struct{}

func (routeBearerVerifier) Kind() string { return identity.BearerKind }
func (routeBearerVerifier) Verify(_ context.Context, c identity.Credential) (identity.Result, error) {
	if c.Value == "good-token" {
		return identity.Result{
			Status:    identity.StatusAuthenticated,
			Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "alice"},
			Tenant:    "t1",
			Method:    identity.MethodJWT,
		}, nil
	}
	return identity.Result{}, identity.ErrUnauthenticated
}

func TestRouteScopeResolverRenameConflictAndAnonymousReadOnly(t *testing.T) {
	repo1 := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "uuid-1"}
	repo2 := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "uuid-2"}
	prov := &routeScopeProv{public: map[scope.ScopeRef]bool{repo1: true}}
	reg, err := scope.NewRegistry(identity.Identity, prov)
	if err != nil {
		t.Fatal(err)
	}

	slugs := map[string]scope.ScopeRef{"acme/backend": repo1}
	var lookups atomic.Int64
	clk := clock.NewFake(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	resolver, err := pghttp.NewRouteScopeResolver(pghttp.RouteScopeConfig{
		Registry:         reg,
		Clock:            clk,
		CacheTTL:         time.Minute,
		NegativeCacheTTL: 10 * time.Second,
		MaxCacheEntries:  8,
		Lookup: func(_ context.Context, tenantID string, r *http.Request) (scope.ScopeRef, string, error) {
			lookups.Add(1)
			ref, ok := slugs[r.PathValue("slug")]
			if !ok {
				return scope.ScopeRef{}, "", nil
			}
			ref.TenantID = tenantID
			return ref, "v1", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	pipe, _ := identity.NewPipeline(routeBearerVerifier{})
	mgr, _ := uow.NewManager(routeNoopRes{}, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	ep, err := pghttp.NewEndpoints(pghttp.EndpointConfig{
		Timeout:      time.Second,
		MaxBodyBytes: 4096,
		Manager:      mgr,
		Authenticate: func(ctx context.Context, token string) (context.Context, error) {
			return pipe.AuthenticateCredential(ctx, identity.Credential{Kind: identity.BearerKind, Value: token})
		},
		ResolveTenant: func(ctx context.Context, _ *http.Request) (context.Context, error) { return ctx, nil },
		ResolveScope:  resolver.Resolve,
		Authorize:     func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	// CommandEndpoint MUST reject WithAnonymousAllowed at construction.
	if _, err := pghttp.CommandEndpoint(ep, func(context.Context, pghttp.Input[struct{}]) (string, error) {
		return "ok", nil
	}, pghttp.WithPermission("repo.write"), pghttp.WithAnonymousAllowed(func(*http.Request) (string, error) {
		return "t1", nil
	})); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatalf("CommandEndpoint must reject WithAnonymousAllowed, got %v", err)
	}

	// QueryEndpoint with anonymous opt-in.
	readHandler, err := pghttp.QueryEndpoint(ep, func(ctx context.Context, _ pghttp.QueryInput) (string, error) {
		b, _ := scope.Current(ctx)
		return b.Ref.ID + ":" + b.Principal.Kind, nil
	}, pghttp.WithPermission("repo.read"), pghttp.WithAnonymousAllowed(func(*http.Request) (string, error) {
		return "t1", nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /repos/{slug...}", readHandler)

	// 1. Anonymous read of Public repo1 succeeds and hits cache on second call.
	req := httptest.NewRequest(http.MethodGet, "/repos/acme/backend", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "uuid-1:anonymous") {
		t.Fatalf("public anon read = %d %s", rec.Code, rec.Body.String())
	}
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/repos/acme/backend", nil))
	if lookups.Load() != 1 {
		t.Fatalf("expected cache hit (1 lookup), got %d", lookups.Load())
	}

	// 2. Invalid bearer token MUST NOT fall back to anonymous (401).
	badTok := httptest.NewRequest(http.MethodGet, "/repos/acme/backend", nil)
	badTok.Header.Set("Authorization", "Bearer bad-token")
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badTok)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token must return 401, got %d %s", badRec.Code, badRec.Body.String())
	}

	// 3. Conflicting X-Scope-ID header returns 400 SCOPE_HINT_CONFLICT.
	conflict := httptest.NewRequest(http.MethodGet, "/repos/acme/backend", nil)
	conflict.Header.Set("X-Scope-ID", "other-uuid")
	conflictRec := httptest.NewRecorder()
	mux.ServeHTTP(conflictRec, conflict)
	if conflictRec.Code != http.StatusBadRequest || !strings.Contains(conflictRec.Body.String(), "SCOPE_HINT_CONFLICT") {
		t.Fatalf("header conflict = %d %s", conflictRec.Code, conflictRec.Body.String())
	}

	// 4. Rename repo1 -> legacy, reuse acme/backend for private repo2, invalidate -> zero cross-read!
	slugs["acme/legacy"] = repo1
	slugs["acme/backend"] = repo2
	resolver.InvalidateScope(repo1)
	// Anonymous read on private repo2 MUST fail (403).
	privRec := httptest.NewRecorder()
	mux.ServeHTTP(privRec, httptest.NewRequest(http.MethodGet, "/repos/acme/backend", nil))
	if privRec.Code != http.StatusForbidden {
		t.Fatalf("private repo2 anonymous read must return 403, got %d %s", privRec.Code, privRec.Body.String())
	}
	// Authenticated read on reused slug acme/backend resolves strictly to uuid-2 (not cached uuid-1!).
	authReq := httptest.NewRequest(http.MethodGet, "/repos/acme/backend", nil)
	authReq.Header.Set("Authorization", "Bearer good-token")
	authRec := httptest.NewRecorder()
	mux.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK || !strings.Contains(authRec.Body.String(), "uuid-2:user") {
		t.Fatalf("reused slug read = %d %s", authRec.Code, authRec.Body.String())
	}

	// InvalidateTenant & negative cache branch.
	resolver.InvalidateTenant("t1")
	missRec := httptest.NewRecorder()
	mux.ServeHTTP(missRec, httptest.NewRequest(http.MethodGet, "/repos/acme/nope", nil))
	if missRec.Code != http.StatusForbidden {
		t.Fatalf("missing slug expected 403, got %d", missRec.Code)
	}
	resolver.InvalidateAll()
}
