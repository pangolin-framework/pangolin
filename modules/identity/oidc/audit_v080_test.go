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

func setupAuditOIDCEnvWithState(t *testing.T, fk *clock.Fake, idpByIssuer map[string]*localTestIdP, stateStore oidc.StateStore) (*oidc.Service, *oidc.DBStore, *modid.Service, *policy.MemoryGrantStore) {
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
		Store:      oidcStore,
		StateStore: stateStore,
		Identity:   idSvc,
		Encryptor:  enc,
		RoleStore:  roleStore,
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

func setupAuditOIDCEnv(t *testing.T, fk *clock.Fake, idpByIssuer map[string]*localTestIdP) (*oidc.Service, *oidc.DBStore, *modid.Service, *policy.MemoryGrantStore) {
	t.Helper()
	return setupAuditOIDCEnvWithState(t, fk, idpByIssuer, nil)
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

	p1, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "corp",
		Name:         "Corp SSO",
		IssuerURL:    idpA.issuer,
		ClientID:     idpA.clientID,
		ClientSecret: "sec-a",
		RedirectURL:  "http://127.0.0.1:8080/cb",
		Enabled:      true,
	}))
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
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "corp",
		Name:         "Corp SSO",
		IssuerURL:    idpB.issuer,
		ClientID:     idpB.clientID,
		ClientSecret: "sec-b",
		RedirectURL:  "http://127.0.0.1:8080/cb",
		Enabled:      true,
	})); !errors.Is(err, oidc.ErrIssuerChangeDenied) {
		t.Fatalf("in-place IssuerURL change with links = %v, want ErrIssuerChangeDenied", err)
	}

	// Explicit RotateProviderTrust bumps Generation -> 2.
	p2, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "corp",
		Name:         "Corp SSO v2",
		IssuerURL:    idpB.issuer,
		ClientID:     idpB.clientID,
		ClientSecret: "sec-b",
		RedirectURL:  "http://127.0.0.1:8080/cb",
		Enabled:      true,
	}))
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
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, provCfg)); err != nil {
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
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, provCfg)); err != nil {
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
	if _, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, provCfg)); err != nil {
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

	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "idp-a", Name: "IdP A", IssuerURL: idpA.issuer, ClientID: idpA.clientID,
		ClientSecret: "sa", RedirectURL: "http://127.0.0.1:8080/cb",
		GroupRoleMap: map[string]string{"g-edit": "role-editor", "g-view": "role-viewer"},
		Enabled:      true,
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "idp-b", Name: "IdP B", IssuerURL: idpB.issuer, ClientID: idpB.clientID,
		ClientSecret: "sb", RedirectURL: "http://127.0.0.1:8080/cb",
		GroupRoleMap: map[string]string{"g-view": "role-viewer"},
		Enabled:      true,
	})); err != nil {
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
	if _, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{TenantID: "", ID: ""})); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("RotateProviderTrust empty = %v", err)
	}
	if _, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{TenantID: "t1", ID: "missing", Name: "x", IssuerURL: idpA.issuer, ClientID: "c", ClientSecret: "s", RedirectURL: "http://127.0.0.1:8080/cb"})); !errors.Is(err, oidc.ErrProviderNotFound) {
		t.Fatalf("RotateProviderTrust missing = %v", err)
	}
	if _, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{TenantID: "t1", ID: "idp-a", Name: "x", IssuerURL: "http://169.254.169.254", ClientID: "c", ClientSecret: "s", RedirectURL: "http://127.0.0.1:8080/cb"})); err == nil {
		t.Fatal("RotateProviderTrust invalid URL succeeded")
	}
	// Provider with 0 links changing IssuerURL bumps generation cleanly without ErrIssuerChangeDenied.
	longID := "long-provider-" + string(make([]byte, 0)) + "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz"
	pZero, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: longID, Name: "Long", IssuerURL: idpA.issuer, ClientID: idpA.clientID,
		ClientSecret: "sa", RedirectURL: "http://127.0.0.1:8080/cb", Enabled: true,
		GroupRoleMap: map[string]string{"g-view": "role-viewer"},
	}))
	if err != nil || pZero.Generation != 1 {
		t.Fatalf("UpsertProvider longID gen1 = (%+v, %v)", pZero, err)
	}
	pZero2, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: longID, Name: "Long", IssuerURL: idpB.issuer, ClientID: idpB.clientID,
		ClientSecret: "sb", RedirectURL: "http://127.0.0.1:8080/cb", Enabled: true,
		GroupRoleMap: map[string]string{"g-view": "role-viewer"},
	}))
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

	// P1-2: Two long provider IDs with identical 130-char prefix AND multi-byte
	// UTF-8 suffix MUST hash to distinct, valid pure-ASCII origins <= MaxOriginLength
	// so unbinding one never clears the other's roles.
	sharedPrefix := "prov-" + strings.Repeat("a", 125)
	longIDA := sharedPrefix + "-alpha-中文"
	longIDB := sharedPrefix + "-beta-日本語"
	for _, tc := range []struct {
		id  string
		idp *localTestIdP
		sub string
	}{
		{longIDA, idpA, "sub-la"},
		{longIDB, idpB, "sub-lb"},
	} {
		if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
			TenantID: "t1", ID: tc.id, Name: tc.id, IssuerURL: tc.idp.issuer, ClientID: tc.idp.clientID,
			ClientSecret: "s", RedirectURL: "http://127.0.0.1:8080/cb", Enabled: true,
			GroupRoleMap: map[string]string{"g-view": "role-viewer"},
		})); err != nil {
			t.Fatalf("UpsertProvider %s: %v", tc.id, err)
		}
		cbL := login(tc.id, tc.idp, tc.sub, []string{"g-view"})
		if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
			TenantID: "t1", LinkTicket: cbL.LinkTicket, AccountID: acc.ID,
		}); err != nil {
			t.Fatalf("bind %s: %v", tc.id, err)
		}
	}
	assigns, err := roleStore.ListRoleAssignments(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}
	seenHashed := map[string]bool{}
	for _, a := range assigns {
		if len(a.Origin) > policy.MaxOriginLength {
			t.Fatalf("origin %q exceeds MaxOriginLength", a.Origin)
		}
		if strings.Contains(a.Origin, ":sha256:") {
			seenHashed[a.Origin] = true
		}
	}
	if len(seenHashed) < 2 {
		t.Fatalf("expected 2 distinct sha256-hashed origins for long provider IDs, got %v", seenHashed)
	}
	// Unbinding longIDA MUST leave longIDB's role-viewer intact!
	if err := svc.UnbindAccountLink(ctx, "t1", acc.ID, longIDA, "sub-la"); err != nil {
		t.Fatalf("UnbindAccountLink longIDA: %v", err)
	}
	rolesAfterUnbindA, err := roleStore.PrincipalRoleIDs(ctx, t1, principal)
	if err != nil || !slices.Contains(rolesAfterUnbindA, "role-viewer") {
		t.Fatalf("unbinding longIDA stripped longIDB role-viewer: %v (err=%v)", rolesAfterUnbindA, err)
	}
}

// P1-1 & P1-3: Strict fail-closed ticket validation (missing generation/issuer/clientID
// MUST be rejected) and historical-generation unbinding after RotateProviderTrust.
func TestAuditRound1OIDCTicketStrictAndHistoricalUnbind(t *testing.T) {
	ctx := context.Background()
	fk := clock.NewFake(clock.SentinelTime)
	idpA := newLocalTestIdP(t, "http://127.0.0.1:9011", "client-a", "kid-a", fk.Now)
	idpB := newLocalTestIdP(t, "http://127.0.0.1:9012", "client-b", "kid-b", fk.Now)
	idpC := newLocalTestIdP(t, "http://127.0.0.1:9013", "client-c", "kid-c", fk.Now)

	stateSt := newCustomStateStore()
	svc, _, idSvc, roleStore := setupAuditOIDCEnvWithState(t, fk, map[string]*localTestIdP{
		idpA.issuer: idpA,
		idpB.issuer: idpB,
		idpC.issuer: idpC,
	}, stateSt)
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "role-g1", Name: "G1"})
	_, _ = roleStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "role-g2", Name: "G2"})

	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "corp", Name: "Corp", IssuerURL: idpA.issuer, ClientID: idpA.clientID,
		ClientSecret: "s1", RedirectURL: "http://127.0.0.1:8080/cb",
		RegistrationMode: oidc.RegistrationAuto, Enabled: true,
		GroupRoleMap: map[string]string{"g1": "role-g1"},
	})); err != nil {
		t.Fatal(err)
	}
	acc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Username: "u1", Email: "u1@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}

	// P1-1: Tickets missing ProviderGeneration, IssuerURL, or ClientID MUST be rejected!
	incompleteTickets := []struct {
		name string
		t    oidc.LinkTicket
	}{
		{"zero-gen", oidc.LinkTicket{TenantID: "t1", ProviderID: "corp", ProviderGeneration: 0, IssuerURL: idpA.issuer, ClientID: idpA.clientID, Subject: "s", Email: "u1@example.com", EmailVerified: true, ExpiresAt: fk.Now().Add(time.Hour)}},
		{"empty-issuer", oidc.LinkTicket{TenantID: "t1", ProviderID: "corp", ProviderGeneration: 1, IssuerURL: "", ClientID: idpA.clientID, Subject: "s", Email: "u1@example.com", EmailVerified: true, ExpiresAt: fk.Now().Add(time.Hour)}},
		{"empty-client", oidc.LinkTicket{TenantID: "t1", ProviderID: "corp", ProviderGeneration: 1, IssuerURL: idpA.issuer, ClientID: "", Subject: "s", Email: "u1@example.com", EmailVerified: true, ExpiresAt: fk.Now().Add(time.Hour)}},
	}
	for _, tc := range incompleteTickets {
		tok := "bad_" + tc.name
		_ = stateSt.PutTicket(ctx, tok, tc.t)
		if _, err := svc.CompleteUnboundCreate(ctx, "t1", tok, "new_"+tc.name, "1.1.1.1", "ua"); !errors.Is(err, oidc.ErrTicketInvalid) {
			t.Fatalf("Create with %s ticket = %v, want ErrTicketInvalid", tc.name, err)
		}
		if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
			TenantID: "t1", LinkTicket: tok, AccountID: acc.ID,
		}); !errors.Is(err, oidc.ErrTicketInvalid) {
			t.Fatalf("Bind with %s ticket = %v, want ErrTicketInvalid", tc.name, err)
		}
	}

	// P1-3: Bind gen 1 link -> rotate to gen 2 -> UnbindAccountLink unbinds sole historical gen 1 link & revokes role-g1!
	loginBind := func(idp *localTestIdP, sub string, groups []string) {
		start, err := svc.BeginAuth(ctx, "t1", "corp")
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(start.AuthURL)
		idp.nextNonce = u.Query().Get("nonce")
		idp.nextSub = sub
		idp.nextEmail = "u1@example.com"
		idp.nextGroups = groups
		cb, err := svc.HandleCallback(ctx, "t1", "corp", start.State, "code", "1.1.1.1", "ua")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
			TenantID: "t1", LinkTicket: cb.LinkTicket, AccountID: acc.ID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	loginBind(idpA, "sub-rot", []string{"g1"})
	if _, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "corp", Name: "Corp v2", IssuerURL: idpB.issuer, ClientID: idpB.clientID,
		ClientSecret: "s2", RedirectURL: "http://127.0.0.1:8080/cb",
		RegistrationMode: oidc.RegistrationAuto, Enabled: true,
		GroupRoleMap: map[string]string{"g2": "role-g2"},
	})); err != nil {
		t.Fatal(err)
	}
	// Sole historical gen 1 link MUST be unbindable via UnbindAccountLink!
	if err := svc.UnbindAccountLink(ctx, "t1", acc.ID, "corp", "sub-rot"); err != nil {
		t.Fatalf("UnbindAccountLink historical gen1 = %v", err)
	}
	principal := scope.PrincipalRef{Kind: "user", ID: acc.ID}
	if roles, err := roleStore.PrincipalRoleIDs(ctx, t1, principal); err != nil || len(roles) != 0 {
		t.Fatalf("expected gen1 roles revoked after historical unbind, got %v (err=%v)", roles, err)
	}
	// Non-existent link still returns ErrLinkNotFound.
	if err := svc.UnbindAccountLink(ctx, "t1", acc.ID, "corp", "sub-rot"); !errors.Is(err, oidc.ErrLinkNotFound) {
		t.Fatalf("UnbindAccountLink missing = %v, want ErrLinkNotFound", err)
	}

	// Ambiguous multiple historical generations (gen 2 and gen 3, after rotating to gen 4):
	loginBind(idpB, "sub-multi", []string{"g2"})
	if _, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "corp", Name: "Corp v3", IssuerURL: idpC.issuer, ClientID: idpC.clientID,
		ClientSecret: "s3", RedirectURL: "http://127.0.0.1:8080/cb",
		RegistrationMode: oidc.RegistrationAuto, Enabled: true,
		GroupRoleMap: map[string]string{"g1": "role-g1"},
	})); err != nil {
		t.Fatal(err)
	}
	loginBind(idpC, "sub-multi", []string{"g1"})
	if _, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "corp", Name: "Corp v4", IssuerURL: idpA.issuer, ClientID: idpA.clientID,
		ClientSecret: "s4", RedirectURL: "http://127.0.0.1:8080/cb",
		RegistrationMode: oidc.RegistrationAuto, Enabled: true,
	})); err != nil {
		t.Fatal(err)
	}
	if err := svc.UnbindAccountLink(ctx, "t1", acc.ID, "corp", "sub-multi"); !errors.Is(err, oidc.ErrConflict) {
		t.Fatalf("ambiguous historical UnbindAccountLink = %v, want ErrConflict", err)
	}
	// Validation errors on UnbindAccountLinkForGeneration.
	if err := svc.UnbindAccountLinkForGeneration(ctx, "t1", acc.ID, "corp", 0, "sub-multi"); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("UnbindAccountLinkForGeneration gen=0 = %v, want ErrInvalid", err)
	}
	if err := svc.UnbindAccountLinkForGeneration(ctx, "t1", "other-acc", "corp", 2, "sub-multi"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("UnbindAccountLinkForGeneration wrong account = %v, want ErrDenied", err)
	}
	// Explicit generation unbind removes only gen 2 and its role-g2 while keeping gen 3's role-g1!
	if err := svc.UnbindAccountLinkForGeneration(ctx, "t1", acc.ID, "corp", 2, "sub-multi"); err != nil {
		t.Fatalf("UnbindAccountLinkForGeneration gen2 = %v", err)
	}
	if roles, err := roleStore.PrincipalRoleIDs(ctx, t1, principal); err != nil || len(roles) != 1 || roles[0] != "role-g1" {
		t.Fatalf("after unbinding gen2, expected [role-g1], got %v (err=%v)", roles, err)
	}

	// R2-3: After RotateProviderTrust, when the new IdP binds the SAME external
	// subject ("shared-1001") to Bob (gen 5) while Alice still holds gen 4,
	// Alice's UnbindAccountLink MUST unbind Alice's historical gen 4 link & roles
	// without touching Bob's gen 5 link, while unrelated Charlie MUST still get scope.ErrDenied.
	aliceAcc := acc
	bobAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Username: "bob_r2", Email: "bob_r2@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	charlieAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Username: "charlie_r2", Email: "charlie_r2@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "corp", Name: "Corp v4 roles", IssuerURL: idpA.issuer, ClientID: idpA.clientID,
		ClientSecret: "s4", RedirectURL: "http://127.0.0.1:8080/cb",
		RegistrationMode: oidc.RegistrationAuto, Enabled: true,
		GroupRoleMap: map[string]string{"g1": "role-g1"},
	})); err != nil {
		t.Fatal(err)
	}
	loginBindFor := func(idp *localTestIdP, sub, email string, groups []string, targetAccID string) {
		start, err := svc.BeginAuth(ctx, "t1", "corp")
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(start.AuthURL)
		idp.nextNonce = u.Query().Get("nonce")
		idp.nextSub = sub
		idp.nextEmail = email
		idp.nextGroups = groups
		cb, err := svc.HandleCallback(ctx, "t1", "corp", start.State, "code", "1.1.1.1", "ua")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
			TenantID: "t1", LinkTicket: cb.LinkTicket, AccountID: targetAccID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Alice binds "shared-1001" on gen 4.
	loginBindFor(idpA, "shared-1001", "u1@example.com", []string{"g1"}, aliceAcc.ID)
	// Rotate provider to gen 5 (idpB) and bind "shared-1001" to Bob!
	if _, err := svc.RotateProviderTrust(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "corp", Name: "Corp v5", IssuerURL: idpB.issuer, ClientID: idpB.clientID,
		ClientSecret: "s5", RedirectURL: "http://127.0.0.1:8080/cb",
		RegistrationMode: oidc.RegistrationAuto, Enabled: true,
		GroupRoleMap: map[string]string{"g2": "role-g2"},
	})); err != nil {
		t.Fatal(err)
	}
	loginBindFor(idpB, "shared-1001", "bob_r2@example.com", []string{"g2"}, bobAcc.ID)

	// Unrelated Charlie MUST still receive scope.ErrDenied!
	if err := svc.UnbindAccountLink(ctx, "t1", charlieAcc.ID, "corp", "shared-1001"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unrelated Charlie UnbindAccountLink = %v, want scope.ErrDenied", err)
	}
	// Alice MUST succeed in unbinding her own sole gen 4 historical link!
	if err := svc.UnbindAccountLink(ctx, "t1", aliceAcc.ID, "corp", "shared-1001"); err != nil {
		t.Fatalf("Alice historical UnbindAccountLink with same sub owned by Bob in current gen = %v", err)
	}
	// Bob's gen 5 link and role-g2 MUST remain intact!
	bobLinks, err := svc.ListAccountLinks(ctx, "t1", bobAcc.ID)
	if err != nil || len(bobLinks) != 1 || bobLinks[0].ExternalSubject != "shared-1001" || bobLinks[0].ProviderGeneration != 5 {
		t.Fatalf("Bob gen5 link affected: (%+v, %v)", bobLinks, err)
	}
	bobRoles, err := roleStore.PrincipalRoleIDs(ctx, t1, scope.PrincipalRef{Kind: "user", ID: bobAcc.ID})
	if err != nil || len(bobRoles) != 1 || bobRoles[0] != "role-g2" {
		t.Fatalf("Bob role-g2 affected: (%v, %v)", bobRoles, err)
	}
}
