package apikey_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func p1SetupAPIKey(t *testing.T, env *ucharness.Env, clk *ucharness.Clock, onExpiring func(context.Context, apikey.APIKey) error) (*apikey.Service, *ucharness.Actors, policy.Authorizer, *policy.MemoryGrantStore) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.APIKeyMigration(env.Engine),
	)
	store, err := apikeydb.NewStore(env.DB, env.Dialect)
	if err != nil {
		t.Fatalf("apikeydb.NewStore: %v", err)
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:      store,
		Clock:      clk.Now,
		OnExpiring: onExpiring,
	})
	if err != nil {
		t.Fatalf("apikey.NewService: %v", err)
	}
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(apikey.RegisterPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "orders", DisplayName: "Orders"})
			b.Add(policy.PermissionDefinition{Code: "orders.read", Group: "orders"})
			return nil
		}),
	)
	if err != nil {
		t.Fatalf("policy.NewRegistry: %v", err)
	}
	gStore := policy.NewMemoryGrantStore()
	authz := &policy.GrantAuthorizer{Store: gStore, Registry: reg}
	actors := ucharness.NewActors(t, env)
	return svc, actors, authz, gStore
}

func p1GrantKeyUser(t *testing.T, actors *ucharness.Actors, gStore *policy.MemoryGrantStore, tenant, user string) context.Context {
	t.Helper()
	ctx := actors.AsUser(t, tenant, user)
	sc := scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant}
	key := policy.PrincipalKey(scope.PrincipalRef{ID: user, Kind: "user"})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: sc, Provider: policy.ProviderUser, ProviderKey: key, Permission: apikey.PermissionManage, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: sc, Provider: policy.ProviderUser, ProviderKey: key, Permission: apikey.PermissionRead, Decision: policy.Allow})
	_ = gStore.SetGrant(context.Background(), policy.Grant{Scope: sc, Provider: policy.ProviderUser, ProviderKey: key, Permission: "orders.read", Decision: policy.Allow})
	return ctx
}

func TestUC_AK_05_TenantIsolationAndExpiringNotificationList(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "ak_05")
	clk := ucharness.NewDefaultClock()

	var mu sync.Mutex
	var hookErr error
	var notifiedIDs []string
	svc, actors, authz, gStore := p1SetupAPIKey(t, env, clk, func(_ context.Context, k apikey.APIKey) error {
		mu.Lock()
		defer mu.Unlock()
		if hookErr != nil {
			return hookErr
		}
		notifiedIDs = append(notifiedIDs, k.ID)
		return nil
	})

	alphaCtx := p1GrantKeyUser(t, actors, gStore, "t-alpha", "alice")
	betaCtx := p1GrantKeyUser(t, actors, gStore, "t-beta", "bob")
	alphaScope := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
	betaScope := scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}
	tbl := env.Observer.Table("pangolin_security", "api_keys")

	now := clk.Now()
	expSoon := now.Add(2 * time.Hour)
	expLater := now.Add(48 * time.Hour)
	expBoundary := now.Add(24 * time.Hour)

	kAlphaSoon, err := svc.Create(alphaCtx, authz, apikey.CreateRequest{Name: "svc-key", Permissions: []string{"orders.read"}, ExpiresAt: &expSoon})
	if err != nil {
		t.Fatalf("create kAlphaSoon: %v", err)
	}
	kAlphaLater, err := svc.Create(alphaCtx, authz, apikey.CreateRequest{Name: "later-key", Permissions: []string{"orders.read"}, ExpiresAt: &expLater})
	if err != nil {
		t.Fatalf("create kAlphaLater: %v", err)
	}
	kAlphaForever, err := svc.Create(alphaCtx, authz, apikey.CreateRequest{Name: "forever-key", Permissions: []string{"orders.read"}})
	if err != nil {
		t.Fatalf("create kAlphaForever: %v", err)
	}
	kAlphaRevoked, err := svc.Create(alphaCtx, authz, apikey.CreateRequest{Name: "revoked-soon", Permissions: []string{"orders.read"}, ExpiresAt: &expSoon})
	if err != nil {
		t.Fatalf("create kAlphaRevoked: %v", err)
	}
	if err := svc.Revoke(alphaCtx, authz, kAlphaRevoked.Key.ID); err != nil {
		t.Fatalf("revoke kAlphaRevoked: %v", err)
	}
	kBetaSoon, err := svc.Create(betaCtx, authz, apikey.CreateRequest{Name: "svc-key", Permissions: []string{"orders.read"}, ExpiresAt: &expSoon})
	if err != nil {
		t.Fatalf("create kBetaSoon: %v", err)
	}

	t.Run("happy-tenant-isolated-list-and-expiring-notifications-deduplicated", func(t *testing.T) {
		alphaList, err := svc.List(alphaCtx, authz)
		if err != nil || len(alphaList) != 4 {
			t.Fatalf("alpha List = (%d, %v), want 4", len(alphaList), err)
		}
		for _, k := range alphaList {
			if k.Scope.TenantID != "t-alpha" || k.ID == kBetaSoon.Key.ID {
				t.Fatalf("t-beta key leaked into t-alpha list: %+v", k)
			}
		}
		betaList, err := svc.List(betaCtx, authz)
		if err != nil || len(betaList) != 1 || betaList[0].ID != kBetaSoon.Key.ID {
			t.Fatalf("beta List = (%+v, %v)", betaList, err)
		}

		// NotifyExpiring(alphaScope, 24h) returns ONLY kAlphaSoon (not later, not forever, not revoked, not beta).
		got, err := svc.NotifyExpiring(context.Background(), alphaScope, 24*time.Hour)
		if err != nil || len(got) != 1 || got[0].ID != kAlphaSoon.Key.ID {
			t.Fatalf("NotifyExpiring alpha = (%+v, %v), want [%s]", got, err, kAlphaSoon.Key.ID)
		}
		// Observer confirms expiry_notified_at persisted for kAlphaSoon only.
		if env.Observer.Count(t, tbl, "id='"+kAlphaSoon.Key.ID+"' AND expiry_notified_at IS NOT NULL") != 1 {
			t.Fatal("expected expiry_notified_at persisted in DB")
		}
		if env.Observer.Count(t, tbl, "id='"+kAlphaLater.Key.ID+"' AND expiry_notified_at IS NOT NULL") != 0 ||
			env.Observer.Count(t, tbl, "id='"+kAlphaForever.Key.ID+"' AND expiry_notified_at IS NOT NULL") != 0 ||
			env.Observer.Count(t, tbl, "id='"+kBetaSoon.Key.ID+"' AND expiry_notified_at IS NOT NULL") != 0 {
			t.Fatal("non-matching or cross-tenant key unexpectedly marked notified")
		}

		// Second call is idempotent (already notified).
		again, err := svc.NotifyExpiring(context.Background(), alphaScope, 24*time.Hour)
		if err != nil || len(again) != 0 {
			t.Fatalf("second NotifyExpiring = (%+v, %v), want empty", again, err)
		}

		// Beta tenant receives its own notification independently.
		betaGot, err := svc.NotifyExpiring(context.Background(), betaScope, 24*time.Hour)
		if err != nil || len(betaGot) != 1 || betaGot[0].ID != kBetaSoon.Key.ID {
			t.Fatalf("NotifyExpiring beta = (%+v, %v), want [%s]", betaGot, err, kBetaSoon.Key.ID)
		}
	})

	t.Run("negative-cross-tenant-revoke-fails-and-onexpiring-error-releases-claim", func(t *testing.T) {
		if err := svc.Revoke(alphaCtx, authz, kBetaSoon.Key.ID); !errors.Is(err, apikey.ErrNotFound) {
			t.Fatalf("cross-tenant Revoke err = %v, want ErrNotFound", err)
		}
		if res, err := svc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: kBetaSoon.Secret}); err != nil || res.Tenant != "t-beta" {
			t.Fatalf("kBetaSoon should still verify after failed cross-tenant revoke: (%+v, %v)", res, err)
		}

		// Create a key in t-alpha expiring within window; fail OnExpiring first, then succeed on retry.
		expRetry := clk.Now().Add(3 * time.Hour)
		kRetry, err := svc.Create(alphaCtx, authz, apikey.CreateRequest{Name: "retry-key", Permissions: []string{"orders.read"}, ExpiresAt: &expRetry})
		if err != nil {
			t.Fatalf("create kRetry: %v", err)
		}
		mu.Lock()
		hookErr = errors.New("smtp down")
		mu.Unlock()
		if _, err := svc.NotifyExpiring(context.Background(), alphaScope, 24*time.Hour); err == nil {
			t.Fatal("expected NotifyExpiring to propagate OnExpiring error")
		}
		if env.Observer.Count(t, tbl, "id='"+kRetry.Key.ID+"' AND expiry_notified_at IS NOT NULL") != 0 {
			t.Fatal("failed OnExpiring must release expiry_notified_at claim")
		}

		mu.Lock()
		hookErr = nil
		mu.Unlock()
		retried, err := svc.NotifyExpiring(context.Background(), alphaScope, 24*time.Hour)
		if err != nil || len(retried) != 1 || retried[0].ID != kRetry.Key.ID {
			t.Fatalf("retry NotifyExpiring = (%+v, %v), want [%s]", retried, err, kRetry.Key.ID)
		}
	})

	t.Run("boundary-invalid-window-and-exact-cutoff-and-case-variant-tenant-isolation", func(t *testing.T) {
		if _, err := svc.NotifyExpiring(context.Background(), alphaScope, 0); !errors.Is(err, apikey.ErrInvalid) {
			t.Fatalf("zero window err = %v, want ErrInvalid", err)
		}
		if _, err := svc.NotifyExpiring(context.Background(), scope.ScopeRef{TenantID: "T-ALPHA", Kind: "tenant", ID: "T-ALPHA"}, 24*time.Hour); err != nil {
			t.Fatalf("case-variant tenant NotifyExpiring err = %v", err)
		}
		// Exact cutoff boundary key: expires at now+24h; window 24h includes it.
		kExact, err := svc.Create(alphaCtx, authz, apikey.CreateRequest{Name: "exact-boundary", Permissions: []string{"orders.read"}, ExpiresAt: &expBoundary})
		if err != nil {
			t.Fatalf("create kExact: %v", err)
		}
		got, err := svc.NotifyExpiring(context.Background(), alphaScope, 24*time.Hour)
		if err != nil || len(got) != 1 || got[0].ID != kExact.Key.ID {
			t.Fatalf("exact boundary NotifyExpiring = (%+v, %v)", got, err)
		}
	})
}
