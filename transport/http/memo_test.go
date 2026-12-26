package http

import (
	"context"
	"errors"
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
	calls  atomic.Int32
	denied atomic.Bool
}

func (s *spyMemoAuthority) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	s.calls.Add(1)
	if s.denied.Load() {
		return "", scope.ErrDenied
	}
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
		spy.denied.Store(false)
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
			Work: func(context.Context, any) (any, error) {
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
			// ResolveTenant + Scope.Bind + ReadOnly UOW Admit all share the single request memo.
			if got := spy.calls.Load(); got != reqIdx {
				t.Fatalf("req %d: expected %d spy.Check calls across ResolveTenant->Bind->ReadOnly Admit, got %d", reqIdx, reqIdx, got)
			}
		}
	})

	t.Run("pipeline-command-bypasses-memo-in-readwrite-admit", func(t *testing.T) {
		spy.calls.Store(0)
		spy.denied.Store(false)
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
			Work: func(context.Context, any) (any, error) {
				// No artificial reg.Admit call: uow.Within(ReadWrite)'s built-in scope.Admit must re-check live authority.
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
			// 1 call shared by ResolveTenant+Bind + 1 live check by ReadWrite root uow.Within scope.Admit = 2/req.
			if got := spy.calls.Load(); got != reqIdx*2 {
				t.Fatalf("req %d: expected %d spy.Check calls (1 pre-tx memo + 1 ReadWrite Admit live check), got %d", reqIdx, reqIdx*2, got)
			}
		}
	})

	t.Run("endpoints-query", func(t *testing.T) {
		spy.calls.Store(0)
		spy.denied.Store(false)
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
		handler, err := QueryEndpoint(ep, func(context.Context, QueryInput) (map[string]bool, error) {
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
				t.Fatalf("req %d: expected %d spy.Check calls across ResolveTenant->Bind->Query Admit, got %d", reqIdx, reqIdx, got)
			}
		}
	})

	t.Run("endpoints-command-bypasses-memo-in-readwrite-admit", func(t *testing.T) {
		spy.calls.Store(0)
		spy.denied.Store(false)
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
		handler, err := CommandEndpoint(ep, func(context.Context, Input[struct{}]) (map[string]bool, error) {
			return map[string]bool{"ok": true}, nil
		}, WithEntry(func(context.Context) error { return nil }))
		if err != nil {
			t.Fatal(err)
		}
		for reqIdx := int32(1); reqIdx <= 2; reqIdx++ {
			r := httptest.NewRequest(http.MethodPost, "/memo", strings.NewReader("{}"))
			r.Header.Set("Authorization", "Bearer valid")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("req %d failed: %d %s", reqIdx, w.Code, w.Body.String())
			}
			if got := spy.calls.Load(); got != reqIdx*2 {
				t.Fatalf("req %d: expected %d spy.Check calls (1 pre-tx memo + 1 ReadWrite Admit live check), got %d", reqIdx, reqIdx*2, got)
			}
		}
	})

	t.Run("readwrite-uow-rejects-revoked-authority-despite-warm-request-memo", func(t *testing.T) {
		spy.calls.Store(0)
		spy.denied.Store(false)
		reqCtx := kcache.WithRequestMemo(context.Background())
		tCtx, err := tenantResolver.Resolve(reqCtx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		bound, err := reg.Bind(tCtx, tenantRef)
		if err != nil {
			t.Fatal(err)
		}
		// Revoke AFTER Bind populated RequestMemo on the same context.
		spy.denied.Store(true)
		err = mgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error {
			t.Fatal("ReadWrite callback must never execute after concurrent revocation")
			return nil
		})
		if !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("ReadWrite uow.Within must reject revoked authority despite warm memo: got %v", err)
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
