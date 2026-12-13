package oidc_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type customStateStore struct {
	states  map[string]oidc.AuthState
	tickets map[string]oidc.LinkTicket
	putErr  error
	takeErr error
	peekErr error
}

func newCustomStateStore() *customStateStore {
	return &customStateStore{
		states:  map[string]oidc.AuthState{},
		tickets: map[string]oidc.LinkTicket{},
	}
}

func (c *customStateStore) PutState(_ context.Context, state string, val oidc.AuthState) error {
	if c.putErr != nil {
		return c.putErr
	}
	c.states[state] = val
	return nil
}

func (c *customStateStore) TakeState(_ context.Context, state string) (oidc.AuthState, bool, error) {
	if c.takeErr != nil {
		return oidc.AuthState{}, false, c.takeErr
	}
	v, ok := c.states[state]
	delete(c.states, state)
	return v, ok, nil
}

func (c *customStateStore) PutTicket(_ context.Context, ticket string, val oidc.LinkTicket) error {
	if c.putErr != nil {
		return c.putErr
	}
	c.tickets[ticket] = val
	return nil
}

func (c *customStateStore) PeekTicket(_ context.Context, ticket string) (oidc.LinkTicket, bool, error) {
	if c.peekErr != nil {
		return oidc.LinkTicket{}, false, c.peekErr
	}
	v, ok := c.tickets[ticket]
	return v, ok, nil
}

func (c *customStateStore) TakeTicket(_ context.Context, ticket string) (oidc.LinkTicket, bool, error) {
	if c.takeErr != nil {
		return oidc.LinkTicket{}, false, c.takeErr
	}
	v, ok := c.tickets[ticket]
	delete(c.tickets, ticket)
	return v, ok, nil
}

func TestOIDCAllowPrivateNetworksBlocksMetadataAndLoopback(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "priv.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	runner, _ := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dbport.EngineSQLite),
		"oidc":     oidc.MigrationsFor(dbport.EngineSQLite),
	}), 4910002, 5000000)
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatal(err)
	}

	idStore, _ := iddb.NewStore(res.Pool(), res.Dialect())
	oidcStore, _ := oidc.NewDBStore(res.Pool(), res.Dialect())
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)
	idSvc, _ := modid.NewService(modid.Config{
		Store: idStore, KeyRing: krMgr, Issuer: "https://id.test", Audience: "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})

	svc, err := oidc.NewService(oidc.Config{
		Store:                oidcStore,
		Identity:             idSvc,
		Encryptor:            enc,
		AllowPrivateNetworks: true, // RFC1918 + ULA + CGNAT HTTPS allowed; metadata & loopback still blocked!
		Clock:                clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	// RFC1918, ULA, CGNAT HTTPS MUST be accepted.
	for i, iss := range []string{
		"https://10.20.30.40/realms/corp",
		"https://172.16.0.10/oidc",
		"https://192.168.1.50/oidc",
		"https://100.64.1.5/oidc",
		"https://[fc00::1]/oidc",
	} {
		if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
			TenantID: "t1", ID: "priv-" + string(rune('a'+i)), Name: "Priv",
			IssuerURL: iss, ClientID: "c", ClientSecret: "s",
			RedirectURL: "https://10.20.30.41/cb", Enabled: true,
		})); err != nil {
			t.Fatalf("expected private HTTPS %s allowed, got %v", iss, err)
		}
	}

	// Link-local metadata (169.254.169.254, fe80::1), loopback (127.0.0.1, localhost),
	// multicast, unspecified, and plaintext HTTP on private IP MUST ALL remain blocked!
	for _, blocked := range []string{
		"https://169.254.169.254/latest",
		"https://[fe80::1]/oidc",
		"https://127.0.0.1/oidc",
		"https://localhost/oidc",
		"https://224.0.0.1/oidc",
		"https://0.0.0.0/oidc",
		"http://10.20.30.40/oidc",
	} {
		if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
			TenantID: "t1", ID: "bad", Name: "Bad",
			IssuerURL: blocked, ClientID: "c", ClientSecret: "s",
			RedirectURL: "https://10.20.30.41/cb", Enabled: true,
		})); !errors.Is(err, oidc.ErrInvalid) {
			t.Fatalf("URL %s MUST be blocked under AllowPrivateNetworks, got %v", blocked, err)
		}
	}

	// Invalid CAPEM and invalid RegistrationMode rejected on UpsertProvider.
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "badca", Name: "BadCA",
		IssuerURL: "https://10.20.30.40/oidc", ClientID: "c", ClientSecret: "s",
		RedirectURL: "https://10.20.30.41/cb", CAPEM: "not-a-pem", Enabled: true,
	})); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("invalid ca_pem = %v, want ErrInvalid", err)
	}
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "badreg", Name: "BadReg",
		IssuerURL: "https://10.20.30.40/oidc", ClientID: "c", ClientSecret: "s",
		RedirectURL: "https://10.20.30.41/cb", RegistrationMode: "open", Enabled: true,
	})); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("invalid registration_mode = %v, want ErrInvalid", err)
	}
}

func generateTestSelfSignedCA(t *testing.T) string {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "pangolin-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestOIDCSelfSignedCAPEMAndPerProviderClientFactory(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	caPEM := generateTestSelfSignedCA(t)
	_ = rsa.GenerateKey
	_ = sha256.Sum256
	_ = base64.RawURLEncoding
	_ = json.Marshal

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ca.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	runner, _ := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dbport.EngineSQLite),
		"oidc":     oidc.MigrationsFor(dbport.EngineSQLite),
	}), 4910002, 5000000)
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatal(err)
	}
	idStore, _ := iddb.NewStore(res.Pool(), res.Dialect())
	oidcStore, _ := oidc.NewDBStore(res.Pool(), res.Dialect())
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)
	idSvc, _ := modid.NewService(modid.Config{
		Store: idStore, KeyRing: krMgr, Issuer: "https://id.test", Audience: "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})

	env := newMockOIDCEnv(t, "https://10.20.30.40", &now)
	var seenCAPEM string
	factoryErr := errors.New("factory boom")

	svc, err := oidc.NewService(oidc.Config{
		Store:                oidcStore,
		Identity:             idSvc,
		Encryptor:            enc,
		AllowPrivateNetworks: true,
		HTTPClientForProvider: func(_ context.Context, p oidc.ProviderConfig) (*http.Client, error) {
			switch p.ID {
			case "with-ca":
				seenCAPEM = p.CAPEM
				return env.client, nil
			case "nil-client":
				return nil, nil
			default:
				return nil, factoryErr
			}
		},
		Clock: clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. UpsertProvider persists CAPEM, InsecureSkipVerify, AllowedGroups, RegistrationMode across DB round-trip.
	saved, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "with-ca", Name: "WithCA",
		IssuerURL: "https://10.20.30.40", ClientID: "client-1", ClientSecret: "sec",
		RedirectURL: "https://10.20.30.41/cb", CAPEM: caPEM,
		InsecureSkipVerify: true, AllowedGroups: []string{"eng", " eng ", ""},
		RegistrationMode: oidc.RegistrationAuto, Enabled: true,
	}))
	if err != nil || saved.CAPEM != strings.TrimSpace(caPEM) || !saved.InsecureSkipVerify || !slices.Equal(saved.AllowedGroups, []string{"eng"}) {
		t.Fatalf("UpsertProvider(with-ca) = (%+v, %v)", saved, err)
	}
	loaded, err := oidcStore.GetProvider(ctx, "t1", "with-ca")
	if err != nil || loaded.CAPEM != strings.TrimSpace(caPEM) || !loaded.InsecureSkipVerify || !slices.Equal(loaded.AllowedGroups, []string{"eng"}) || loaded.RegistrationMode != oidc.RegistrationAuto {
		t.Fatalf("GetProvider round-trip = (%+v, %v)", loaded, err)
	}

	// 2. BeginAuth + HandleCallback invoke HTTPClientForProvider with persisted CAPEM.
	env.sub = "sub-ca-1"
	env.email = "ca@example.com"
	env.groups = []string{"eng"}
	start := env.beginAndCapture(t, svc, "t1", "with-ca")
	if seenCAPEM != strings.TrimSpace(caPEM) {
		t.Fatalf("HTTPClientForProvider did not receive persisted CAPEM")
	}
	cb, err := svc.HandleCallback(ctx, "t1", "with-ca", start.State, "code-ca", "10.0.0.1", "ua")
	if err != nil || cb.Status != oidc.CallbackUnbound {
		t.Fatalf("HandleCallback(with-ca) = (%+v, %v)", cb, err)
	}

	// 3. HTTPClientForProvider nil client & error guards on BeginAuth and HandleCallback.
	for _, id := range []string{"nil-client", "err-client"} {
		if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
			TenantID: "t1", ID: id, Name: id,
			IssuerURL: "https://10.20.30.40", ClientID: "client-1", ClientSecret: "sec",
			RedirectURL: "https://10.20.30.41/cb", Enabled: true,
		})); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.BeginAuth(ctx, "t1", "nil-client"); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("BeginAuth nil client = %v, want ErrInvalid", err)
	}
	if _, err := svc.BeginAuth(ctx, "t1", "err-client"); !errors.Is(err, factoryErr) {
		t.Fatalf("BeginAuth factory err = %v, want factoryErr", err)
	}

	// 4. Without HTTPClientForProvider, corrupt CAPEM stored directly in DB fails closed in BeginAuth.
	directSvc, err := oidc.NewService(oidc.Config{
		Store: oidcStore, Identity: idSvc, Encryptor: enc, AllowPrivateNetworks: true,
		Clock: clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	corrupt := loaded
	corrupt.ID = "corrupt-ca"
	corrupt.CAPEM = "corrupted-pem"
	if err := oidcStore.UpsertProvider(ctx, corrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := directSvc.BeginAuth(ctx, "t1", "corrupt-ca"); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("BeginAuth corrupt stored CAPEM = %v, want ErrInvalid", err)
	}
}

func TestOIDCGroupsRegistrationModesBindForAccountPeekLinksAndStateStore(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ent.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	runner, _ := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dbport.EngineSQLite),
		"oidc":     oidc.MigrationsFor(dbport.EngineSQLite),
	}), 4910002, 5000000)
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatal(err)
	}
	idStore, _ := iddb.NewStore(res.Pool(), res.Dialect())
	oidcStore, _ := oidc.NewDBStore(res.Pool(), res.Dialect())
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)
	idSvc, _ := modid.NewService(modid.Config{
		Store: idStore, KeyRing: krMgr, Issuer: "https://id.test", Audience: "api",
		AllowOptionalEmail: true,
		RequireApproval:    true,
		PasswordParams:     modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:              clock.Func(func() time.Time { return now }),
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	})

	customSt := newCustomStateStore()
	env := newMockOIDCEnv(t, "https://idp.test", &now)
	svc, err := oidc.NewService(oidc.Config{
		Store:      oidcStore,
		Identity:   idSvc,
		Encryptor:  enc,
		StateStore: customSt,
		HTTPClient: env.client,
		Clock:      clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Provider with AllowedGroups + RegistrationMode = "disabled".
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "p-disabled", Name: "DisabledReg",
		IssuerURL: "https://idp.test", ClientID: "client-1", ClientSecret: "sec",
		RedirectURL: "https://app.test/cb", AllowedGroups: []string{"eng", "ops"},
		RegistrationMode: oidc.RegistrationDisabled, Enabled: true,
	})); err != nil {
		t.Fatal(err)
	}
	// Provider with RegistrationMode = "auto" (overrides RequireApproval=true).
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "p-auto", Name: "AutoReg",
		IssuerURL: "https://idp.test", ClientID: "client-1", ClientSecret: "sec",
		RedirectURL: "https://app.test/cb", RegistrationMode: oidc.RegistrationAuto, Enabled: true,
	})); err != nil {
		t.Fatal(err)
	}
	// Provider with RegistrationMode = "approval".
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "p-approval", Name: "ApprovalReg",
		IssuerURL: "https://idp.test", ClientID: "client-1", ClientSecret: "sec",
		RedirectURL: "https://app.test/cb", RegistrationMode: oidc.RegistrationApproval, Enabled: true,
	})); err != nil {
		t.Fatal(err)
	}

	// 1. Disallowed group blocked with ErrGroupNotAllowed.
	env.sub = "sub-1"
	env.email = "u1@example.com"
	env.groups = []string{"sales"}
	st := env.beginAndCapture(t, svc, "t1", "p-disabled")
	if _, err := svc.HandleCallback(ctx, "t1", "p-disabled", st.State, "c1", "", ""); !errors.Is(err, oidc.ErrGroupNotAllowed) {
		t.Fatalf("disallowed group = %v, want ErrGroupNotAllowed", err)
	}

	// 2. Allowed group -> unbound -> PeekLinkTicket (non-consuming!) -> CompleteUnboundCreate rejected with ErrRegistrationDisabled.
	env.groups = []string{"eng"}
	st2 := env.beginAndCapture(t, svc, "t1", "p-disabled")
	cb2, err := svc.HandleCallback(ctx, "t1", "p-disabled", st2.State, "c2", "", "")
	if err != nil || cb2.Status != oidc.CallbackUnbound {
		t.Fatalf("HandleCallback allowed = (%+v, %v)", cb2, err)
	}
	info, err := svc.PeekLinkTicket(ctx, "t1", cb2.LinkTicket)
	if err != nil || info.ProviderID != "p-disabled" || info.Email != "u1@example.com" || !slices.Equal(info.Groups, []string{"eng"}) {
		t.Fatalf("PeekLinkTicket = (%+v, %v)", info, err)
	}
	if _, err := svc.PeekLinkTicket(ctx, "other-tenant", cb2.LinkTicket); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("PeekLinkTicket wrong tenant = %v, want ErrTicketInvalid", err)
	}
	if _, err := svc.PeekLinkTicket(nil, "t1", cb2.LinkTicket); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("PeekLinkTicket nil ctx = %v", err)
	}
	if _, err := svc.CompleteUnboundCreate(ctx, "t1", cb2.LinkTicket, "u1", "", ""); !errors.Is(err, oidc.ErrRegistrationDisabled) {
		t.Fatalf("CompleteUnboundCreate disabled = %v, want ErrRegistrationDisabled", err)
	}
	// Pre-validation must NOT burn LinkTicket when registration is disabled, so caller can still bind!
	if _, err := svc.PeekLinkTicket(ctx, "t1", cb2.LinkTicket); err != nil {
		t.Fatalf("LinkTicket should remain unconsumed after ErrRegistrationDisabled: %v", err)
	}

	// 3. CompleteUnboundBindForAccount with SkipEmailMatch=true binds an email-less local account without prior HTTP session.
	localNoEmail, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Username: "local_only", Password: "Password123!", InitialState: modid.StateActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	st3 := env.beginAndCapture(t, svc, "t1", "p-disabled")
	cb3, err := svc.HandleCallback(ctx, "t1", "p-disabled", st3.State, "c3", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// First verify SkipEmailMatch=false fails when local account has empty email.
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
		TenantID: "t1", LinkTicket: cb3.LinkTicket, AccountID: localNoEmail.ID, SkipEmailMatch: false,
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("BindForAccount strict email mismatch = %v, want ErrDenied", err)
	}
	// Now issue a fresh ticket and bind with SkipEmailMatch=true.
	st4 := env.beginAndCapture(t, svc, "t1", "p-disabled")
	cb4, err := svc.HandleCallback(ctx, "t1", "p-disabled", st4.State, "c4", "", "")
	if err != nil {
		t.Fatal(err)
	}
	toks, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{
		TenantID: "t1", LinkTicket: cb4.LinkTicket, AccountID: localNoEmail.ID, SkipEmailMatch: true,
	})
	if err != nil || toks.AccessToken == "" || toks.Account.ID != localNoEmail.ID {
		t.Fatalf("CompleteUnboundBindForAccount = (%+v, %v)", toks, err)
	}
	// ListAccountLinks & UnbindAccountLink (including wrong-owner denial and validation errors).
	links, err := svc.ListAccountLinks(ctx, "t1", localNoEmail.ID)
	if err != nil || len(links) != 1 || links[0].ExternalSubject != "sub-1" {
		t.Fatalf("ListAccountLinks = (%+v, %v)", links, err)
	}
	if _, err := svc.ListAccountLinks(ctx, "", localNoEmail.ID); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("ListAccountLinks empty tenant = %v", err)
	}
	if err := svc.UnbindAccountLink(ctx, "t1", "other-user", "p-disabled", "sub-1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("UnbindAccountLink wrong owner = %v, want ErrDenied", err)
	}
	if err := svc.UnbindAccountLink(ctx, "t1", localNoEmail.ID, "", "sub-1"); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("UnbindAccountLink empty provider = %v", err)
	}
	if err := svc.UnbindAccountLink(ctx, "t1", localNoEmail.ID, "p-disabled", "sub-1"); err != nil {
		t.Fatalf("UnbindAccountLink valid = %v", err)
	}
	if linksAfter, err := svc.ListAccountLinks(ctx, "t1", localNoEmail.ID); err != nil || len(linksAfter) != 0 {
		t.Fatalf("ListAccountLinks after unbind = (%+v, %v)", linksAfter, err)
	}

	// 4. RegistrationMode = "auto" creates StateActive even though RequireApproval=true.
	env.sub = "sub-auto"
	env.email = "auto@example.com"
	stAuto := env.beginAndCapture(t, svc, "t1", "p-auto")
	cbAuto, err := svc.HandleCallback(ctx, "t1", "p-auto", stAuto.State, "ca", "", "")
	if err != nil {
		t.Fatal(err)
	}
	autoRes, err := svc.CompleteUnboundCreate(ctx, "t1", cbAuto.LinkTicket, "auto_user", "", "")
	if err != nil || autoRes.Status != oidc.CreateAuthenticated || autoRes.Account.State != modid.StateActive || autoRes.Tokens == nil || autoRes.Tokens.AccessToken == "" {
		t.Fatalf("CompleteUnboundCreate(auto) = (%+v, %v)", autoRes, err)
	}
	autoAcc := autoRes.Account

	// 5. RegistrationMode = "approval" creates StatePending and persists link with nil error (UOW-safe).
	env.sub = "sub-appr"
	env.email = "appr@example.com"
	stAppr := env.beginAndCapture(t, svc, "t1", "p-approval")
	cbAppr, err := svc.HandleCallback(ctx, "t1", "p-approval", stAppr.State, "cp", "", "")
	if err != nil {
		t.Fatal(err)
	}
	apprRes, err := svc.CompleteUnboundCreate(ctx, "t1", cbAppr.LinkTicket, "appr_user", "", "")
	if err != nil || apprRes.Status != oidc.CreatePendingApproval || apprRes.Tokens != nil || apprRes.Account.State != modid.StatePending {
		t.Fatalf("CompleteUnboundCreate(approval) = (%+v, %v)", apprRes, err)
	}

	// 6. StateStore error propagation (Put/Take/Peek errors) + BindForAccount validation/impersonation errors.
	if _, err := svc.CompleteUnboundBindForAccount(nil, oidc.BindRequest{}); !errors.Is(err, oidc.ErrInvalid) {
		t.Fatalf("BindForAccount nil ctx = %v", err)
	}
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{TenantID: "t1", AccountID: localNoEmail.ID}); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("BindForAccount empty ticket = %v", err)
	}
	impTok, err := idSvc.Impersonate(bindUserScope(t, "t1", autoAcc.ID), allowAll{}, localNoEmail.ID, "support")
	if err != nil {
		t.Fatal(err)
	}
	pipe, _ := secid.NewPipeline(idSvc.AccessTokenVerifier())
	impAuth, _ := pipe.Authenticate(ctx, impTok)
	if _, err := svc.CompleteUnboundBindForAccount(impAuth, oidc.BindRequest{
		TenantID: "t1", LinkTicket: "any", AccountID: localNoEmail.ID, SkipEmailMatch: true,
	}); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("BindForAccount impersonated = %v, want ErrImpersonationDenied", err)
	}

	boom := errors.New("redis down")
	customSt.peekErr = boom
	if _, err := svc.PeekLinkTicket(ctx, "t1", "any"); !errors.Is(err, boom) {
		t.Fatalf("PeekLinkTicket err = %v", err)
	}
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{TenantID: "t1", LinkTicket: "t", AccountID: localNoEmail.ID}); !errors.Is(err, boom) {
		t.Fatalf("BindForAccount PeekTicket err = %v", err)
	}
	customSt.peekErr = nil
	_ = customSt.PutTicket(ctx, "t", oidc.LinkTicket{
		TenantID: "t1", ProviderID: "p-auto", ProviderGeneration: 1,
		ProviderIncarnation: incarnationOf(t, svc, "t1", "p-auto"),
		IssuerURL:           "https://idp.test", ClientID: "client-1",
		Subject: "s-err", Groups: []string{"eng"}, ExpiresAt: now.Add(time.Hour),
	})
	customSt.takeErr = boom
	if _, err := svc.HandleCallback(ctx, "t1", "p-auto", "s", "c", "", ""); !errors.Is(err, boom) {
		t.Fatalf("HandleCallback TakeState err = %v", err)
	}
	if _, err := svc.CompleteUnboundBindForAccount(ctx, oidc.BindRequest{TenantID: "t1", LinkTicket: "t", AccountID: localNoEmail.ID}); !errors.Is(err, boom) {
		t.Fatalf("BindForAccount TakeTicket err = %v", err)
	}
	customSt.takeErr = nil
	customSt.putErr = boom
	if _, err := svc.BeginAuth(ctx, "t1", "p-auto"); !errors.Is(err, boom) {
		t.Fatalf("BeginAuth PutState err = %v", err)
	}
	_ = strings.TrimSpace
}

func TestOIDCDefaultStateStorePeekAndDBStoreUOWReads(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "uow_peek.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	runner, _ := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dbport.EngineSQLite),
		"oidc":     oidc.MigrationsFor(dbport.EngineSQLite),
	}), 4910002, 5000000)
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatal(err)
	}
	idStore, _ := iddb.NewStore(res.Pool(), res.Dialect())
	oidcStore, _ := oidc.NewDBStore(res.Pool(), res.Dialect())
	krStore, _ := keyring.NewMemoryStore()
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)
	idSvc, _ := modid.NewService(modid.Config{
		Store: idStore, KeyRing: krMgr, Issuer: "https://id.test", Audience: "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	env := newMockOIDCEnv(t, "https://idp.peek.test", &now)
	svc, err := oidc.NewService(oidc.Config{
		Store:      oidcStore,
		Identity:   idSvc,
		Encryptor:  enc,
		HTTPClient: env.client,
		Clock:      clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertProvider(ctx, echoSnapshot(t, svc, oidc.ProviderConfig{
		TenantID: "t1", ID: "idp-mem", Name: "Mem",
		IssuerURL: "https://idp.peek.test", ClientID: "client-1", ClientSecret: "sec",
		RedirectURL: "https://app.test/cb", Enabled: true,
	})); err != nil {
		t.Fatal(err)
	}

	// Default memoryStateStore.PeekTicket: valid, wrong tenant, expired, missing.
	env.sub = "sub-mem-1"
	env.email = "mem@example.com"
	st := env.beginAndCapture(t, svc, "t1", "idp-mem")
	cb, err := svc.HandleCallback(ctx, "t1", "idp-mem", st.State, "code-mem", "", "")
	if err != nil || cb.Status != oidc.CallbackUnbound {
		t.Fatalf("HandleCallback = (%+v, %v)", cb, err)
	}
	info, err := svc.PeekLinkTicket(ctx, "t1", cb.LinkTicket)
	if err != nil || info.Email != "mem@example.com" || info.ProviderID != "idp-mem" {
		t.Fatalf("PeekLinkTicket default store = (%+v, %v)", info, err)
	}
	if _, err := svc.PeekLinkTicket(ctx, "t2", cb.LinkTicket); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("PeekLinkTicket wrong tenant = %v, want ErrTicketInvalid", err)
	}
	if _, err := svc.PeekLinkTicket(ctx, "t1", "missing-ticket"); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("PeekLinkTicket missing = %v, want ErrTicketInvalid", err)
	}
	now = now.Add(time.Hour)
	if _, err := svc.PeekLinkTicket(ctx, "t1", cb.LinkTicket); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("PeekLinkTicket expired = %v, want ErrTicketInvalid", err)
	}

	// DBStore UOW read/write/delete & canceled context paths on MaxOpen:1.
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Username: "uow_oidc", Email: "uow@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	uowCtx := bindUserScope(t, "t1", acc.ID)
	if err := mgr.Within(uowCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		if _, err := oidcStore.GetProvider(txCtx, "t1", "idp-mem"); err != nil {
			return err
		}
		if list, err := oidcStore.ListProviders(txCtx, "t1"); err != nil || len(list) != 1 {
			t.Fatalf("ListProviders in UOW = (%d, %v)", len(list), err)
		}
		if err := oidcStore.CreateLink(txCtx, oidc.ExternalLink{
			TenantID: "t1", ProviderID: "idp-mem", ExternalSubject: "s-uow", AccountID: acc.ID, LinkedAt: now,
		}); err != nil {
			return err
		}
		gotLink, err := oidcStore.GetLink(txCtx, "t1", "idp-mem", 1, "s-uow")
		if err != nil {
			return err
		}
		if err := oidcStore.UpdateLinkSyncedRoles(txCtx, gotLink, []string{"r1"}); err != nil {
			return err
		}
		if err := oidcStore.VerifyLink(txCtx, gotLink); err != nil {
			return err
		}
		if links, err := oidcStore.ListAccountLinks(txCtx, "t1", acc.ID); err != nil || len(links) != 1 {
			t.Fatalf("ListAccountLinks in UOW = (%d, %v)", len(links), err)
		}
		if err := oidcStore.DeleteLink(txCtx, gotLink); err != nil {
			return err
		}
		if err := oidcStore.DeleteProvider(txCtx, "t1", "idp-mem"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("OIDC DBStore UOW commit failed: %v", err)
	}
	_ = mgr.Within(uowCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
		subC, cancel := context.WithCancel(txCtx)
		cancel()
		if _, err := oidcStore.GetProvider(subC, "t1", "idp-mem"); err == nil {
			t.Fatal("GetProvider canceled in UOW must fail")
		}
		return nil
	})

	cCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := oidcStore.UpsertProvider(cCtx, oidc.ProviderConfig{TenantID: "t1", ID: "c"}); err == nil {
		t.Fatal("UpsertProvider canceled must fail")
	}
	if _, err := oidcStore.GetProvider(cCtx, "t1", "c"); err == nil {
		t.Fatal("GetProvider canceled must fail")
	}
	if _, err := oidcStore.ListProviders(cCtx, "t1"); err == nil {
		t.Fatal("ListProviders canceled must fail")
	}
	if err := oidcStore.DeleteProvider(cCtx, "t1", "c"); err == nil {
		t.Fatal("DeleteProvider canceled must fail")
	}
	if _, err := oidcStore.GetLink(cCtx, "t1", "c", 1, "s"); err == nil {
		t.Fatal("GetLink canceled must fail")
	}
	if err := oidcStore.CreateLink(cCtx, oidc.ExternalLink{TenantID: "t1", ProviderID: "c", ExternalSubject: "s", AccountID: acc.ID}); err == nil {
		t.Fatal("CreateLink canceled must fail")
	}
	if err := oidcStore.UpdateLinkSyncedRoles(cCtx, oidc.ExternalLink{LinkID: "l1", TenantID: "t1", ProviderID: "c", ProviderGeneration: 1, ExternalSubject: "s", AccountID: acc.ID}, nil); err == nil {
		t.Fatal("UpdateLinkSyncedRoles canceled must fail")
	}
	if err := oidcStore.VerifyLink(cCtx, oidc.ExternalLink{LinkID: "l1", TenantID: "t1", ProviderID: "c", ProviderGeneration: 1, ExternalSubject: "s", AccountID: acc.ID}); err == nil {
		t.Fatal("VerifyLink canceled must fail")
	}
	if _, err := oidcStore.ListAccountLinks(cCtx, "t1", acc.ID); err == nil {
		t.Fatal("ListAccountLinks canceled must fail")
	}
	if err := oidcStore.DeleteLink(cCtx, oidc.ExternalLink{LinkID: "l1", TenantID: "t1", ProviderID: "c", ProviderGeneration: 1, ExternalSubject: "s", AccountID: acc.ID}); err == nil {
		t.Fatal("DeleteLink canceled must fail")
	}
}
