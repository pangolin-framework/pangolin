package oidc_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	akdb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	pkdb "github.com/pangolin-framework/pangolin/modules/pubkeyauth/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	setdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	krdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	poldb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type captureSettingsPublisher struct {
	changes []settings.Change
}

func (p *captureSettingsPublisher) Publish(_ context.Context, ch settings.Change) error {
	p.changes = append(p.changes, ch)
	return nil
}

func TestOIDCUnboundCreateRequireApprovalPersistsLinkAndAllowsLoginAfterApprove(t *testing.T) {
	ctx := context.Background()
	oidcSvc, idSvc, dbStore, _, roleStore, env, _ := setupOIDCStack(t, true, 0, 0, false)

	_, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "idp-approve",
		Name:         "Approval IdP",
		IssuerURL:    "https://idp.test",
		ClientID:     "client-1",
		ClientSecret: "csecret",
		RedirectURL:  "https://app.test/cb",
		GroupClaim:   "groups",
		GroupRoleMap: map[string]string{
			"eng": "role-eng",
		},
		Enabled: true,
	}))
	if err != nil {
		t.Fatalf("UpsertProvider: %v", err)
	}

	env.sub = "ext-pending-1"
	env.email = "pending-user@example.com"
	env.name = "Pending User"
	env.groups = []string{"eng"}

	st1 := env.beginAndCapture(t, oidcSvc, "t1", "idp-approve")
	cb1, err := oidcSvc.HandleCallback(ctx, "t1", "idp-approve", st1.State, "code-1", "127.0.0.1", "ua")
	if err != nil || cb1.Status != oidc.CallbackUnbound || cb1.LinkTicket == "" {
		t.Fatalf("HandleCallback(unbound) = (%+v, %v)", cb1, err)
	}

	created, err := oidcSvc.CompleteUnboundCreate(ctx, "t1", cb1.LinkTicket, "pending_oidc", "127.0.0.1", "ua")
	if err != nil {
		t.Fatalf("CompleteUnboundCreate err = %v, want nil (CreatePendingApproval)", err)
	}
	pendingAcc := created.Account
	if created.Status != oidc.CreatePendingApproval || created.Tokens != nil || pendingAcc.State != modid.StatePending {
		t.Fatalf("expected CreatePendingApproval, nil tokens, StatePending; got %+v", created)
	}

	// ExternalLink MUST be persisted so admins can inspect pending OIDC links.
	links, err := dbStore.ListAccountLinks(ctx, "t1", pendingAcc.ID)
	if err != nil || len(links) != 1 || links[0].ExternalSubject != "ext-pending-1" || links[0].ProviderID != "idp-approve" {
		t.Fatalf("ListAccountLinks = (%+v, %v), want 1 persisted link", links, err)
	}
	t1Ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	if roles, _ := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: pendingAcc.ID}); len(roles) != 0 {
		t.Fatalf("roles before approval = %v, want empty", roles)
	}

	// Admin approves the pending account.
	adminAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1",
		Email:    "admin@example.com",
		Username: "admin",
		Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := bindUserScope(t, "t1", adminAcc.ID)
	approved, err := idSvc.ApproveAccount(adminCtx, allowAll{}, pendingAcc.ID)
	if err != nil || approved.State != modid.StateActive {
		t.Fatalf("ApproveAccount = (%+v, %v)", approved, err)
	}

	// Subsequent OIDC callback MUST hit the persisted link, sync group roles, and authenticate.
	st2 := env.beginAndCapture(t, oidcSvc, "t1", "idp-approve")
	cb2, err := oidcSvc.HandleCallback(ctx, "t1", "idp-approve", st2.State, "code-2", "127.0.0.1", "ua")
	if err != nil || cb2.Status != oidc.CallbackAuthenticated || cb2.Tokens == nil || cb2.Tokens.AccessToken == "" {
		t.Fatalf("HandleCallback(post-approve) = (%+v, %v)", cb2, err)
	}
	if cb2.Tokens.Account.ID != pendingAcc.ID {
		t.Fatalf("authenticated account = %s, want %s", cb2.Tokens.Account.ID, pendingAcc.ID)
	}
	rolesAfter, err := roleStore.PrincipalRoleIDs(ctx, t1Ref, scope.PrincipalRef{Kind: "user", ID: pendingAcc.ID})
	if err != nil || !slices.Equal(rolesAfter, []string{"role-eng"}) {
		t.Fatalf("roles after approval login = (%v, %v), want [role-eng]", rolesAfter, err)
	}
}

func TestSQLiteMaxOpenOneMultiStoreUOWCommitAndRollback(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "single_conn_uow.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"keyring":    krdb.MigrationsFor(dialect.Engine),
		"policy":     poldb.MigrationsFor(dialect.Engine),
		"settings":   setdb.MigrationsFor(dialect.Engine),
		"identity":   iddb.MigrationsFor(dialect.Engine),
		"oidc":       oidc.MigrationsFor(dialect.Engine),
		"apikey":     akdb.MigrationsFor(dialect.Engine),
		"pubkeyauth": pkdb.MigrationsFor(dialect.Engine),
	}), 4900001, 6000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "keyring", Directory: "keyring"},
		{Module: "policy", Directory: "policy"},
		{Module: "settings", Directory: "settings"},
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
		{Module: "apikey", Directory: "apikey"},
		{Module: "pubkeyauth", Directory: "pubkeyauth"},
	}); err != nil {
		t.Fatal(err)
	}

	krStore, err := krdb.NewStore(res.Pool(), dialect, nil)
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

	polStore, _ := poldb.NewStore(res.Pool(), dialect)
	pub := &captureSettingsPublisher{}
	setStore, _ := setdb.NewStore(res.Pool(), dialect, pub)
	idStore, _ := iddb.NewStore(res.Pool(), dialect)
	oidcStore, _ := oidc.NewDBStore(res.Pool(), dialect)
	akStore, _ := akdb.NewStore(res.Pool(), dialect)
	pkStore, _ := pkdb.NewStore(res.Pool(), dialect)

	akDefs, err := apikey.SettingDefinitions(apikey.WithDefaultPrefix("uow_"))
	if err != nil {
		t.Fatal(err)
	}
	memCache, err := cache.NewMemory("test", "v1", 100)
	if err != nil {
		t.Fatal(err)
	}
	setSvc, err := settings.New(setStore, memCache, nil, time.Minute, akDefs...)
	if err != nil {
		t.Fatal(err)
	}

	idSvc, err := modid.NewService(modid.Config{
		Store:          idStore,
		KeyRing:        krMgr,
		Encryptor:      enc,
		Issuer:         "https://pangolin.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	oidcSvc, err := oidc.NewService(oidc.Config{
		Store:     oidcStore,
		Identity:  idSvc,
		Encryptor: enc,
		RoleStore: polStore,
		Clock:     clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	akSvc, err := apikey.NewService(apikey.Config{
		Store:       akStore,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Settings:    setSvc,
		Clock:       clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	pkSvc, err := pubkeyauth.NewService(pubkeyauth.Config{
		Store:    pkStore,
		Accounts: idSvc,
		Clock:    clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Pre-create one role and one OIDC provider outside UOW for foreign key references.
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	if _, err := polStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "role-member", Name: "Member"}); err != nil {
		t.Fatal(err)
	}
	if _, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
		TenantID:     "t1",
		ID:           "idp1",
		Name:         "Corp IdP",
		IssuerURL:    "https://idp.example.com",
		ClientID:     "client-1",
		ClientSecret: "sec",
		RedirectURL:  "https://app.example.com/cb",
		Enabled:      true,
	})); err != nil {
		t.Fatal(err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	adminAcc, err := idSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1",
		Email:    "admin@example.com",
		Username: "admin",
		Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := bindUserScope(t, "t1", adminAcc.ID)
	pub1, _, _ := ed25519.GenerateKey(rand.Reader)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)

	// 1. Single ReadWrite UOW across all 7 DB stores under SQLite MaxOpen=1 MUST commit without deadlock.
	var committedAccID, committedKeyID, committedPKID string
	err = mgr.Within(adminCtx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		// Settings write inside UOW (notification deferred until commit).
		if _, err := setStore.Put(uctx, settings.Layer{Ref: t1}, apikey.SettingKeyPrefix, json.RawMessage(`"uow1_"`)); err != nil {
			return err
		}
		// KeyRing read/auto-init inside UOW.
		if _, err := krMgr.Active(uctx, keyring.PurposeJWTSigning); err != nil {
			return err
		}
		acc, err := idSvc.Register(uctx, modid.RegisterRequest{
			TenantID: "t1",
			Email:    "commit@example.com",
			Username: "commituser",
			Password: "Password123!",
		})
		if err != nil {
			return err
		}
		committedAccID = acc.ID
		if err := polStore.AssignRole(uctx, policy.RoleAssignment{
			Scope:     t1,
			Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
			RoleID:    "role-member",
		}); err != nil {
			return err
		}
		if err := oidcStore.CreateLink(uctx, oidc.ExternalLink{
			TenantID:        "t1",
			ProviderID:      "idp1",
			ExternalSubject: "sub-commit",
			AccountID:       acc.ID,
			Email:           acc.Email,
			LinkedAt:        now,
		}); err != nil {
			return err
		}
		issued, err := akSvc.Create(uctx, allowAll{}, apikey.CreateRequest{
			Name:        "commit-key",
			Permissions: []string{"books.read"},
		})
		if err != nil {
			return err
		}
		committedKeyID = issued.Key.ID
		pk, err := pkSvc.ImportKey(uctx, allowAll{}, pubkeyauth.ImportKeyRequest{
			PublicKey: pub1,
			Hostname:  "host-commit",
			Label:     "commit-dev",
		})
		if err != nil {
			return err
		}
		committedPKID = pk.ID
		return nil
	})
	if err != nil {
		t.Fatalf("committed multi-store UOW failed: %v", err)
	}
	if len(pub.changes) != 1 || pub.changes[0].Key != apikey.SettingKeyPrefix {
		t.Fatalf("settings publisher after commit = %+v, want 1 change", pub.changes)
	}
	if _, err := idStore.GetAccount(ctx, "t1", committedAccID); err != nil {
		t.Fatalf("committed account missing: %v", err)
	}
	if roles, err := polStore.PrincipalRoleIDs(ctx, t1, scope.PrincipalRef{Kind: "user", ID: committedAccID}); err != nil || !slices.Equal(roles, []string{"role-member"}) {
		t.Fatalf("committed roles = (%v, %v)", roles, err)
	}
	if _, err := oidcStore.GetLink(ctx, "t1", "idp1", 1, "sub-commit"); err != nil {
		t.Fatalf("committed oidc link missing: %v", err)
	}
	if _, err := akStore.Get(ctx, t1, committedKeyID); err != nil {
		t.Fatalf("committed api key missing: %v", err)
	}
	if _, err := pkStore.GetKey(ctx, committedPKID); err != nil {
		t.Fatalf("committed pubkey missing: %v", err)
	}

	// 2. Sentinel error at the end of UOW MUST roll back ALL stores atomically and NOT publish settings change.
	sentinelErr := errors.New("abort-all-stores")
	var rolledAccID, rolledKeyID, rolledPKID string
	err = mgr.Within(adminCtx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		if _, err := setStore.Put(uctx, settings.Layer{Ref: t1}, apikey.SettingKeyPrefix, json.RawMessage(`"roll_"`)); err != nil {
			return err
		}
		acc, err := idSvc.Register(uctx, modid.RegisterRequest{
			TenantID: "t1",
			Email:    "rollback@example.com",
			Username: "rollbackuser",
			Password: "Password123!",
		})
		if err != nil {
			return err
		}
		rolledAccID = acc.ID
		if err := polStore.AssignRole(uctx, policy.RoleAssignment{
			Scope:     t1,
			Principal: scope.PrincipalRef{Kind: "user", ID: acc.ID},
			RoleID:    "role-member",
		}); err != nil {
			return err
		}
		if err := oidcStore.CreateLink(uctx, oidc.ExternalLink{
			TenantID:        "t1",
			ProviderID:      "idp1",
			ExternalSubject: "sub-rollback",
			AccountID:       acc.ID,
			Email:           acc.Email,
			LinkedAt:        now,
		}); err != nil {
			return err
		}
		issued, err := akSvc.Create(uctx, allowAll{}, apikey.CreateRequest{
			Name:        "rollback-key",
			Permissions: []string{"books.read"},
		})
		if err != nil {
			return err
		}
		rolledKeyID = issued.Key.ID
		pk, err := pkSvc.ImportKey(uctx, allowAll{}, pubkeyauth.ImportKeyRequest{
			PublicKey: pub2,
			Hostname:  "host-rollback",
			Label:     "rollback-dev",
		})
		if err != nil {
			return err
		}
		rolledPKID = pk.ID
		return sentinelErr
	})
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("rollback UOW err = %v, want %v", err, sentinelErr)
	}
	if len(pub.changes) != 1 {
		t.Fatalf("settings publisher must NOT fire on rollback, got %d changes", len(pub.changes))
	}
	if _, err := idStore.GetAccount(ctx, "t1", rolledAccID); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("rolled-back account persisted: %v", err)
	}
	if roles, err := polStore.PrincipalRoleIDs(ctx, t1, scope.PrincipalRef{Kind: "user", ID: rolledAccID}); err != nil || len(roles) != 0 {
		t.Fatalf("rolled-back roles persisted: (%v, %v)", roles, err)
	}
	if _, err := oidcStore.GetLink(ctx, "t1", "idp1", 1, "sub-rollback"); !errors.Is(err, oidc.ErrLinkNotFound) {
		t.Fatalf("rolled-back oidc link persisted: %v", err)
	}
	if _, err := akStore.Get(ctx, t1, rolledKeyID); !errors.Is(err, apikey.ErrNotFound) {
		t.Fatalf("rolled-back api key persisted: %v", err)
	}
	if _, err := pkStore.GetKey(ctx, rolledPKID); !errors.Is(err, pubkeyauth.ErrNotFound) {
		t.Fatalf("rolled-back pubkey persisted: %v", err)
	}
	snap, err := setStore.Read(ctx, []settings.Layer{{Ref: t1}}, apikey.SettingKeyPrefix)
	if err != nil || len(snap.Values) != 1 || string(snap.Values[0]) != `"uow1_"` {
		t.Fatalf("rolled-back setting leaked: (%+v, %v)", snap, err)
	}
}

func TestOIDCUnboundCreatePendingCommitsInsideOuterUOW(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "oidc_pending_uow.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"keyring":  krdb.MigrationsFor(d.Engine),
		"policy":   poldb.MigrationsFor(d.Engine),
		"identity": iddb.MigrationsFor(d.Engine),
		"oidc":     oidc.MigrationsFor(d.Engine),
	}), 4200001, 6000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "keyring", Directory: "keyring"},
		{Module: "policy", Directory: "policy"},
		{Module: "identity", Directory: "identity"},
		{Module: "oidc", DependsOn: []string{"identity"}, Directory: "oidc"},
	}); err != nil {
		t.Fatal(err)
	}

	krStore, _ := krdb.NewStore(res.Pool(), d, nil)
	krMgr, _ := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
		keyring.PurposeOIDCSecret: keyring.AlgAES256GCM,
	}))
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)
	polStore, _ := poldb.NewStore(res.Pool(), d)
	idStore, _ := iddb.NewStore(res.Pool(), d)
	oidcStore, _ := oidc.NewDBStore(res.Pool(), d)
	clk := clock.Func(func() time.Time { return now })

	idSvc, _ := modid.NewService(modid.Config{
		Store:           idStore,
		KeyRing:         krMgr,
		Encryptor:       enc,
		Issuer:          "https://pangolin.test",
		Audience:        "api",
		RequireApproval: true,
		PasswordParams:  modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:           clk,
	})
	stateStore := newCustomStateStore()
	oidcSvc, _ := oidc.NewService(oidc.Config{
		Store:      oidcStore,
		StateStore: stateStore,
		Identity:   idSvc,
		Encryptor:  enc,
		RoleStore:  polStore,
		Clock:      clk,
	})
	appr, err := oidcSvc.UpsertProvider(ctx, echoSnapshot(t, oidcSvc, oidc.ProviderConfig{
		TenantID:         "t1",
		ID:               "idp-appr",
		Name:             "Approval IdP",
		IssuerURL:        "https://idp.test",
		ClientID:         "c1",
		ClientSecret:     "sec",
		RedirectURL:      "https://app.test/cb",
		RegistrationMode: oidc.RegistrationApproval,
		Enabled:          true,
	}))
	if err != nil {
		t.Fatal(err)
	}

	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	ticket := "olt_uow_pending_r15"
	if err := stateStore.PutTicket(ctx, ticket, oidc.LinkTicket{
		TenantID:            "t1",
		ProviderID:          "idp-appr",
		ProviderGeneration:  1,
		ProviderIncarnation: appr.Incarnation,
		IssuerURL:           "https://idp.test",
		ClientID:            "c1",
		Subject:             "sub-uow-r15",
		Email:               "uow-r15@example.com",
		EmailVerified:       true,
		DisplayName:         "UOW Pending User",
		ExpiresAt:           now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	uCtx := bindUserScope(t, "t1", "anon")
	var resCreate oidc.CreateResult
	if err := mgr.Within(uCtx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		var cerr error
		resCreate, cerr = oidcSvc.CompleteUnboundCreate(uctx, "t1", ticket, "uow_pending", "127.0.0.1", "ua")
		return cerr
	}); err != nil {
		t.Fatalf("outer ReadWrite UOW returned error on pending create: %v", err)
	}
	if resCreate.Status != oidc.CreatePendingApproval || resCreate.Tokens != nil || resCreate.Account.State != modid.StatePending {
		t.Fatalf("unexpected CreateResult: %+v", resCreate)
	}
	// Both Account and ExternalLink MUST be committed atomically!
	persistedAcc, err := idStore.GetAccount(ctx, "t1", resCreate.Account.ID)
	if err != nil || persistedAcc.State != modid.StatePending {
		t.Fatalf("pending account not committed: (%+v, %v)", persistedAcc, err)
	}
	links, err := oidcStore.ListAccountLinks(ctx, "t1", resCreate.Account.ID)
	if err != nil || len(links) != 1 || links[0].ExternalSubject != "sub-uow-r15" {
		t.Fatalf("external link not committed: (%+v, %v)", links, err)
	}
	// Ticket was consumed cleanly.
	if _, err := oidcSvc.PeekLinkTicket(ctx, "t1", ticket); !errors.Is(err, oidc.ErrTicketInvalid) {
		t.Fatalf("consumed ticket should be invalid, got %v", err)
	}
}
