package oidc_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"net/http"
	"net/url"
	"path/filepath"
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

type localTestIdP struct {
	issuer   string
	clientID string
	key      *rsa.PrivateKey
	kid      string
	now      func() time.Time

	nextNonce  string
	nextSub    string
	nextEmail  string
	nextGroups []string
	mux        *http.ServeMux
}

func newLocalTestIdP(t *testing.T, issuer, clientID, kid string, now func() time.Time) *localTestIdP {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	idp := &localTestIdP{
		issuer:     issuer,
		clientID:   clientID,
		key:        priv,
		kid:        kid,
		now:        now,
		nextSub:    "shared-sub-1",
		nextEmail:  "alice@example.com",
		nextGroups: []string{"eng"},
		mux:        http.NewServeMux(),
	}
	idp.mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 idp.issuer,
			"authorization_endpoint": idp.issuer + "/authorize",
			"token_endpoint":         idp.issuer + "/token",
			"jwks_uri":               idp.issuer + "/jwks",
		})
	})
	idp.mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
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
	idp.mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		idTok := signRS256(t, idp.key, idp.kid, map[string]any{
			"iss":            idp.issuer,
			"sub":            idp.nextSub,
			"aud":            idp.clientID,
			"exp":            idp.now().Add(time.Hour).Unix(),
			"iat":            idp.now().Unix(),
			"nonce":          idp.nextNonce,
			"email":          idp.nextEmail,
			"email_verified": true,
			"name":           "Test User",
			"groups":         idp.nextGroups,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at",
			"token_type":   "Bearer",
			"expires_in":   3600,
			"id_token":     idTok,
		})
	})
	return idp
}

func setupAuditOIDCEnv(t *testing.T, fk *clock.Fake, idpByIssuer map[string]*localTestIdP) (*oidc.Service, *oidc.DBStore, *modid.Service, *policy.MemoryGrantStore) {
	t.Helper()
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "oidc_audit.db"), MaxOpen: 2})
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
		{Module: "oidc", Directory: "oidc"},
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
	svc, err := oidc.NewService(oidc.Config{
		Store:     oidcStore,
		Identity:  idSvc,
		Encryptor: enc,
		RoleStore: roleStore,
		HTTPClientForProvider: func(_ context.Context, p oidc.ProviderConfig) (*http.Client, error) {
			idp, ok := idpByIssuer[p.IssuerURL]
			if !ok {
				return nil, errors.New("unknown test issuer")
			}
			return &http.Client{Transport: handlerRoundTripper{handler: idp.mux}}, nil
		},
		AllowInsecureLoopbackForTesting: true,
		Clock:                           fk,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, oidcStore, idSvc, roleStore
}

// D-08: Replacing IssuerURL on a provider with existing links MUST fail closed
// on UpsertProvider (ErrIssuerChangeDenied); explicit RotateProviderTrust
// advances Generation, isolates identical subjects from old links while
// preserving historical link records, and invalidates pending AuthStates.
func TestAuditD08OIDCIssuerAndGenerationIsolation(t *testing.T) {
	ctx := context.Background()
	fk := clock.NewFake(clock.SentinelTime)
	idpA := newLocalTestIdP(t, "http://127.0.0.1:9001", "client-a", "kid-a", fk.Now)
	idpB := newLocalTestIdP(t, "http://127.0.0.1:9002", "client-b", "kid-b", fk.Now)
	svc, store, _, _ := setupAuditOIDCEnv(t, fk, map[string]*localTestIdP{
		idpA.issuer: idpA,
		idpB.issuer: idpB,
	})

	p1, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "corp",
		Name:         "Corp SSO",
		IssuerURL:    idpA.issuer,
		ClientID:     idpA.clientID,
		ClientSecret: "sec-a",
		RedirectURL:  "http://127.0.0.1:8080/cb",
		Enabled:      true,
	})
	if err != nil || p1.Generation != 1 {
		t.Fatalf("UpsertProvider gen1 = (%+v, %v)", p1, err)
	}

	// Complete login & create account on IdP A with subject "shared-sub-1".
	startA, err := svc.BeginAuth(ctx, "t1", "corp")
	if err != nil {
		t.Fatal(err)
	}
	uA, _ := url.Parse(startA.AuthURL)
	idpA.nextNonce = uA.Query().Get("nonce")
	idpA.nextSub = "shared-sub-1"
	idpA.nextEmail = "alice-a@example.com"
	cbA, err := svc.HandleCallback(ctx, "t1", "corp", startA.State, "code-a", "1.1.1.1", "ua")
	if err != nil || cbA.Status != oidc.CallbackUnbound {
		t.Fatalf("HandleCallback A = (%+v, %v)", cbA, err)
	}
	createdA, err := svc.CompleteUnboundCreate(ctx, "t1", cbA.LinkTicket, "alice_a", "1.1.1.1", "ua")
	if err != nil || createdA.Status != oidc.CreateAuthenticated {
		t.Fatalf("CompleteUnboundCreate A = (%+v, %v)", createdA, err)
	}

	// Start an in-flight AuthState on gen 1 before rotating trust.
	staleAuth, err := svc.BeginAuth(ctx, "t1", "corp")
	if err != nil {
		t.Fatal(err)
	}

	// Attempting to mutate IssuerURL in-place via UpsertProvider MUST fail closed!
	if _, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "corp",
		Name:         "Corp SSO",
		IssuerURL:    idpB.issuer,
		ClientID:     idpB.clientID,
		ClientSecret: "sec-b",
		RedirectURL:  "http://127.0.0.1:8080/cb",
		Enabled:      true,
	}); !errors.Is(err, oidc.ErrIssuerChangeDenied) {
		t.Fatalf("in-place IssuerURL change with links = %v, want ErrIssuerChangeDenied", err)
	}

	// Explicit RotateProviderTrust bumps Generation -> 2.
	p2, err := svc.RotateProviderTrust(ctx, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "corp",
		Name:         "Corp SSO v2",
		IssuerURL:    idpB.issuer,
		ClientID:     idpB.clientID,
		ClientSecret: "sec-b",
		RedirectURL:  "http://127.0.0.1:8080/cb",
		Enabled:      true,
	})
	if err != nil || p2.Generation != 2 {
		t.Fatalf("RotateProviderTrust = (%+v, %v)", p2, err)
	}

	// In-flight gen 1 AuthState MUST be rejected after trust rotation!
	if _, err := svc.HandleCallback(ctx, "t1", "corp", staleAuth.State, "code-stale", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrStateInvalid) {
		t.Fatalf("stale gen1 AuthState = %v, want ErrStateInvalid", err)
	}

	// Login against IdP B with the EXACT SAME subject "shared-sub-1" MUST NOT
	// authenticate as Alice A; it MUST return CallbackUnbound!
	startB, err := svc.BeginAuth(ctx, "t1", "corp")
	if err != nil {
		t.Fatal(err)
	}
	uB, _ := url.Parse(startB.AuthURL)
	idpB.nextNonce = uB.Query().Get("nonce")
	idpB.nextSub = "shared-sub-1"
	idpB.nextEmail = "bob-b@example.com"
	cbB, err := svc.HandleCallback(ctx, "t1", "corp", startB.State, "code-b", "2.2.2.2", "ua")
	if err != nil {
		t.Fatalf("HandleCallback B err = %v", err)
	}
	if cbB.Status != oidc.CallbackUnbound {
		t.Fatalf("IDENTITY COLLISION: different issuer with same sub matched old account! status=%s", cbB.Status)
	}

	// Historical gen 1 link MUST remain preserved for audit!
	histLink, err := store.GetLink(ctx, "t1", "corp", 1, "shared-sub-1")
	if err != nil || histLink.AccountID != createdA.Account.ID || histLink.IssuerURL != idpA.issuer {
		t.Fatalf("historical gen1 link lost or corrupted: (%+v, %v)", histLink, err)
	}
}

// D-09: Tightening AllowedGroups or rotating provider trust while a LinkTicket
// is pending MUST cause both CompleteUnboundCreate and CompleteUnboundBindForAccount
// to reject the stale ticket.
func TestAuditD09LinkTicketRechecksAllowedGroupsAndTrustGeneration(t *testing.T) {
	ctx := context.Background()
	fk := clock.NewFake(clock.SentinelTime)
	idp := newLocalTestIdP(t, "http://127.0.0.1:9003", "client-g", "kid-g", fk.Now)
	svc, _, idSvc, _ := setupAuditOIDCEnv(t, fk, map[string]*localTestIdP{idp.issuer: idp})

	provCfg := oidc.ProviderConfig{
		TenantID:      "t1",
		ID:            "corp",
		Name:          "Corp",
		IssuerURL:     idp.issuer,
		ClientID:      idp.clientID,
		ClientSecret:  "sec",
		RedirectURL:   "http://127.0.0.1:8080/cb",
		AllowedGroups: []string{"old-group", "new-group"},
		Enabled:       true,
	}
	if _, err := svc.UpsertProvider(ctx, provCfg); err != nil {
		t.Fatal(err)
	}

	issueTicket := func(sub, email string) string {
		start, err := svc.BeginAuth(ctx, "t1", "corp")
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(start.AuthURL)
		idp.nextNonce = u.Query().Get("nonce")
		idp.nextSub = sub
		idp.nextEmail = email
		idp.nextGroups = []string{"old-group"}
		cb, err := svc.HandleCallback(ctx, "t1", "corp", start.State, "code", "1.1.1.1", "ua")
		if err != nil || cb.Status != oidc.CallbackUnbound {
			t.Fatalf("HandleCallback = (%+v, %v)", cb, err)
		}
		return cb.LinkTicket
	}

	ticketForCreate := issueTicket("sub-c", "c@example.com")
	ticketForBind := issueTicket("sub-b", "b@example.com")

	// Create local account for bind test.
	existingAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "b@example.com", Username: "bob_local", Password: "Password123!", DisplayName: "Bob",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Admin tightens AllowedGroups -> removes "old-group".
	provCfg.AllowedGroups = []string{"new-group"}
	if _, err := svc.UpsertProvider(ctx, provCfg); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.CompleteUnboundCreate(ctx, "t1", ticketForCreate, "charlie", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrGroupNotAllowed) {
		t.Fatalf("CompleteUnboundCreate after tightened AllowedGroups = %v, want ErrGroupNotAllowed", err)
	}
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
		TenantID: "t1", LinkTicket: ticketForBind, AccountID: existingAcc.ID, ClientIP: "1.1.1.1", UserAgent: "ua",
	}); !errors.Is(err, oidc.ErrGroupNotAllowed) {
		t.Fatalf("CompleteUnboundBindForAccount after tightened AllowedGroups = %v, want ErrGroupNotAllowed", err)
	}

	// Re-allow "old-group", then rotate trust generation -> tickets from gen 1 MUST still fail with ErrTicketInvalid!
	provCfg.AllowedGroups = []string{"old-group", "new-group"}
	if _, err := svc.RotateProviderTrust(ctx, provCfg); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteUnboundCreate(ctx, "t1", ticketForCreate, "charlie", "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("CompleteUnboundCreate after RotateProviderTrust = %v, want ErrTicketInvalid", err)
	}
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
		TenantID: "t1", LinkTicket: ticketForBind, AccountID: existingAcc.ID, ClientIP: "1.1.1.1", UserAgent: "ua",
	}); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("CompleteUnboundBindForAccount after RotateProviderTrust = %v, want ErrTicketInvalid", err)
	}
}

// D-14: OIDC syncGroupRoles and UnbindAccountLink operate solely on their own
// provider origin and NEVER revoke manual admin roles or roles granted by
// another OIDC provider.
func TestAuditD14OIDCMultiOriginRoleOwnership(t *testing.T) {
	ctx := context.Background()
	fk := clock.NewFake(clock.SentinelTime)
	idpA := newLocalTestIdP(t, "http://127.0.0.1:9011", "client-a", "kid-a", fk.Now)
	idpB := newLocalTestIdP(t, "http://127.0.0.1:9012", "client-b", "kid-b", fk.Now)
	svc, _, idSvc, roleStore := setupAuditOIDCEnv(t, fk, map[string]*localTestIdP{
		idpA.issuer: idpA,
		idpB.issuer: idpB,
	})

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	for _, rid := range []string{"role-editor", "role-viewer"} {
		if _, err := roleStore.CreateRole(ctx, policy.Role{Scope: t1, ID: rid, Name: rid}); err != nil {
			t.Fatal(err)
		}
	}

	acc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "multi@example.com", Username: "multi", Password: "Password123!", DisplayName: "Multi",
	})
	if err != nil {
		t.Fatal(err)
	}
	principal := scope.PrincipalRef{Kind: "user", ID: acc.ID}
	// Admin manually grants role-editor.
	if err := roleStore.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: principal, RoleID: "role-editor"}); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID: "t1", ID: "idp-a", Name: "IdP A", IssuerURL: idpA.issuer, ClientID: idpA.clientID,
		ClientSecret: "sa", RedirectURL: "http://127.0.0.1:8080/cb",
		GroupRoleMap: map[string]string{"g-edit": "role-editor", "g-view": "role-viewer"},
		Enabled:      true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID: "t1", ID: "idp-b", Name: "IdP B", IssuerURL: idpB.issuer, ClientID: idpB.clientID,
		ClientSecret: "sb", RedirectURL: "http://127.0.0.1:8080/cb",
		GroupRoleMap: map[string]string{"g-view": "role-viewer"},
		Enabled:      true,
	}); err != nil {
		t.Fatal(err)
	}

	login := func(pid string, idp *localTestIdP, sub string, groups []string) oidc.CallbackResult {
		start, err := svc.BeginAuth(ctx, "t1", pid)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(start.AuthURL)
		idp.nextNonce = u.Query().Get("nonce")
		idp.nextSub = sub
		idp.nextEmail = "multi@example.com"
		idp.nextGroups = groups
		cb, err := svc.HandleCallback(ctx, "t1", pid, start.State, "code", "1.1.1.1", "ua")
		if err != nil {
			t.Fatal(err)
		}
		return cb
	}

	// Bind IdP A (groups: g-edit, g-view) and IdP B (groups: g-view) to acc.
	cbA := login("idp-a", idpA, "sub-a", []string{"g-edit", "g-view"})
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
		TenantID: "t1", LinkTicket: cbA.LinkTicket, AccountID: acc.ID,
	}); err != nil {
		t.Fatal(err)
	}
	cbB := login("idp-b", idpB, "sub-b", []string{"g-view"})
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
		TenantID: "t1", LinkTicket: cbB.LinkTicket, AccountID: acc.ID,
	}); err != nil {
		t.Fatal(err)
	}

	// Now user loses ALL groups in IdP A and logs in again via IdP A:
	// role-editor MUST survive (manual origin) and role-viewer MUST survive (IdP B origin)!
	cbA2 := login("idp-a", idpA, "sub-a", nil)
	if cbA2.Status != oidc.CallbackAuthenticated {
		t.Fatalf("expected CallbackAuthenticated, got %s", cbA2.Status)
	}
	roles, err := roleStore.PrincipalRoleIDs(ctx, t1, principal)
	if err != nil || len(roles) != 2 {
		t.Fatalf("expected manual role-editor and IdP B role-viewer to survive, got %v (err=%v)", roles, err)
	}

	// Unbinding IdP B revokes role-viewer while manual role-editor STILL survives!
	if err := svc.UnbindAccountLink(ctx, "t1", acc.ID, "idp-b", "sub-b"); err != nil {
		t.Fatal(err)
	}
	roles, err = roleStore.PrincipalRoleIDs(ctx, t1, principal)
	if err != nil || len(roles) != 1 || roles[0] != "role-editor" {
		t.Fatalf("after unbinding IdP B, expected [role-editor], got %v (err=%v)", roles, err)
	}

	// Cover RotateProviderTrust error paths & zero-link IssuerURL change bumping Generation + long providerID origin bounding.
	if _, err := svc.RotateProviderTrust(ctx, oidc.ProviderConfig{TenantID: "", ID: ""}); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("RotateProviderTrust empty = %v", err)
	}
	if _, err := svc.RotateProviderTrust(ctx, oidc.ProviderConfig{TenantID: "t1", ID: "missing", Name: "x", IssuerURL: idpA.issuer, ClientID: "c", ClientSecret: "s", RedirectURL: "http://127.0.0.1:8080/cb"}); !errors.Is(err, oidc.ErrProviderNotFound) {
		t.Fatalf("RotateProviderTrust missing = %v", err)
	}
	if _, err := svc.RotateProviderTrust(ctx, oidc.ProviderConfig{TenantID: "t1", ID: "idp-a", Name: "x", IssuerURL: "http://169.254.169.254", ClientID: "c", ClientSecret: "s", RedirectURL: "http://127.0.0.1:8080/cb"}); err == nil {
		t.Fatal("RotateProviderTrust invalid URL succeeded")
	}
	// Provider with 0 links changing IssuerURL bumps generation cleanly without ErrIssuerChangeDenied.
	longID := "long-provider-" + string(make([]byte, 0)) + "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz"
	pZero, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID: "t1", ID: longID, Name: "Long", IssuerURL: idpA.issuer, ClientID: idpA.clientID,
		ClientSecret: "sa", RedirectURL: "http://127.0.0.1:8080/cb", Enabled: true,
		GroupRoleMap: map[string]string{"g-view": "role-viewer"},
	})
	if err != nil || pZero.Generation != 1 {
		t.Fatalf("UpsertProvider longID gen1 = (%+v, %v)", pZero, err)
	}
	pZero2, err := svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID: "t1", ID: longID, Name: "Long", IssuerURL: idpB.issuer, ClientID: idpB.clientID,
		ClientSecret: "sb", RedirectURL: "http://127.0.0.1:8080/cb", Enabled: true,
		GroupRoleMap: map[string]string{"g-view": "role-viewer"},
	})
	if err != nil || pZero2.Generation != 2 {
		t.Fatalf("UpsertProvider zero-link issuer change expected gen=2, got (%+v, %v)", pZero2, err)
	}
	// Login with long provider ID exercises bounded linkRoleOrigin branch!
	cbLong := login(longID, idpB, "sub-long", []string{"g-view"})
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
		TenantID: "t1", LinkTicket: cbLong.LinkTicket, AccountID: acc.ID,
	}); err != nil {
		t.Fatalf("bind long provider ID = %v", err)
	}
}
