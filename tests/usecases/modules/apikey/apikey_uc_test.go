package apikey_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	htransport "github.com/pangolin-framework/pangolin/transport/http"
)

func setupAPIKey(t *testing.T, env *ucharness.Env, clk *ucharness.Clock) (*apikey.Service, *ucharness.Actors, policy.Authorizer, *policy.MemoryGrantStore, *atomic.Int64) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.APIKeyMigration(env.Engine),
	)
	store, err := apikeydb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("apikeydb.NewStore: %v", err)
	}
	var revokedCount atomic.Int64
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       clk,
		OnRevoked: func(context.Context, scope.ScopeRef, string) {
			revokedCount.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(apikey.RegisterPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "orders", DisplayName: "Orders"})
			b.Add(policy.PermissionDefinition{Code: "orders.read", Group: "orders"})
			b.Add(policy.PermissionDefinition{Code: "orders.delete", Group: "orders"})
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("policy.NewRegistry: %v", err)
	}
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
	actors := ucharness.NewActors(t, env)
	return svc, actors, authz, gStore, &revokedCount
}

func TestUC_AK_01_CreatorPermissionCeilingEnforced(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		svc, actors, authz, gStore, _ := setupAPIKey(t, env, clk)
		tbl := env.Observer.Table("pangolin_security", "api_keys")

		ctx := actors.AsUser(t, "t-alpha", "alice")
		alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		aliceKey := policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"})
		_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: apikey.PermissionManage, Decision: policy.Allow})
		_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: "orders.read", Decision: policy.Allow})
		// Note: alice does NOT have orders.delete!

		t.Run("happy-create-key-within-creator-permissions-succeeds", func(t *testing.T) {
			issued, err := svc.Create(ctx, authz, apikey.CreateRequest{
				Name: "ci-reader", Permissions: []string{"orders.read"},
			})
			if err != nil || issued.Key.ID == "" {
				t.Fatalf("Create within ceiling: (%+v, %v)", issued, err)
			}
			if env.Observer.Count(t, tbl, "name='ci-reader'") != 1 {
				t.Fatal("expected api key persisted in DB")
			}
		})

		t.Run("negative-create-key-exceeding-creator-permissions-rejected", func(t *testing.T) {
			if _, err := svc.Create(ctx, authz, apikey.CreateRequest{
				Name: "ci-escalated", Permissions: []string{"orders.read", "orders.delete"},
			}); !errors.Is(err, apikey.ErrPermissionEscalation) {
				t.Fatalf("escalation err = %v, want ErrPermissionEscalation", err)
			}
			if env.Observer.Count(t, tbl, "name='ci-escalated'") != 0 {
				t.Fatal("escalated key must leave zero rows")
			}
		})

		t.Run("boundary-creator-without-apikeys-manage-rejected", func(t *testing.T) {
			bobCtx := actors.AsUser(t, "t-alpha", "bob")
			_ = gStore.SetGrant(context.Background(), policy.Grant{
				Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "bob", Kind: "user"}),
				Permission: "orders.read", Decision: policy.Allow,
			})
			if _, err := svc.Create(bobCtx, authz, apikey.CreateRequest{
				Name: "bob-key", Permissions: []string{"orders.read"},
			}); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("missing manage perm err = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_AK_02_RawSecretReturnedOnceDBStoresHashOnly(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ak_02")
	clk := ucharness.NewDefaultClock()
	svc, actors, authz, gStore, _ := setupAPIKey(t, env, clk)
	tbl := env.Observer.Table("pangolin_security", "api_keys")

	ctx := actors.AsUser(t, "t-alpha", "alice")
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	aliceKey := policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: apikey.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: apikey.PermissionRead, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: "orders.read", Decision: policy.Allow})

	var issued apikey.IssuedKey
	t.Run("happy-create-returns-secret-once-db-stores-hash-only", func(t *testing.T) {
		var err error
		issued, err = svc.Create(ctx, authz, apikey.CreateRequest{Name: "secret-once", Permissions: []string{"orders.read"}})
		if err != nil || issued.Secret == "" {
			t.Fatalf("Create: (%+v, %v)", issued, err)
		}
		var hashCol string
		p1 := env.Observer.Placeholder(1)
		if err := env.Observer.Row("SELECT secret_hash FROM "+tbl+" WHERE id="+p1, issued.Key.ID).Scan(&hashCol); err != nil {
			t.Fatalf("scan secret_hash: %v", err)
		}
		if hashCol == "" || strings.Contains(hashCol, issued.Secret) || hashCol != apikey.HashSecret(issued.Secret) {
			t.Fatalf("DB secret_hash mismatch/plaintext leak: %q", hashCol)
		}
	})

	t.Run("negative-list-never-exposes-raw-secret", func(t *testing.T) {
		keys, err := svc.List(ctx, authz)
		if err != nil || len(keys) != 1 {
			t.Fatalf("List: (%+v, %v)", keys, err)
		}
		if keys[0].SecretHash == issued.Secret {
			t.Fatal("List exposed plaintext secret")
		}
	})

	t.Run("boundary-hash-secret-is-deterministic-and-distinct-from-plaintext", func(t *testing.T) {
		h1 := apikey.HashSecret(issued.Secret)
		h2 := apikey.HashSecret(issued.Secret)
		if h1 != h2 || h1 == issued.Secret {
			t.Fatalf("HashSecret invalid: %q", h1)
		}
	})
}

func TestUC_AK_03_PipelineHTTPAuthSetsAPIKeyPrincipalAndBoundsPermissions(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ak_03")
	clk := ucharness.NewDefaultClock()
	svc, actors, authz, gStore, _ := setupAPIKey(t, env, clk)

	ctx := actors.AsUser(t, "t-alpha", "alice")
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	aliceKey := policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: apikey.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: "orders.read", Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: "orders.delete", Decision: policy.Allow})

	issued, err := svc.Create(ctx, authz, apikey.CreateRequest{
		Name:        "readonly-ci",
		Permissions: []string{"orders.read"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	pipe, err := secid.NewPipeline(svc)
	if err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	ga := authz.(*policy.GrantAuthorizer)
	scopedAuthz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: authz, Restrictions: ga})
	if err != nil {
		t.Fatalf("NewAuthorizer: %v", err)
	}
	uowMgr := env.NewUOW()

	tenantScopeResolver := scope.NewTenantResolver(secid.Identity)
	ep, err := htransport.NewEndpoints(htransport.EndpointConfig{
		Timeout:      2 * time.Second,
		MaxBodyBytes: 64 * 1024,
		Manager:      uowMgr,
		Credentials: func(r *http.Request) (secid.Credential, bool, error) {
			if raw := r.Header.Get("X-API-Key"); raw != "" {
				return secid.Credential{Kind: svc.Kind(), Value: raw}, true, nil
			}
			return secid.Credential{}, false, nil
		},
		AuthenticateCredential: pipe.AuthenticateCredential,
		ResolveTenant: func(ctx context.Context, r *http.Request) (context.Context, error) {
			_, tid, ok := secid.Identity(ctx)
			if !ok {
				return nil, scope.ErrDenied
			}
			if h := r.Header.Get("X-Tenant-ID"); h != "" && h != tid {
				return nil, scope.ErrDenied
			}
			return ctx, nil
		},
		ResolveScope: func(ctx context.Context, _ *http.Request) (context.Context, error) {
			_, tid, ok := secid.Identity(ctx)
			if !ok {
				return nil, scope.ErrDenied
			}
			return tenantScopeResolver.Bind(ctx, scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
		},
		Authorize: func(ctx context.Context, perm string) error {
			return policy.Require(ctx, scopedAuthz, perm, nil)
		},
	})
	if err != nil {
		t.Fatalf("NewEndpoints: %v", err)
	}

	// Grant the APIKey principal permissions in gStore so we prove apikey.Authorizer bounds it to issued.Permissions!
	keyPrincipalKey := policy.PrincipalKey(issued.Key.PrincipalRef())
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: keyPrincipalKey, Permission: "orders.read", Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: keyPrincipalKey, Permission: "orders.delete", Decision: policy.Allow})

	var seenPrincipal scope.PrincipalRef
	readH, _ := htransport.QueryEndpoint(ep, func(ctx context.Context, _ htransport.QueryInput) (map[string]string, error) {
		b, _ := scope.Current(ctx)
		seenPrincipal = b.Principal
		return map[string]string{"ok": "read"}, nil
	}, htransport.WithPermission("orders.read"))
	delH, _ := htransport.CommandEndpoint(ep, func(ctx context.Context, _ htransport.Input[map[string]string]) (map[string]string, error) {
		return map[string]string{"ok": "deleted"}, nil
	}, htransport.WithPermission("orders.delete"))

	t.Run("happy-allowed-key-permission-passes-with-apikey-principal-kind", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/orders", nil)
		req.Header.Set("X-API-Key", issued.Secret)
		req.Header.Set("X-Tenant-ID", "t-alpha")
		rec := httptest.NewRecorder()
		readH.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || seenPrincipal != issued.Key.PrincipalRef() || !strings.HasPrefix(seenPrincipal.ID, "apikey:") {
			t.Fatalf("status=%d principal=%+v want=%+v body=%s", rec.Code, seenPrincipal, issued.Key.PrincipalRef(), rec.Body.String())
		}
	})

	t.Run("negative-permission-outside-key-scope-returns-403", func(t *testing.T) {
		// Even though gStore granted orders.delete to the apikey principal, the key's own permission set only allows orders.read!
		req := httptest.NewRequest(http.MethodDelete, "/orders", strings.NewReader(`{}`))
		req.Header.Set("X-API-Key", issued.Secret)
		req.Header.Set("X-Tenant-ID", "t-alpha")
		rec := httptest.NewRecorder()
		delH.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("outside key scope status=%d, want 403 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("boundary-invalid-api-key-returns-401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/orders", nil)
		req.Header.Set("X-API-Key", "pg_invalid_secret")
		req.Header.Set("X-Tenant-ID", "t-alpha")
		rec := httptest.NewRecorder()
		readH.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("invalid key status=%d, want 401", rec.Code)
		}
	})
}

func TestUC_AK_04_RotationGracePeriodInstantRevocationAndExpiry(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ak_04")
	clk := ucharness.NewDefaultClock()
	svc, actors, authz, gStore, revokedCount := setupAPIKey(t, env, clk)

	ctx := actors.AsUser(t, "t-alpha", "alice")
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	aliceKey := policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: apikey.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: alphaScope, Provider: policy.ProviderUser, ProviderKey: aliceKey, Permission: "orders.read", Decision: policy.Allow})

	exp := clk.Now().Add(time.Hour)
	issued1, _ := svc.Create(ctx, authz, apikey.CreateRequest{Name: "rotatable", Permissions: []string{"orders.read"}, ExpiresAt: &exp})
	issued2, err := svc.Rotate(ctx, authz, issued1.Key.ID, 5*time.Minute)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}

	t.Run("happy-old-key-valid-during-grace-then-rejected-after-grace", func(t *testing.T) {
		if _, err := svc.Verify(context.Background(), secid.Credential{Kind: svc.Kind(), Value: issued1.Secret}); err != nil {
			t.Fatalf("old secret during grace failed: %v", err)
		}
		if _, err := svc.Verify(context.Background(), secid.Credential{Kind: svc.Kind(), Value: issued2.Secret}); err != nil {
			t.Fatalf("new secret failed: %v", err)
		}
		clk.Advance(6 * time.Minute)
		if _, err := svc.Verify(context.Background(), secid.Credential{Kind: svc.Kind(), Value: issued1.Secret}); err == nil {
			t.Fatal("old secret must fail after grace window")
		}
		if _, err := svc.Verify(context.Background(), secid.Credential{Kind: svc.Kind(), Value: issued2.Secret}); err != nil {
			t.Fatalf("new secret must still succeed: %v", err)
		}
	})

	t.Run("negative-revoke-takes-effect-immediately-and-fires-hook", func(t *testing.T) {
		if err := svc.Revoke(ctx, authz, issued1.Key.ID); err != nil {
			t.Fatalf("Revoke: %v", err)
		}
		if revokedCount.Load() != 1 {
			t.Fatalf("OnRevoked count=%d, want 1", revokedCount.Load())
		}
		if _, err := svc.Verify(context.Background(), secid.Credential{Kind: svc.Kind(), Value: issued2.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
			t.Fatalf("verify revoked key err = %v, want ErrUnauthenticated", err)
		}
	})

	t.Run("boundary-expired-key-returns-ErrUnauthenticated", func(t *testing.T) {
		expShort := clk.Now().Add(time.Minute)
		shortKey, _ := svc.Create(ctx, authz, apikey.CreateRequest{Name: "short", Permissions: []string{"orders.read"}, ExpiresAt: &expShort})
		clk.Advance(2 * time.Minute)
		if _, err := svc.Verify(context.Background(), secid.Credential{Kind: svc.Kind(), Value: shortKey.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
			t.Fatalf("verify expired key err = %v, want ErrUnauthenticated", err)
		}
	})

	t.Run("happy-runtime-last-used-touch-interval-via-settings", func(t *testing.T) {
		defs, derr := apikey.SettingDefinitions()
		if derr != nil {
			t.Fatal(derr)
		}
		memProv := settings.NewMemoryProvider(nil)
		scCache, cerr := cache.NewMemory("uc-ak-settings", "v1", 32)
		if cerr != nil {
			t.Fatal(cerr)
		}
		setSvc, serr := settings.NewWithOptions(memProv, scCache, nil, time.Minute, settings.WithDefinitions(defs...))
		if serr != nil {
			t.Fatal(serr)
		}
		store, serr := apikeydb.NewStore(env.AppDB, env.Dialect)
		if serr != nil {
			t.Fatal(serr)
		}
		akSvc, serr := apikey.NewService(apikey.Config{
			Store:       store,
			DefaultMode: apikey.AuthorityModeIndependentService,
			Clock:       clk,
			Settings:    setSvc,
		})
		if serr != nil {
			t.Fatal(serr)
		}
		issued, cerr := akSvc.Create(ctx, authz, apikey.CreateRequest{Name: "rt-touch", Permissions: []string{"orders.read"}})
		if cerr != nil {
			t.Fatal(cerr)
		}
		cred := secid.Credential{Kind: akSvc.Kind(), Value: issued.Secret}
		if _, err := setSvc.UpdateLayer(ctx, ucAKAllowAll{}, settings.LayerTenant, apikey.SettingKeyLastUsedTouchInterval, json.RawMessage(`"2m"`)); err != nil {
			t.Fatal(err)
		}
		if _, err := akSvc.Verify(context.Background(), cred); err != nil {
			t.Fatal(err)
		}
		first, err := store.Get(ctx, issued.Key.Scope, issued.Key.ID)
		if err != nil || first.LastUsedAt == nil {
			t.Fatalf("expected LastUsedAt recorded: %+v err=%v", first, err)
		}
		clk.Advance(30 * time.Second)
		if _, err := akSvc.Verify(context.Background(), cred); err != nil {
			t.Fatal(err)
		}
		throttled, err := store.Get(ctx, issued.Key.Scope, issued.Key.ID)
		if err != nil || throttled.LastUsedAt == nil || !throttled.LastUsedAt.Equal(*first.LastUsedAt) {
			t.Fatalf("expected throttled LastUsedAt inside 2m window: %v -> %v", first.LastUsedAt, throttled.LastUsedAt)
		}
		if _, err := setSvc.UpdateLayer(ctx, ucAKAllowAll{}, settings.LayerTenant, apikey.SettingKeyLastUsedTouchInterval, json.RawMessage(`"0s"`)); err != nil {
			t.Fatal(err)
		}
		if _, err := akSvc.Verify(context.Background(), cred); err != nil {
			t.Fatal(err)
		}
		updated, err := store.Get(ctx, issued.Key.Scope, issued.Key.ID)
		if err != nil || updated.LastUsedAt == nil || !updated.LastUsedAt.After(*first.LastUsedAt) {
			t.Fatalf("expected immediate touch after setting 0s: %v -> %v", first.LastUsedAt, updated.LastUsedAt)
		}
	})
}

type ucAKAllowAll struct{}

func (ucAKAllowAll) Authorize(context.Context, string) error { return nil }
