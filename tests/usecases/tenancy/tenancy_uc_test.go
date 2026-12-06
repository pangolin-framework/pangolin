package tenancy_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	phttp "github.com/pangolin-framework/pangolin/transport/http"
)

func TestUC_TEN_01_HintMismatchWithPrincipalRejectedBeforeBusinessAccess(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ten_01")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()
	app := ucharness.NewHTTPApp(t, env, mgr)

	var handlerRan atomic.Int64
	epHandler, err := phttp.CommandEndpoint[struct{}, map[string]string](
		app.Endpoints,
		func(context.Context, phttp.Input[struct{}]) (map[string]string, error) {
			handlerRan.Add(1)
			return map[string]string{"ok": "1"}, nil
		},
		phttp.WithEntry(func(context.Context) error { return nil }),
	)
	if err != nil {
		t.Fatalf("CommandEndpoint: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST /tenants/{tenant}/items", epHandler)

	tokAlpha := app.IssueToken(t, "alice", "t-alpha")
	// Even if alice is also a member of t-beta, her token's tenant_id claim is t-alpha!
	app.Actors.GrantTenant(t, "t-beta", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)

	t.Run("negative-header-or-route-tenant-mismatch-rejected-before-handler", func(t *testing.T) {
		// Header X-Tenant-ID: t-beta while JWT tenant is t-alpha.
		handlerRan.Store(0)
		req1 := httptest.NewRequest(http.MethodPost, "/tenants/t-alpha/items", strings.NewReader(`{}`))
		req1.Header.Set("Authorization", "Bearer "+tokAlpha)
		req1.Header.Set("X-Tenant-ID", "t-beta")
		rec1 := httptest.NewRecorder()
		mux.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusBadRequest && rec1.Code != http.StatusForbidden {
			t.Fatalf("header mismatch status=%d body=%s", rec1.Code, rec1.Body.String())
		}
		if handlerRan.Load() != 0 {
			t.Fatalf("handler ran %d times on header mismatch", handlerRan.Load())
		}

		// Route {tenant}=t-beta while JWT tenant is t-alpha.
		handlerRan.Store(0)
		req2 := httptest.NewRequest(http.MethodPost, "/tenants/t-beta/items", strings.NewReader(`{}`))
		req2.Header.Set("Authorization", "Bearer "+tokAlpha)
		rec2 := httptest.NewRecorder()
		mux.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusForbidden && rec2.Code != http.StatusBadRequest {
			t.Fatalf("route mismatch status=%d body=%s", rec2.Code, rec2.Body.String())
		}
		if handlerRan.Load() != 0 {
			t.Fatalf("handler ran %d times on route mismatch", handlerRan.Load())
		}
	})

	t.Run("happy-matching-route-and-header-succeeds", func(t *testing.T) {
		handlerRan.Store(0)
		req := httptest.NewRequest(http.MethodPost, "/tenants/t-alpha/items", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tokAlpha)
		req.Header.Set("X-Tenant-ID", "t-alpha")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || handlerRan.Load() != 1 {
			t.Fatalf("matching hints status=%d calls=%d body=%s", rec.Code, handlerRan.Load(), rec.Body.String())
		}
	})

	t.Run("boundary-case-variant-hint-T-ALPHA-rejected-for-t-alpha-token", func(t *testing.T) {
		handlerRan.Store(0)
		req := httptest.NewRequest(http.MethodPost, "/tenants/T-ALPHA/items", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tokAlpha)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK || handlerRan.Load() != 0 {
			t.Fatalf("case-variant tenant hint should be rejected (status=%d calls=%d)", rec.Code, handlerRan.Load())
		}
	})
}

func TestUC_TEN_02_ActiveMembershipInstallsBindingAndReadableByIdentity(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		actors := ucharness.NewActors(t, env)

		t.Run("happy-active-member-installs-tenancy-identity", func(t *testing.T) {
			ctx := actors.AsUser(t, "t-alpha", "alice")
			prin, ten, ok := tenancy.Identity(ctx)
			if !ok || prin.ID != "alice" || prin.Kind != identity.PrincipalUser || ten != "t-alpha" {
				t.Fatalf("tenancy.Identity = (%+v, %q, %v)", prin, ten, ok)
			}
			// Independent Observer confirms membership row exists.
			tbl := env.Observer.Table("pangolin_security", "tenant_memberships")
			if cnt := env.Observer.Count(t, tbl, "tenant_id='t-alpha' AND principal_id='alice' AND state='active'"); cnt != 1 {
				t.Fatalf("expected 1 active membership row, got %d", cnt)
			}
		})

		t.Run("negative-non-member-denied-and-identity-not-installed", func(t *testing.T) {
			ctx, err := actors.TryAsUser(context.Background(), "t-beta", "stranger")
			if !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("non-member TryAsUser err = %v, want ErrDenied", err)
			}
			if _, _, ok := tenancy.Identity(ctx); ok {
				t.Fatal("tenancy.Identity must be false when rejected")
			}
		})

		t.Run("boundary-case-variant-tenant-requires-exact-membership", func(t *testing.T) {
			// alice is active in t-alpha, NOT in T-ALPHA.
			if _, err := actors.TryAsUser(context.Background(), "T-ALPHA", "alice"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("T-ALPHA TryAsUser for t-alpha member err = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_TEN_03_RevokedOrSuspendedTenantDenied(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.SQLite, ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		actors := ucharness.NewActors(t, env)

		// Seed active, then revoke.
		actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 1)
		actors.RevokeTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"})

		t.Run("negative-revoked-membership-denied", func(t *testing.T) {
			ctx, err := actors.TryAsUser(context.Background(), "t-alpha", "alice")
			if !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("revoked TryAsUser err = %v, want ErrDenied", err)
			}
			if _, _, ok := tenancy.Identity(ctx); ok {
				t.Fatal("revoked user must not install tenancy.Identity")
			}
		})

		t.Run("happy-re-granted-membership-admitted-with-bumped-revision", func(t *testing.T) {
			actors.GrantTenant(t, "t-alpha", scope.PrincipalRef{ID: "alice", Kind: "user"}, 3)
			ctx, err := actors.TryAsUser(context.Background(), "t-alpha", "alice")
			if err != nil {
				t.Fatalf("re-granted TryAsUser err = %v", err)
			}
			b, ok := scope.Current(ctx)
			if !ok || b.AuthorityRevision != "3" {
				t.Fatalf("ScopeBinding = (%+v, %v), want rev=3", b, ok)
			}
		})

		t.Run("boundary-suspended-authority-rejects-all-principals-for-tenant", func(t *testing.T) {
			// Simulate tenant-level suspension via custom Authority returning ErrDenied for suspended tenant.
			suspAuth := ucharness.NewMemoryAuthority()
			suspAuth.Grant("t-active", scope.PrincipalRef{ID: "alice", Kind: "user"}, "1")
			// t-suspended has no active grant -> denied.
			suspActors := ucharness.NewActors(t, nil, ucharness.WithAuthority(suspAuth))
			if _, err := suspActors.TryAsUser(context.Background(), "t-suspended", "alice"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("suspended tenant err = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_TEN_04_SingleTenantModeRejectsForeignHintsAndDefaultsToHost(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ten_04")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	mgr := env.NewUOW()

	st, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		TenantID: tenancy.DefaultHostTenantID,
		Identity: identity.Identity,
	})
	if err != nil {
		t.Fatalf("NewSingleTenant: %v", err)
	}

	// Build pipeline authenticating bearer token as user in "host" (or empty tenant claim).
	authFn := func(ctx context.Context, tok string) (context.Context, error) {
		p, err := identity.NewPipeline(singleTenantVerifier{})
		if err != nil {
			return ctx, err
		}
		return p.Authenticate(ctx, tok)
	}
	baseCfg := phttp.EndpointConfig{
		Timeout:      ucharness.NewDefaultClock().Now().Sub(ucharness.NewDefaultClock().Now()) + 5e9,
		MaxBodyBytes: 64 * 1024,
		Manager:      mgr,
		Authenticate: authFn,
		Authorize: func(ctx context.Context, perm string) error {
			return st.Authorize(ctx, perm)
		},
	}
	cfg := phttp.WithSingleTenant(baseCfg, st)
	ep, err := phttp.NewEndpoints(cfg)
	if err != nil {
		t.Fatalf("NewEndpoints(WithSingleTenant): %v", err)
	}

	var resolvedTenant string
	handler, err := phttp.QueryEndpoint[map[string]string](
		ep,
		func(ctx context.Context, _ phttp.QueryInput) (map[string]string, error) {
			_, ten, _ := tenancy.Identity(ctx)
			resolvedTenant = ten
			return map[string]string{"tenant": ten}, nil
		},
		phttp.WithEntry(func(context.Context) error { return nil }),
	)
	if err != nil {
		t.Fatalf("QueryEndpoint: %v", err)
	}

	t.Run("happy-no-hint-uses-default-host-tenant", func(t *testing.T) {
		resolvedTenant = ""
		req := httptest.NewRequest(http.MethodGet, "/items", nil)
		req.Header.Set("Authorization", "Bearer host-alice")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || resolvedTenant != "host" {
			t.Fatalf("status=%d tenant=%q body=%s", rec.Code, resolvedTenant, rec.Body.String())
		}
	})

	t.Run("negative-foreign-tenant-hint-rejected", func(t *testing.T) {
		resolvedTenant = ""
		for _, foreign := range []string{"t-alpha", "t-beta", "HOST"} {
			req := httptest.NewRequest(http.MethodGet, "/items", nil)
			req.Header.Set("Authorization", "Bearer host-alice")
			req.Header.Set("X-Tenant-ID", foreign)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code == http.StatusOK || resolvedTenant != "" {
				t.Fatalf("foreign hint %q unexpectedly succeeded (status=%d)", foreign, rec.Code)
			}
		}
	})

	t.Run("boundary-explicit-host-hint-accepted", func(t *testing.T) {
		resolvedTenant = ""
		req := httptest.NewRequest(http.MethodGet, "/items", nil)
		req.Header.Set("Authorization", "Bearer host-alice")
		req.Header.Set("X-Tenant-ID", "host")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || resolvedTenant != "host" {
			t.Fatalf("explicit host hint status=%d tenant=%q", rec.Code, resolvedTenant)
		}
	})
}

func TestUC_TEN_05_HostTenantOperationsOnlyAllowHostPrincipal(t *testing.T) {
	t.Run("happy-host-principal-resolves-host-tenant-and-runs-host-op", func(t *testing.T) {
		st, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
			Identity: identity.Identity,
			Permission: func(context.Context, scope.ScopeBinding, string) error {
				return nil
			},
		})
		if err != nil {
			t.Fatalf("NewSingleTenant: %v", err)
		}
		pipe, _ := identity.NewPipeline(singleTenantVerifier{})
		authCtx, err := pipe.Authenticate(context.Background(), "host-alice")
		if err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		resCtx, err := st.ResolveTenant(authCtx)
		if err != nil {
			t.Fatalf("ResolveTenant: %v", err)
		}
		boundCtx, err := st.Registry().Bind(resCtx, st.ScopeRef())
		if err != nil {
			t.Fatalf("Registry.Bind: %v", err)
		}
		b, ok := scope.Current(boundCtx)
		if !ok || b.Ref != (scope.ScopeRef{TenantID: tenancy.DefaultHostTenantID, Kind: "tenant", ID: tenancy.DefaultHostTenantID}) {
			t.Fatalf("unexpected host binding: (%+v, %v)", b, ok)
		}

		var ran atomic.Bool
		hostOp := policy.Host{
			Identity: tenancy.Identity,
			Check: func(_ context.Context, p scope.PrincipalRef, _, _ string) error {
				if p.ID == "alice" {
					return nil
				}
				return scope.ErrDenied
			},
			Audit: func(context.Context, scope.PrincipalRef, string, string) error { return nil },
		}
		if err := hostOp.Run(boundCtx, "t-alpha", "host.inspect", func(_ context.Context, tid string) error {
			ran.Store(tid == "t-alpha")
			return nil
		}); err != nil || !ran.Load() {
			t.Fatalf("hostOp.Run = (%v, ran=%v)", err, ran.Load())
		}
	})

	t.Run("negative-non-host-tenant-principal-rejected-by-host-authority-and-single-tenant", func(t *testing.T) {
		hostAuth, err := tenancy.NewStaticHostAuthority(tenancy.DefaultHostTenantID, "rev-1")
		if err != nil {
			t.Fatalf("NewStaticHostAuthority: %v", err)
		}
		if _, err := hostAuth.Check(context.Background(), scope.PrincipalRef{ID: "eve", Kind: "user"}, "t-alpha"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("StaticHostAuthority(t-alpha) err = %v, want ErrDenied", err)
		}

		st, _ := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{Identity: identity.Identity})
		nonHostPipe, _ := identity.NewPipeline(actorVerifierFunc(func() (scope.PrincipalRef, string) {
			return scope.PrincipalRef{ID: "eve", Kind: "user"}, "t-alpha"
		}))
		eveCtx, _ := nonHostPipe.Authenticate(context.Background(), "tok")
		if _, err := st.ResolveTenant(eveCtx); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("SingleTenant ResolveTenant for foreign-tenant principal err = %v, want ErrDenied", err)
		}
	})

	t.Run("boundary-invalid-principal-kind-rejected-by-host-authority", func(t *testing.T) {
		hostAuth, _ := tenancy.NewStaticHostAuthority("", "")
		if _, err := hostAuth.Check(context.Background(), scope.PrincipalRef{ID: "anon", Kind: "anonymous"}, tenancy.DefaultHostTenantID); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("StaticHostAuthority(anonymous) err = %v, want ErrDenied", err)
		}
	})
}

type actorVerifierFunc func() (scope.PrincipalRef, string)

func (actorVerifierFunc) Kind() string { return "bearer" }
func (f actorVerifierFunc) Verify(context.Context, identity.Credential) (identity.Result, error) {
	p, ten := f()
	return identity.Result{Status: identity.StatusAuthenticated, Principal: p, Tenant: ten, Method: identity.MethodJWT}, nil
}

func TestUC_TEN_06_CaseSensitiveTenantIDsStayDistinct(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.SequenceMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)

		lowerCtx := actors.AsUser(t, "t-alpha", "alice")
		upperCtx := actors.AsUser(t, "T-ALPHA", "alice")

		t.Run("happy-lower-and-upper-case-tenants-resolve-and-isolate-independently", func(t *testing.T) {
			_, tLower, ok1 := tenancy.Identity(lowerCtx)
			_, tUpper, ok2 := tenancy.Identity(upperCtx)
			if !ok1 || !ok2 || tLower != "t-alpha" || tUpper != "T-ALPHA" || tLower == tUpper {
				t.Fatalf("tenancy.Identity = (%q/%v, %q/%v)", tLower, ok1, tUpper, ok2)
			}

			seq := sequence.NewStore(env.Dialect)
			var nLower, nUpper int64
			if err := mgr.Within(lowerCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				nLower, err = seq.Next(work, "order", "default")
				return err
			}); err != nil {
				t.Fatalf("seq lower: %v", err)
			}
			if err := mgr.Within(upperCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				nUpper, err = seq.Next(work, "order", "default")
				return err
			}); err != nil {
				t.Fatalf("seq upper: %v", err)
			}
			// Independent sequences mean both start at 1 (never merged into one row!).
			if nLower != 1 || nUpper != 1 {
				t.Fatalf("sequences collided across case-different tenants: lower=%d upper=%d", nLower, nUpper)
			}
		})

		t.Run("negative-case-different-hint-rejected-with-ErrDenied", func(t *testing.T) {
			pipeCtx, err := actors.Pipeline.AuthenticateCredential(context.Background(), identity.Credential{
				Kind:  "uc-test-actor",
				Value: `{"principal_id":"alice","principal_kind":"user","tenant":"t-alpha"}`,
			})
			if err != nil {
				t.Fatalf("AuthenticateCredential: %v", err)
			}
			if _, err := actors.Resolver.Resolve(pipeCtx, "", "T-ALPHA"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("Resolve(t-alpha with T-ALPHA hint) err = %v, want ErrDenied", err)
			}
		})

		t.Run("boundary-ScopeRef-and-Observer-preserve-exact-case-distinctly", func(t *testing.T) {
			tbl := env.Observer.Table("pangolin_security", "tenant_memberships")
			if env.Observer.Count(t, tbl, "tenant_id='t-alpha'") != 1 || env.Observer.Count(t, tbl, "tenant_id='T-ALPHA'") != 1 {
				t.Fatalf("expected 1 membership each for t-alpha and T-ALPHA")
			}
		})
	})
}

type singleTenantVerifier struct{}

func (singleTenantVerifier) Kind() string { return "bearer" }
func (singleTenantVerifier) Verify(_ context.Context, c identity.Credential) (identity.Result, error) {
	if c.Value != "host-alice" {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: scope.PrincipalRef{ID: "alice", Kind: identity.PrincipalUser},
		Tenant:    "host",
		Method:    identity.MethodJWT,
	}, nil
}
