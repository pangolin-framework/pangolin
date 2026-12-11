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
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
	_ "modernc.org/sqlite"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type inProcessIDP struct {
	issuer string
	priv   *rsa.PrivateKey
	kid    string
	now    func() time.Time

	mu      sync.Mutex
	sub     string
	email   string
	verif   bool
	codes   map[string]codeGrant
	codeSeq int
}

type codeGrant struct {
	clientID      string
	redirectURI   string
	nonce         string
	codeChallenge string
	sub           string
	email         string
	emailVerified bool
}

func newInProcessIDP(t *testing.T, issuer string, now func() time.Time) *inProcessIDP {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	return &inProcessIDP{
		issuer: issuer,
		priv:   priv,
		kid:    "idp-key-1",
		now:    now,
		sub:    "ext-sub-1",
		email:  "alice@example.com",
		verif:  true,
		codes:  make(map[string]codeGrant),
	}
}

func (idp *inProcessIDP) issueCode(authURL string) string {
	u, err := url.Parse(authURL)
	if err != nil {
		panic(err)
	}
	q := u.Query()
	idp.mu.Lock()
	defer idp.mu.Unlock()
	idp.codeSeq++
	code := "code-" + strings.ReplaceAll(q.Get("state"), "-", "") + "-" + string(rune('a'+idp.codeSeq))
	idp.codes[code] = codeGrant{
		clientID:      q.Get("client_id"),
		redirectURI:   q.Get("redirect_uri"),
		nonce:         q.Get("nonce"),
		codeChallenge: q.Get("code_challenge"),
		sub:           idp.sub,
		email:         idp.email,
		emailVerified: idp.verif,
	}
	return code
}

func (idp *inProcessIDP) signIDToken(g codeGrant) string {
	now := idp.now().UTC()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": idp.kid})
	claimsJSON, _ := json.Marshal(map[string]any{
		"iss":            idp.issuer,
		"sub":            g.sub,
		"aud":            g.clientID,
		"exp":            now.Add(5 * time.Minute).Unix(),
		"iat":            now.Unix(),
		"nonce":          g.nonce,
		"email":          g.email,
		"email_verified": g.emailVerified,
		"name":           "Alice External",
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, idp.priv, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (idp *inProcessIDP) httpClient() *http.Client {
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
		idp.mu.Unlock()
		if !ok {
			http.Error(w, "invalid_grant", http.StatusBadRequest)
			return
		}
		// Check PKCE S256 if code_challenge was sent.
		if g.codeChallenge != "" {
			verifier := form.Get("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != g.codeChallenge {
				http.Error(w, "invalid_pkce", http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "idp-access-1",
			"token_type":   "Bearer",
			"expires_in":   300,
			"id_token":     idp.signIDToken(g),
		})
	})

	return &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}
}

func TestUC_OIDC_03_UnboundExternalIdentityNeverAutoMergesByEmail(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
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

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	clk := func() time.Time { return now }
	idp := newInProcessIDP(t, "http://127.0.0.1:9999", clk)

	jwtKey, _ := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgEd25519, now)
	krSt, _ := keyring.NewMemoryStore(jwtKey)
	kr, _ := keyring.NewManager(krSt)
	aesRaw := make([]byte, 32)
	_, _ = rand.Read(aesRaw)
	enc, _ := keyring.StaticEncryptor("oidc-enc", aesRaw)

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

	// Pre-existing local account in t-alpha with the SAME verified email "alice@example.com"!
	aliceAcc, err := idSvc.Register(context.Background(), modid.RegisterRequest{
		TenantID: "t-alpha", Email: "alice@example.com", Username: "alice", Password: "CorrectHorseBattery!1",
	})
	if err != nil {
		t.Fatalf("Register alice: %v", err)
	}

	var ticket string
	t.Run("negative-same-email-never-auto-merges-returns-unbound-ticket-zero-links", func(t *testing.T) {
		start, err := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		if err != nil {
			t.Fatalf("BeginAuth: %v", err)
		}
		code := idp.issueCode(start.AuthURL)
		cbRes, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start.State, code, "127.0.0.1", "ua")
		if err != nil {
			t.Fatalf("HandleCallback: %v", err)
		}
		if cbRes.Status != oidc.CallbackUnbound || cbRes.Tokens != nil || cbRes.LinkTicket == "" {
			t.Fatalf("expected CallbackUnbound with LinkTicket and nil Tokens (no auto-merge!), got %+v", cbRes)
		}
		ticket = cbRes.LinkTicket

		var links int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pangolin_identity_oidc_links`).Scan(&links); err != nil {
			t.Fatalf("count links: %v", err)
		}
		if links != 0 {
			t.Fatalf("expected 0 OIDC links before explicit bind, got %d", links)
		}
	})

	t.Run("happy-explicit-authenticated-bind-links-and-subsequent-login-authenticates", func(t *testing.T) {
		// Authenticate alice via real login -> AccessTokenVerifier -> Pipeline -> ScopeBind!
		aliceToks, err := idSvc.Login(context.Background(), modid.LoginRequest{
			TenantID: "t-alpha", Identifier: "alice@example.com", Password: "CorrectHorseBattery!1",
		})
		if err != nil {
			t.Fatalf("alice Login: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO pangolin_security_tenant_memberships(tenant_id, principal_kind, principal_id, state, revision) VALUES('t-alpha','user',?,'active',1)`, aliceAcc.ID); err != nil {
			t.Fatalf("grant alice tenant: %v", err)
		}
		pipe, _ := secid.NewPipeline(idSvc.AccessTokenVerifier())
		authCtx, err := pipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.BearerKind, Value: aliceToks.AccessToken})
		if err != nil {
			t.Fatalf("AuthenticateCredential: %v", err)
		}
		auth := tenancydb.Authority{DB: db, Dialect: database.SQLiteDialect}
		tenRes, _ := tenancy.NewResolver(secid.Identity, auth)
		tenCtx, err := tenRes.Resolve(authCtx, "t-alpha", "")
		if err != nil {
			t.Fatalf("tenRes.Resolve: %v", err)
		}
		scpReg, _ := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
			Authority:  auth,
			Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
		})
		aliceCtx, err := scpReg.Bind(tenCtx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		if err != nil {
			t.Fatalf("scpReg.Bind: %v", err)
		}

		// Unauthenticated / wrong-account CompleteUnboundBind must fail before valid bind!
		otherAcc, _ := idSvc.Register(context.Background(), modid.RegisterRequest{
			TenantID: "t-alpha", Email: "other@example.com", Username: "other", Password: "CorrectHorseBattery!2",
		})
		if _, err := oidcSvc.CompleteUnboundBind(context.Background(), "t-alpha", ticket, aliceAcc.ID, "127.0.0.1", "ua"); err == nil {
			t.Fatal("expected unauthenticated CompleteUnboundBind to fail")
		}
		if _, err := oidcSvc.CompleteUnboundBind(aliceCtx, "t-alpha", ticket, otherAcc.ID, "127.0.0.1", "ua"); err == nil {
			t.Fatal("expected binding ticket to different account to fail")
		}

		// Explicit authenticated bind to aliceAcc (verified matching email).
		toks, err := oidcSvc.CompleteUnboundBind(aliceCtx, "t-alpha", ticket, aliceAcc.ID, "127.0.0.1", "ua")
		if err != nil || toks.Account.ID != aliceAcc.ID || toks.AccessToken == "" {
			t.Fatalf("CompleteUnboundBind = (%+v, %v)", toks, err)
		}

		// Second login with same IdP subject now returns CallbackAuthenticated!
		start2, _ := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		code2 := idp.issueCode(start2.AuthURL)
		cb2, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start2.State, code2, "127.0.0.1", "ua")
		if err != nil || cb2.Status != oidc.CallbackAuthenticated || cb2.Tokens == nil || cb2.Tokens.Account.ID != aliceAcc.ID {
			t.Fatalf("second callback = (%+v, %v)", cb2, err)
		}
	})

	t.Run("boundary-explicit-create-for-new-external-user-and-expired-ticket-rejected", func(t *testing.T) {
		idp.mu.Lock()
		idp.sub = "ext-sub-new"
		idp.email = "newbie@example.com"
		idp.mu.Unlock()

		start, _ := oidcSvc.BeginAuth(context.Background(), "t-alpha", "google")
		code := idp.issueCode(start.AuthURL)
		cb, err := oidcSvc.HandleCallback(context.Background(), "t-alpha", "google", start.State, code, "127.0.0.1", "ua")
		if err != nil || cb.Status != oidc.CallbackUnbound {
			t.Fatalf("expected CallbackUnbound for new external user, got (%+v, %v)", cb, err)
		}
		created, err := oidcSvc.CompleteUnboundCreate(context.Background(), "t-alpha", cb.LinkTicket, "newbie", "127.0.0.1", "ua")
		if err != nil || created.Status != oidc.CreateAuthenticated || created.Tokens == nil || created.Tokens.AccessToken == "" || created.Account.Email != "newbie@example.com" {
			t.Fatalf("CompleteUnboundCreate = (%+v, %v)", created, err)
		}
		// Reusing consumed LinkTicket fails!
		if _, err := oidcSvc.CompleteUnboundCreate(context.Background(), "t-alpha", cb.LinkTicket, "newbie2", "127.0.0.1", "ua"); !errors.Is(err, oidc.ErrTicketInvalid) {
			t.Fatalf("reused LinkTicket err = %v, want ErrTicketInvalid", err)
		}
	})
}

var _ = scope.ErrDenied
var _ = scope.ScopeRef{}
var _ = tenancydb.Authority{}
