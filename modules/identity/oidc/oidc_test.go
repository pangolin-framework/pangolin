package oidc_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type staticTenant struct{}

func (staticTenant) Kinds() []string { return []string{"tenant"} }
func (staticTenant) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (staticTenant) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type handlerRoundTripper struct {
	handler http.Handler
}

func (rt handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.handler.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

func bindUserScope(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	}, staticTenant{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func signRS256(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	p, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestOIDCAuthCodePKCEUnboundCreateBindAndGroupRoleSync(t *testing.T) {
	testOIDCUsernameCase(t, false)
}

func TestOIDCUsernameCase(t *testing.T) {
	testOIDCUsernameCase(t, true)
}

func testOIDCUsernameCase(t *testing.T, exact bool) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "idp-key-1"

	var (
		serverURL     string
		expectedNonce string
		expectedChal  string
		currentSub    = "ext-alice-1"
		currentEmail  = "alice.oidc@example.com"
		currentGroups = []string{"eng-leads", "readers"}
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 serverURL,
			"authorization_endpoint": serverURL + "/authorize",
			"token_endpoint":         serverURL + "/token",
			"jwks_uri":               serverURL + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"kid": kid,
				"n":   base64.RawURLEncoding.EncodeToString(rsaKey.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(rsaKey.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		verifier := r.FormValue("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		gotChal := base64.RawURLEncoding.EncodeToString(sum[:])
		if gotChal != expectedChal {
			http.Error(w, "pkce mismatch", http.StatusBadRequest)
			return
		}
		idTok := signRS256(t, rsaKey, kid, map[string]any{
			"iss":            serverURL,
			"sub":            currentSub,
			"aud":            "client-1",
			"exp":            now.Add(time.Hour).Unix(),
			"iat":            now.Unix(),
			"nonce":          expectedNonce,
			"email":          currentEmail,
			"email_verified": true,
			"name":           "Alice OIDC",
			"groups":         currentGroups,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ext-at",
			"token_type":   "Bearer",
			"id_token":     idTok,
		})
	})
	serverURL = "https://idp.test"
	httpClient := &http.Client{Transport: handlerRoundTripper{handler: mux}}

	// Set up SQLite DB with identity + OIDC migrations.
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "oidc.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dialect.Engine),
		"oidc":     oidc.MigrationsFor(dialect.Engine),
	}), 4400002, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatal(err)
	}

	if exact {
		o := iddb.UsernameCaseOptions{Uniqueness: modid.UniquenessPerTenant, CaseSensitiveUsername: true}
		pre, err := iddb.InspectUsernameCase(ctx, res.Pool(), dialect, o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = iddb.MigrateUsernameCase(ctx, res.Pool(), dialect, o, pre.Source); err != nil {
			t.Fatal(err)
		}
	}
	idStore, err := iddb.NewStoreWithUsernameCase(ctx, res.Pool(), dialect, exact)
	if err != nil {
		t.Fatal(err)
	}
	oidcStore, _ := oidc.NewDBStore(res.Pool(), dialect)
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)

	idSvc, err := modid.NewService(modid.Config{
		Store: idStore, CaseSensitiveUsername: exact,
		KeyRing:        krMgr,
		Issuer:         "https://pangolin.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Role store with roles mapped from IdP groups.
	roleStore := policy.NewMemoryGrantStore()
	t1Ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1Ref, ID: "role-lead", Name: "Lead"})
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1Ref, ID: "role-reader", Name: "Reader"})

	oidcSvc, err := oidc.NewService(oidc.Config{
		Store:      oidcStore,
		Identity:   idSvc,
		Encryptor:  enc,
		RoleStore:  roleStore,
		HTTPClient: httpClient,
		Clock:      clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Dynamic provider creation encrypts client secret.
	prov, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "google",
		Name:         "Google Workspace",
		IssuerURL:    serverURL,
		ClientID:     "client-1",
		ClientSecret: "super-secret-oidc-client",
		RedirectURL:  "https://app.test/callback",
		GroupClaim:   "groups",
		GroupRoleMap: map[string]string{
			"eng-leads": "role-lead",
			"readers":   "role-reader",
		},
		Enabled: true,
	}))
	if err != nil || prov.ClientSecret != "" {
		t.Fatalf("UpsertProvider = (%+v, %v)", prov, err)
	}

	// 1. BeginAuth + HandleCallback -> unbound -> CompleteUnboundCreate + group role sync!
	start, err := oidcSvc.BeginAuth(ctx, "t1", "google")
	if err != nil {
		t.Fatal(err)
	}
	parsedURL, _ := url.Parse(start.AuthURL)
	expectedNonce = parsedURL.Query().Get("nonce")
	expectedChal = parsedURL.Query().Get("code_challenge")

	cb, err := oidcSvc.HandleCallback(ctx, "t1", "google", start.State, "auth-code-1", "127.0.0.1", "test")
	if err != nil || cb.Status != oidc.CallbackUnbound || cb.LinkTicket == "" {
		t.Fatalf("HandleCallback(unbound) = (%+v, %v)", cb, err)
	}
	created, err := oidcSvc.CompleteUnboundCreate(ctx, "t1", cb.LinkTicket, "alice_oidc", "127.0.0.1", "test")
	if err != nil || created.Status != oidc.CreateAuthenticated || created.Tokens == nil || created.Tokens.AccessToken == "" {
		t.Fatalf("CompleteUnboundCreate = (%+v, %v)", created, err)
	}
	acc := created.Account
	if exact {
		variant, err := idSvc.CreateExternalAccount(ctx, "t1", "alt@example.com", "Alice_oidc", "")
		if err != nil || variant.ID == acc.ID {
			t.Fatal("OIDC username collision", err)
		}
	}
	roles, _ := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: acc.ID})
	if !slices.Equal(roles, []string{"role-lead", "role-reader"}) {
		t.Fatalf("synced roles = %v, want [role-lead role-reader]", roles)
	}

	// 2. Subsequent login with updated IdP groups (removed "eng-leads") authenticates directly and syncs roles!
	currentGroups = []string{"readers"}
	start2, err := oidcSvc.BeginAuth(ctx, "t1", "google")
	if err != nil {
		t.Fatal(err)
	}
	parsed2, _ := url.Parse(start2.AuthURL)
	expectedNonce = parsed2.Query().Get("nonce")
	expectedChal = parsed2.Query().Get("code_challenge")

	cb2, err := oidcSvc.HandleCallback(ctx, "t1", "google", start2.State, "auth-code-2", "127.0.0.1", "test")
	if err != nil || cb2.Status != oidc.CallbackAuthenticated || cb2.Tokens == nil {
		t.Fatalf("HandleCallback(linked) = (%+v, %v)", cb2, err)
	}
	roles2, _ := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: acc.ID})
	if !slices.Equal(roles2, []string{"role-reader"}) {
		t.Fatalf("re-synced roles = %v, want [role-reader]", roles2)
	}

	// 3. Unbound bind to existing local account!
	localAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1",
		Email:    "bob@example.com",
		Username: "bob",
		Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	currentSub = "ext-bob-2"
	currentEmail = "bob@example.com"
	currentGroups = []string{"eng-leads"}
	start3, _ := oidcSvc.BeginAuth(ctx, "t1", "google")
	parsed3, _ := url.Parse(start3.AuthURL)
	expectedNonce = parsed3.Query().Get("nonce")
	expectedChal = parsed3.Query().Get("code_challenge")

	cb3, err := oidcSvc.HandleCallback(ctx, "t1", "google", start3.State, "auth-code-3", "127.0.0.1", "test")
	if err != nil || cb3.Status != oidc.CallbackUnbound {
		t.Fatalf("HandleCallback(bob unbound) = (%+v, %v)", cb3, err)
	}
	bobCtx := bindUserScope(t, "t1", localAcc.ID)
	bindTokens, err := oidcSvc.CompleteUnboundBind(bobCtx, "t1", cb3.LinkTicket, localAcc.ID, "127.0.0.1", "test")
	if err != nil || bindTokens.AccessToken == "" {
		t.Fatalf("CompleteUnboundBind = (%+v, %v)", bindTokens, err)
	}
}

func TestOIDCMigrationsForAllEngines(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(oidc.MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
}
