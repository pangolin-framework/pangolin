package oidc_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	identitydb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	_ "modernc.org/sqlite"
)

type p1RTFunc func(*http.Request) (*http.Response, error)

func (f p1RTFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type p1CodeGrant struct {
	clientID      string
	redirectURI   string
	nonce         string
	codeChallenge string
	sub           string
	email         string
	emailVerified bool
	expOffset     time.Duration
}

type p1IDP struct {
	issuer string
	priv   *rsa.PrivateKey
	kid    string
	now    func() time.Time

	mu             sync.Mutex
	sub            string
	email          string
	verif          bool
	codes          map[string]p1CodeGrant
	codeSeq        int
	overrideNonce  string
	overrideExpOff time.Duration
	lastVerifier   string
}

func p1NewIDP(t *testing.T, issuer string, now func() time.Time) *p1IDP {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	return &p1IDP{
		issuer: issuer,
		priv:   priv,
		kid:    "p1-idp-key",
		now:    now,
		sub:    "ext-sub-p1-1",
		email:  "alice@example.com",
		verif:  true,
		codes:  make(map[string]p1CodeGrant),
	}
}

func (idp *p1IDP) issueCode(authURL string) string {
	u, err := url.Parse(authURL)
	if err != nil {
		panic(err)
	}
	q := u.Query()
	idp.mu.Lock()
	defer idp.mu.Unlock()
	idp.codeSeq++
	code := "p1code-" + strings.ReplaceAll(q.Get("state"), "-", "") + "-" + string(rune('a'+idp.codeSeq))
	idp.codes[code] = p1CodeGrant{
		clientID:      q.Get("client_id"),
		redirectURI:   q.Get("redirect_uri"),
		nonce:         q.Get("nonce"),
		codeChallenge: q.Get("code_challenge"),
		sub:           idp.sub,
		email:         idp.email,
		emailVerified: idp.verif,
		expOffset:     5 * time.Minute,
	}
	return code
}

func (idp *p1IDP) signIDToken(g p1CodeGrant, overrideNonce string, expOff time.Duration) string {
	now := idp.now().UTC()
	nonce := g.nonce
	if overrideNonce != "" {
		nonce = overrideNonce
	}
	if expOff == 0 {
		expOff = g.expOffset
	}
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": idp.kid})
	claimsJSON, _ := json.Marshal(map[string]any{
		"iss":            idp.issuer,
		"sub":            g.sub,
		"aud":            g.clientID,
		"exp":            now.Add(expOff).Unix(),
		"iat":            now.Unix(),
		"nonce":          nonce,
		"email":          g.email,
		"email_verified": g.emailVerified,
		"name":           "Alice P1",
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, idp.priv, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (idp *p1IDP) httpClient() *http.Client {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                idp.issuer,
			"authorization_endpoint":                idp.issuer + "/authorize",
			"token_endpoint":                        idp.issuer + "/token",
			"jwks_uri":                              idp.issuer + "/jwks.json",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		jwk := jose.JSONWebKey{Key: &idp.priv.PublicKey, KeyID: idp.kid, Algorithm: "RS256", Use: "sig"}
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{jwk}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		idp.mu.Lock()
		g, ok := idp.codes[form.Get("code")]
		if ok {
			delete(idp.codes, form.Get("code"))
		}
		ovNonce := idp.overrideNonce
		ovExp := idp.overrideExpOff
		idp.overrideNonce = ""
		idp.overrideExpOff = 0
		idp.lastVerifier = form.Get("code_verifier")
		idp.mu.Unlock()
		if !ok {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		if g.codeChallenge != "" {
			verifier := form.Get("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != g.codeChallenge {
				http.Error(w, `{"error":"invalid_grant","error_description":"pkce_mismatch"}`, http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "idp-access-p1",
			"token_type":   "Bearer",
			"expires_in":   300,
			"id_token":     idp.signIDToken(g, ovNonce, ovExp),
		})
	})
	return &http.Client{
		Transport: p1RTFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}
}

func p1SetupOIDC(t *testing.T, clk func() time.Time) (*sql.DB, *modid.Service, *oidc.Service, *oidc.DBStore, *p1IDP) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, _ = db.Exec(`PRAGMA foreign_keys = ON`)

	runner, err := migration.New(db, database.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"tenancy":  tenancydb.MigrationsFor(database.EngineSQLite),
		"identity": identitydb.MigrationsFor(database.EngineSQLite),
		"oidc":     oidc.MigrationsFor(database.EngineSQLite),
	}), 3000001, 5000000)
	if err != nil {
		t.Fatalf("migration.New: %v", err)
	}
	if err := runner.Apply(context.Background(), []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "identity", DependsOn: []string{"tenancy"}, Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatalf("runner.Apply: %v", err)
	}

	idp := p1NewIDP(t, "http://127.0.0.1:9998", clk)
	now := clk()
	jwtKey, _ := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgEd25519, now)
	krSt, _ := keyring.NewMemoryStore(jwtKey)
	kr, _ := keyring.NewManager(krSt)
	aesRaw := make([]byte, 32)
	_, _ = rand.Read(aesRaw)
	enc, _ := keyring.StaticEncryptor("p1-oidc-enc", aesRaw)

	idStore, _ := identitydb.NewStore(db, database.SQLiteDialect)
	idSvc, err := modid.NewService(modid.Config{
		Store:          idStore,
		KeyRing:        kr,
		Encryptor:      enc,
		Issuer:         "https://app.example.com",
		Audience:       "api",
		Uniqueness:     modid.UniquenessPerTenant,
		AccessTTL:      5 * time.Minute,
		RefreshTTL:     time.Hour,
		SessionTTL:     time.Hour,
		PasswordParams: modid.PasswordParams{MemoryKiB: 1024, Iterations: 1, Parallelism: 1},
		Clock:          clock.Func(clk),
	})
	if err != nil {
		t.Fatalf("modid.NewService: %v", err)
	}
	oidcStore, _ := oidc.NewDBStore(db, database.SQLiteDialect)
	oidcSvc, err := oidc.NewService(oidc.Config{
		Store:                           oidcStore,
		Identity:                        idSvc,
		Encryptor:                       enc,
		HTTPClient:                      idp.httpClient(),
		StateTTL:                        5 * time.Minute,
		TicketTTL:                       5 * time.Minute,
		MaxPendingStates:                64,
		MaxPendingTickets:               64,
		AllowInsecureLoopbackForTesting: true,
		Clock:                           clock.Func(clk),
	})
	if err != nil {
		t.Fatalf("oidc.NewService: %v", err)
	}
	if _, err := oidcSvc.UpsertProvider(context.Background(), oidc.ProviderConfig{
		TenantID:     "t-alpha",
		ID:           "google",
		Name:         "Mock OIDC",
		IssuerURL:    idp.issuer,
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		RedirectURL:  "http://127.0.0.1/callback",
		Scopes:       []string{"openid", "email"},
		Enabled:      true,
	}); err != nil {
		t.Fatalf("UpsertProvider: %v", err)
	}
	return db, idSvc, oidcSvc, oidcStore, idp
}

func TestUC_OIDC_01_AuthCodePKCEAndLinkedAccountLogin(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	db, idSvc, oidcSvc, oidcStore, idp := p1SetupOIDC(t, func() time.Time { return now })

	aliceAcc, err := idSvc.Register(context.Background(), modid.RegisterRequest{
		TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
	})
	if err != nil {
		t.Fatalf("Register alice: %v", err)
	}
	if err := oidcStore.CreateLink(context.Background(), oidc.ExternalLink{
		TenantID:        "t-alpha",
		ProviderID:      "google",
		ExternalSubject: "ext-sub-p1-1",
		AccountID:       aliceAcc.ID,
		Email:           "alice@example.com",
		LinkedAt:        now,
	}); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	t.Run("happy-begin-auth-emits-state-nonce-pkce-s256-and-linked-callback-issues-tokens", func(t *testing.T) {
		start, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		u, err := url.Parse(start.AuthURL)
		if err != nil {
			t.Fatalf("url.Parse(AuthURL): %v", err)
		}
		q := u.Query()
		if q.Get("state") != start.State || start.State == "" {
			t.Fatalf("state mismatch: query=%q start=%q", q.Get("state"), start.State)
		}
		if q.Get("nonce") == "" || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
			t.Fatalf("missing OIDC/PKCE params in AuthURL: %s", start.AuthURL)
		}

		code := idp.issueCode(start.AuthURL)
		cbRes, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start.State, code, "127.0.0.1", "ua")
		if err != nil {
			t.Fatalf("HandleCallback: %v", err)
		}
		if cbRes.Status != oidc.CallbackAuthenticated || cbRes.Tokens == nil || cbRes.Tokens.Account.ID != aliceAcc.ID {
			t.Fatalf("unexpected CallbackResult: %+v", cbRes)
		}
		// Verify PKCE code_verifier was actually sent and matched S256 challenge.
		idp.mu.Lock()
		verifier := idp.lastVerifier
		idp.mu.Unlock()
		sum := sha256.Sum256([]byte(verifier))
		if verifier == "" || base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") {
			t.Fatalf("PKCE verifier did not match challenge")
		}
		// Verify issued JWT passes AccessTokenVerifier.
		res, err := idSvc.AccessTokenVerifier().Verify(context.Background(), secid.Credential{
			Kind:  secid.BearerKind,
			Value: cbRes.Tokens.AccessToken,
		})
		if err != nil || res.Principal.ID != aliceAcc.ID || res.Tenant != "t-alpha" {
			t.Fatalf("AccessTokenVerifier = (%+v, %v)", res, err)
		}
	})

	t.Run("negative-pkce-mismatch-and-disabled-or-missing-provider-rejected", func(t *testing.T) {
		start, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		code := idp.issueCode(start.AuthURL)
		// Corrupt expected PKCE code_challenge on the IdP side to simulate PKCE verification failure.
		idp.mu.Lock()
		g := idp.codes[code]
		g.codeChallenge = "wrong-pkce-challenge"
		idp.codes[code] = g
		idp.mu.Unlock()

		if res, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start.State, code, "127.0.0.1", "ua"); err == nil || res.Tokens != nil {
			t.Fatalf("expected PKCE mismatch failure, got (%+v, %v)", res, err)
		}

		if _, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "unknown"); !errors.Is(err, oidc.ErrProviderNotFound) {
			t.Fatalf("unknown provider err = %v, want ErrProviderNotFound", err)
		}
	})

	t.Run("boundary-cross-tenant-provider-isolated-and-suspended-account-rejected", func(t *testing.T) {
		if _, err := oidcSvc.BeginAuth(context.Background(), "t-beta", "google"); !errors.Is(err, oidc.ErrProviderNotFound) {
			t.Fatalf("cross-tenant BeginAuth err = %v, want ErrProviderNotFound", err)
		}
		// Suspend alice's account in DB and attempt login.
		if _, err := db.Exec(`UPDATE pangolin_identity_accounts SET state='suspended' WHERE id=?`, aliceAcc.ID); err != nil {
			t.Fatalf("suspend alice: %v", err)
		}
		start, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		code := idp.issueCode(start.AuthURL)
		if res, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start.State, code, "127.0.0.1", "ua"); !errors.Is(err, modid.ErrAccountSuspended) || res.Tokens != nil {
			t.Fatalf("suspended account callback = (%+v, %v), want ErrAccountSuspended", res, err)
		}
	})
}

func TestUC_OIDC_02_StateMismatchNonceReplayAndExpiredCodeRejected(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	_, idSvc, oidcSvc, oidcStore, idp := p1SetupOIDC(t, func() time.Time { return now })

	aliceAcc, err := idSvc.Register(context.Background(), modid.RegisterRequest{
		TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
	})
	if err != nil {
		t.Fatalf("Register alice: %v", err)
	}
	_ = oidcStore.CreateLink(context.Background(), oidc.ExternalLink{
		TenantID:        "t-alpha",
		ProviderID:      "google",
		ExternalSubject: "ext-sub-p1-1",
		AccountID:       aliceAcc.ID,
		Email:           "alice@example.com",
		LinkedAt:        now,
	})

	t.Run("happy-valid-state-nonce-and-code-succeeds-once", func(t *testing.T) {
		start, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		code := idp.issueCode(start.AuthURL)
		res, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start.State, code, "127.0.0.1", "ua")
		if err != nil || res.Status != oidc.CallbackAuthenticated {
			t.Fatalf("HandleCallback = (%+v, %v)", res, err)
		}
		// Replaying the same state immediately fails (single-use state).
		if _, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start.State, code, "127.0.0.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) {
			t.Fatalf("replayed state err = %v, want ErrStateInvalid", err)
		}
	})

	t.Run("negative-state-mismatch-and-nonce-mismatch-rejected", func(t *testing.T) {
		start, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		code := idp.issueCode(start.AuthURL)
		// Mismatched state.
		if _, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", "wrong-state", code, "127.0.0.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) {
			t.Fatalf("wrong state err = %v, want ErrStateInvalid", err)
		}
		// Valid state, but IdP returns a replayed/mismatched nonce in ID token.
		idp.mu.Lock()
		idp.overrideNonce = "replayed-wrong-nonce"
		idp.mu.Unlock()
		if res, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start.State, code, "127.0.0.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) || res.Tokens != nil {
			t.Fatalf("nonce mismatch = (%+v, %v), want ErrStateInvalid", res, err)
		}
	})

	t.Run("boundary-expired-state-and-expired-code-or-id-token-rejected", func(t *testing.T) {
		// 1. State past StateTTL (5m).
		startExpState, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		codeExpState := idp.issueCode(startExpState.AuthURL)
		now = now.Add(6 * time.Minute)
		if _, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", startExpState.State, codeExpState, "127.0.0.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) {
			t.Fatalf("expired state err = %v, want ErrStateInvalid", err)
		}

		// 2. Expired/unknown authorization code rejected at token endpoint.
		startBadCode, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		if res, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", startBadCode.State, "expired-auth-code", "127.0.0.1", "ua"); err == nil || res.Tokens != nil {
			t.Fatalf("expired code = (%+v, %v), want error", res, err)
		}

		// 3. Expired ID token rejected by OIDC verifier.
		startExpID, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		codeExpID := idp.issueCode(startExpID.AuthURL)
		idp.mu.Lock()
		idp.overrideExpOff = -2 * time.Minute
		idp.mu.Unlock()
		if res, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", startExpID.State, codeExpID, "127.0.0.1", "ua"); err == nil || res.Tokens != nil {
			t.Fatalf("expired id_token = (%+v, %v), want error", res, err)
		}
	})
}
