package identity_test

import (
	"context"
	"errors"
	"io/fs"
	"sync"
	"sync/atomic"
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
	plainCfg := cfg
	plainCfg.Store = struct{ identity.Store }{st}
	plain, e := identity.NewService(plainCfg)
	must(t, e)
	if _, err := plain.IssueTokensForPasskeyLogin(ctx, "t-1", a.ID, nil, true, "", ""); !errors.Is(err, identity.ErrInvalid) {
		t.Fatal("issued without evidence store", err)
	}
	if ok, e := plain.WebAuthnSessionVerified(ctx, "t-1", a.ID, tok.SessionID); e != nil || ok {
		t.Fatal("unexpected assurance", e)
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
	_, _, e = plain.VerifySession(ctx, tok.SessionToken)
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
	var wg sync.WaitGroup
	for _, reader := range []*identity.Service{plain, peer} {
		for range 4 {
			wg.Go(func() {
				if _, err := reader.AccessTokenVerifier().Verify(ctx, cred); err == nil {
					t.Error("stale bearer")
				}
				if _, _, err := reader.VerifySession(ctx, tok.SessionToken); err == nil {
					t.Error("stale session")
				}
			})
		}
	}
	wg.Wait()
	_, e = svc.ActivateAccountSystem(ctx, "t-1", a.ID)
	must(t, e)
	fresh, e := svc.IssueTokensForPasskeyLogin(ctx, "t-1", a.ID, nil, true, "", "")
	must(t, e)
	for _, reader := range []*identity.Service{plain, peer} {
		if _, _, e := reader.VerifySession(ctx, tok.SessionToken); e == nil {
			t.Fatal("reactivation revived old session")
		}
		_, _, e = reader.VerifySession(ctx, fresh.SessionToken)
		must(t, e)
	}
}

func TestRevokeSessionDeferredAndKeepSessionUnderCacheOutage(t *testing.T) {
	ctx := bound(t)
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	mem, e := kcache.NewMemory(128, clk)
	must(t, e)
	cs := &deleteError{Memory: mem, failSet: true}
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
	cfg := identity.Config{
		OnSessionRevoked: func(context.Context, string, string, string) { revocations++ },
		Store:            st,
		KeyRing:          kr,
		Issuer:           "https://issuer.test",
		Audience:         "api",
		Clock:            clk,
		Cache:            cs,
		CacheTTL:         time.Minute,
	}
	svc, e := identity.NewService(cfg)
	must(t, e)
	peer, e := identity.NewService(cfg)
	must(t, e)

	_, e = svc.Register(ctx, identity.RegisterRequest{TenantID: "t-1", Email: "bob@example.com", Username: "bob", Password: "Old-Password-123!"})
	must(t, e)
	login1, e := svc.Login(ctx, identity.LoginRequest{TenantID: "t-1", Identifier: "bob", Password: "Old-Password-123!"})
	must(t, e)
	login2, e := svc.Login(ctx, identity.LoginRequest{TenantID: "t-1", Identifier: "bob", Password: "Old-Password-123!"})
	must(t, e)

	// Warm caches on peer.
	_, _, e = peer.VerifySession(ctx, login1.SessionToken)
	must(t, e)
	_, e = peer.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: login2.AccessToken})
	must(t, e)

	// RevokeSession inside rolled-back UOW must NOT fire OnSessionRevoked.
	rbErr := errors.New("abort revoke")
	e = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		if err := svc.RevokeSession(tx, "t-1", login1.Account.ID, login2.SessionID); err != nil {
			return err
		}
		return rbErr
	})
	if !errors.Is(e, rbErr) || revocations != 0 {
		t.Fatalf("rolled back RevokeSession err=%v revocations=%d", e, revocations)
	}

	// Commit RevokeSession fires hook once and preserves ErrSessionRevoked (not ErrAccountSuspended).
	must(t, mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		return svc.RevokeSession(tx, "t-1", login1.Account.ID, login2.SessionID)
	}))
	if revocations != 1 {
		t.Fatalf("committed RevokeSession revocations=%d, want 1", revocations)
	}
	if _, err := peer.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: login2.AccessToken}); err == nil {
		t.Fatal("expected revoked session JWT rejected on peer")
	}
	if _, _, err := peer.VerifySession(ctx, login2.SessionToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("expected ErrSessionRevoked for revoked session on peer, got %v", err)
	}

	// ChangePassword(..., keepSessionID) under cache invalidation outage keeps login1 valid on peer.
	cs.fail = true
	_, e = svc.ChangePassword(ctx, "t-1", login1.Account.ID, "Old-Password-123!", "New-Password-456!", login1.SessionID, "")
	must(t, e)
	cs.fail = false
	if _, _, err := peer.VerifySession(ctx, login1.SessionToken); err != nil {
		t.Fatalf("kept session unexpectedly rejected on peer after password change under cache outage: %v", err)
	}
	if _, err := peer.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: login1.AccessToken}); err != nil {
		t.Fatalf("kept session JWT unexpectedly rejected on peer after password change under cache outage: %v", err)
	}
}

func TestReactivatedCache(t *testing.T) {
	c := bound(t)
	clk := clock.NewSentinelFake()
	mem, e := kcache.NewMemory(128, clk)
	must(t, e)
	cs := &deleteError{Memory: mem, failSet: true}
	ks, e := keyring.NewMemoryStore()
	must(t, e)
	kr, e := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}))
	must(t, e)
	cfg := identity.Config{Store: identity.NewMemoryStore(), KeyRing: kr, Issuer: "https://t", Audience: "api", Cache: cs, CacheTTL: time.Minute, Clock: clk}
	writer, e := identity.NewService(cfg)
	must(t, e)
	reader, e := identity.NewService(cfg)
	must(t, e)
	a, e := writer.CreateExternalAccount(c, "t-1", "alice@example.com", "alice", "Alice")
	must(t, e)
	_, e = writer.SuspendAccountSystem(c, "t-1", a.ID, "test")
	must(t, e)
	if reader.CheckAccountActive(c, "t-1", a.ID) == nil {
		t.Fatal("expected suspension")
	}
	if _, _, err := reader.VerifySession(c, "invalid"); err == nil {
		t.Fatal("accepted missing session")
	}
	cs.fail = true
	a, e = writer.ActivateAccountSystem(c, "t-1", a.ID)
	must(t, e)
	cs.fail = false
	tok, e := writer.IssueTokensForPasskeyLogin(c, "t-1", a.ID, nil, true, "", "")
	must(t, e)
	_, _, writerErr := writer.VerifySession(c, tok.SessionToken)
	_, _, peerErr := reader.VerifySession(c, tok.SessionToken)
	if peerErr != nil || writerErr != nil {
		t.Errorf("state=%s, writer=%v peer=%v", a.State, writerErr, peerErr)
	}

	cs.fail = true
	_, e = writer.SuspendAccountSystem(c, "t-1", a.ID, "second")
	must(t, e)
	_, e = writer.ActivateAccountSystem(c, "t-1", a.ID)
	must(t, e)
	cs.fail = false
	if _, _, err := reader.VerifySession(c, tok.SessionToken); err == nil {
		t.Fatal("reactivation revived revoked session")
	}
	fresh, e := writer.IssueTokensForPasskeyLogin(c, "t-1", a.ID, nil, true, "", "")
	must(t, e)
	_, _, e = reader.VerifySession(c, fresh.SessionToken)
	must(t, e)
	cfg.RequireApproval = true
	approver, e := identity.NewService(cfg)
	must(t, e)
	b, e := approver.Register(c, identity.RegisterRequest{TenantID: "t-1", Username: "pending", Email: "pending@example.test", Password: "StrongPassword!123"})
	must(t, e)
	if !errors.Is(reader.CheckAccountActive(c, "t-1", b.ID), identity.ErrAccountPending) {
		t.Fatal("expected pending")
	}
	cs.fail = true
	_, e = approver.ApproveAccount(c, allowAll{}, b.ID)
	must(t, e)
	cs.fail = false
	must(t, reader.CheckAccountActive(c, "t-1", b.ID))
}

type authReadSpy struct {
	identity.Store
	accReads      atomic.Int32
	sessHashReads atomic.Int32
}

func (s *authReadSpy) ValidateAuthSnapshot(ctx context.Context, tid, aid, sid string, rev int64) error {
	return s.Store.(identity.AuthSnapshotValidator).ValidateAuthSnapshot(ctx, tid, aid, sid, rev)
}

func (s *authReadSpy) CreateAuthenticatedSession(ctx context.Context, sess identity.Session, rt identity.RefreshToken, method string) error {
	return s.Store.(identity.SessionAuthenticationStore).CreateAuthenticatedSession(ctx, sess, rt, method)
}

func (s *authReadSpy) HasSessionAuthentication(ctx context.Context, tid, sid, method string) (bool, error) {
	return s.Store.(identity.SessionAuthenticationStore).HasSessionAuthentication(ctx, tid, sid, method)
}

func (s *authReadSpy) GetAccount(ctx context.Context, tid, aid string) (identity.Account, error) {
	s.accReads.Add(1)
	return s.Store.GetAccount(ctx, tid, aid)
}

func (s *authReadSpy) GetSessionByTokenHash(ctx context.Context, h string) (identity.Session, error) {
	s.sessHashReads.Add(1)
	return s.Store.GetSessionByTokenHash(ctx, h)
}

func TestAuthCacheSelfHealingResumesCachedReadsAfterOutage(t *testing.T) {
	ctx := bound(t)
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	mem, e := kcache.NewMemory(128, clk)
	must(t, e)
	cs := &deleteError{Memory: mem, failSet: true}
	ms, e := keyring.NewMemoryStore()
	must(t, e)
	kr, e := keyring.NewManager(ms, keyring.WithClock(clk))
	must(t, e)
	_, e = kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	must(t, e)
	spy := &authReadSpy{Store: identity.NewMemoryStore()}
	cfg := identity.Config{Store: spy, KeyRing: kr, Issuer: "https://issuer.test", Audience: "api", Clock: clk, Cache: cs, CacheTTL: time.Minute}
	svc, e := identity.NewService(cfg)
	must(t, e)
	peer, e := identity.NewService(cfg)
	must(t, e)

	a1, e := svc.CreateExternalAccount(ctx, "t-1", "a1@example.com", "a1", "A1")
	must(t, e)
	a2, e := svc.CreateExternalAccount(ctx, "t-1", "a2@example.com", "a2", "A2")
	must(t, e)
	tok1, e := svc.IssueTokensForPasskeyLogin(ctx, "t-1", a1.ID, nil, true, "", "")
	must(t, e)
	tok2, e := svc.IssueTokensForPasskeyLogin(ctx, "t-1", a2.ID, nil, true, "", "")
	must(t, e)

	// Warm caches on both instances.
	_, _, e = svc.VerifySession(ctx, tok1.SessionToken)
	must(t, e)
	_, e = svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tok1.AccessToken})
	must(t, e)
	_, _, e = svc.VerifySession(ctx, tok2.SessionToken)
	must(t, e)
	_, _, e = peer.VerifySession(ctx, tok1.SessionToken)
	must(t, e)

	// Outage during suspension puts svc into bypass mode; peer still rejects immediately.
	cs.fail = true
	_, e = svc.SuspendAccountSystem(ctx, "t-1", a1.ID, "offboard")
	must(t, e)
	if _, _, err := peer.VerifySession(ctx, tok1.SessionToken); err == nil {
		t.Fatal("peer accepted suspended account during cache outage")
	}

	// Cache recovers; verifying active tok2 flushes pending invalidations and resumes cached reads.
	cs.fail = false
	_, _, e = svc.VerifySession(ctx, tok2.SessionToken)
	must(t, e)
	if _, _, err := svc.VerifySession(ctx, tok1.SessionToken); err == nil {
		t.Fatal("svc accepted suspended account after recovery")
	}
	accBefore := spy.accReads.Load()
	hashBefore := spy.sessHashReads.Load()
	_, _, e = svc.VerifySession(ctx, tok2.SessionToken)
	must(t, e)
	if spy.accReads.Load() != accBefore || spy.sessHashReads.Load() != hashBefore {
		t.Fatalf("expected cache reads to resume after recovery: acc %d->%d sessHash %d->%d",
			accBefore, spy.accReads.Load(), hashBefore, spy.sessHashReads.Load())
	}
}

func TestActivateAccountSystemRejectsPendingAndRejected(t *testing.T) {
	ctx := bound(t)
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	ms, e := keyring.NewMemoryStore()
	must(t, e)
	kr, e := keyring.NewManager(ms, keyring.WithClock(clk))
	must(t, e)
	_, e = kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	must(t, e)
	svc, e := identity.NewService(identity.Config{
		Store:           identity.NewMemoryStore(),
		KeyRing:         kr,
		Issuer:          "https://issuer.test",
		Audience:        "api",
		Clock:           clk,
		RequireApproval: true,
	})
	must(t, e)

	pendingAcc, e := svc.Register(ctx, identity.RegisterRequest{
		TenantID: "t-1", Email: "pend@example.com", Username: "pend", Password: "StrongPassword!123",
	})
	must(t, e)
	if pendingAcc.State != identity.StatePending {
		t.Fatalf("expected pending state, got %s", pendingAcc.State)
	}
	if _, err := svc.ActivateAccountSystem(ctx, "t-1", pendingAcc.ID); !errors.Is(err, identity.ErrInvalid) {
		t.Fatalf("ActivateAccountSystem(pending) = %v, want ErrInvalid", err)
	}
	gotPend, e := svc.GetAccount(ctx, "t-1", pendingAcc.ID)
	must(t, e)
	if gotPend.State != identity.StatePending {
		t.Fatalf("pending account mutated to %s", gotPend.State)
	}

	rejectedAcc, e := svc.Register(ctx, identity.RegisterRequest{
		TenantID: "t-1", Email: "rej@example.com", Username: "rej", Password: "StrongPassword!123",
	})
	must(t, e)
	rejectedAcc, e = svc.RejectAccount(ctx, allowAll{}, rejectedAcc.ID, "denied")
	must(t, e)
	if _, err := svc.ActivateAccountSystem(ctx, "t-1", rejectedAcc.ID); !errors.Is(err, identity.ErrInvalid) {
		t.Fatalf("ActivateAccountSystem(rejected) = %v, want ErrInvalid", err)
	}
	gotRej, e := svc.GetAccount(ctx, "t-1", rejectedAcc.ID)
	must(t, e)
	if gotRej.State != identity.StateRejected {
		t.Fatalf("rejected account mutated to %s", gotRej.State)
	}

	approved, e := svc.ApproveAccount(ctx, allowAll{}, pendingAcc.ID)
	must(t, e)
	if act, e := svc.ActivateAccountSystem(ctx, "t-1", approved.ID); e != nil || act.State != identity.StateActive {
		t.Fatalf("idempotent activate active = (%+v, %v)", act, e)
	}
	_, e = svc.SuspendAccountSystem(ctx, "t-1", approved.ID, "pause")
	must(t, e)
	if act, e := svc.ActivateAccountSystem(ctx, "t-1", approved.ID); e != nil || act.State != identity.StateActive {
		t.Fatalf("reactivate suspended = (%+v, %v)", act, e)
	}
}

func TestAllRevocationPathsDeferOnSessionRevokedUntilCommit(t *testing.T) {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}, "t-1", true
	}
	reg, e := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	must(t, e)
	ctx, e := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-1", Kind: "tenant", ID: "t-1"})
	must(t, e)

	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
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

	var calls int
	svc, e := identity.NewService(identity.Config{
		Store:            st,
		KeyRing:          kr,
		Issuer:           "https://issuer.test",
		Audience:         "api",
		Clock:            clk,
		PasswordParams:   identity.PasswordParams{MemoryKiB: 8192, Iterations: 1, Parallelism: 1, MinLength: 8},
		OnSessionRevoked: func(context.Context, string, string, string) { calls++ },
	})
	must(t, e)

	acc, e := svc.Register(ctx, identity.RegisterRequest{
		TenantID: "t-1", Email: "defer@example.com", Username: "defer", Password: "Old-Password-123!",
	})
	must(t, e)
	tok, e := svc.Login(ctx, identity.LoginRequest{
		TenantID: "t-1", Identifier: "defer", Password: "Old-Password-123!",
	})
	must(t, e)
	// Rotate once so tok.RefreshToken is already marked used for replay detection.
	_, e = svc.Refresh(ctx, tok.RefreshToken, "127.0.0.1")
	must(t, e)

	abort := errors.New("abort uow")
	cases := []struct {
		name string
		op   func(tx context.Context) error
	}{
		{"ChangePassword", func(tx context.Context) error {
			_, err := svc.ChangePassword(tx, "t-1", acc.ID, "Old-Password-123!", "New-Password-456!", "", "127.0.0.1")
			return err
		}},
		{"ResetPasswordSystem", func(tx context.Context) error {
			_, err := svc.ResetPasswordSystem(tx, "t-1", acc.ID, "Reset-Password-789!")
			return err
		}},
		{"SuspendAccount", func(tx context.Context) error {
			_, err := svc.SuspendAccount(tx, allowAll{}, acc.ID, "policy")
			return err
		}},
		{"DeleteAccount", func(tx context.Context) error {
			return svc.DeleteAccount(tx, allowAll{}, acc.ID)
		}},
		{"RefreshReplay", func(tx context.Context) error {
			_, err := svc.Refresh(tx, tok.RefreshToken, "127.0.0.1")
			if !errors.Is(err, identity.ErrRefreshReplay) {
				return err
			}
			return nil
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name+"_rollback", func(t *testing.T) {
			calls = 0
			err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
				if err := tc.op(tx); err != nil {
					return err
				}
				if calls != 0 {
					t.Errorf("%s fired OnSessionRevoked before commit", tc.name)
				}
				return abort
			})
			if !errors.Is(err, abort) || calls != 0 {
				t.Fatalf("%s rollback err=%v calls=%d, want abort and 0", tc.name, err, calls)
			}
		})
	}

	// Verify commit fires the hook strictly after commit.
	calls = 0
	var insideCalls int
	must(t, mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		if _, err := svc.SuspendAccount(tx, allowAll{}, acc.ID, "commit"); err != nil {
			return err
		}
		insideCalls = calls
		return nil
	}))
	if insideCalls != 0 || calls != 1 {
		t.Fatalf("SuspendAccount commit inside=%d after=%d, want 0 and 1", insideCalls, calls)
	}
}
