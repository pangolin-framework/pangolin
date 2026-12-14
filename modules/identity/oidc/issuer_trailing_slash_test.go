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
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type pathAwareTestIdP struct {
	issuer           string
	clientID         string
	key              *rsa.PrivateKey
	kid              string
	now              func() time.Time
	expectedNonce    string
	expectedChal     string
	nextSub          string
	nextEmail        string
	nextGroups       []string
	overrideTokenIss string
	mux              *http.ServeMux
}

func newPathAwareTestIdP(t *testing.T, issuer, clientID, kid string, now func() time.Time) *pathAwareTestIdP {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(issuer)
	if err != nil {
		t.Fatal(err)
	}
	basePath := strings.TrimSuffix(parsed.Path, "/")
	baseOrigin := parsed.Scheme + "://" + parsed.Host + basePath
	idp := &pathAwareTestIdP{
		issuer:     issuer,
		clientID:   clientID,
		key:        priv,
		kid:        kid,
		now:        now,
		nextSub:    "ext-authentik-1",
		nextEmail:  "alice@example.com",
		nextGroups: []string{"eng"},
		mux:        http.NewServeMux(),
	}
	discoveryPath := basePath + "/.well-known/openid-configuration"
	authPath := basePath + "/authorize/"
	tokenPath := basePath + "/token/"
	jwksPath := basePath + "/jwks/"

	idp.mux.HandleFunc(discoveryPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 idp.issuer,
			"authorization_endpoint": baseOrigin + "/authorize/",
			"token_endpoint":         baseOrigin + "/token/",
			"jwks_uri":               baseOrigin + "/jwks/",
		})
	})
	idp.mux.HandleFunc(authPath, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	idp.mux.HandleFunc(jwksPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"kid": idp.kid,
				"n":   base64.RawURLEncoding.EncodeToString(idp.key.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(idp.key.E)).Bytes()),
			}},
		})
	})
	idp.mux.HandleFunc(tokenPath, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		verifier := r.FormValue("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		if idp.expectedChal != "" && base64.RawURLEncoding.EncodeToString(sum[:]) != idp.expectedChal {
			http.Error(w, "pkce mismatch", http.StatusBadRequest)
			return
		}
		issClaim := idp.issuer
		if idp.overrideTokenIss != "" {
			issClaim = idp.overrideTokenIss
		}
		idTok := signRS256(t, idp.key, idp.kid, map[string]any{
			"iss":            issClaim,
			"sub":            idp.nextSub,
			"aud":            idp.clientID,
			"exp":            idp.now().Add(time.Hour).Unix(),
			"iat":            idp.now().Unix(),
			"nonce":          idp.expectedNonce,
			"email":          idp.nextEmail,
			"email_verified": true,
			"name":           "Authentik User",
			"groups":         idp.nextGroups,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ext-at",
			"token_type":   "Bearer",
			"expires_in":   3600,
			"id_token":     idTok,
		})
	})
	return idp
}

func (idp *pathAwareTestIdP) beginAndCapture(t *testing.T, svc *oidc.Service, tenantID, providerID string) oidc.AuthStartResult {
	t.Helper()
	start, err := svc.BeginAuth(context.Background(), tenantID, providerID)
	if err != nil {
		t.Fatalf("BeginAuth(%s): %v", providerID, err)
	}
	u, err := url.Parse(start.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	idp.expectedNonce = u.Query().Get("nonce")
	idp.expectedChal = u.Query().Get("code_challenge")
	return start
}

func setupTrailingSlashEnv(t *testing.T, fk *clock.Fake, clientFor func(oidc.ProviderConfig) (*http.Client, error), stateStore oidc.StateStore) (*oidc.Service, *oidc.DBStore, *modid.Service, *policy.MemoryGrantStore) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "oidc_trailing_slash.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Pool().Close() })
	d := res.Dialect()
	r, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(d.Engine),
		"oidc":     oidc.MigrationsFor(d.Engine),
	}), 4400001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatal(err)
	}
	idStore, err := iddb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	oidcStore, err := oidc.NewDBStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	krStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatal(err)
	}
	idSvc, err := modid.NewService(modid.Config{
		Store:          idStore,
		KeyRing:        krMgr,
		Issuer:         "https://app.example.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          fk,
	})
	if err != nil {
		t.Fatal(err)
	}
	roleStore := policy.NewMemoryGrantStore()
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "role-eng", Name: "Engineering"})
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "role-ops", Name: "Operations"})

	svc, err := oidc.NewService(oidc.Config{
		Store:      oidcStore,
		StateStore: stateStore,
		Identity:   idSvc,
		Encryptor:  enc,
		RoleStore:  roleStore,
		HTTPClientForProvider: func(_ context.Context, p oidc.ProviderConfig) (*http.Client, error) {
			return clientFor(p)
		},
		Clock: fk,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, oidcStore, idSvc, roleStore
}

func TestOIDCIssuerURLPreservesTrailingSlashEndToEnd(t *testing.T) {
	ctx := context.Background()
	fk := clock.NewFake(clock.SentinelTime)

	const (
		authentikIssuer = "https://idp.example/application/o/pangolin-app/"
		auth0Issuer     = "https://tenant.auth0.example/"
		keycloakIssuer  = "https://idp.example/realms/corp"
	)

	authentikIDP := newPathAwareTestIdP(t, authentikIssuer, "authentik-client", "kid-authentik", fk.Now)
	auth0IDP := newPathAwareTestIdP(t, auth0Issuer, "auth0-client", "kid-auth0", fk.Now)
	keycloakIDP := newPathAwareTestIdP(t, keycloakIssuer, "kc-client", "kid-kc", fk.Now)

	stateSt := newCustomStateStore()
	svc, store, idSvc, roleStore := setupTrailingSlashEnv(t, fk, func(p oidc.ProviderConfig) (*http.Client, error) {
		switch strings.TrimSuffix(p.IssuerURL, "/") {
		case strings.TrimSuffix(authentikIssuer, "/"):
			return &http.Client{Transport: handlerRoundTripper{handler: authentikIDP.mux}}, nil
		case strings.TrimSuffix(auth0Issuer, "/"):
			return &http.Client{Transport: handlerRoundTripper{handler: auth0IDP.mux}}, nil
		case strings.TrimSuffix(keycloakIssuer, "/"):
			return &http.Client{Transport: handlerRoundTripper{handler: keycloakIDP.mux}}, nil
		default:
			return nil, errors.New("unexpected issuer: " + p.IssuerURL)
		}
	}, stateSt)

	t1Ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}

	// 1. Authentik-style path issuer ending with "/": surrounding whitespace is trimmed,
	// trailing slash is preserved verbatim in both the returned struct and persisted row.
	saved, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "authentik",
		Name:         "Authentik",
		IssuerURL:    "  " + authentikIssuer + " \t\n",
		ClientID:     authentikIDP.clientID,
		ClientSecret: "authentik-secret",
		RedirectURL:  "https://app.example/auth/oidc/authentik/callback",
		GroupClaim:   "groups",
		GroupRoleMap: map[string]string{"eng": "role-eng", "ops": "role-ops"},
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("UpsertProvider(authentik): %v", err)
	}
	if saved.IssuerURL != authentikIssuer {
		t.Fatalf("saved IssuerURL = %q, want %q", saved.IssuerURL, authentikIssuer)
	}
	loaded, err := store.GetProvider(ctx, "t1", "authentik")
	if err != nil || loaded.IssuerURL != authentikIssuer {
		t.Fatalf("stored IssuerURL = (%q, %v), want %q", loaded.IssuerURL, err, authentikIssuer)
	}

	// 2. Full login -> unbound LinkTicket -> CompleteUnboundCreate -> bound re-login -> role sync!
	authentikIDP.nextSub = "authentik-alice"
	authentikIDP.nextEmail = "alice@example.com"
	authentikIDP.nextGroups = []string{"eng"}

	start1 := authentikIDP.beginAndCapture(t, svc, "t1", "authentik")
	cb1, err := svc.HandleCallback(ctx, "t1", "authentik", start1.State, "code-1", "1.1.1.1", "ua")
	if err != nil || cb1.Status != oidc.CallbackUnbound || cb1.LinkTicket == "" {
		t.Fatalf("HandleCallback(unbound) = (%+v, %v)", cb1, err)
	}
	created, err := svc.CompleteUnboundCreate(ctx, "t1", cb1.LinkTicket, "alice_authentik", "1.1.1.1", "ua")
	if err != nil || created.Status != oidc.CreateAuthenticated || created.Tokens == nil {
		t.Fatalf("CompleteUnboundCreate = (%+v, %v)", created, err)
	}
	link, err := store.GetLink(ctx, "t1", "authentik", 1, "authentik-alice")
	if err != nil || link.IssuerURL != authentikIssuer {
		t.Fatalf("persisted link = (%+v, %v), want IssuerURL=%q", link, err, authentikIssuer)
	}
	if roles, err := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: created.Account.ID}); err != nil || !slices.Equal(roles, []string{"role-eng"}) {
		t.Fatalf("synced roles after create = (%v, %v), want [role-eng]", roles, err)
	}

	// Subsequent login hits the existing link (checks link.IssuerURL == cur.IssuerURL) and re-syncs roles.
	authentikIDP.nextGroups = []string{"ops"}
	start2 := authentikIDP.beginAndCapture(t, svc, "t1", "authentik")
	cb2, err := svc.HandleCallback(ctx, "t1", "authentik", start2.State, "code-2", "1.1.1.1", "ua")
	if err != nil || cb2.Status != oidc.CallbackAuthenticated || cb2.Tokens == nil || cb2.Tokens.Account.ID != created.Account.ID {
		t.Fatalf("HandleCallback(bound re-login) = (%+v, %v)", cb2, err)
	}
	if roles, err := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: created.Account.ID}); err != nil || !slices.Equal(roles, []string{"role-ops"}) {
		t.Fatalf("synced roles after re-login = (%v, %v), want [role-ops]", roles, err)
	}

	// 3. CompleteUnboundBind flow also works with trailing-slash issuer.
	bobAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "bob@example.com", Username: "bob", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	authentikIDP.nextSub = "authentik-bob"
	authentikIDP.nextEmail = "bob@example.com"
	authentikIDP.nextGroups = []string{"eng"}
	startBob := authentikIDP.beginAndCapture(t, svc, "t1", "authentik")
	cbBob, err := svc.HandleCallback(ctx, "t1", "authentik", startBob.State, "code-bob", "1.1.1.1", "ua")
	if err != nil || cbBob.Status != oidc.CallbackUnbound {
		t.Fatalf("HandleCallback(bob unbound) = (%+v, %v)", cbBob, err)
	}
	bindToks, err := svc.CompleteUnboundBind(bindUserScope(t, "t1", bobAcc.ID), "t1", cbBob.LinkTicket, bobAcc.ID, "1.1.1.1", "ua")
	if err != nil || bindToks.AccessToken == "" {
		t.Fatalf("CompleteUnboundBind = (%+v, %v)", bindToks, err)
	}
	bobLink, err := store.GetLink(ctx, "t1", "authentik", 1, "authentik-bob")
	if err != nil || bobLink.IssuerURL != authentikIssuer {
		t.Fatalf("bob link = (%+v, %v), want IssuerURL=%q", bobLink, err, authentikIssuer)
	}

	// 4. Updating non-issuer fields while preserving the exact trailing-slash IssuerURL succeeds
	// without bumping Generation or triggering ErrIssuerChangeDenied.
	updatedProv := echoSnapshot(t, svc, saved)
	updatedProv.Name = "Authentik Corp"
	updatedProv.IssuerURL = authentikIssuer
	updatedProv, err = svc.UpsertProvider(ctx, updatedProv)
	if err != nil || updatedProv.Generation != 1 || updatedProv.IssuerURL != authentikIssuer {
		t.Fatalf("non-issuer UpsertProvider = (%+v, %v)", updatedProv, err)
	}

	// 5. Root-level issuer ending with "/" (Auth0-style) also succeeds end-to-end.
	savedAuth0, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "auth0",
		Name:         "Auth0",
		IssuerURL:    auth0Issuer,
		ClientID:     auth0IDP.clientID,
		ClientSecret: "auth0-secret",
		RedirectURL:  "https://app.example/auth/oidc/auth0/callback",
		Enabled:      true,
	})
	if err != nil || savedAuth0.IssuerURL != auth0Issuer {
		t.Fatalf("UpsertProvider(auth0) = (%+v, %v)", savedAuth0, err)
	}
	auth0IDP.nextSub = "auth0-user-1"
	auth0IDP.nextEmail = "auth0@example.com"
	stA0 := auth0IDP.beginAndCapture(t, svc, "t1", "auth0")
	cbA0, err := svc.HandleCallback(ctx, "t1", "auth0", stA0.State, "code-a0", "1.1.1.1", "ua")
	if err != nil || cbA0.Status != oidc.CallbackUnbound {
		t.Fatalf("HandleCallback(auth0 unbound) = (%+v, %v)", cbA0, err)
	}
	if _, err := svc.CompleteUnboundCreate(ctx, "t1", cbA0.LinkTicket, "auth0_u1", "1.1.1.1", "ua"); err != nil {
		t.Fatalf("CompleteUnboundCreate(auth0): %v", err)
	}
	stA0Login := auth0IDP.beginAndCapture(t, svc, "t1", "auth0")
	cbA0Login, err := svc.HandleCallback(ctx, "t1", "auth0", stA0Login.State, "code-a0-2", "1.1.1.1", "ua")
	if err != nil || cbA0Login.Status != oidc.CallbackAuthenticated {
		t.Fatalf("HandleCallback(auth0 bound) = (%+v, %v)", cbA0Login, err)
	}

	// 6. Negative: discovery issuer mismatch when trailing slash differs in either direction.
	t.Run("negative-discovery-mismatch-when-trailing-slash-differs", func(t *testing.T) {
		// Configured without "/" against an IdP publishing issuer WITH "/".
		if _, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
			TenantID:     "t1",
			ID:           "authentik-missing-slash",
			Name:         "Authentik Missing Slash",
			IssuerURL:    strings.TrimSuffix(authentikIssuer, "/"),
			ClientID:     authentikIDP.clientID,
			ClientSecret: "sec",
			RedirectURL:  "https://app.example/cb",
			Enabled:      true,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.BeginAuth(ctx, "t1", "authentik-missing-slash"); err == nil || !strings.Contains(err.Error(), "did not match") {
			t.Fatalf("BeginAuth missing trailing slash = %v, want go-oidc issuer mismatch error", err)
		}

		// Configured WITH "/" against a Keycloak-style IdP publishing issuer WITHOUT "/".
		if _, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
			TenantID:     "t1",
			ID:           "keycloak-extra-slash",
			Name:         "Keycloak Extra Slash",
			IssuerURL:    keycloakIssuer + "/",
			ClientID:     keycloakIDP.clientID,
			ClientSecret: "sec",
			RedirectURL:  "https://app.example/cb",
			Enabled:      true,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.BeginAuth(ctx, "t1", "keycloak-extra-slash"); err == nil || !strings.Contains(err.Error(), "did not match") {
			t.Fatalf("BeginAuth extra trailing slash = %v, want go-oidc issuer mismatch error", err)
		}
	})

	// 7. Negative: ID token "iss" claim missing the trailing slash MUST be rejected.
	t.Run("negative-id-token-iss-missing-trailing-slash-rejected", func(t *testing.T) {
		stBadIss := authentikIDP.beginAndCapture(t, svc, "t1", "authentik")
		authentikIDP.overrideTokenIss = strings.TrimSuffix(authentikIssuer, "/")
		defer func() { authentikIDP.overrideTokenIss = "" }()
		if _, err := svc.HandleCallback(ctx, "t1", "authentik", stBadIss.State, "code-bad-iss", "1.1.1.1", "ua"); err == nil {
			t.Fatal("HandleCallback accepted ID token whose iss claim lacked trailing slash")
		}
	})

	// 8. Negative: exact issuer boundary checks on provider edit, state, ticket, and stored link.
	t.Run("negative-exact-issuer-fences-reject-slash-drift", func(t *testing.T) {
		// In-place UpsertProvider removing trailing slash while links exist -> ErrIssuerChangeDenied.
		strippedProv := echoSnapshot(t, svc, updatedProv)
		strippedProv.IssuerURL = strings.TrimSuffix(authentikIssuer, "/")
		if _, err := svc.UpsertProvider(ctx, strippedProv); !errors.Is(err, oidc.ErrIssuerChangeDenied) {
			t.Fatalf("in-place trailing-slash removal with live links = %v, want ErrIssuerChangeDenied", err)
		}

		// AuthState missing trailing slash -> ErrStateInvalid.
		_ = stateSt.PutState(ctx, "state-no-slash", oidc.AuthState{
			TenantID:            "t1",
			ProviderID:          "authentik",
			ProviderGeneration:  1,
			ProviderIncarnation: updatedProv.Incarnation,
			IssuerURL:           strings.TrimSuffix(authentikIssuer, "/"),
			ClientID:            authentikIDP.clientID,
			Nonce:               "n1",
			CodeVerifier:        "v1",
			ExpiresAt:           fk.Now().Add(time.Hour),
		})
		if _, err := svc.HandleCallback(ctx, "t1", "authentik", "state-no-slash", "code", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) {
			t.Fatalf("HandleCallback with stripped AuthState.IssuerURL = %v, want ErrStateInvalid", err)
		}

		// LinkTicket missing trailing slash -> ErrTicketInvalid (exact check, no TrimRight!).
		_ = stateSt.PutTicket(ctx, "ticket-no-slash", oidc.LinkTicket{
			TenantID:            "t1",
			ProviderID:          "authentik",
			ProviderGeneration:  1,
			ProviderIncarnation: updatedProv.Incarnation,
			IssuerURL:           strings.TrimSuffix(authentikIssuer, "/"),
			ClientID:            authentikIDP.clientID,
			Subject:             "sub-no-slash",
			Email:               "bob@example.com",
			EmailVerified:       true,
			ExpiresAt:           fk.Now().Add(time.Hour),
		})
		if _, err := svc.CompleteUnboundCreate(ctx, "t1", "ticket-no-slash", "u_noslash", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrTicketInvalid) {
			t.Fatalf("CompleteUnboundCreate with stripped LinkTicket.IssuerURL = %v, want ErrTicketInvalid", err)
		}
		if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
			TenantID: "t1", LinkTicket: "ticket-no-slash", AccountID: bobAcc.ID,
		}); !errors.Is(err, oidc.ErrTicketInvalid) {
			t.Fatalf("CompleteUnboundBindForAccount with stripped LinkTicket.IssuerURL = %v, want ErrTicketInvalid", err)
		}

		// Stored ExternalLink whose IssuerURL lacks trailing slash while provider has trailing slash -> ErrIssuerChangeDenied.
		if err := store.CreateLink(ctx, oidc.ExternalLink{
			TenantID:           "t1",
			ProviderID:         "authentik",
			ProviderGeneration: 1,
			IssuerURL:          strings.TrimSuffix(authentikIssuer, "/"),
			ExternalSubject:    "sub-drifted-link",
			AccountID:          bobAcc.ID,
			Email:              "bob@example.com",
			LinkedAt:           fk.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		authentikIDP.nextSub = "sub-drifted-link"
		authentikIDP.nextEmail = "bob@example.com"
		stDrift := authentikIDP.beginAndCapture(t, svc, "t1", "authentik")
		if _, err := svc.HandleCallback(ctx, "t1", "authentik", stDrift.State, "code-drift", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrIssuerChangeDenied) {
			t.Fatalf("HandleCallback with drifted link IssuerURL = %v, want ErrIssuerChangeDenied", err)
		}

		// Slash-only IssuerURLs still rejected with ErrInvalid.
		for _, bad := range []string{"/", "///", "https:///"} {
			if _, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
				TenantID: "t1", ID: "bad-slash", Name: "Bad", IssuerURL: bad,
				ClientID: "c", ClientSecret: "s", RedirectURL: "https://app.example/cb", Enabled: true,
			}); !errors.Is(err, oidc.ErrInvalid) {
				t.Fatalf("UpsertProvider IssuerURL=%q = %v, want ErrInvalid", bad, err)
			}
		}

		// Reverse direction: provider WITHOUT trailing slash MUST reject AuthState, LinkTicket,
		// and ExternalLink whose IssuerURL carries a trailing slash.
		kcProv, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
			TenantID:     "t1",
			ID:           "keycloak",
			Name:         "Keycloak",
			IssuerURL:    keycloakIssuer,
			ClientID:     keycloakIDP.clientID,
			ClientSecret: "kc-sec",
			RedirectURL:  "https://app.example/cb",
			Enabled:      true,
		})
		if err != nil || kcProv.IssuerURL != keycloakIssuer {
			t.Fatalf("UpsertProvider(keycloak) = (%+v, %v)", kcProv, err)
		}
		_ = stateSt.PutState(ctx, "state-extra-slash", oidc.AuthState{
			TenantID:            "t1",
			ProviderID:          "keycloak",
			ProviderGeneration:  1,
			ProviderIncarnation: kcProv.Incarnation,
			IssuerURL:           keycloakIssuer + "/",
			ClientID:            keycloakIDP.clientID,
			Nonce:               "n2",
			CodeVerifier:        "v2",
			ExpiresAt:           fk.Now().Add(time.Hour),
		})
		if _, err := svc.HandleCallback(ctx, "t1", "keycloak", "state-extra-slash", "code", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) {
			t.Fatalf("HandleCallback with extra-slash AuthState.IssuerURL = %v, want ErrStateInvalid", err)
		}
		_ = stateSt.PutTicket(ctx, "ticket-extra-slash", oidc.LinkTicket{
			TenantID:            "t1",
			ProviderID:          "keycloak",
			ProviderGeneration:  1,
			ProviderIncarnation: kcProv.Incarnation,
			IssuerURL:           keycloakIssuer + "/",
			ClientID:            keycloakIDP.clientID,
			Subject:             "sub-extra-slash",
			Email:               "bob@example.com",
			EmailVerified:       true,
			ExpiresAt:           fk.Now().Add(time.Hour),
		})
		if _, err := svc.CompleteUnboundCreate(ctx, "t1", "ticket-extra-slash", "u_extraslash", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrTicketInvalid) {
			t.Fatalf("CompleteUnboundCreate with extra-slash LinkTicket.IssuerURL = %v, want ErrTicketInvalid", err)
		}
		if err := store.CreateLink(ctx, oidc.ExternalLink{
			TenantID:           "t1",
			ProviderID:         "keycloak",
			ProviderGeneration: 1,
			IssuerURL:          keycloakIssuer + "/",
			ExternalSubject:    "sub-kc-extra-slash",
			AccountID:          bobAcc.ID,
			Email:              "bob@example.com",
			LinkedAt:           fk.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		keycloakIDP.nextSub = "sub-kc-extra-slash"
		keycloakIDP.nextEmail = "bob@example.com"
		stKCDrift := keycloakIDP.beginAndCapture(t, svc, "t1", "keycloak")
		if _, err := svc.HandleCallback(ctx, "t1", "keycloak", stKCDrift.State, "code-kc-drift", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrIssuerChangeDenied) {
			t.Fatalf("HandleCallback with extra-slash link IssuerURL = %v, want ErrIssuerChangeDenied", err)
		}

		// Zero-link provider toggling trailing slash via UpsertProvider bumps Generation.
		zeroProv, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
			TenantID:     "t1",
			ID:           "zero-link-slash",
			Name:         "Zero Link",
			IssuerURL:    authentikIssuer,
			ClientID:     authentikIDP.clientID,
			ClientSecret: "sec",
			RedirectURL:  "https://app.example/cb",
			Enabled:      true,
		})
		if err != nil || zeroProv.Generation != 1 || zeroProv.IssuerURL != authentikIssuer {
			t.Fatalf("UpsertProvider(zero-link-slash) = (%+v, %v)", zeroProv, err)
		}
		zeroProv2 := echoSnapshot(t, svc, zeroProv)
		zeroProv2.IssuerURL = strings.TrimSuffix(authentikIssuer, "/")
		zeroProv2, err = svc.UpsertProvider(ctx, zeroProv2)
		if err != nil || zeroProv2.Generation != 2 || zeroProv2.IssuerURL != strings.TrimSuffix(authentikIssuer, "/") {
			t.Fatalf("UpsertProvider(zero-link-slash toggle) = (%+v, %v)", zeroProv2, err)
		}
	})

	// 9. Boundary: RotateProviderTrust from trailing-slash issuer to non-trailing-slash issuer
	// advances Generation cleanly and isolates historical links.
	t.Run("boundary-rotate-trust-across-trailing-slash", func(t *testing.T) {
		staleStart := authentikIDP.beginAndCapture(t, svc, "t1", "authentik")

		rot := echoSnapshot(t, svc, updatedProv)
		rot.IssuerURL = keycloakIssuer
		rot.ClientID = keycloakIDP.clientID
		rotated, err := svc.RotateProviderTrust(ctx, rot)
		if err != nil || rotated.Generation != 2 || rotated.IssuerURL != keycloakIssuer {
			t.Fatalf("RotateProviderTrust = (%+v, %v)", rotated, err)
		}
		// Stale gen-1 state from trailing-slash issuer rejected.
		if _, err := svc.HandleCallback(ctx, "t1", "authentik", staleStart.State, "code-stale", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) {
			t.Fatalf("stale gen1 state after rotation = %v, want ErrStateInvalid", err)
		}
		// Historical gen-1 link retains its trailing-slash IssuerURL.
		hist, err := store.GetLink(ctx, "t1", "authentik", 1, "authentik-alice")
		if err != nil || hist.IssuerURL != authentikIssuer {
			t.Fatalf("historical gen1 link = (%+v, %v), want IssuerURL=%q", hist, err, authentikIssuer)
		}
	})
}
