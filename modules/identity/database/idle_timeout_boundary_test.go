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
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSQLiteIdleTimeoutBoundaryAndUOWTouchSemantics(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()

	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "idle_boundary.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	runner, err := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dbport.EngineSQLite),
	}), 4910001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}); err != nil {
		t.Fatal(err)
	}

	store, err := iddb.NewStore(res.Pool(), res.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	krStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
	}))
	if err != nil {
		t.Fatal(err)
	}

	svc, err := modid.NewService(modid.Config{
		Store:                store,
		KeyRing:              krMgr,
		Issuer:               "https://id.test",
		Audience:             "api",
		AccessTTL:            1 * time.Hour,
		RefreshTTL:           4 * time.Hour,
		SessionTTL:           2 * time.Hour,
		IdleTimeout:          30 * time.Minute,
		SessionTouchInterval: 30 * time.Second,
		PasswordParams:       modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:                clk,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "dbidle@example.com", Password: "Password123!",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Exact IdleTimeout boundary on real SQLite rejects without extending last_seen_at.
	t0 := clk.Now()
	tok1, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "dbidle@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(30 * time.Minute)
	if _, _, err := svc.VerifySession(ctx, tok1.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("SQLite VerifySession at exact IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tok1.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("SQLite AccessTokenVerifier at exact IdleTimeout = %v, want ErrUnauthenticated", err)
	}
	if _, err := svc.Refresh(ctx, tok1.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("SQLite Refresh at exact IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	s1, err := store.GetSession(ctx, "t1", tok1.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !s1.LastSeenAt.Equal(t0) {
		t.Fatalf("SQLite last_seen_at mutated on exact-boundary rejection: got %v, want %v", s1.LastSeenAt, t0)
	}

	// 2. 1ns before boundary accepts and updates last_seen_at; next exact 30m rejects cleanly.
	t1 := clk.Now()
	tok2, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "dbidle@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(30*time.Minute - time.Nanosecond)
	touchedAt := t1.Add(30*time.Minute - time.Nanosecond)
	if _, _, err := svc.VerifySession(ctx, tok2.SessionToken); err != nil {
		t.Fatalf("SQLite VerifySession at IdleTimeout-1ns: %v", err)
	}
	s2, err := store.GetSession(ctx, "t1", tok2.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !s2.LastSeenAt.Equal(touchedAt) {
		t.Fatalf("SQLite last_seen_at after valid touch = %v, want %v", s2.LastSeenAt, touchedAt)
	}
	clk.Advance(30 * time.Minute)
	if _, _, err := svc.VerifySession(ctx, tok2.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("SQLite VerifySession at slid exact IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	s2After, err := store.GetSession(ctx, "t1", tok2.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !s2After.LastSeenAt.Equal(touchedAt) {
		t.Fatalf("SQLite last_seen_at mutated on slid rejection: got %v, want %v", s2After.LastSeenAt, touchedAt)
	}

	// 3. UOW semantics for caller-side post-verification checks:
	//    - ReadOnly UOW: VerifySession succeeds without mutating last_seen_at.
	//    - ReadWrite UOW rollback: caller rejection undoes TouchSession atomically.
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
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "caller"}, "t1", true
	})
	bctx, err := resolver.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	t2 := clk.Now()
	tok3, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "dbidle@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(5 * time.Minute)

	if err := mgr.Within(bctx, uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		_, _, err := svc.VerifySession(uctx, tok3.SessionToken)
		return err
	}); err != nil {
		t.Fatalf("ReadOnly UOW VerifySession: %v", err)
	}
	s3RO, _ := store.GetSession(ctx, "t1", tok3.SessionID)
	if !s3RO.LastSeenAt.Equal(t2) {
		t.Fatalf("ReadOnly UOW VerifySession mutated last_seen_at: got %v, want %v", s3RO.LastSeenAt, t2)
	}

	policyReject := errors.New("caller policy rejected session")
	err = mgr.Within(bctx, uow.Options{Mode: uow.ReadWrite}, func(uctx context.Context) error {
		if _, _, err := svc.VerifySession(uctx, tok3.SessionToken); err != nil {
			return err
		}
		return policyReject
	})
	if !errors.Is(err, policyReject) {
		t.Fatalf("ReadWrite UOW rollback err = %v, want %v", err, policyReject)
	}
	s3RB, _ := store.GetSession(ctx, "t1", tok3.SessionID)
	if !s3RB.LastSeenAt.Equal(t2) {
		t.Fatalf("ReadWrite UOW rollback left last_seen_at mutated: got %v, want %v", s3RB.LastSeenAt, t2)
	}
}
