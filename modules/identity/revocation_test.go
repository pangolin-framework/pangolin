package identity_test

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func bound(t *testing.T) context.Context {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "scim"}, "t-1", true
	}
	reg, e := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	must(t, e)
	c, e := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	must(t, e)
	return c
}

type deleteError struct {
	*kcache.Memory
	fail    bool
	failSet bool
}

func (c *deleteError) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	if c.fail {
		return errors.New("injected cache invalidation failure")
	}
	return c.Memory.DeleteMany(ctx, keys...)
}

func (c *deleteError) Set(ctx context.Context, k kcache.Key, value []byte, ttl time.Duration) error {
	if c.fail && c.failSet {
		return errors.New("injected cache write failure")
	}
	return c.Memory.Set(ctx, k, value, ttl)
}
func TestSuspendedSessions(t *testing.T) {
	for _, failSet := range []bool{false, true} {
		t.Run(map[bool]string{false: "deletion", true: "all_writes"}[failSet], func(t *testing.T) { testSuspension(t, failSet) })
	}
}
func testSuspension(t *testing.T, failSet bool) {
	ctx := bound(t)
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	mem, e := kcache.NewMemory(128, clk)
	must(t, e)
	cs := &deleteError{Memory: mem, failSet: failSet}
	ms, e := keyring.NewMemoryStore()
	must(t, e)
	kr, e := keyring.NewManager(ms, keyring.WithClock(clk))
	must(t, e)
	_, e = kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	must(t, e)
	res, e := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	must(t, e)
	defer res.Pool().Close()
	runner, e := migration.New(res.Pool(), res.Dialect(), migration.JoinFS(map[string]fs.FS{"identity": iddb.MigrationsFor(dbport.EngineSQLite)}), 4400001, 5000000)
	must(t, e)
	must(t, runner.Apply(ctx, []migration.ModuleMigrations{{Module: "identity", Directory: "identity"}}))
	st, e := iddb.NewStore(res.Pool(), res.Dialect())
	must(t, e)
	mgr, e := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4, DefaultIsolation: uow.Serializable})
	must(t, e)
	revocations := 0
	cfg := identity.Config{OnSessionRevoked: func(context.Context, string, string, string) { revocations++ }, Store: st, KeyRing: kr, Issuer: "https://issuer.test", Audience: "api", Clock: clk, Cache: cs, CacheTTL: time.Minute}
	svc, e := identity.NewService(cfg)
	must(t, e)
	peer, e := identity.NewService(cfg)
	must(t, e)
	a, e := svc.CreateExternalAccount(ctx, "t-1", "alice@example.com", "alice", "Alice")
	must(t, e)
	tok, e := svc.IssueTokensForPasskeyLogin(ctx, "t-1", a.ID, nil, true, "", "")
	must(t, e)
	ok, e := svc.WebAuthnSessionVerified(ctx, "t-1", a.ID, tok.SessionID)
	must(t, e)
	if !ok {
		t.Fatal("missing persisted WebAuthn evidence")
	}
	v := svc.AccessTokenVerifier()
	cred := secid.Credential{Kind: secid.BearerKind, Value: tok.AccessToken}
	_, e = v.Verify(ctx, cred)
	must(t, e)
	_, _, e = svc.VerifySession(ctx, tok.SessionToken)
	must(t, e)
	rollback := errors.New("abort offboarding")
	e = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		if _, err := svc.SuspendAccountSystem(tx, "t-1", a.ID, "rollback"); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(e, rollback) || revocations != 0 {
		t.Fatalf("rollback err=%v notifications=%d", e, revocations)
	}
	_, _, e = peer.VerifySession(ctx, tok.SessionToken)
	must(t, e)
	cs.fail = true
	must(t, mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		_, err := svc.SuspendAccountSystem(tx, "t-1", a.ID, "test")
		return err
	}))
	if revocations != 1 {
		t.Fatalf("notifications=%d", revocations)
	}
	cs.fail = false
	got, e := svc.GetAccount(ctx, "t-1", a.ID)
	must(t, e)
	_, jwtErr := v.Verify(ctx, cred)
	_, _, sessErr := svc.VerifySession(ctx, tok.SessionToken)
	if _, err := peer.AccessTokenVerifier().Verify(ctx, cred); err == nil {
		t.Error("a second service accepted a revoked JWT")
	}
	if _, _, err := peer.VerifySession(ctx, tok.SessionToken); err == nil {
		t.Error("a second service accepted a revoked session")
	}
	if got.State != identity.StateSuspended || jwtErr == nil || sessErr == nil {
		t.Errorf("store state=%v JWT error=%v session error=%v", got.State, jwtErr, sessErr)
	}
}
