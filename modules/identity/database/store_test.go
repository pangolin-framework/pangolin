package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type tenantProv struct{}

func (tenantProv) Kinds() []string { return []string{"tenant"} }
func (tenantProv) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (tenantProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestSQLiteIdentityStoreEndToEnd(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "identity.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dialect.Engine),
	}), 4400001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatal(err)
	}

	store, err := iddb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	krStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC)
	svc, err := modid.NewService(modid.Config{
		Store:           store,
		KeyRing:         krMgr,
		Encryptor:       enc,
		Issuer:          "https://id.test",
		Audience:        "api",
		RequireApproval: true,
		PasswordParams:  modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:           clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	reg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin-1"}, "t1", true
	}, tenantProv{})
	adminCtx, _ := reg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1",
		Email:    "alice@example.com",
		Username: "alice",
		Password: "Password123!",
	})
	if err != nil || acc.State != modid.StatePending {
		t.Fatalf("Register = (%+v, %v)", acc, err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!"}); !errors.Is(err, modid.ErrAccountPending) {
		t.Fatalf("pending login = %v, want ErrAccountPending", err)
	}
	if _, err := svc.ApproveAccount(adminCtx, allowAll{}, acc.ID); err != nil {
		t.Fatal(err)
	}

	tok1, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice@example.com", Password: "Password123!"})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tok1.AccessToken}); err != nil {
		t.Fatalf("AccessTokenVerifier: %v", err)
	}
	if _, err := svc.SessionVerifier().Verify(ctx, secid.Credential{Kind: secid.SessionKind, Value: tok1.SessionToken}); err != nil {
		t.Fatalf("SessionVerifier: %v", err)
	}

	// Rotate refresh token, then replay old token -> entire family revoked!
	tok2, err := svc.Refresh(ctx, tok1.RefreshToken, "127.0.0.1")
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if _, err := svc.Refresh(ctx, tok1.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrRefreshReplay) {
		t.Fatalf("replay refresh = %v, want ErrRefreshReplay", err)
	}
	if _, err := svc.Refresh(ctx, tok2.RefreshToken, "127.0.0.1"); err == nil {
		t.Fatal("revoked family refresh token must fail")
	}

	// TOTP enrollment + recovery code + instant suspension.
	enr, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin")
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := modid.GenerateTOTPCode(enr.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	recoveryCodes, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, code)
	if err != nil || len(recoveryCodes) == 0 {
		t.Fatalf("ConfirmTOTP = (%v, %v)", recoveryCodes, err)
	}
	tok3, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "Password123!", RecoveryCode: recoveryCodes[0]})
	if err != nil {
		t.Fatalf("Login with recovery code: %v", err)
	}
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, acc.ID, "policy violation"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tok3.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("suspended access JWT must fail immediately, got %v", err)
	}
}

func TestMigrationsForReturnsAllEngines(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(iddb.MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
}
