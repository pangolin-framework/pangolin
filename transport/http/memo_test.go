package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

type spyMemoAuthority struct {
	calls atomic.Int32
}

func (s *spyMemoAuthority) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	s.calls.Add(1)
	return "rev-1", nil
}

func TestPipelineAndEndpointsDeduplicateAuthorityCheckPerRequest(t *testing.T) {
	spy := &spyMemoAuthority{}
	cachedAuth, err := tenancy.NewCachedAuthority(spy, kcache.Nop())
	if err != nil {
		t.Fatal(err)
	}
	principal := scope.PrincipalRef{ID: "alice", Kind: "user"}
	authIDFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return principal, "tenant-a", true
	}
	tenantResolver, err := tenancy.NewResolver(authIDFn, cachedAuth)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority:  cachedAuth,
		Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(&pipelineResource{}, uow.DefaultOptions{
		DefaultTimeout:      time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	tenantRef := scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"}

	t.Run("pipeline-readonly", func(t *testing.T) {
		spy.calls.Store(0)
		p, err := NewPipeline(PipelineOptions{
			Timeout:      time.Second,
			MaxBodyBytes: 64,
			ReadOnly:     true,
			Manager:      mgr,
			Authenticate: func(c context.Context, _ string) (context.Context, error) { return c, nil },
			ResolveTenant: func(c context.Context, _ *http.Request) (context.Context, error) {
				return tenantResolver.Resolve(c, "", "")
			},
			ResolveScope: func(c context.Context, _ *http.Request) (context.Context, error) {
				return reg.Bind(c, tenantRef)
			},
			Entry:  func(context.Context) error { return nil },
			Decode: func([]byte) (any, error) { return struct{}{}, nil },
			Work: func(c context.Context, _ any) (any, error) {
				b, ok := scope.Current(c)
				if !ok {
					return nil, scope.ErrDenied
				}
				if _, aerr := reg.Admit(c, b); aerr != nil {
					return nil, aerr
				}
				return map[string]bool{"ok": true}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		for reqIdx := int32(1); reqIdx <= 2; reqIdx++ {
			r := httptest.NewRequest(http.MethodPost, "/memo", strings.NewReader("{}"))
			r.Header.Set("Authorization", "Bearer valid")
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("req %d failed: %d %s", reqIdx, w.Code, w.Body.String())
			}
			if got := spy.calls.Load(); got != reqIdx {
				t.Fatalf("req %d: expected %d total spy.Check calls across ResolveTenant->Bind->Admit, got %d", reqIdx, reqIdx, got)
			}
		}
	})

	t.Run("pipeline-command-bypasses-memo-in-write-tx", func(t *testing.T) {
		spy.calls.Store(0)
		p, err := NewPipeline(PipelineOptions{
			Timeout:      time.Second,
			MaxBodyBytes: 64,
			ReadOnly:     false,
			Manager:      mgr,
			Authenticate: func(c context.Context, _ string) (context.Context, error) { return c, nil },
			ResolveTenant: func(c context.Context, _ *http.Request) (context.Context, error) {
				return tenantResolver.Resolve(c, "", "")
			},
			ResolveScope: func(c context.Context, _ *http.Request) (context.Context, error) {
				return reg.Bind(c, tenantRef)
			},
			Entry:  func(context.Context) error { return nil },
			Decode: func([]byte) (any, error) { return struct{}{}, nil },
			Work: func(c context.Context, _ any) (any, error) {
				b, ok := scope.Current(c)
				if !ok {
					return nil, scope.ErrDenied
				}
				if _, aerr := reg.Admit(c, b); aerr != nil {
					return nil, aerr
				}
				return map[string]bool{"ok": true}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		for reqIdx := int32(1); reqIdx <= 2; reqIdx++ {
			r := httptest.NewRequest(http.MethodPost, "/memo", strings.NewReader("{}"))
			r.Header.Set("Authorization", "Bearer valid")
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("req %d failed: %d %s", reqIdx, w.Code, w.Body.String())
			}
			// ResolveTenant+Bind share 1 memoized call; Admit inside ReadWrite tx intentionally bypasses memo (+1).
			if got := spy.calls.Load(); got != reqIdx*2 {
				t.Fatalf("req %d: expected %d spy.Check calls (1 pre-tx memo + 1 write-tx live check), got %d", reqIdx, reqIdx*2, got)
			}
		}
	})

	t.Run("endpoints", func(t *testing.T) {
		spy.calls.Store(0)
		ep, err := NewEndpoints(EndpointConfig{
			Timeout:      time.Second,
			MaxBodyBytes: 64,
			Manager:      mgr,
			AuthenticateCredential: func(c context.Context, _ identity.Credential) (context.Context, error) {
				return c, nil
			},
			ResolveTenant: func(c context.Context, _ *http.Request) (context.Context, error) {
				return tenantResolver.Resolve(c, "", "")
			},
			ResolveScope: func(c context.Context, _ *http.Request) (context.Context, error) {
				return reg.Bind(c, tenantRef)
			},
			Authorize: func(context.Context, string) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		handler, err := QueryEndpoint(ep, func(c context.Context, _ QueryInput) (map[string]bool, error) {
			b, ok := scope.Current(c)
			if !ok {
				return nil, scope.ErrDenied
			}
			if _, aerr := reg.Admit(c, b); aerr != nil {
				return nil, aerr
			}
			return map[string]bool{"ok": true}, nil
		}, WithEntry(func(context.Context) error { return nil }))
		if err != nil {
			t.Fatal(err)
		}
		for reqIdx := int32(1); reqIdx <= 2; reqIdx++ {
			r := httptest.NewRequest(http.MethodGet, "/memo", nil)
			r.Header.Set("Authorization", "Bearer valid")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("req %d failed: %d %s", reqIdx, w.Code, w.Body.String())
			}
			if got := spy.calls.Load(); got != reqIdx {
				t.Fatalf("req %d: expected %d total spy.Check calls across ResolveTenant->Bind->Admit, got %d", reqIdx, reqIdx, got)
			}
		}
	})
}

func TestRequestMemoClearedByDetachAndImpersonation(t *testing.T) {
	memoKey, err := kcache.NewKey("http", "tenant-a", "memo", "probe")
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := identity.NewPipeline(memoStubVerifier{})
	if err != nil {
		t.Fatal(err)
	}
	base, err := pipe.AuthenticateCredential(context.Background(), identity.Credential{Kind: identity.BearerKind, Value: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	reqCtx := kcache.WithRequestMemo(base)
	kcache.MemoSet(reqCtx, memoKey, "secret-actor-memo")
	if v, ok := kcache.MemoGet[string](reqCtx, memoKey); !ok || v != "secret-actor-memo" {
		t.Fatal("expected memo entry active before Detach/Impersonate")
	}

	detached := uow.Detach(reqCtx)
	if _, ok := kcache.MemoGet[string](detached, memoKey); ok {
		t.Fatal("uow.Detach must clear active request memo")
	}

	imp := &identity.Impersonator{
		Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
		Audit:     func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	}
	impCtx, err := imp.Impersonate(reqCtx, identity.ImpersonationRequest{
		Target: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "bob"},
		Tenant: "tenant-a",
		Reason: "support",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := kcache.MemoGet[string](impCtx, memoKey); ok {
		t.Fatal("Impersonate must clear active request memo via registered cleaner")
	}
}

type memoStubVerifier struct{}

func (memoStubVerifier) Kind() string { return identity.BearerKind }
func (memoStubVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "admin"},
		Tenant:    "tenant-a",
		Method:    identity.MethodJWT,
	}, nil
}
