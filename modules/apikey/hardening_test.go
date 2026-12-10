package apikey_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestAPIKeyRotatePrivilegeEscalationBlocked(t *testing.T) {
	store := newTestSQLiteStore(t)
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	adminCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1")
	adminAuthz := fixedAuthz{allowed: []string{apikey.PermissionManage, "books.read", "billing.admin"}}
	created, err := svc.Create(adminCtx, adminAuthz, apikey.CreateRequest{
		Name:        "high-priv-key",
		Permissions: []string{"books.read", "billing.admin"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Low-privileged operator holds apikeys.manage + books.read, but NOT billing.admin!
	// Critical #2: Rotate MUST fail closed with ErrPermissionEscalation.
	lowCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "operator"}, "t1")
	lowAuthz := fixedAuthz{allowed: []string{apikey.PermissionManage, "books.read"}}
	if _, err := svc.Rotate(lowCtx, lowAuthz, created.Key.ID, time.Hour); !errors.Is(err, apikey.ErrPermissionEscalation) {
		t.Fatalf("low-priv Rotate = %v, want ErrPermissionEscalation", err)
	}
	// Admin holding all key permissions can still rotate legitimately.
	if _, err := svc.Rotate(adminCtx, adminAuthz, created.Key.ID, time.Hour); err != nil {
		t.Fatalf("admin Rotate failed: %v", err)
	}
}

func TestAPIKeyAuthorizerEnforcesExplicitBaseAndAncestorDenies(t *testing.T) {
	ctx := context.Background()
	store := newTestSQLiteStore(t)
	now := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Build real policy.Registry with parent -> child permission hierarchy.
	b := policy.NewDefinitionBuilder()
	b.AddGroup(policy.PermissionGroup{Name: "books", DisplayName: "Books"})
	b.Add(policy.PermissionDefinition{Code: "books.read", Group: "books", DisplayName: "Read Books"})
	b.Add(policy.PermissionDefinition{Code: "books.write", Group: "books", Parent: "books.read", DisplayName: "Write Books"})
	b.Add(policy.PermissionDefinition{Code: "org.only", Group: "books", AllowedScopeKinds: []string{"org.organization"}, DisplayName: "Org Only"})
	reg, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	grantStore := policy.NewMemoryGrantStore()
	ga := &policy.GrantAuthorizer{Store: grantStore, Registry: reg}

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	creatorCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	creatorAuthz := fixedAuthz{allowed: []string{apikey.PermissionManage, "books.read", "books.write", "org.only"}}
	created, err := svc.Create(creatorCtx, creatorAuthz, apikey.CreateRequest{
		Name:        "svc-key",
		Permissions: []string{"books.read", "books.write", "org.only"},
	})
	if err != nil {
		t.Fatal(err)
	}
	keyPrincipal := created.Key.PrincipalRef()
	keyCtx := bindPrincipal(t, keyPrincipal, "t1")
	authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: ga, Restrictions: ga})
	if err != nil {
		t.Fatal(err)
	}

	// Baseline: API key with no explicit deny in GrantAuthorizer is allowed its granted permissions!
	if err := authz.Authorize(keyCtx, "books.write"); err != nil {
		t.Fatalf("baseline GrantAuthorizer allow failed: %v", err)
	}
	// Scope-kind restriction in Registry is enforced!
	if err := authz.Authorize(keyCtx, "org.only"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("invalid scope kind allowed: %v", err)
	}

	// High #9a: Explicit ancestor deny on API key principal blocks child permission!
	if err := grantStore.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(keyPrincipal),
		Permission: "books.read", Decision: policy.Deny,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authz.Authorize(keyCtx, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ancestor deny bypassed: %v, want ErrDenied", err)
	}
	// Clear user deny; test direct tenant deny!
	_ = grantStore.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(keyPrincipal),
		Permission: "books.read", Decision: policy.Abstain,
	})
	if err := grantStore.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderTenant, ProviderKey: "t1",
		Permission: "books.write", Decision: policy.Deny,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authz.Authorize(keyCtx, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("tenant deny bypassed: %v, want ErrDenied", err)
	}
	// Clear tenant deny; test positive ServicePolicy restriction!
	_ = grantStore.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderTenant, ProviderKey: "t1",
		Permission: "books.write", Decision: policy.Abstain,
	})
	svcPolicyAuthz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: ga, ServicePolicy: ga})
	if err != nil {
		t.Fatal(err)
	}
	// Key principal has no positive grant in GrantStore, so ServicePolicy denies books.write!
	if err := svcPolicyAuthz.Authorize(keyCtx, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ServicePolicy missing allow bypassed: %v, want ErrDenied", err)
	}
	// Nil GrantAuthorizer Store passed as Restrictions fails closed!
	nilGA, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Restrictions: &policy.GrantAuthorizer{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := nilGA.Authorize(keyCtx, "books.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil GrantAuthorizer.Store allowed: %v", err)
	}
}

func TestAPIKeyConcurrentRotateCASAndNotifyExpiringRace(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "apikey_race.db")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(dialect.Engine),
	}), 4800029, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	store, err := apikeydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	var notifyHits atomic.Int32
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       clock.Func(func() time.Time { return now }),
		OnExpiring: func(_ context.Context, _ apikey.APIKey) error {
			notifyHits.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	creatorCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	authz := fixedAuthz{allowed: []string{apikey.PermissionManage, "books.read"}}
	exp := now.Add(6 * time.Hour)
	created, err := svc.Create(creatorCtx, authz, apikey.CreateRequest{
		Name:        "race-key",
		Permissions: []string{"books.read"},
		ExpiresAt:   &exp,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Barrier concurrency test: concurrent Rotate CAS — at least one wins, conflicting concurrent calls get ErrConflict!
	const workers = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	var rotatedCount atomic.Int32
	var conflictCount atomic.Int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.Rotate(creatorCtx, authz, created.Key.ID, time.Hour)
			if err == nil {
				rotatedCount.Add(1)
			} else if errors.Is(err, apikey.ErrConflict) {
				conflictCount.Add(1)
			} else {
				t.Errorf("unexpected Rotate race error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if rotatedCount.Load() < 1 || rotatedCount.Load()+conflictCount.Load() != workers {
		t.Fatalf("concurrent Rotate: ok=%d conflict=%d total=%d", rotatedCount.Load(), conflictCount.Load(), workers)
	}

	// Barrier concurrency test: concurrent NotifyExpiring — OnExpiring MUST fire EXACTLY ONCE!
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	startN := make(chan struct{})
	var wgN sync.WaitGroup
	for i := 0; i < workers; i++ {
		wgN.Add(1)
		go func() {
			defer wgN.Done()
			<-startN
			if _, err := svc.NotifyExpiring(ctx, t1, 24*time.Hour); err != nil {
				t.Errorf("unexpected NotifyExpiring error: %v", err)
			}
		}()
	}
	close(startN)
	wgN.Wait()
	if notifyHits.Load() != 1 {
		t.Fatalf("OnExpiring fired %d times under concurrent NotifyExpiring, want 1", notifyHits.Load())
	}
}
