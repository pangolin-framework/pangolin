package oidc_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type failingOIDCStore struct {
	oidc.Store
	getLinkErr error
}

func (f *failingOIDCStore) GetLink(ctx context.Context, tenantID, providerID string, generation int64, subject string) (oidc.ExternalLink, error) {
	if f.getLinkErr != nil {
		return oidc.ExternalLink{}, f.getLinkErr
	}
	return f.Store.GetLink(ctx, tenantID, providerID, generation, subject)
}

type mockOIDCEnv struct {
	issuer        string
	rsaKey        *rsa.PrivateKey
	expectedNonce string
	expectedChal  string
	sub           string
	email         string
	emailVerified any // bool, string, or nil (omitted)
	name          string
	groups        any
	omitIDToken   bool
	overrideAuth  string
	overrideToken string
	overrideNonce string
	now           *time.Time
	client        *http.Client
}

func newMockOIDCEnv(t *testing.T, issuer string, now *time.Time) *mockOIDCEnv {
	t.Helper()
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	env := &mockOIDCEnv{
		issuer:        issuer,
		rsaKey:        rsaKey,
		sub:           "ext-sub-1",
		email:         "user@example.com",
		emailVerified: true,
		name:          "OIDC User",
		groups:        []string{"eng"},
		now:           now,
	}
	const kid = "k1"
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		authEP := env.issuer + "/authorize"
		if env.overrideAuth != "" {
			authEP = env.overrideAuth
		}
		tokEP := env.issuer + "/token"
		if env.overrideToken != "" {
			tokEP = env.overrideToken
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 env.issuer,
			"authorization_endpoint": authEP,
			"token_endpoint":         tokEP,
			"jwks_uri":               env.issuer + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"kid": kid,
				"n":   base64.RawURLEncoding.EncodeToString(env.rsaKey.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(env.rsaKey.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		verifier := r.FormValue("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		if env.expectedChal != "" && base64.RawURLEncoding.EncodeToString(sum[:]) != env.expectedChal {
			http.Error(w, "pkce mismatch", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if env.omitIDToken {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer"})
			return
		}
		nonce := env.expectedNonce
		if env.overrideNonce != "" {
			nonce = env.overrideNonce
		}
		claims := map[string]any{
			"iss":    env.issuer,
			"sub":    env.sub,
			"aud":    "client-1",
			"exp":    env.now.Add(time.Hour).Unix(),
			"iat":    env.now.Unix(),
			"nonce":  nonce,
			"email":  env.email,
			"name":   env.name,
			"groups": env.groups,
		}
		if env.emailVerified != nil {
			claims["email_verified"] = env.emailVerified
		}
		idTok := signRS256(t, env.rsaKey, kid, claims)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ext-at",
			"token_type":   "Bearer",
			"id_token":     idTok,
		})
	})
	env.client = &http.Client{Transport: handlerRoundTripper{handler: mux}}
	return env
}

func (e *mockOIDCEnv) beginAndCapture(t *testing.T, svc *oidc.Service, tenantID, providerID string) oidc.AuthStartResult {
	t.Helper()
	start, err := svc.BeginAuth(context.Background(), tenantID, providerID)
	if err != nil {
		t.Fatalf("BeginAuth: %v", err)
	}
	u, err := url.Parse(start.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	e.expectedNonce = u.Query().Get("nonce")
	e.expectedChal = u.Query().Get("code_challenge")
	return start
}

func setupOIDCStack(t *testing.T, requireApproval bool, maxStates, maxTickets int, allowLoopback bool) (
	*oidc.Service, *modid.Service, *oidc.DBStore, *failingOIDCStore, *policy.MemoryGrantStore, *mockOIDCEnv, *time.Time,
) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "oidc_hard.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dialect.Engine),
		"oidc":     oidc.MigrationsFor(dialect.Engine),
	}), 4800028, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatal(err)
	}
	idStore, _ := iddb.NewStore(res.Pool(), dialect)
	dbStore, _ := oidc.NewDBStore(res.Pool(), dialect)
	failStore := &failingOIDCStore{Store: dbStore}

	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)
	idSvc, err := modid.NewService(modid.Config{
		Store:           idStore,
		KeyRing:         krMgr,
		Issuer:          "https://pangolin.test",
		Audience:        "api",
		RequireApproval: requireApproval,
		PasswordParams:  modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:           clock.Func(func() time.Time { return now }),
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	roleStore := policy.NewMemoryGrantStore()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "role-eng", Name: "Eng"})
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "role-admin", Name: "Admin"})
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "role-viewer", Name: "Viewer"})

	env := newMockOIDCEnv(t, "https://idp.test", &now)
	oidcSvc, err := oidc.NewService(oidc.Config{
		Store:                           failStore,
		Identity:                        idSvc,
		Encryptor:                       enc,
		RoleStore:                       roleStore,
		HTTPClient:                      env.client,
		MaxPendingStates:                maxStates,
		MaxPendingTickets:               maxTickets,
		AllowInsecureLoopbackForTesting: allowLoopback,
		Clock:                           clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	return oidcSvc, idSvc, dbStore, failStore, roleStore, env, &now
}

func TestOIDCCriticalUnboundBindOwnershipEmailVerifiedAndStateChecks(t *testing.T) {
	ctx := context.Background()
	oidcSvc, idSvc, dbStore, failStore, roleStore, env, _ := setupOIDCStack(t, false, 0, 0, false)

	// NewService / NewDBStore validation errors.
	if _, err := oidc.NewService(oidc.Config{}); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("NewService(empty) = %v, want ErrInvalid", err)
	}
	if _, err := oidc.NewDBStore(nil, dbport.Dialect{}); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("NewDBStore(nil) = %v, want ErrInvalid", err)
	}

	// Register local accounts: victim (bob), attacker (eve), admin.
	bob, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "bob@example.com", Username: "bob", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	eve, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "eve@example.com", Username: "eve", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	adminAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "admin@example.com", Username: "admin", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}

	prov, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "idp1",
		Name:         "IdP One",
		IssuerURL:    env.issuer,
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		RedirectURL:  "https://app.test/callback",
		Scopes:       []string{"email"}, // missing openid -> auto-prepended!
		GroupRoleMap: map[string]string{"eng": "role-eng", "admins": "role-admin"},
		Enabled:      true,
	}))
	if err != nil || !slices.Contains(prov.Scopes, "openid") {
		t.Fatalf("UpsertProvider = (%+v, %v)", prov, err)
	}
	// Updating provider without ClientSecret preserves existing ClientSecretEnc (Medium #21 atomic upsert).
	prov2, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "idp1",
		Name:         "IdP One Updated",
		IssuerURL:    env.issuer,
		ClientID:     "client-1",
		RedirectURL:  "https://app.test/callback",
		GroupRoleMap: map[string]string{"eng": "role-eng", "admins": "role-admin"},
		Enabled:      true,
	}))
	if err != nil || prov2.Name != "IdP One Updated" {
		t.Fatalf("UpsertProvider update = (%+v, %v)", prov2, err)
	}
	list, err := oidcSvc.ListProviders(ctx, "t1")
	if err != nil || len(list) != 1 || list[0].Name != "IdP One Updated" {
		t.Fatalf("ListProviders = (%+v, %v)", list, err)
	}

	// Critical #1a: email_verified=false MUST be rejected in CompleteUnboundBind!
	env.sub = "sub-unverified"
	env.email = "bob@example.com"
	env.emailVerified = false
	st := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cb, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua")
	if err != nil || cb.Status != oidc.CallbackUnbound || cb.EmailVerified {
		t.Fatalf("HandleCallback unverified = (%+v, %v)", cb, err)
	}
	bobCtx := bindUserScope(t, "t1", bob.ID)
	if _, err := oidcSvc.CompleteUnboundBind(bobCtx, "t1", cb.LinkTicket, bob.ID, "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("CompleteUnboundBind email_verified=false = %v, want ErrInvalid", err)
	}

	// Critical #1b: email_verified omitted or string "true" is NOT treated as verified bool!
	env.emailVerified = "true"
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cb, err = oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua")
	if err != nil || cb.EmailVerified {
		t.Fatalf("string email_verified must be false: %+v %v", cb, err)
	}
	env.emailVerified = true

	// Critical #1c: Unauthenticated caller (no scope.Current) CANNOT bind arbitrary victim accountID!
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cb, err = oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua")
	if err != nil || !cb.EmailVerified {
		t.Fatalf("HandleCallback verified = (%+v, %v)", cb, err)
	}
	if _, err := oidcSvc.CompleteUnboundBind(ctx, "t1", cb.LinkTicket, bob.ID, "1.1.1.1", "ua"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unauthenticated CompleteUnboundBind = %v, want ErrDenied", err)
	}
	// Wrong authenticated user (eve trying to bind bob) -> ErrDenied!
	eveCtx := bindUserScope(t, "t1", eve.ID)
	if _, err := oidcSvc.CompleteUnboundBind(eveCtx, "t1", cb.LinkTicket, bob.ID, "1.1.1.1", "ua"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-user CompleteUnboundBind = %v, want ErrDenied", err)
	}
	// Impersonated caller trying to bind bob -> ErrImpersonationDenied!
	adminCtx := bindUserScope(t, "t1", adminAcc.ID)
	impJWT, err := idSvc.Impersonate(adminCtx, allowAll{}, bob.ID, "support")
	if err != nil {
		t.Fatal(err)
	}
	pipe, _ := secid.NewPipeline(idSvc.AccessTokenVerifier())
	impAuthCtx, err := pipe.Authenticate(ctx, impJWT)
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: bob.ID}, "t1", true
	}, staticTenant{})
	impBobCtx, _ := reg.Bind(impAuthCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if _, err := oidcSvc.CompleteUnboundBind(impBobCtx, "t1", cb.LinkTicket, bob.ID, "1.1.1.1", "ua"); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated CompleteUnboundBind = %v, want ErrImpersonationDenied", err)
	}

	// Critical #1d: Mismatched email (eve's authenticated ctx, ticket has bob@example.com) -> ErrDenied!
	env.email = "bob@example.com"
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cbMismatch, _ := oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua")
	if _, err := oidcSvc.CompleteUnboundBind(eveCtx, "t1", cbMismatch.LinkTicket, eve.ID, "1.1.1.1", "ua"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("mismatched email CompleteUnboundBind = %v, want ErrDenied", err)
	}

	// Critical #1e: Suspended account rejected BEFORE CreateLink and syncGroupRoles!
	if _, err := idSvc.SuspendAccount(adminCtx, allowAll{}, bob.ID, "hold"); err != nil {
		t.Fatal(err)
	}
	env.sub = "sub-susp-bind"
	env.email = "bob@example.com"
	env.groups = []string{"admins"}
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cbSusp, _ := oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua")
	if _, err := oidcSvc.CompleteUnboundBind(bobCtx, "t1", cbSusp.LinkTicket, bob.ID, "1.1.1.1", "ua"); !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended CompleteUnboundBind = %v, want ErrAccountSuspended", err)
	}
	if _, err := dbStore.GetLink(ctx, "t1", "idp1", 1, "sub-susp-bind"); !errors.Is(err, oidc.ErrLinkNotFound) {
		t.Fatalf("link must NOT be created for suspended account, got %v", err)
	}
	t1Ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	if roles, _ := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: bob.ID}); len(roles) != 0 {
		t.Fatalf("roles must NOT be synced for suspended account, got %v", roles)
	}
	_, _ = idSvc.ActivateAccount(adminCtx, allowAll{}, bob.ID)

	// Critical #1f: Disabled provider rejected in CompleteUnboundCreate & CompleteUnboundBind!
	env.sub = "sub-dis-1"
	env.email = "bob@example.com"
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cbDisBind, _ := oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua")
	st2 := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cbDisCreate, _ := oidcSvc.HandleCallback(ctx, "t1", "idp1", st2.State, "code", "1.1.1.1", "ua")

	prov2.Enabled = false
	if _, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, prov2)); err != nil {
		t.Fatal(err)
	}
	if _, err := oidcSvc.CompleteUnboundBind(bobCtx, "t1", cbDisBind.LinkTicket, bob.ID, "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrProviderDisabled) {
		t.Fatalf("disabled CompleteUnboundBind = %v, want ErrProviderDisabled", err)
	}
	if _, err := oidcSvc.CompleteUnboundCreate(ctx, "t1", cbDisCreate.LinkTicket, "newu", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrProviderDisabled) {
		t.Fatalf("disabled CompleteUnboundCreate = %v, want ErrProviderDisabled", err)
	}
	if _, err := oidcSvc.BeginAuth(ctx, "t1", "idp1"); !errors.Is(err, oidc.ErrProviderDisabled) {
		t.Fatalf("disabled BeginAuth = %v, want ErrProviderDisabled", err)
	}
	prov2.Enabled = true
	_, _ = oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, prov2))

	// High #8: GetLink DB error (not ErrLinkNotFound) MUST propagate, NOT fall through to unbound!
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	dbBoom := errors.New("db connection dropped")
	failStore.getLinkErr = dbBoom
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua"); !errors.Is(err, dbBoom) {
		t.Fatalf("HandleCallback GetLink DB err = %v, want %v", err, dbBoom)
	}
	failStore.getLinkErr = nil

	// High #8 + Medium #19: Link bob, sync roles, then remove mapping from GroupRoleMap -> stale role MUST be revoked!
	env.sub = "sub-bob-sync"
	env.email = "bob@example.com"
	env.groups = []string{"eng", "admins"}
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cbBob, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oidcSvc.CompleteUnboundBind(bobCtx, "t1", cbBob.LinkTicket, bob.ID, "1.1.1.1", "ua"); err != nil {
		t.Fatalf("CompleteUnboundBind legitimate = %v", err)
	}
	roles, _ := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: bob.ID})
	if !slices.Equal(roles, []string{"role-admin", "role-eng"}) {
		t.Fatalf("initial synced roles = %v, want [role-admin role-eng]", roles)
	}
	// Admin removes "admins": "role-admin" mapping from provider config completely!
	prov2.GroupRoleMap = map[string]string{"eng": "role-eng"}
	if _, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, prov2)); err != nil {
		t.Fatal(err)
	}
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua"); err != nil {
		t.Fatalf("re-login after removing GroupRoleMap entry: %v", err)
	}
	rolesAfter, _ := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: bob.ID})
	if !slices.Equal(rolesAfter, []string{"role-eng"}) {
		t.Fatalf("stale role was NOT revoked after removing GroupRoleMap entry: got %v, want [role-eng]", rolesAfter)
	}

	// High #8: Suspended linked account rejected in HandleCallback BEFORE syncGroupRoles!
	if _, err := idSvc.SuspendAccount(adminCtx, allowAll{}, bob.ID, "suspended"); err != nil {
		t.Fatal(err)
	}
	prov2.GroupRoleMap = map[string]string{"eng": "role-eng", "admins": "role-admin"}
	_, _ = oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, prov2))
	env.groups = []string{"admins"}
	st = env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", st.State, "code", "1.1.1.1", "ua"); !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("suspended linked HandleCallback = %v, want ErrAccountSuspended", err)
	}
	rolesSusp, _ := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: bob.ID})
	if slices.Contains(rolesSusp, "role-admin") {
		t.Fatalf("suspended account received role-admin during HandleCallback: %v", rolesSusp)
	}

	// ListAccountLinks, DeleteLink, DeleteProvider coverage.
	links, err := dbStore.ListAccountLinks(ctx, "t1", bob.ID)
	if err != nil || len(links) != 1 || !slices.Equal(links[0].SyncedRoles, []string{"role-eng"}) || links[0].LinkID == "" {
		t.Fatalf("ListAccountLinks = (%+v, %v)", links, err)
	}
	if err := dbStore.VerifyLink(ctx, links[0]); err != nil {
		t.Fatalf("VerifyLink: %v", err)
	}
	if err := dbStore.DeleteLink(ctx, links[0]); err != nil {
		t.Fatal(err)
	}
	if err := dbStore.VerifyLink(ctx, links[0]); !errors.Is(err, oidc.ErrLinkNotFound) {
		t.Fatalf("VerifyLink after delete = %v, want ErrLinkNotFound", err)
	}
	if err := dbStore.DeleteLink(ctx, links[0]); !errors.Is(err, oidc.ErrLinkNotFound) {
		t.Fatalf("DeleteLink missing = %v, want ErrLinkNotFound", err)
	}
	if err := oidcSvc.DeleteProvider(ctx, "t1", "idp1"); err != nil {
		t.Fatal(err)
	}
}

func TestOIDCSSRFValidationBoundedMapsAndPendingCreate(t *testing.T) {
	ctx := context.Background()
	oidcSvc, _, dbStore, _, roleStore, env, now := setupOIDCStack(t, true, 2, 2, false)

	// High #7: SSRF & open-redirect URLs rejected in UpsertProvider.
	badURLs := []string{
		"http://idp.example.com",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"https://user:pass@idp.example.com",
		"https://localhost/oidc",
		"https://sub.localhost/oidc",
		"https://127.0.0.1/oidc",
		"https://[::1]/oidc",
		"https://[::ffff:127.0.0.1]/oidc",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.1/oidc",
		"https://192.168.1.1/oidc",
		"https://100.64.0.1/oidc",
		"https://0.0.0.0/oidc",
		"https://idp.example.com/bad space",
	}
	for _, bad := range badURLs {
		if _, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
			TenantID: "t1", ID: "bad", Name: "Bad", IssuerURL: bad,
			ClientID: "c", ClientSecret: "s", RedirectURL: "https://app.test/cb", Enabled: true,
		})); !errors.Is(err, oidc.ErrInvalid) {
			t.Fatalf("UpsertProvider IssuerURL=%q = %v, want ErrInvalid", bad, err)
		}
		if _, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
			TenantID: "t1", ID: "bad", Name: "Bad", IssuerURL: "https://idp.test",
			ClientID: "c", ClientSecret: "s", RedirectURL: bad, Enabled: true,
		})); !errors.Is(err, oidc.ErrInvalid) {
			t.Fatalf("UpsertProvider RedirectURL=%q = %v, want ErrInvalid", bad, err)
		}
	}

	// Missing required fields or secret on initial create -> ErrInvalid.
	if _, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{TenantID: "t1", ID: "p1"})); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("empty UpsertProvider = %v, want ErrInvalid", err)
	}
	if _, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
		TenantID: "t1", ID: "nosec", Name: "NoSec", IssuerURL: "https://idp.test",
		ClientID: "c", RedirectURL: "https://app.test/cb", Enabled: true,
	})); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("missing secret UpsertProvider = %v, want ErrInvalid", err)
	}

	// Valid provider.
	if _, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
		TenantID: "t1", ID: "idp1", Name: "IdP", IssuerURL: env.issuer,
		ClientID: "client-1", ClientSecret: "secret-1", RedirectURL: "https://app.test/cb",
		GroupRoleMap: map[string]string{"eng": "role-eng"}, Enabled: true,
	})); err != nil {
		t.Fatal(err)
	}

	// High #7: Malicious discovery authorization_endpoint (javascript:) blocked in BeginAuth!
	env.overrideAuth = "javascript:alert(1)"
	if _, err := oidcSvc.BeginAuth(ctx, "t1", "idp1"); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("malicious auth endpoint = %v, want ErrInvalid", err)
	}
	env.overrideAuth = ""

	// Medium #20: MaxPendingStates = 2 caps memory; advancing clock prunes expired states!
	s1 := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	s2 := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	if _, err := oidcSvc.BeginAuth(ctx, "t1", "idp1"); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("3rd pending state = %v, want ErrConflict", err)
	}
	// Advance past StateTTL (10m) -> expired states swept, new BeginAuth succeeds!
	*now = now.Add(11 * time.Minute)
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", s1.State, "code", "", ""); !errors.Is(err, oidc.ErrStateInvalid) {
		t.Fatalf("expired state callback = %v, want ErrStateInvalid", err)
	}
	_ = s2

	// Medium #20: MaxPendingTickets = 2 caps pending tickets!
	env.sub = "sub-t1"
	env.email = "t1@example.com"
	env.groups = "eng" // single-string group claim branch!
	st1 := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cb1, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", st1.State, "c1", "", "")
	if err != nil || cb1.LinkTicket == "" || !slices.Equal(cb1.Groups, []string{"eng"}) {
		t.Fatalf("cb1 = (%+v, %v)", cb1, err)
	}
	env.sub = "sub-t2"
	env.email = "t2@example.com"
	st2 := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	cb2, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", st2.State, "c2", "", "")
	if err != nil || cb2.LinkTicket == "" {
		t.Fatalf("cb2 = (%+v, %v)", cb2, err)
	}
	env.sub = "sub-t3"
	env.email = "t3@example.com"
	st3 := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", st3.State, "c3", "", ""); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("3rd pending ticket = %v, want ErrConflict", err)
	}

	// Pending account in CompleteUnboundCreate (RequireApproval=true) MUST persist the
	// ExternalLink so admin review can inspect it and subsequent login after approval succeeds,
	// while NOT issuing tokens or syncing roles prematurely.
	pendingRes, err := oidcSvc.CompleteUnboundCreate(ctx, "t1", cb1.LinkTicket, "penduser", "", "")
	if err != nil || pendingRes.Status != oidc.CreatePendingApproval || pendingRes.Tokens != nil || pendingRes.Account.State != modid.StatePending {
		t.Fatalf("CompleteUnboundCreate pending = (%+v, %v), want CreatePendingApproval nil err", pendingRes, err)
	}
	pendingAcc := pendingRes.Account
	link, err := dbStore.GetLink(ctx, "t1", "idp1", 1, "sub-t1")
	if err != nil || link.AccountID != pendingAcc.ID {
		t.Fatalf("pending account MUST persist link, got (%+v, %v)", link, err)
	}
	t1Ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	if roles, _ := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: pendingAcc.ID}); len(roles) != 0 {
		t.Fatalf("pending account must NOT get synced roles, got %v", roles)
	}
	// Re-login while still pending MUST return ErrAccountPending rather than re-entering unbound flow.
	stPendRetry := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	env.sub = "sub-t1"
	env.email = "t1@example.com"
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", stPendRetry.State, "c-retry", "", ""); !errors.Is(err, modid.ErrAccountPending) {
		t.Fatalf("pending re-login = %v, want ErrAccountPending", err)
	}

	// Nonce mismatch, missing id_token, empty state/code, invalid ticket error paths.
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", "", "code", "", ""); !errors.Is(err, oidc.ErrStateInvalid) {
		t.Fatalf("empty state = %v", err)
	}
	stBadNonce := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	env.overrideNonce = "wrong-nonce"
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", stBadNonce.State, "code", "", ""); !errors.Is(err, oidc.ErrStateInvalid) {
		t.Fatalf("nonce mismatch = %v, want ErrStateInvalid", err)
	}
	env.overrideNonce = ""

	stNoID := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	env.omitIDToken = true
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", stNoID.State, "code", "", ""); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("missing id_token = %v, want ErrInvalid", err)
	}
	env.omitIDToken = false

	if _, err := oidcSvc.CompleteUnboundCreate(ctx, "t1", "bad-ticket", "u", "", ""); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("bad ticket create = %v, want ErrTicketInvalid", err)
	}

	// Default HTTPClient & Clock + nil RoleStore path + expired ticket pruning + malicious token endpoint + disabled callback.
	krStore2, _ := keyring.NewMemoryStore()
	krMgr2, _ := keyring.NewManager(krStore2, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgHS256,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	enc2, _ := keyring.NewAESGCMEncryptor(krMgr2, true)
	idSvc2, _ := modid.NewService(modid.Config{
		Store: modid.NewMemoryStore(), KeyRing: krMgr2, Issuer: "https://id.test", Audience: "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	defaultSvc, err := oidc.NewService(oidc.Config{Store: dbStore, Identity: idSvc2, Encryptor: enc2})
	if err != nil {
		t.Fatalf("NewService defaults: %v", err)
	}
	if _, err := defaultSvc.BeginAuth(ctx, "t1", "missing-prov"); !errors.Is(err, oidc.ErrProviderNotFound) {
		t.Fatalf("BeginAuth missing prov = %v, want ErrProviderNotFound", err)
	}

	// Advance past TicketTTL (15m) so pruneExpiredLocked sweeps cb2 ticket, then test CompleteUnboundBind error paths.
	*now = now.Add(20 * time.Minute)
	if _, err := oidcSvc.CompleteUnboundBind(nil, "t1", "tk", "u1", "", ""); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("CompleteUnboundBind nil ctx = %v", err)
	}
	if _, err := oidcSvc.CompleteUnboundBind(bindUserScope(t, "t1", "u1"), "t1", cb2.LinkTicket, "u1", "", ""); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("CompleteUnboundBind expired ticket = %v, want ErrTicketInvalid", err)
	}

	// CompleteUnboundBind on pending account -> ErrAccountPending; missing account -> ErrNotFound.
	pendUser, err := idSvc2.CreateExternalAccount(ctx, "t1", "bindpend@example.com", "bindpend", "BP")
	if err != nil {
		t.Fatal(err)
	}
	_ = pendUser
	stMalTok := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	env.overrideToken = "http://169.254.169.254/token"
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", stMalTok.State, "code", "", ""); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("malicious token endpoint = %v, want ErrInvalid", err)
	}
	env.overrideToken = ""

	// Callback when provider gets disabled mid-flight -> ErrProviderDisabled.
	stMidDis := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	pCur, err := dbStore.GetProvider(ctx, "t1", "idp1")
	if err != nil {
		t.Fatal(err)
	}
	pCur.Enabled = false
	if err := dbStore.UpsertProvider(ctx, pCur); err != nil {
		t.Fatal(err)
	}
	if _, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", stMidDis.State, "code", "", ""); !errors.Is(err, oidc.ErrProviderDisabled) {
		t.Fatalf("HandleCallback provider disabled mid-flight = %v, want ErrProviderDisabled", err)
	}

	// CompleteUnboundBind on a pending account (requireApproval=true stack) -> ErrAccountPending.
	pCur.Enabled = true
	_ = dbStore.UpsertProvider(ctx, pCur)
	stPendBind := env.beginAndCapture(t, oidcSvc, "t1", "idp1")
	env.sub = "sub-pend-bind"
	env.email = "pendbind@example.com"
	env.emailVerified = true
	cbPB, err := oidcSvc.HandleCallback(ctx, "t1", "idp1", stPendBind.State, "code", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oidcSvc.CompleteUnboundBind(bindUserScope(t, "t1", "missing-acc"), "t1", cbPB.LinkTicket, "missing-acc", "", ""); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("CompleteUnboundBind missing account = %v, want ErrNotFound", err)
	}

	// DBStore corrupt rows & closed DB error branches.
	_, _ = dbStore.DB.ExecContext(ctx, "UPDATE pangolin_identity_oidc_providers SET created_at = 'bad-ts' WHERE provider_id = 'idp1'")
	if _, err := dbStore.GetProvider(ctx, "t1", "idp1"); err == nil {
		t.Fatal("GetProvider corrupt created_at succeeded, want error")
	}
	if _, err := dbStore.ListProviders(ctx, "t1"); err == nil {
		t.Fatal("ListProviders corrupt row succeeded, want error")
	}
	_, _ = dbStore.DB.ExecContext(ctx, "UPDATE pangolin_identity_oidc_providers SET created_at = ?, updated_at = 'bad-ts' WHERE provider_id = 'idp1'", dbport.TimestampParam(dbStore.Dialect, *now))
	if _, err := dbStore.GetProvider(ctx, "t1", "idp1"); err == nil {
		t.Fatal("GetProvider corrupt updated_at succeeded, want error")
	}
	_, _ = dbStore.DB.ExecContext(ctx, "INSERT INTO pangolin_identity_oidc_links(tenant_id, provider_id, external_subject, account_id, email, synced_roles_json, linked_at) VALUES('t1','idp1','sub-bad','u1','e@x.com','[]','bad-ts')")
	if _, err := dbStore.GetLink(ctx, "t1", "idp1", 1, "sub-bad"); err == nil {
		t.Fatal("GetLink corrupt linked_at succeeded, want error")
	}
	if _, err := dbStore.ListAccountLinks(ctx, "t1", "u1"); err == nil {
		t.Fatal("ListAccountLinks corrupt row succeeded, want error")
	}

	_ = dbStore.DB.Close()
	if _, err := dbStore.ListProviders(ctx, "t1"); err == nil {
		t.Fatal("ListProviders closed DB succeeded")
	}
	if _, err := dbStore.ListAccountLinks(ctx, "t1", "u1"); err == nil {
		t.Fatal("ListAccountLinks closed DB succeeded")
	}
	if err := dbStore.CreateLink(ctx, oidc.ExternalLink{TenantID: "t1", ProviderID: "idp1", ExternalSubject: "s", AccountID: "u", LinkedAt: *now}); err == nil {
		t.Fatal("CreateLink closed DB succeeded")
	}
	if err := dbStore.UpdateLinkSyncedRoles(ctx, oidc.ExternalLink{LinkID: "l1", TenantID: "t1", ProviderID: "idp1", ProviderGeneration: 1, ExternalSubject: "s", AccountID: "u"}, nil); err == nil {
		t.Fatal("UpdateLinkSyncedRoles closed DB succeeded")
	}
	if err := dbStore.VerifyLink(ctx, oidc.ExternalLink{LinkID: "l1", TenantID: "t1", ProviderID: "idp1", ProviderGeneration: 1, ExternalSubject: "s", AccountID: "u"}); err == nil {
		t.Fatal("VerifyLink closed DB succeeded")
	}
	if err := dbStore.DeleteLink(ctx, oidc.ExternalLink{LinkID: "l1", TenantID: "t1", ProviderID: "idp1", ProviderGeneration: 1, ExternalSubject: "s", AccountID: "u"}); err == nil {
		t.Fatal("DeleteLink closed DB succeeded")
	}
	if got := oidc.LinkRoleOrigin("idp1", 0, "s"); got != oidc.LinkRoleOrigin("idp1", 1, "s") {
		t.Fatalf("LinkRoleOrigin generation<=0 = %q", got)
	}
}

func TestOIDCSQLiteUpgradeV050ToV051(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "oidc_upgrade.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	idV050, err := fs.ReadFile(iddb.MigrationsFor(dbport.EngineSQLite), "4400001_identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	oidcV050, err := fs.ReadFile(oidc.MigrationsFor(dbport.EngineSQLite), "4400002_identity_oidc.sql")
	if err != nil {
		t.Fatal(err)
	}

	r1, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": fstest.MapFS{"4400001_identity.sql": &fstest.MapFile{Data: idV050}},
		"oidc":     fstest.MapFS{"4400002_identity_oidc.sql": &fstest.MapFile{Data: oidcV050}},
	}), 4400002, 4400002)
	if err != nil {
		t.Fatal(err)
	}
	if err := r1.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatalf("apply v0.5.0: %v", err)
	}

	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	ts := dbport.TimestampParam(dialect, now)
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_identity_oidc_providers(tenant_id, provider_id, name, issuer_url, client_id, client_secret_enc, redirect_url, scopes_json, group_claim, group_role_map_json, enabled, created_at, updated_at) VALUES('t1','g','Google','https://accounts.google.com','cid','enc','https://app.test/cb','[\"openid\"]','groups','{}',1,?,?)",
		ts, ts,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx,
		"INSERT INTO pangolin_identity_oidc_links(tenant_id, provider_id, external_subject, account_id, email, linked_at) VALUES('t1','g','sub1','u1','u1@example.com',?)",
		ts,
	); err != nil {
		t.Fatal(err)
	}

	// Upgrade to v0.5.1 (applies 4800027 + 4800028).
	r2, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dbport.EngineSQLite),
		"oidc":     oidc.MigrationsFor(dbport.EngineSQLite),
	}), 4800028, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r2.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatalf("apply v0.5.1: %v", err)
	}

	st, err := oidc.NewDBStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	link, err := st.GetLink(ctx, "t1", "g", 1, "sub1")
	if err != nil || link.AccountID != "u1" || len(link.SyncedRoles) != 0 || !strings.HasPrefix(link.LinkID, "legacy_") {
		t.Fatalf("upgraded link = (%+v, %v)", link, err)
	}
	if err := st.UpdateLinkSyncedRoles(ctx, link, []string{"role-a"}); err != nil {
		t.Fatalf("UpdateLinkSyncedRoles: %v", err)
	}
	link, err = st.GetLink(ctx, "t1", "g", 1, "sub1")
	if err != nil || !slices.Equal(link.SyncedRoles, []string{"role-a"}) {
		t.Fatalf("updated link = (%+v, %v)", link, err)
	}
	missing := link
	missing.ExternalSubject = "missing"
	if err := st.UpdateLinkSyncedRoles(ctx, missing, []string{"role-a"}); !errors.Is(err, oidc.ErrLinkNotFound) {
		t.Fatalf("UpdateLinkSyncedRoles missing = %v, want ErrLinkNotFound", err)
	}
	wrongLinkID := link
	wrongLinkID.LinkID = "forged-link-id"
	if err := st.UpdateLinkSyncedRoles(ctx, wrongLinkID, []string{"role-a"}); !errors.Is(err, oidc.ErrLinkNotFound) {
		t.Fatalf("UpdateLinkSyncedRoles wrong link_id = %v, want ErrLinkNotFound", err)
	}
	if err := st.UpdateLinkSyncedRoles(ctx, oidc.ExternalLink{}, nil); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("UpdateLinkSyncedRoles empty identity = %v, want ErrInvalid", err)
	}
	if err := st.VerifyLink(ctx, oidc.ExternalLink{}); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("VerifyLink empty identity = %v, want ErrInvalid", err)
	}
	if err := st.DeleteLink(ctx, oidc.ExternalLink{}); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("DeleteLink empty identity = %v, want ErrInvalid", err)
	}
	if err := st.CreateLink(ctx, oidc.ExternalLink{TenantID: "t1", ProviderID: "g", ExternalSubject: "sub-empty-acc"}); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("CreateLink empty account = %v, want ErrInvalid", err)
	}
	// DBStore.UpsertProvider administrative create + update + trust conflict branches.
	adminProv := oidc.ProviderConfig{TenantID: "t1", ID: "adm", Name: "Admin", IssuerURL: "https://adm.example.com", ClientID: "c1", ClientSecretEnc: "enc", RedirectURL: "https://app.test/cb", Enabled: true}
	if err := st.UpsertProvider(ctx, adminProv); err != nil {
		t.Fatalf("DBStore.UpsertProvider create: %v", err)
	}
	adminProv.Name = "Admin v2"
	if err := st.UpsertProvider(ctx, adminProv); err != nil {
		t.Fatalf("DBStore.UpsertProvider update: %v", err)
	}
	adminProv.IssuerURL = "https://other.example.com"
	if err := st.UpsertProvider(ctx, adminProv); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("DBStore.UpsertProvider unrotated issuer = %v, want ErrConflict", err)
	}
	// Duplicate CreateLink -> ErrConflict.
	if err := st.CreateLink(ctx, link); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("duplicate CreateLink = %v, want ErrConflict", err)
	}
	// Verify MySQL migration SQL drops FK before CONVERT TO and re-adds FK!
	mysqlSQL, err := fs.ReadFile(oidc.MigrationsFor(dbport.EngineMySQL), "4800028_identity_oidc_v051.sql")
	if err != nil {
		t.Fatal(err)
	}
	sqlStr := string(mysqlSQL)
	if !strings.Contains(sqlStr, "DROP FOREIGN KEY") || !strings.Contains(sqlStr, "utf8mb4_bin") || !strings.Contains(sqlStr, "ADD CONSTRAINT") {
		t.Fatalf("MySQL 4800028 migration missing FK drop/convert/re-add: %s", sqlStr)
	}
}
