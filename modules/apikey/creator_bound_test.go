package apikey_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type dynamicTenantAuth struct {
	active map[string]bool
	err    error
	rev    string
}

func (a *dynamicTenantAuth) Check(_ context.Context, p scope.PrincipalRef, tenantID string) (string, error) {
	if a.err != nil {
		return "", a.err
	}
	if !a.active[tenantID+":"+p.Kind+":"+p.ID] {
		return "", scope.ErrDenied
	}
	if a.rev == "" {
		return "rev-1", nil
	}
	return a.rev, nil
}

type transparentAuthzDecorator struct {
	inner policy.Authorizer
	calls int
}

func (d *transparentAuthzDecorator) Authorize(ctx context.Context, permission string) error {
	d.calls++
	return d.inner.Authorize(ctx, permission)
}

type faultPolicyAuthorizer struct {
	err error
}

func (f faultPolicyAuthorizer) AuthorizePrincipal(context.Context, scope.ScopeRef, scope.PrincipalRef, string) error {
	return f.err
}

type faultRestrictionChecker struct {
	err error
}

func (f faultRestrictionChecker) CheckRestrictions(context.Context, scope.ScopeRef, scope.PrincipalRef, string) error {
	return f.err
}

type failingGetStore struct {
	apikey.Store
	getErr error
}

func (f failingGetStore) Get(ctx context.Context, target scope.ScopeRef, keyID string) (apikey.APIKey, error) {
	if f.getErr != nil {
		return apikey.APIKey{}, f.getErr
	}
	return f.Store.Get(ctx, target, keyID)
}

type creatorBoundFixture struct {
	db         *sqlite.Resource
	clk        *clock.Fake
	akStore    *apikeydb.Store
	idSvc      *modid.Service
	polStore   *policydb.Store
	polReg     *policy.Registry
	ga         *policy.GrantAuthorizer
	tenantAuth *dynamicTenantAuth
	scopeReg   *scope.Registry
	creatorCA  apikey.CreatorAuthority
}

func newCreatorBoundFixture(t *testing.T) *creatorBoundFixture {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "cb_apikey.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		MaxOpen: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"policy":   policydb.MigrationsFor(d.Engine),
		"identity": identitydb.MigrationsFor(d.Engine),
		"apikey":   apikeydb.MigrationsFor(d.Engine),
	}), 4300001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "policy", Directory: "policy"},
		{Module: "identity", Directory: "identity"},
		{Module: "apikey", Directory: "apikey"},
	}); err != nil {
		t.Fatal(err)
	}

	akStore, err := apikeydb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	polStore, err := policydb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	polStore.Clock = clk

	idStore, err := identitydb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	krStore, _ := keyring.NewMemoryStore()
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
	}), keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	idSvc, err := modid.NewService(modid.Config{
		Store:          idStore,
		KeyRing:        krMgr,
		Issuer:         "https://id.pangolin.local",
		Audience:       "pangolin-api",
		Clock:          clk,
		PasswordParams: modid.PasswordParams{MemoryKiB: 16 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatal(err)
	}

	pb := policy.NewDefinitionBuilder()
	_ = apikey.RegisterPermissions(pb)
	_ = modid.RegisterPermissions(pb)
	pb.AddGroup(policy.PermissionGroup{Name: "deployments", DisplayName: "Deployments"})
	pb.Add(policy.PermissionDefinition{Code: "deployments.read", Group: "deployments"})
	pb.Add(policy.PermissionDefinition{Code: "deployments.write", Group: "deployments", Parent: "deployments.read"})
	pb.Add(policy.PermissionDefinition{Code: "billing.admin", Group: "deployments"})
	polReg, err := pb.Build()
	if err != nil {
		t.Fatal(err)
	}
	ga := &policy.GrantAuthorizer{Store: polStore, Registry: polReg}

	tenantAuth := &dynamicTenantAuth{active: map[string]bool{}}
	scopeReg, err := scope.NewRegistry(secid.Identity, tenancy.Provider{Authority: tenantAuth})
	if err != nil {
		t.Fatal(err)
	}

	liveness := apikey.PrincipalLivenessFunc(func(ctx context.Context, tenantID string, p scope.PrincipalRef) error {
		if p.Kind != secid.PrincipalUser {
			return errors.Join(scope.ErrDenied, apikey.ErrCreatorInactive)
		}
		return idSvc.CheckAccountActive(ctx, tenantID, p.ID)
	})
	creatorCA, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness:    liveness,
		Membership:  scopeReg,
		Permissions: ga,
	})
	if err != nil {
		t.Fatal(err)
	}

	return &creatorBoundFixture{
		db:         res,
		clk:        clk,
		akStore:    akStore,
		idSvc:      idSvc,
		polStore:   polStore,
		polReg:     polReg,
		ga:         ga,
		tenantAuth: tenantAuth,
		scopeReg:   scopeReg,
		creatorCA:  creatorCA,
	}
}

func TestAPIKeyCreatorBoundStartupAndModeValidation(t *testing.T) {
	fx := newCreatorBoundFixture(t)

	// AK-001: Missing DefaultMode fails closed.
	if _, err := apikey.NewService(apikey.Config{Store: fx.akStore}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("missing DefaultMode = %v, want ErrInvalid", err)
	}
	// Invalid AllowedModes or DefaultMode not in AllowedModes fails closed.
	if _, err := apikey.NewService(apikey.Config{
		Store:        fx.akStore,
		DefaultMode:  apikey.AuthorityModeIndependentService,
		AllowedModes: []apikey.AuthorityMode{"bogus"},
	}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("invalid AllowedModes = %v, want ErrInvalid", err)
	}
	if _, err := apikey.NewService(apikey.Config{
		Store:            fx.akStore,
		DefaultMode:      apikey.AuthorityModeIndependentService,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound},
		CreatorAuthority: fx.creatorCA,
	}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("DefaultMode missing from AllowedModes = %v, want ErrInvalid", err)
	}
	// AK-001: CreatorBound without CreatorAuthority fails closed at NewService.
	if _, err := apikey.NewService(apikey.Config{
		Store:       fx.akStore,
		DefaultMode: apikey.AuthorityModeCreatorBound,
	}); !errors.Is(err, apikey.ErrCreatorAuthorityRequired) {
		t.Fatalf("CreatorBound without CreatorAuthority = %v, want ErrCreatorAuthorityRequired", err)
	}
	// AK-001: NewCreatorAuthority missing any of Liveness/Membership/Permissions fails closed.
	if _, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{Membership: fx.scopeReg, Permissions: fx.ga}); !errors.Is(err, apikey.ErrCreatorAuthorityRequired) {
		t.Fatalf("missing Liveness = %v, want ErrCreatorAuthorityRequired", err)
	}
	if _, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{Liveness: apikey.PrincipalLivenessFunc(func(context.Context, string, scope.PrincipalRef) error { return nil }), Permissions: fx.ga}); !errors.Is(err, apikey.ErrCreatorAuthorityRequired) {
		t.Fatalf("missing Membership = %v, want ErrCreatorAuthorityRequired", err)
	}
	if _, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{Liveness: apikey.PrincipalLivenessFunc(func(context.Context, string, scope.PrincipalRef) error { return nil }), Membership: fx.scopeReg}); !errors.Is(err, apikey.ErrCreatorAuthorityRequired) {
		t.Fatalf("missing Permissions = %v, want ErrCreatorAuthorityRequired", err)
	}
	// Nil PrincipalLivenessFunc fails closed.
	var nilFn apikey.PrincipalLivenessFunc
	if err := nilFn.CheckActive(context.Background(), "t1", scope.PrincipalRef{Kind: "user", ID: "u1"}); !errors.Is(err, apikey.ErrCreatorAuthorityRequired) {
		t.Fatalf("nil PrincipalLivenessFunc = %v", err)
	}
	// Nil Service.NewAuthorizer fails closed.
	var nilSvc *apikey.Service
	if _, err := nilSvc.NewAuthorizer(apikey.AuthorizerConfig{}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("nil Service.NewAuthorizer = %v, want ErrInvalid", err)
	}

	// AK-014: Coexistence of both modes + rejection of unsupported mode.
	svcOnlyInd, err := apikey.NewService(apikey.Config{
		Store:       fx.akStore,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       fx.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	authz := fixedAuthz{allowed: []string{apikey.PermissionManage, "deployments.write"}}
	if _, err := svcOnlyInd.Create(aliceCtx, authz, apikey.CreateRequest{
		Name:        "disallowed-cb",
		Mode:        apikey.AuthorityModeCreatorBound,
		Permissions: []string{"deployments.write"},
	}); !errors.Is(err, apikey.ErrModeUnsupported) {
		t.Fatalf("Create disallowed mode = %v, want ErrModeUnsupported", err)
	}
}

func TestAPIKeyCreatorBoundLiveGrantRevocationSuspensionAndDualInstance(t *testing.T) {
	ctx := context.Background()
	fx := newCreatorBoundFixture(t)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	// Create real active user account in modules/identity + admin account.
	aliceAcc, err := fx.idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: aliceAcc.ID}
	adminP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}
	fx.tenantAuth.active["t1:user:"+aliceAcc.ID] = true
	fx.tenantAuth.active["t1:user:admin"] = true

	// Grant alice apikeys.manage + deployments.write; grant admin identity.accounts.manage.
	for _, perm := range []string{apikey.PermissionManage, "deployments.write"} {
		if err := fx.polStore.SetGrant(ctx, policy.Grant{
			Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
			Permission: perm, Decision: policy.Allow,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := fx.polStore.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(adminP),
		Permission: modid.PermissionAccountsManage, Decision: policy.Allow,
	}); err != nil {
		t.Fatal(err)
	}

	// Build TWO independent Service instances sharing the same persistent DB (AK-002).
	svc1, err := apikey.NewService(apikey.Config{
		Store:            fx.akStore,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: fx.creatorCA,
		Clock:            fx.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc2, err := apikey.NewService(apikey.Config{
		Store:            fx.akStore,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: fx.creatorCA,
		Clock:            fx.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	authz1, err := svc1.NewAuthorizer(apikey.AuthorizerConfig{Base: fx.ga, Restrictions: fx.ga})
	if err != nil {
		t.Fatal(err)
	}
	authz2, err := svc2.NewAuthorizer(apikey.AuthorizerConfig{Base: fx.ga, Restrictions: fx.ga})
	if err != nil {
		t.Fatal(err)
	}

	aliceCtx := bindPrincipal(t, aliceP, "t1")
	adminCtx := bindPrincipal(t, adminP, "t1")

	issued, err := svc1.Create(aliceCtx, fx.ga, apikey.CreateRequest{
		Name:        "deploy-cli",
		Permissions: []string{"deployments.write"},
	})
	if err != nil {
		t.Fatalf("Create creator-bound key: %v", err)
	}
	if issued.Key.AuthorityMode != apikey.AuthorityModeCreatorBound {
		t.Fatalf("AuthorityMode = %q, want creator_bound", issued.Key.AuthorityMode)
	}
	keyP := issued.Key.PrincipalRef()
	fx.tenantAuth.active["t1:service:"+keyP.ID] = true
	keyCtx := bindPrincipal(t, keyP, "t1")

	// Baseline: Verify & Authorize succeed on BOTH independent Service instances.
	if res, err := svc2.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}); err != nil || res.Principal != keyP {
		t.Fatalf("svc2.Verify baseline = (%+v, %v)", res, err)
	}
	if err := authz1.Authorize(keyCtx, "deployments.write"); err != nil {
		t.Fatalf("authz1 baseline = %v", err)
	}
	if err := authz2.Authorize(keyCtx, "deployments.write"); err != nil {
		t.Fatalf("authz2 baseline = %v", err)
	}
	// CurrentKey returns sanitized non-secret metadata.
	curKey, err := svc2.CurrentKey(keyCtx)
	if err != nil || curKey.ID != issued.Key.ID || curKey.Creator != aliceP || curKey.SecretHash != "" || curKey.PrevSecretHash != "" {
		t.Fatalf("CurrentKey = (%+v, %v)", curKey, err)
	}

	// AK-004: Granting creator a NEW permission does NOT widen old key beyond its ceiling!
	if err := fx.polStore.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
		Permission: "billing.admin", Decision: policy.Allow,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authz2.Authorize(keyCtx, "billing.admin"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AK-004 ceiling bypass: got %v, want ErrDenied", err)
	}

	// AK-002: Simply REMOVING creator's Allow grant (set to Abstain; NO Deny written!) immediately denies existing key on svc2!
	if err := fx.polStore.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
		Permission: "deployments.write", Decision: policy.Abstain,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authz2.Authorize(keyCtx, "deployments.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AK-002 after Allow removal = %v, want ErrDenied", err)
	}
	// AK-005: Rotate also fails closed when creator lost key permission (even if another admin holds all permissions).
	for _, perm := range []string{apikey.PermissionManage, "deployments.write"} {
		_ = fx.polStore.SetGrant(ctx, policy.Grant{
			Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(adminP),
			Permission: perm, Decision: policy.Allow,
		})
	}
	if _, err := svc2.Rotate(adminCtx, fx.ga, issued.Key.ID, time.Hour); !errors.Is(err, apikey.ErrPermissionEscalation) {
		t.Fatalf("Rotate after creator lost perm = %v, want ErrPermissionEscalation", err)
	}

	// Restore alice's Allow grant and confirm recovery.
	_ = fx.polStore.SetGrant(ctx, policy.Grant{
		Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
		Permission: "deployments.write", Decision: policy.Allow,
	})
	if err := authz2.Authorize(keyCtx, "deployments.write"); err != nil {
		t.Fatalf("recovery Authorize = %v", err)
	}

	// AK-003a: Creator suspension immediately blocks Verify, Authorize, CurrentKey, and Rotate!
	if _, err := fx.idSvc.SuspendAccount(adminCtx, fx.ga, aliceAcc.ID, "offboarded"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc2.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AK-003 Verify after suspend = %v, want ErrUnauthenticated", err)
	}
	if err := authz2.Authorize(keyCtx, "deployments.write"); !errors.Is(err, scope.ErrDenied) || !errors.Is(err, apikey.ErrCreatorInactive) {
		t.Fatalf("AK-003 Authorize after suspend = %v, want ErrDenied+ErrCreatorInactive", err)
	}
	if _, err := svc2.CurrentKey(keyCtx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AK-003 CurrentKey after suspend = %v, want ErrDenied", err)
	}
	if _, err := svc2.Rotate(adminCtx, fx.ga, issued.Key.ID, time.Hour); !errors.Is(err, apikey.ErrCreatorInactive) {
		t.Fatalf("AK-003 Rotate after suspend = %v, want ErrCreatorInactive", err)
	}

	// Reactivate alice, then test scope exit (AK-003b).
	if _, err := fx.idSvc.ActivateAccount(adminCtx, fx.ga, aliceAcc.ID); err != nil {
		t.Fatal(err)
	}
	if err := authz2.Authorize(keyCtx, "deployments.write"); err != nil {
		t.Fatalf("post-reactivate Authorize = %v", err)
	}
	delete(fx.tenantAuth.active, "t1:user:"+aliceAcc.ID)
	if _, err := svc2.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AK-003 Verify after scope exit = %v, want ErrUnauthenticated", err)
	}
	if err := authz2.Authorize(keyCtx, "deployments.write"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("AK-003 Authorize after scope exit = %v, want ErrDenied", err)
	}

	// Restore membership, then delete account (AK-003c).
	fx.tenantAuth.active["t1:user:"+aliceAcc.ID] = true
	if err := fx.idSvc.DeleteAccount(adminCtx, fx.ga, aliceAcc.ID); err != nil {
		t.Fatal(err)
	}
	if err := authz2.Authorize(keyCtx, "deployments.write"); !errors.Is(err, scope.ErrDenied) || !errors.Is(err, apikey.ErrCreatorInactive) {
		t.Fatalf("AK-003 Authorize after delete = %v, want ErrDenied+ErrCreatorInactive", err)
	}
}

func TestAPIKeyCreatorBoundAuthorityFaultInjectionFailClosed(t *testing.T) {
	ctx := context.Background()
	fx := newCreatorBoundFixture(t)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	aliceAcc, err := fx.idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: aliceAcc.ID}
	fx.tenantAuth.active["t1:user:"+aliceAcc.ID] = true
	for _, perm := range []string{apikey.PermissionManage, "deployments.write"} {
		_ = fx.polStore.SetGrant(ctx, policy.Grant{
			Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
			Permission: perm, Decision: policy.Allow,
		})
	}

	svc, err := apikey.NewService(apikey.Config{
		Store:            fx.akStore,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: fx.creatorCA,
		Clock:            fx.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	issued, err := svc.Create(bindPrincipal(t, aliceP, "t1"), fx.ga, apikey.CreateRequest{
		Name:        "fault-key",
		Permissions: []string{"deployments.write"},
	})
	if err != nil {
		t.Fatal(err)
	}
	keyCtx := bindPrincipal(t, issued.Key.PrincipalRef(), "t1")
	outage := errors.New("backend db unreachable")

	// 1. Liveness outage -> fail closed with ErrAuthorityUnavailable on BOTH Verify and Authorize (never falls back to key.Permissions).
	caLiveFail, _ := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness:    apikey.PrincipalLivenessFunc(func(context.Context, string, scope.PrincipalRef) error { return outage }),
		Membership:  fx.scopeReg,
		Permissions: fx.ga,
	})
	svcLiveFail, _ := apikey.NewService(apikey.Config{
		Store:            fx.akStore,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: caLiveFail,
		Clock:            fx.clk,
	})
	if _, err := svcLiveFail.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}); !errors.Is(err, secid.ErrUnauthenticated) || !errors.Is(err, apikey.ErrAuthorityUnavailable) {
		t.Fatalf("P1 #7 Verify liveness outage = %v, want ErrUnauthenticated+ErrAuthorityUnavailable", err)
	}
	authzLiveFail, _ := svcLiveFail.NewAuthorizer(apikey.AuthorizerConfig{})
	if err := authzLiveFail.Authorize(keyCtx, "deployments.write"); !errors.Is(err, apikey.ErrAuthorityUnavailable) || !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("liveness outage = %v, want ErrAuthorityUnavailable", err)
	}

	// 2. Membership outage -> fail closed with ErrAuthorityUnavailable.
	fx.tenantAuth.err = outage
	authzNormal, _ := svc.NewAuthorizer(apikey.AuthorizerConfig{})
	if err := authzNormal.Authorize(keyCtx, "deployments.write"); !errors.Is(err, apikey.ErrAuthorityUnavailable) {
		t.Fatalf("membership outage = %v, want ErrAuthorityUnavailable", err)
	}
	fx.tenantAuth.err = nil

	// 3. Permissions outage -> fail closed with ErrAuthorityUnavailable (and Rotate does NOT misclassify outage as ErrPermissionEscalation).
	caPermFail, _ := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness:    apikey.PrincipalLivenessFunc(func(context.Context, string, scope.PrincipalRef) error { return nil }),
		Membership:  fx.scopeReg,
		Permissions: faultPolicyAuthorizer{err: outage},
	})
	svcPermFail, _ := apikey.NewService(apikey.Config{
		Store:            fx.akStore,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: caPermFail,
		Clock:            fx.clk,
	})
	authzPermFail, _ := svcPermFail.NewAuthorizer(apikey.AuthorizerConfig{})
	if err := authzPermFail.Authorize(keyCtx, "deployments.write"); !errors.Is(err, apikey.ErrAuthorityUnavailable) {
		t.Fatalf("permissions outage = %v, want ErrAuthorityUnavailable", err)
	}
	if _, err := svcPermFail.Rotate(bindPrincipal(t, aliceP, "t1"), fx.ga, issued.Key.ID, time.Hour); !errors.Is(err, apikey.ErrAuthorityUnavailable) || errors.Is(err, apikey.ErrPermissionEscalation) {
		t.Fatalf("P1 #8 Rotate permissions outage = %v, want ErrAuthorityUnavailable (NOT ErrPermissionEscalation)", err)
	}

	// P1 #8: Backend error from Create/Rotate caller authz propagates directly (NOT misclassified as ErrPermissionEscalation).
	errAuthz := fixedErrAuthz{
		allowPerm: apikey.PermissionManage,
		otherErr:  outage,
	}
	if _, err := svc.Create(bindPrincipal(t, aliceP, "t1"), errAuthz, apikey.CreateRequest{
		Name:        "outage-create",
		Permissions: []string{"deployments.write"},
	}); !errors.Is(err, outage) || errors.Is(err, apikey.ErrPermissionEscalation) {
		t.Fatalf("P1 #8 Create backend error = %v, want raw outage (NOT ErrPermissionEscalation)", err)
	}
	if _, err := svc.Rotate(bindPrincipal(t, aliceP, "t1"), errAuthz, issued.Key.ID, time.Hour); !errors.Is(err, outage) || errors.Is(err, apikey.ErrPermissionEscalation) {
		t.Fatalf("P1 #8 Rotate caller backend error = %v, want raw outage (NOT ErrPermissionEscalation)", err)
	}

	// 4. Restrictions outage -> fail closed with ErrAuthorityUnavailable.
	authzRestFail, _ := svc.NewAuthorizer(apikey.AuthorizerConfig{Restrictions: faultRestrictionChecker{err: outage}})
	if err := authzRestFail.Authorize(keyCtx, "deployments.write"); !errors.Is(err, apikey.ErrAuthorityUnavailable) {
		t.Fatalf("restrictions outage = %v, want ErrAuthorityUnavailable", err)
	}

	// 5. Store.Get outage -> fail closed with ErrAuthorityUnavailable.
	svcStoreFail, _ := apikey.NewService(apikey.Config{
		Store:            failingGetStore{Store: fx.akStore, getErr: outage},
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: fx.creatorCA,
		Clock:            fx.clk,
	})
	authzStoreFail, _ := svcStoreFail.NewAuthorizer(apikey.AuthorizerConfig{})
	if err := authzStoreFail.Authorize(keyCtx, "deployments.write"); !errors.Is(err, apikey.ErrAuthorityUnavailable) {
		t.Fatalf("store.Get outage = %v, want ErrAuthorityUnavailable", err)
	}
}

func TestAPIKeyTransparentDecoratorInvarianceAndIdentityBoundaries(t *testing.T) {
	ctx := context.Background()
	fx := newCreatorBoundFixture(t)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	aliceAcc, err := fx.idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: aliceAcc.ID}
	fx.tenantAuth.active["t1:user:"+aliceAcc.ID] = true
	for _, perm := range []string{apikey.PermissionManage, "deployments.write"} {
		_ = fx.polStore.SetGrant(ctx, policy.Grant{
			Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
			Permission: perm, Decision: policy.Allow,
		})
	}

	svc, err := apikey.NewService(apikey.Config{
		Store:            fx.akStore,
		DefaultMode:      apikey.AuthorityModeIndependentService,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeIndependentService, apikey.AuthorityModeCreatorBound},
		CreatorAuthority: fx.creatorCA,
		Clock:            fx.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx := bindPrincipal(t, aliceP, "t1")
	indKey, err := svc.Create(aliceCtx, fx.ga, apikey.CreateRequest{
		Name:        "ind-key",
		Mode:        apikey.AuthorityModeIndependentService,
		Permissions: []string{"deployments.write"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cbKey, err := svc.Create(aliceCtx, fx.ga, apikey.CreateRequest{
		Name:        "cb-key",
		Mode:        apikey.AuthorityModeCreatorBound,
		Permissions: []string{"deployments.write"},
	})
	if err != nil {
		t.Fatal(err)
	}

	indCtx := bindPrincipal(t, indKey.Key.PrincipalRef(), "t1")
	cbCtx := bindPrincipal(t, cbKey.Key.PrincipalRef(), "t1")

	// AK-007 (R-02): Transparent decorator wrapping Base OR wrapping the composed Authorizer MUST NOT alter decisions!
	directAuthz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: fx.ga, Restrictions: fx.ga})
	if err != nil {
		t.Fatal(err)
	}
	wrappedBase := &transparentAuthzDecorator{inner: fx.ga}
	decoratedBaseAuthz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: wrappedBase, Restrictions: fx.ga})
	if err != nil {
		t.Fatal(err)
	}
	outerDecorated := &transparentAuthzDecorator{inner: directAuthz}

	for _, tc := range []struct {
		name      string
		callCtx   context.Context
		perm      string
		wantAllow bool
	}{
		{"ind-allowed", indCtx, "deployments.write", true},
		{"ind-out-of-ceiling", indCtx, "billing.admin", false},
		{"cb-allowed", cbCtx, "deployments.write", true},
		{"cb-out-of-ceiling", cbCtx, "billing.admin", false},
		{"user-allowed", aliceCtx, "deployments.write", true},
		{"user-denied", aliceCtx, "billing.admin", false},
	} {
		for _, impl := range []struct {
			label string
			a     policy.Authorizer
		}{
			{"direct", directAuthz},
			{"decoratedBase", decoratedBaseAuthz},
			{"outerDecorated", outerDecorated},
		} {
			err := impl.a.Authorize(tc.callCtx, tc.perm)
			if tc.wantAllow && err != nil {
				t.Fatalf("%s/%s: got err %v, want allow", tc.name, impl.label, err)
			}
			if !tc.wantAllow && !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("%s/%s: got %v, want ErrDenied", tc.name, impl.label, err)
			}
		}
	}
	if wrappedBase.calls == 0 || outerDecorated.calls == 0 {
		t.Fatalf("expected transparent decorators to be invoked (base=%d outer=%d)", wrappedBase.calls, outerDecorated.calls)
	}

	// AK-009: Identity boundaries — Verify NEVER mints PrincipalUser or impersonation Actor.
	pipe, err := secid.NewPipeline(svc)
	if err != nil {
		t.Fatal(err)
	}
	authedCtx, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: cbKey.Secret})
	if err != nil {
		t.Fatal(err)
	}
	p, tenant, ok := secid.Identity(authedCtx)
	if !ok || p != cbKey.Key.PrincipalRef() || p.Kind != secid.PrincipalService || tenant != "t1" {
		t.Fatalf("Verify identity = (%+v, %q, %v)", p, tenant, ok)
	}
	if secid.IsImpersonating(authedCtx) {
		t.Fatal("API key authentication must NEVER set impersonation Actor")
	}

	// AK-009: API key CANNOT recursively create a creator-bound key even if it somehow held apikeys.manage.
	keyWithManage, err := svc.Create(aliceCtx, fx.ga, apikey.CreateRequest{
		Name:        "key-mgr",
		Mode:        apikey.AuthorityModeIndependentService,
		Permissions: []string{apikey.PermissionManage, "deployments.write"},
	})
	if err != nil {
		t.Fatal(err)
	}
	keyMgrCtx := bindPrincipal(t, keyWithManage.Key.PrincipalRef(), "t1")
	if _, err := svc.Create(keyMgrCtx, directAuthz, apikey.CreateRequest{
		Name:        "recursive-cb",
		Mode:        apikey.AuthorityModeCreatorBound,
		Permissions: []string{"deployments.write"},
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("recursive creator-bound key Create = %v, want ErrDenied", err)
	}

	// AK-009 & P0 #4: External / unauthenticated / user / ANOTHER API key principal CANNOT call Revalidate!
	req := apikey.RevalidateRequest{Target: t1, KeyID: cbKey.Key.ID, Permission: "deployments.write"}
	if _, err := svc.Revalidate(ctx, req); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unauthenticated Revalidate = %v, want ErrDenied", err)
	}
	if _, err := svc.Revalidate(aliceCtx, req); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("end-user Revalidate = %v, want ErrDenied", err)
	}
	if _, err := svc.Revalidate(indCtx, req); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("P0 #4 cross-apikey Revalidate = %v, want ErrDenied", err)
	}
	if _, err := svc.Revalidate(cbCtx, req); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("P0 #4 self-apikey Revalidate = %v, want ErrDenied", err)
	}
	// Wrong target scope also rejected.
	workerWrongScope := bindPrincipal(t, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "worker-1"}, "t2")
	if _, err := svc.Revalidate(workerWrongScope, req); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant worker Revalidate = %v, want ErrDenied", err)
	}
	// Trusted internal worker bound to t1 succeeds!
	workerCtx := bindPrincipal(t, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "worker-1"}, "t1")
	reqWithRestrictions := req
	reqWithRestrictions.Restrictions = fx.ga
	reval, err := svc.Revalidate(workerCtx, reqWithRestrictions)
	if err != nil || reval.Key.ID != cbKey.Key.ID || reval.Key.SecretHash != "" || reval.AuthorityRevision == "" {
		t.Fatalf("trusted worker Revalidate = (%+v, %v)", reval, err)
	}
}

type fixedErrAuthz struct {
	allowPerm string
	otherErr  error
}

func (f fixedErrAuthz) Authorize(_ context.Context, perm string) error {
	if perm == f.allowPerm {
		return nil
	}
	return f.otherErr
}

// TestAPIKeyCreatorAuthoritySingleEvaluationAndSQLiteMaxOpenOneUOW verifies P1 #5
// (single CheckCreator per Authorize/Revalidate/Rotate with multiple permissions)
// and P1 #6 (tenancy/database.Authority participates in active UOW on SQLite MaxOpen(1) without deadlock).
func TestAPIKeyCreatorAuthoritySingleEvaluationAndSQLiteMaxOpenOneUOW(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 9, 16, 30, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "maxopen1_uow.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"tenancy":  tenancydb.MigrationsFor(d.Engine),
		"policy":   policydb.MigrationsFor(d.Engine),
		"identity": identitydb.MigrationsFor(d.Engine),
		"apikey":   apikeydb.MigrationsFor(d.Engine),
	}), 3000001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "policy", Directory: "policy"},
		{Module: "identity", Directory: "identity"},
		{Module: "apikey", Directory: "apikey"},
	}); err != nil {
		t.Fatal(err)
	}

	akStore, _ := apikeydb.NewStore(res.Pool(), d)
	polStore, _ := policydb.NewStore(res.Pool(), d)
	polStore.Clock = clk
	idStore, _ := identitydb.NewStore(res.Pool(), d)
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
	}), keyring.WithClock(clk))
	idSvc, _ := modid.NewService(modid.Config{
		Store: idStore, KeyRing: krMgr, Issuer: "https://id.local", Audience: "api", Clock: clk,
		PasswordParams: modid.PasswordParams{MemoryKiB: 16 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	aliceAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice@example.com", Username: "alice", Password: "StrongPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: aliceAcc.ID}
	workerP := scope.PrincipalRef{Kind: secid.PrincipalService, ID: "worker-1"}
	tmTbl := d.Table("pangolin_security", "tenant_memberships")
	for _, p := range []scope.PrincipalRef{aliceP, workerP} {
		if _, err := res.Pool().ExecContext(ctx,
			"INSERT INTO "+tmTbl+"(tenant_id,principal_kind,principal_id,state,revision) VALUES(?,?,?,?,?)",
			"t1", p.Kind, p.ID, "active", 1,
		); err != nil {
			t.Fatal(err)
		}
	}

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	pb := policy.NewDefinitionBuilder()
	_ = apikey.RegisterPermissions(pb)
	pb.AddGroup(policy.PermissionGroup{Name: "ops", DisplayName: "Ops"})
	pb.Add(policy.PermissionDefinition{Code: "ops.a", Group: "ops"})
	pb.Add(policy.PermissionDefinition{Code: "ops.b", Group: "ops"})
	pb.Add(policy.PermissionDefinition{Code: "ops.c", Group: "ops"})
	polReg, _ := pb.Build()
	ga := &policy.GrantAuthorizer{Store: polStore, Registry: polReg}
	for _, perm := range []string{apikey.PermissionManage, "ops.a", "ops.b", "ops.c"} {
		_ = polStore.SetGrant(ctx, policy.Grant{
			Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(aliceP),
			Permission: perm, Decision: policy.Allow,
		})
	}

	tenantAuth := tenancydb.Authority{DB: res.Pool(), Dialect: d}
	tProv := tenancy.Provider{Authority: tenantAuth}
	scopeReg, _ := scope.NewRegistry(secid.Identity, tProv)

	var livenessCalls, membershipCalls int
	countingCA, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness: apikey.PrincipalLivenessFunc(func(c context.Context, tid string, p scope.PrincipalRef) error {
			livenessCalls++
			return idSvc.CheckAccountActive(c, tid, p.ID)
		}),
		Membership:  countingMembership{inner: scopeReg, count: &membershipCalls},
		Permissions: ga,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:            akStore,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: countingCA,
		Clock:            clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: ga, Restrictions: ga})
	if err != nil {
		t.Fatal(err)
	}

	aliceCtx := bindPrincipal(t, aliceP, "t1")
	issued, err := svc.Create(aliceCtx, ga, apikey.CreateRequest{
		Name:        "multi-perm-key",
		Permissions: []string{"ops.a", "ops.b", "ops.c"},
	})
	if err != nil {
		t.Fatal(err)
	}
	keyCtx := bindPrincipal(t, issued.Key.PrincipalRef(), "t1")

	// P1 #5a: Authorize calls Liveness & Membership EXACTLY ONCE.
	livenessCalls, membershipCalls = 0, 0
	if err := authz.Authorize(keyCtx, "ops.a"); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if livenessCalls != 1 || membershipCalls != 1 {
		t.Fatalf("Authorize calls = (liveness=%d, membership=%d), want (1, 1)", livenessCalls, membershipCalls)
	}

	// P1 #5b: Rotate with 3 permissions calls Liveness & Membership EXACTLY ONCE (no N+1).
	livenessCalls, membershipCalls = 0, 0
	if _, err := svc.Rotate(aliceCtx, ga, issued.Key.ID, time.Hour); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if livenessCalls != 1 || membershipCalls != 1 {
		t.Fatalf("Rotate(3 perms) calls = (liveness=%d, membership=%d), want (1, 1)", livenessCalls, membershipCalls)
	}

	// P1 #6: Revalidate(LockRow:true) inside ReadWrite UOW on SQLite MaxOpen(1) with real tenancy/database.Authority MUST NOT deadlock!
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	workerCtx := bindPrincipal(t, workerP, "t1")
	livenessCalls, membershipCalls = 0, 0
	if err := mgr.Within(workerCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		reval, err := svc.Revalidate(txCtx, apikey.RevalidateRequest{
			Target:       t1,
			KeyID:        issued.Key.ID,
			Permission:   "ops.b",
			LockRow:      true,
			Restrictions: ga,
		})
		if err != nil {
			return err
		}
		if reval.AuthorityRevision == "" {
			t.Fatal("expected non-empty AuthorityRevision")
		}
		return nil
	}); err != nil {
		t.Fatalf("P1 #6 SQLite MaxOpen(1) Revalidate inside ReadWrite UOW failed: %v", err)
	}
	if livenessCalls != 1 || membershipCalls != 1 {
		t.Fatalf("Revalidate calls = (liveness=%d, membership=%d), want (1, 1)", livenessCalls, membershipCalls)
	}
}

type countingMembership struct {
	inner scope.MembershipChecker
	count *int
}

func (c countingMembership) CheckMembership(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (string, error) {
	*c.count++
	return c.inner.CheckMembership(ctx, p, ref)
}

type faultyLookupStore struct {
	apikey.Store
	findErr     error
	findKey     *apikey.APIKey
	tamperedKey *apikey.APIKey
}

func (f faultyLookupStore) FindBySecretHash(ctx context.Context, hash string) (apikey.APIKey, error) {
	if f.findErr != nil {
		return apikey.APIKey{}, f.findErr
	}
	if f.findKey != nil {
		return *f.findKey, nil
	}
	return f.Store.FindBySecretHash(ctx, hash)
}

func (f faultyLookupStore) Get(ctx context.Context, target scope.ScopeRef, keyID string) (apikey.APIKey, error) {
	if f.tamperedKey != nil {
		return *f.tamperedKey, nil
	}
	return f.Store.Get(ctx, target, keyID)
}

func (f faultyLookupStore) GetForShare(ctx context.Context, target scope.ScopeRef, keyID string) (apikey.APIKey, error) {
	if f.tamperedKey != nil {
		return *f.tamperedKey, nil
	}
	return f.Store.GetForShare(ctx, target, keyID)
}

// TestAPIKeyReviewHardeningVerifyCreateRotateAndStoreIntegrity covers P1 #3,
// P2 #5, P2 #6, P2 #7, Nit #10, and Nit #14.
func TestAPIKeyReviewHardeningVerifyCreateRotateAndStoreIntegrity(t *testing.T) {
	ctx := context.Background()
	fx := newCreatorBoundFixture(t)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	aliceAcc, err := fx.idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "alice-rev@example.com", Username: "alice-rev", Password: "StrongPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: aliceAcc.ID}
	adminP := scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin-rev"}
	workerP := scope.PrincipalRef{Kind: secid.PrincipalService, ID: "worker-1"}
	fx.tenantAuth.active["t1:user:"+aliceAcc.ID] = true
	fx.tenantAuth.active["t1:user:admin-rev"] = true
	fx.tenantAuth.active["t1:service:worker-1"] = true
	for _, p := range []scope.PrincipalRef{aliceP, adminP} {
		for _, perm := range []string{apikey.PermissionManage, "deployments.read"} {
			if err := fx.polStore.SetGrant(ctx, policy.Grant{
				Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(p),
				Permission: perm, Decision: policy.Allow,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}

	// P1 #3 & Nit #10: Verify preserves ErrAuthorityUnavailable + cause on non-ErrNotFound store outage
	// without duplicating sentinel text.
	dbDown := errors.New("postgres pool closed")
	svcOutage, err := apikey.NewService(apikey.Config{
		Store:            faultyLookupStore{Store: fx.akStore, findErr: dbDown},
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: fx.creatorCA,
		Clock:            fx.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, verifyErr := svcOutage.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "pgak_some_secret_value_12345678901234567890"})
	if !errors.Is(verifyErr, secid.ErrUnauthenticated) || !errors.Is(verifyErr, apikey.ErrAuthorityUnavailable) || !errors.Is(verifyErr, scope.ErrAuthorityUnavailable) || !errors.Is(verifyErr, dbDown) {
		t.Fatalf("Verify store outage = %v, want Unauthenticated+AuthorityUnavailable+cause", verifyErr)
	}

	// P2 #5 & Nit #14: Create rejects blank permissions in memory BEFORE calling CheckCreator,
	// and defensively copies + normalizes ExpiresAt to UTC.
	var livenessCalls, membershipCalls int
	countingCA, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness: apikey.PrincipalLivenessFunc(func(c context.Context, tid string, p scope.PrincipalRef) error {
			livenessCalls++
			return fx.idSvc.CheckAccountActive(c, tid, p.ID)
		}),
		Membership:  countingMembership{inner: fx.scopeReg, count: &membershipCalls},
		Permissions: fx.ga,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:            fx.akStore,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: countingCA,
		Clock:            fx.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx := bindPrincipal(t, aliceP, "t1")
	if _, err := svc.Create(aliceCtx, fx.ga, apikey.CreateRequest{
		Name:        "bad-perms",
		Permissions: []string{"deployments.read", "   "},
	}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Create blank perm = %v, want ErrInvalid", err)
	}
	if livenessCalls != 0 || membershipCalls != 0 {
		t.Fatalf("Create blank perm hit CheckCreator (liveness=%d, membership=%d), want (0, 0)", livenessCalls, membershipCalls)
	}

	// Nit #14: ExpiresAt pointer is copied and normalized to UTC so caller mutation cannot affect stored key.
	locPlus8 := time.FixedZone("UTC+8", 8*3600)
	expLocal := fx.clk.Now().Add(2 * time.Hour).In(locPlus8)
	origUTC := expLocal.UTC()
	issued, err := svc.Create(aliceCtx, fx.ga, apikey.CreateRequest{
		Name:        "utc-exp",
		Permissions: []string{"deployments.read"},
		ExpiresAt:   &expLocal,
	})
	if err != nil {
		t.Fatal(err)
	}
	expLocal = fx.clk.Now().Add(-time.Hour) // mutate caller's variable after Create
	if issued.Key.ExpiresAt == nil || issued.Key.ExpiresAt.Location() != time.UTC || !issued.Key.ExpiresAt.Equal(origUTC) {
		t.Fatalf("ExpiresAt not copied/UTC-normalized: got %v, want %v UTC", issued.Key.ExpiresAt, origUTC)
	}

	// P2 #7: Rotate rejects empty/whitespace keyID with ErrInvalid, and distinguishes creator
	// membership revocation (scope.ErrDenied, NOT ErrPermissionEscalation) from permission loss.
	adminCtx := bindPrincipal(t, adminP, "t1")
	if _, err := svc.Rotate(adminCtx, fx.ga, "", time.Hour); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Rotate empty keyID = %v, want ErrInvalid", err)
	}
	if _, err := svc.Rotate(adminCtx, fx.ga, " "+issued.Key.ID, time.Hour); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("Rotate whitespace keyID = %v, want ErrInvalid", err)
	}
	// Revoke alice's tenant membership (while alice still has the deployments.read grant!).
	delete(fx.tenantAuth.active, "t1:user:"+aliceAcc.ID)
	_, rotErr := svc.Rotate(adminCtx, fx.ga, issued.Key.ID, time.Hour)
	if !errors.Is(rotErr, scope.ErrDenied) || errors.Is(rotErr, apikey.ErrPermissionEscalation) {
		t.Fatalf("Rotate after membership revocation = %v, want scope.ErrDenied (NOT ErrPermissionEscalation)", rotErr)
	}
	fx.tenantAuth.active["t1:user:"+aliceAcc.ID] = true

	// P2 #6: Store returning a key with mismatched Scope or ID fails closed in Authorize, CurrentKey, Revalidate, and Rotate.
	wrongScopeKey := issued.Key
	wrongScopeKey.Scope = scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}
	svcTampered, err := apikey.NewService(apikey.Config{
		Store:            faultyLookupStore{Store: fx.akStore, tamperedKey: &wrongScopeKey},
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		CreatorAuthority: fx.creatorCA,
		Clock:            fx.clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	authzTampered, err := svcTampered.NewAuthorizer(apikey.AuthorizerConfig{Base: fx.ga, Restrictions: fx.ga})
	if err != nil {
		t.Fatal(err)
	}
	keyCtx := bindPrincipal(t, issued.Key.PrincipalRef(), "t1")
	workerCtx := bindPrincipal(t, workerP, "t1")
	if err := authzTampered.Authorize(keyCtx, "deployments.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("tampered Store Authorize = %v, want ErrDenied", err)
	}
	if _, err := svcTampered.CurrentKey(keyCtx); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("tampered Store CurrentKey = %v, want ErrDenied", err)
	}
	if _, err := svcTampered.Revalidate(workerCtx, apikey.RevalidateRequest{
		Target: t1, KeyID: issued.Key.ID, Permission: "deployments.read",
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("tampered Store Revalidate = %v, want ErrDenied", err)
	}
	if _, err := svcTampered.Rotate(adminCtx, fx.ga, issued.Key.ID, time.Hour); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("tampered Store Rotate = %v, want ErrDenied", err)
	}

	// P1 #2: Verify rejects keys returned with empty ID, untrimmed ID, or invalid Scope
	// so it can NEVER mint a malformed "apikey:" principal that bypasses KeyPrincipalID.
	indSecret := "pgak_verify_integrity_secret_12345678901234567890"
	indHash := apikey.HashSecret(indSecret)
	for _, tc := range []struct {
		name string
		key  apikey.APIKey
	}{
		{"empty-id", apikey.APIKey{ID: "", Scope: t1, SecretHash: indHash, AuthorityMode: apikey.AuthorityModeIndependentService}},
		{"whitespace-id", apikey.APIKey{ID: " ak_1", Scope: t1, SecretHash: indHash, AuthorityMode: apikey.AuthorityModeIndependentService}},
		{"invalid-scope", apikey.APIKey{ID: "ak_1", Scope: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "mismatch"}, SecretHash: indHash, AuthorityMode: apikey.AuthorityModeIndependentService}},
	} {
		kCopy := tc.key
		badVerifySvc, err := apikey.NewService(apikey.Config{
			Store:       faultyLookupStore{Store: fx.akStore, findKey: &kCopy},
			DefaultMode: apikey.AuthorityModeIndependentService,
			Clock:       fx.clk,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := badVerifySvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: indSecret}); !errors.Is(err, secid.ErrUnauthenticated) {
			t.Fatalf("Verify(%s) = %v, want ErrUnauthenticated", tc.name, err)
		}
	}

	// Nit #9: Nil *Service fails closed with ErrInvalid on legacy methods, and RevokeWithReason rejects empty/untrimmed keyID.
	var nilSvc *apikey.Service
	if _, err := nilSvc.Create(aliceCtx, fx.ga, apikey.CreateRequest{Name: "x", Permissions: []string{"deployments.read"}}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("nilSvc.Create = %v, want ErrInvalid", err)
	}
	if _, err := nilSvc.Rotate(adminCtx, fx.ga, issued.Key.ID, time.Hour); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("nilSvc.Rotate = %v, want ErrInvalid", err)
	}
	if err := nilSvc.RevokeWithReason(adminCtx, fx.ga, issued.Key.ID, "r"); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("nilSvc.RevokeWithReason = %v, want ErrInvalid", err)
	}
	if _, err := nilSvc.List(adminCtx, fx.ga); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("nilSvc.List = %v, want ErrInvalid", err)
	}
	if _, err := nilSvc.ListByCreator(aliceCtx, fx.ga, aliceP); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("nilSvc.ListByCreator = %v, want ErrInvalid", err)
	}
	if _, err := nilSvc.NotifyExpiring(ctx, t1, time.Hour); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("nilSvc.NotifyExpiring = %v, want ErrInvalid", err)
	}
	if err := svc.RevokeWithReason(adminCtx, fx.ga, "", "r"); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("RevokeWithReason empty keyID = %v, want ErrInvalid", err)
	}
	if err := svc.RevokeWithReason(adminCtx, fx.ga, " "+issued.Key.ID, "r"); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("RevokeWithReason untrimmed keyID = %v, want ErrInvalid", err)
	}
}
