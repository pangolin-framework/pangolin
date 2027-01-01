package journeys_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	policybridge "github.com/pangolin-framework/pangolin/modules/decisions/policy"
	"github.com/pangolin-framework/pangolin/modules/externalcred"
	ecdb "github.com/pangolin-framework/pangolin/modules/externalcred/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

type jrnMaintenanceProvider struct {
	maintenance atomic.Bool
	timeout     atomic.Bool
}

func (p *jrnMaintenanceProvider) Name() string { return "maint" }
func (p *jrnMaintenanceProvider) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{SupportsBatch: true}
}
func (p *jrnMaintenanceProvider) ValidateDeclaration(decisions.Declaration) error { return nil }
func (p *jrnMaintenanceProvider) Evaluate(_ context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	if p.timeout.Load() {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeTimeout, Message: "eval timeout"}}
	}
	var in policybridge.EvalInput
	_ = json.Unmarshal(req.InputJSON, &in)
	eff := "abstain"
	if p.maintenance.Load() && in.Permission == "ci.deploy.prod" {
		eff = "deny"
	}
	raw, _ := json.Marshal(policybridge.OutputDecision{Effect: eff})
	return decisions.EvalResponse{ValueJSON: raw}
}

type jrnUserVerifier struct {
	principal scope.PrincipalRef
	tenant    string
}

func (v jrnUserVerifier) Kind() string { return identity.BearerKind }
func (v jrnUserVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status: identity.StatusAuthenticated, Principal: v.principal, Tenant: v.tenant, Method: identity.MethodJWT,
	}, nil
}

type jrnKeyVerifier struct {
	principal scope.PrincipalRef
	tenant    string
	repo      scope.ScopeRef
	checker   scope.MembershipChecker
}

func (v jrnKeyVerifier) Kind() string { return identity.APIKeyKind }
func (v jrnKeyVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status: identity.StatusAuthenticated, Principal: v.principal, Tenant: v.tenant, Method: identity.MethodAPIKey,
		Delegation: &identity.KeyDelegation{
			ID: "k-ci", Scope: v.repo,
			Check: func(ctx context.Context, perm string) error {
				if perm != "ci.build.trigger" {
					return scope.ErrDenied
				}
				_, err := v.checker.CheckMembership(ctx, v.principal, v.repo)
				return err
			},
		},
	}, nil
}

func TestJRN_EXT_01_DroneStyleDynamicGitAuthorization(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	admin := scope.PrincipalRef{Kind: "user", ID: "admin"}
	t1 := scope.ScopeRef{TenantID: "acme", Kind: "tenant", ID: "acme"}
	repo := scope.ScopeRef{TenantID: "acme", Kind: "git.repo", ID: "repo-42"}

	// Real SQLite database with both 4980001 (role templates) and 4980002–4980003 (externalcred).
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "drone.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mrun, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"permissions":  policydb.MigrationsFor(d.Engine),
		"externalcred": ecdb.MigrationsFor(d.Engine),
	}), 4980003, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mrun.Apply(ctx, []migration.ModuleMigrations{
		{Module: "permissions", Directory: "permissions"},
		{Module: "externalcred", Directory: "externalcred"},
	}); err != nil {
		t.Fatal(err)
	}

	// Simulated Git Server (OAuth2 PKCE without id_token + live repo permissions API).
	var gitPush atomic.Bool
	var gitAdmin atomic.Bool
	var gitOutage atomic.Bool
	var gitAPICalls atomic.Int64
	gitPush.Store(true)
	gitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"gho_live","refresh_token":"ghr_live","token_type":"Bearer","scope":"repo","expires_in":3600}`))
		case "/api/v1/repos/acme/pay-api":
			gitAPICalls.Add(1)
			if gitOutage.Load() {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "repo-42", "pull": true, "push": gitPush.Load(), "admin": gitAdmin.Load(),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gitSrv.Close()

	// Step 1: Tenant admin creates git.repo role templates keeping AllowedScopeKinds=["git.repo"].
	polStore, _ := policydb.NewStore(res.Pool(), d)
	polStore.Clock = clk
	cache, _ := kcache.NewMemory(256, clk)
	cachedStore, _ := policy.NewCachedGrantStore(polStore, cache)
	polReg, _ := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "ci.repo.read", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
			b.Add(policy.PermissionDefinition{Code: "ci.build.trigger", Group: "ci", Parent: "ci.repo.read", AllowedScopeKinds: []string{"git.repo"}})
			b.Add(policy.PermissionDefinition{Code: "ci.deploy.prod", Group: "ci", Parent: "ci.build.trigger", AllowedScopeKinds: []string{"git.repo"}})
			return nil
		}),
	)
	for _, p := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage} {
		_ = cachedStore.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(admin), Permission: p, Decision: policy.Allow})
	}
	polMgr, _ := policy.NewManager(cachedStore, polReg, nil)
	adminCtx, _ := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) { return admin, "acme", true }).Bind(ctx, t1)
	for _, tpl := range []struct{ id, name string }{{"git.reader", "Reader"}, {"git.writer", "Writer"}, {"git.admin", "Admin"}} {
		if _, err := polMgr.CreateRoleTemplate(adminCtx, "git.repo", tpl.id, tpl.name, ""); err != nil {
			t.Fatal(err)
		}
	}
	_ = polMgr.SetTemplateGrant(adminCtx, "git.repo", "git.writer", "ci.repo.read", policy.Allow)
	_ = polMgr.SetTemplateGrant(adminCtx, "git.repo", "git.writer", "ci.build.trigger", policy.Allow)
	_ = polMgr.SetTemplateGrant(adminCtx, "git.repo", "git.writer", "ci.deploy.prod", policy.Allow)
	_ = polMgr.SetTemplateGrant(adminCtx, "git.repo", "git.admin", "ci.repo.read", policy.Allow)
	_ = polMgr.SetTemplateGrant(adminCtx, "git.repo", "git.admin", "ci.build.trigger", policy.Allow)
	_ = polMgr.SetTemplateGrant(adminCtx, "git.repo", "git.admin", "ci.deploy.prod", policy.Allow)

	// Step 2: Alice binds Git account via modules/externalcred (OAuth2 PKCE, no id_token).
	credStore, _ := ecdb.NewStore(res.Pool(), d)
	credStore.Clock = clk
	memRing, _ := keyring.NewMemoryStore()
	ring, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	enc, _ := keyring.NewAESGCMEncryptor(ring, true)
	credSvc, _ := externalcred.NewService(externalcred.Config{
		Store: credStore, Encryptor: enc, Clock: clk,
		HTTPClientFactory: func(bool, string) (*http.Client, error) { return gitSrv.Client(), nil },
	})
	_, _ = credSvc.CreateConnection(ctx, externalcred.ConnectionInput{
		TenantID: "acme", ConnectionID: "gitea", Name: "Gitea", AuthType: externalcred.AuthTypeOAuth2PKCE,
		AuthorizeURL: gitSrv.URL + "/authorize", TokenURL: gitSrv.URL + "/token", APIBaseURL: gitSrv.URL + "/api/v1",
		ClientID: "drone", AllowPrivateNet: true, Enabled: true,
	})
	start, err := credSvc.StartOAuth2(ctx, "acme", "gitea", alice, "repo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := credSvc.CompleteOAuth2(ctx, start.State, "code-123"); err != nil {
		t.Fatal(err)
	}

	// Step 3: RouteScopeResolver + external.Provider + GrantAuthorizer + ReadWrite UOW (1 Git call!).
	aliceID := func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "acme", true }
	ga := &policy.GrantAuthorizer{Store: cachedStore, Registry: polReg}
	extProv, err := external.NewProvider(external.ProviderConfig{
		Kind: "git.repo", Parents: []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		Identity: aliceID, Permissions: ga, Clock: clk,
		FetchAuthority: func(fctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			tok, terr := credSvc.AcquireAccessToken(fctx, ref.TenantID, "gitea", p)
			if terr != nil {
				return external.ExternalSnapshot{}, scope.ErrDenied
			}
			defer tok.Token.Zero()
			req, _ := http.NewRequestWithContext(fctx, http.MethodGet, gitSrv.URL+"/api/v1/repos/acme/pay-api", nil)
			req.Header.Set("Authorization", "Bearer "+string(tok.Token.Bytes()))
			resp, rerr := gitSrv.Client().Do(req)
			if rerr != nil {
				return external.ExternalSnapshot{}, external.ClassifyUpstreamError(0, rerr)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return external.ExternalSnapshot{}, external.ClassifyUpstreamError(resp.StatusCode, nil)
			}
			var body struct {
				Pull  bool `json:"pull"`
				Push  bool `json:"push"`
				Admin bool `json:"admin"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&body)
			var roles []string
			if body.Pull {
				roles = append(roles, "git.reader")
			}
			if body.Push {
				roles = append(roles, "git.writer")
			}
			if body.Admin {
				roles = append(roles, "git.admin")
			}
			if len(roles) == 0 {
				return external.ExternalSnapshot{}, scope.ErrDenied
			}
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: roles}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ga.RoleResolvers = []policy.RoleResolver{extProv}
	rb, _ := scope.NewRegistryBuilder(aliceID)
	_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: aliceID}})
	_ = extProv.RegisterWithBuilder(rb)
	sreg, _ := rb.Build()
	extProv.SetRegistry(sreg)

	routeResolver, err := transport.NewRouteScopeResolver(transport.RouteScopeConfig{
		Registry: sreg,
		Clock:    clk,
		Lookup: func(_ context.Context, tenantID string, r *http.Request) (scope.ScopeRef, string, error) {
			if tenantID == "acme" && r.URL.Path == "/repos/acme/pay-api" {
				return repo, "v1", nil
			}
			return scope.ScopeRef{}, "", scope.ErrDenied
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	uowMgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second,
		HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})

	userPipe, err := identity.NewPipeline(jrnUserVerifier{principal: alice, tenant: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/repos/acme/pay-api", nil)
	reqCtx, err := userPipe.Authenticate(kcache.WithRequestMemo(ctx), "tok-alice")
	if err != nil {
		t.Fatal(err)
	}
	boundCtx, err := routeResolver.Resolve(reqCtx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := uowMgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return policy.Require(txCtx, sreg, "ci.deploy.prod", nil)
	}); err != nil {
		t.Fatalf("step 3 build/deploy should pass: %v", err)
	}
	if gitAPICalls.Load() != 1 {
		t.Fatalf("expected 1 Git API call across Resolve + ReadWrite Within, got %d", gitAPICalls.Load())
	}

	// Step 4: Disable ci.deploy.prod on git.writer template -> immediate 403 on next request.
	if err := polMgr.SetTemplateGrant(adminCtx, "git.repo", "git.writer", "ci.deploy.prod", policy.Deny); err != nil {
		t.Fatal(err)
	}
	b4, _ := sreg.Bind(kcache.WithRequestMemo(ctx), repo)
	if err := sreg.Authorize(b4, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("step 4 template revoke must deny immediately: %v", err)
	}

	// Step 5: Re-enable template, add local User Deny, promote Alice to git.admin -> STILL 403.
	_ = polMgr.SetTemplateGrant(adminCtx, "git.repo", "git.writer", "ci.deploy.prod", policy.Allow)
	_ = cachedStore.SetGrant(ctx, policy.Grant{Scope: repo, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "ci.deploy.prod", Decision: policy.Deny})
	gitAdmin.Store(true)
	b5, _ := sreg.Bind(kcache.WithRequestMemo(ctx), repo)
	if err := sreg.Authorize(b5, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("step 5 user deny must beat git.admin: %v", err)
	}

	// Step 6: Creator-bound API key & delegated check fail immediately when Git revokes push/pull.
	pipe, _ := identity.NewPipeline(jrnKeyVerifier{principal: alice, tenant: "acme", repo: repo, checker: extProv})
	keyCtx, err := pipe.AuthenticateCredential(ctx, identity.Credential{Kind: identity.APIKeyKind, Value: "k"})
	if err != nil {
		t.Fatal(err)
	}
	keyReg, _ := scope.NewRegistry(identity.Identity, extProv)
	keyBound, err := keyReg.Bind(keyCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := identity.CheckDelegation(keyBound, "ci.build.trigger"); err != nil {
		t.Fatalf("step 6 active key should pass: %v", err)
	}
	gitPush.Store(false)
	gitAdmin.Store(false)
	if _, err := extProv.CheckMembership(ctx, alice, repo); err != nil {
		// pull is still true -> still member; verify role-based build fails via GrantAuthorizer.
		t.Fatalf("unexpected error while pull is true: %v", err)
	}
	b6, _ := sreg.Bind(kcache.WithRequestMemo(ctx), repo)
	if err := sreg.Authorize(b6, "ci.build.trigger"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("step 6 revoked push must deny ci.build.trigger: %v", err)
	}

	// Step 7: Git outage -> 503 ErrAuthorityUnavailable.
	gitOutage.Store(true)
	if _, err := sreg.Bind(kcache.WithRequestMemo(ctx), repo); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("step 7 outage must return ErrAuthorityUnavailable, got %v", err)
	}
	gitOutage.Store(false)
	gitPush.Store(true)
	_ = cachedStore.SetGrant(ctx, policy.Grant{Scope: repo, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "ci.deploy.prod", Decision: policy.Abstain})

	// Step 8: Mount modules/decisions/policy (RestrictOnly: true) maintenance window + Undetermined timeout.
	maintProv := &jrnMaintenanceProvider{}
	maintProv.maintenance.Store(true)
	spec, _ := policybridge.DefineSpec("authz.jrn.maint", decisions.WithProvider("maint"))
	decSvc, _ := decisions.NewService(decisions.Config{})
	_ = decSvc.RegisterProvider(maintProv)
	_ = decisions.RegisterSpec(decSvc, spec)
	bridge, _ := policybridge.NewEvaluator(policybridge.Config{Service: decSvc, Spec: spec, RestrictOnly: true})
	ga.RuleEvaluators = []policy.RuleEvaluator{bridge}

	b8, _ := sreg.Bind(kcache.WithRequestMemo(ctx), repo)
	if err := sreg.Authorize(b8, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("step 8 maintenance window must block ci.deploy.prod: %v", err)
	}
	if err := sreg.Authorize(b8, "ci.build.trigger"); err != nil {
		t.Fatalf("step 8 non-deploy action should stay allowed: %v", err)
	}
	maintProv.timeout.Store(true)
	if err := sreg.Authorize(b8, "ci.deploy.prod"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("step 8 Undetermined decision must fail closed with ErrAuthorityUnavailable: %v", err)
	}
}
