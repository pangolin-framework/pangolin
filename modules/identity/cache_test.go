package identity_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyIdentityStore struct {
	identity.Store
	accReads       atomic.Int32
	sessReads      atomic.Int32
	sessHashReads  atomic.Int32
	failGetSession atomic.Bool
}

func (s *spyIdentityStore) ValidateAuthSnapshot(ctx context.Context, tid, aid, sid string, rev int64) error {
	return s.Store.(identity.AuthSnapshotValidator).ValidateAuthSnapshot(ctx, tid, aid, sid, rev)
}
func (s *spyIdentityStore) GetAccount(ctx context.Context, tid, aid string) (identity.Account, error) {
	s.accReads.Add(1)
	return s.Store.GetAccount(ctx, tid, aid)
}
func (s *spyIdentityStore) GetSession(ctx context.Context, tid, sid string) (identity.Session, error) {
	if s.failGetSession.Load() {
		return identity.Session{}, errors.New("temporary read failure")
	}
	s.sessReads.Add(1)
	return s.Store.GetSession(ctx, tid, sid)
}
func (s *spyIdentityStore) GetSessionByTokenHash(ctx context.Context, h string) (identity.Session, error) {
	s.sessHashReads.Add(1)
	return s.Store.GetSessionByTokenHash(ctx, h)
}
func (s *spyIdentityStore) AdvanceSessionRevision(ctx context.Context, tid, aid, sid string, oldRev, newRev int64) error {
	if adv, ok := s.Store.(interface {
		AdvanceSessionRevision(context.Context, string, string, string, int64, int64) error
	}); ok {
		return adv.AdvanceSessionRevision(ctx, tid, aid, sid, oldRev, newRev)
	}
	return nil
}

type capturingCache struct {
	inner  *kcache.Memory
	values [][]byte
}

func (c *capturingCache) Backend() string { return "redis" }
func (c *capturingCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	return c.inner.Get(ctx, k)
}
func (c *capturingCache) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	c.values = append(c.values, append([]byte(nil), v...))
	return c.inner.Set(ctx, k, v, ttl)
}
func (c *capturingCache) Delete(ctx context.Context, k kcache.Key) error {
	return c.inner.Delete(ctx, k)
}
func (c *capturingCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	return c.inner.DeleteMany(ctx, keys...)
}
func (c *capturingCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	return c.inner.GetMany(ctx, keys)
}
func (c *capturingCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	for _, it := range items {
		c.values = append(c.values, append([]byte(nil), it.Value...))
	}
	return c.inner.SetMany(ctx, items, ttl)
}
func (c *capturingCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return c.inner.Load(ctx, k, ttl, load)
}

func TestIdentityCacheRedactionHitsAndImmediateRevocation(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	baseStore := identity.NewMemoryStore()
	spy := &spyIdentityStore{Store: baseStore}
	memRing, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	rawCache, _ := kcache.NewMemory(64, clk)
	capCache := &capturingCache{inner: rawCache}

	svc, err := identity.NewService(identity.Config{
		Store:    spy,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Cache:    capCache,
		CacheTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := svc.Register(ctx, identity.RegisterRequest{
		TenantID: "t1",
		Email:    "alice@example.com",
		Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := svc.Login(ctx, identity.LoginRequest{
		TenantID:   "t1",
		Identifier: "alice@example.com",
		Password:   "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}

	// First VerifySession populates cache; second hits cache with 0 DB reads.
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err != nil {
		t.Fatal(err)
	}
	shBefore := spy.sessHashReads.Load()
	accBefore := spy.accReads.Load()
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err != nil {
		t.Fatal(err)
	}
	if spy.sessHashReads.Load() != shBefore || spy.accReads.Load() != accBefore {
		t.Fatalf("expected VerifySession cache hit: sessHash %d->%d acc %d->%d", shBefore, spy.sessHashReads.Load(), accBefore, spy.accReads.Load())
	}

	// SECURITY: Verify no password hash, TOTP secret, or plaintext token enters cache.
	storedAcc, _ := baseStore.GetAccount(ctx, "t1", acc.ID)
	for _, raw := range capCache.values {
		if bytes.Contains(raw, []byte(storedAcc.PasswordHash)) || bytes.Contains(raw, []byte(tokens.SessionToken)) {
			t.Fatal("SECURITY VIOLATION: secret password hash or plaintext session token stored in cache!")
		}
		if bytes.Contains(raw, []byte("password_hash")) || bytes.Contains(raw, []byte("token_hash")) {
			t.Fatal("SECURITY VIOLATION: sensitive field key present in identity cache snapshot!")
		}
	}

	// Refresh rotation followed by replay while GetSession transiently fails must still reject VerifySession.
	if _, err := svc.Refresh(ctx, tokens.RefreshToken, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err != nil {
		t.Fatal(err)
	}
	spy.failGetSession.Store(true)
	if _, err := svc.Refresh(ctx, tokens.RefreshToken, ""); !errors.Is(err, identity.ErrRefreshReplay) {
		t.Fatalf("expected ErrRefreshReplay, got %v", err)
	}
	spy.failGetSession.Store(false)
	ses, err := baseStore.GetSession(ctx, "t1", tokens.SessionID)
	if err != nil || !ses.Revoked {
		t.Fatalf("expected revoked session in store: %+v err=%v", ses, err)
	}
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err == nil {
		t.Fatal("VerifySession accepted revoked session after replay")
	}

	// Suspend account immediately invalidates cached account snapshot.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	admCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if _, err := svc.SuspendAccount(admCtx, allowAll{}, acc.ID, "policy"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err == nil {
		t.Fatal("suspended account session must be rejected immediately")
	}
}

type failingIdentityCache struct{ err error }

func (f failingIdentityCache) Backend() string { return "redis" }
func (f failingIdentityCache) Get(context.Context, kcache.Key) ([]byte, bool, error) {
	return nil, false, f.err
}
func (f failingIdentityCache) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return f.err
}
func (f failingIdentityCache) Delete(context.Context, kcache.Key) error        { return f.err }
func (f failingIdentityCache) DeleteMany(context.Context, ...kcache.Key) error { return f.err }
func (f failingIdentityCache) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, f.err
}
func (f failingIdentityCache) SetMany(context.Context, []kcache.Item, time.Duration) error {
	return f.err
}
func (f failingIdentityCache) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, f.err
}

func TestIdentityCacheJWTImpersonationKeepSessionRefreshReplayAndOutage(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	baseStore := identity.NewMemoryStore()
	spy := &spyIdentityStore{Store: baseStore}
	memRing, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
	cacheStore, _ := kcache.NewMemory(128, clk)

	svc, err := identity.NewService(identity.Config{
		Store:              spy,
		KeyRing:            kr,
		Issuer:             "https://issuer.test",
		Audience:           "api",
		Clock:              clk,
		Cache:              cacheStore,
		CacheTTL:           time.Minute,
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	adminAcc, err := svc.Register(ctx, identity.RegisterRequest{TenantID: "t1", Email: "admin@example.com", Password: "StrongPassword!123"})
	if err != nil {
		t.Fatal(err)
	}
	userAcc, err := svc.Register(ctx, identity.RegisterRequest{TenantID: "t1", Email: "bob@example.com", Password: "StrongPassword!123"})
	if err != nil {
		t.Fatal(err)
	}
	tok1, err := svc.Login(ctx, identity.LoginRequest{TenantID: "t1", Identifier: "bob@example.com", Password: "StrongPassword!123"})
	if err != nil {
		t.Fatal(err)
	}
	tok2, err := svc.Login(ctx, identity.LoginRequest{TenantID: "t1", Identifier: "bob@example.com", Password: "StrongPassword!123"})
	if err != nil {
		t.Fatal(err)
	}

	// JWT verification hits cached account and session snapshots with 0 DB reads on second call.
	verifier := svc.AccessTokenVerifier()
	cred := secid.Credential{Kind: secid.BearerKind, Value: tok1.AccessToken}
	if _, err := verifier.Verify(ctx, cred); err != nil {
		t.Fatalf("first JWT verify: %v", err)
	}
	a0, s0 := spy.accReads.Load(), spy.sessReads.Load()
	if _, err := verifier.Verify(ctx, cred); err != nil {
		t.Fatalf("second JWT verify: %v", err)
	}
	if spy.accReads.Load() != a0 || spy.sessReads.Load() != s0 {
		t.Fatalf("expected JWT cache hit: acc %d->%d sess %d->%d", a0, spy.accReads.Load(), s0, spy.sessReads.Load())
	}

	// Warm VerifySession cache for tok1 (kept across ChangePassword) and tok2 (revoked).
	if _, _, err := svc.VerifySession(ctx, tok1.SessionToken); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tok2.SessionToken); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ChangePassword(ctx, "t1", userAcc.ID, "StrongPassword!123", "NewStrongPass!456", tok1.SessionID, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	// Kept session's sesshash cache MUST have been evicted so VerifySession stays valid with new revision.
	if _, _, err := svc.VerifySession(ctx, tok1.SessionToken); err != nil {
		t.Fatalf("kept session should remain valid after ChangePassword: %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, tok2.SessionToken); err == nil {
		t.Fatal("other session must be rejected after ChangePassword")
	}

	// Impersonate actor cache & actor suspension invalidation.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: adminAcc.ID}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	admCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	impJWT, err := svc.Impersonate(admCtx, allowAll{}, userAcc.ID, "support")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: impJWT}); err != nil {
		t.Fatalf("impersonation JWT verify: %v", err)
	}
	if _, err := svc.SuspendAccount(admCtx, allowAll{}, adminAcc.ID, "sec"); err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: impJWT}); err == nil {
		t.Fatal("suspended actor must invalidate impersonation JWT")
	}

	// Refresh replay evicts sesshash so VerifySession rejects immediately.
	tok3, err := svc.Login(ctx, identity.LoginRequest{TenantID: "t1", Identifier: "bob@example.com", Password: "NewStrongPass!456"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tok3.SessionToken); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(ctx, tok3.RefreshToken, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(ctx, tok3.RefreshToken, "127.0.0.1"); !errors.Is(err, identity.ErrRefreshReplay) {
		t.Fatalf("expected ErrRefreshReplay, got %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, tok3.SessionToken); err == nil {
		t.Fatal("replayed session must fail VerifySession immediately via sesshash eviction")
	}

	// CheckAccountActive, UpdateProfile, RevokeSession.
	if err := svc.CheckAccountActive(ctx, "t1", userAcc.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckAccountActive(ctx, "t1", "missing-id"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := svc.CheckAccountActive(ctx, "t1", adminAcc.ID); !errors.Is(err, identity.ErrAccountSuspended) {
		t.Fatalf("expected ErrAccountSuspended, got %v", err)
	}
	if _, err := svc.UpdateProfile(ctx, "t1", userAcc.ID, "Bob Updated", nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.RevokeSession(ctx, "t1", userAcc.ID, tok1.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tok1.SessionToken); err == nil {
		t.Fatal("revoked session must fail VerifySession")
	}

	// Cache outage degrades gracefully to authoritative store.
	badSvc, err := identity.NewService(identity.Config{
		Store:    spy,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Cache:    failingIdentityCache{err: errors.New("redis down")},
		CacheTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := badSvc.CheckAccountActive(ctx, "t1", userAcc.ID); err != nil {
		t.Fatalf("expected CheckAccountActive fallback on cache outage: %v", err)
	}
	// Missing session hash is negatively cached and returns ErrSessionRevoked.
	if _, _, err := svc.VerifySession(ctx, "pgs_nonexistent_token"); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("expected ErrSessionRevoked for missing token, got %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, "pgs_nonexistent_token"); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("expected cached ErrSessionRevoked, got %v", err)
	}
}

type stubMFAProvider struct {
	req bool
}

func (p stubMFAProvider) Required(context.Context, identity.MFASubject) (bool, error) {
	return p.req, nil
}
func (p stubMFAProvider) Verify(_ context.Context, _ identity.MFASubject, proof identity.MFAProof) (string, error) {
	if proof.Code == "123456" {
		return "custom", nil
	}
	return "", identity.ErrInvalidTOTP
}

func TestMFAChallengeValidateHashAndImportIdentifiers(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	baseStore := identity.NewMemoryStore()
	memRing, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)

	if _, err := identity.NewServiceWithMFA(identity.Config{}, nil); !errors.Is(err, identity.ErrInvalid) {
		t.Fatal("nil MFA provider")
	}
	cfg := identity.Config{Store: baseStore, KeyRing: kr, Issuer: "https://issuer.test", Audience: "api", Clock: clk}
	svcNoMFA, err := identity.NewServiceWithMFA(cfg, stubMFAProvider{req: false})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := svcNoMFA.Register(ctx, identity.RegisterRequest{TenantID: "t1", Email: "mfa@example.com", Password: "StrongPassword!123"})
	if err != nil {
		t.Fatal(err)
	}
	chStore := identity.NewMemoryMFAChallengeStore(clk)
	// No MFA required returns tokens immediately.
	if _, ch, err := svcNoMFA.BeginLogin(ctx, identity.LoginRequest{TenantID: "t1", Identifier: "mfa@example.com", Password: "StrongPassword!123"}, chStore); err != nil || ch != "" {
		t.Fatalf("BeginLogin no-MFA: ch=%q err=%v", ch, err)
	}

	// With MFA required returns challenge, completes once, and rejects replay/expiry.
	svcMFA, err := identity.NewServiceWithMFA(cfg, stubMFAProvider{req: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svcMFA.BeginLogin(ctx, identity.LoginRequest{TenantID: "t1", Identifier: "mfa@example.com", Password: "StrongPassword!123"}, nil); !errors.Is(err, identity.ErrInvalid) {
		t.Fatal("nil challenge store")
	}
	_, ch, err := svcMFA.BeginLogin(ctx, identity.LoginRequest{TenantID: "t1", Identifier: "mfa@example.com", Password: "StrongPassword!123"}, chStore)
	if err != nil || ch == "" {
		t.Fatalf("BeginLogin MFA: ch=%q err=%v", ch, err)
	}
	if _, err := svcMFA.CompleteLogin(ctx, identity.MFARequest{}, chStore); !errors.Is(err, identity.ErrInvalid) {
		t.Fatal("empty CompleteLogin")
	}
	if _, err := svcMFA.CompleteLogin(ctx, identity.MFARequest{Challenge: ch, Code: "999999"}, chStore); !errors.Is(err, identity.ErrInvalidTOTP) {
		t.Fatalf("bad code: %v", err)
	}
	toks, err := svcMFA.CompleteLogin(ctx, identity.MFARequest{Challenge: ch, Code: "123456"}, chStore)
	if err != nil || toks.Account.ID != acc.ID {
		t.Fatalf("CompleteLogin valid: %v", err)
	}
	if _, err := svcMFA.CompleteLogin(ctx, identity.MFARequest{Challenge: ch, Code: "123456"}, chStore); !errors.Is(err, identity.ErrInvalidCredentials) {
		t.Fatalf("replayed challenge must fail: %v", err)
	}
	// Expired challenge is evicted on FindChallenge and SaveChallenge sweeps stale entries.
	_, ch2, err := svcMFA.BeginLogin(ctx, identity.LoginRequest{TenantID: "t1", Identifier: "mfa@example.com", Password: "StrongPassword!123"}, chStore)
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(6 * time.Minute)
	if _, err := svcMFA.CompleteLogin(ctx, identity.MFARequest{Challenge: ch2, Code: "123456"}, chStore); !errors.Is(err, identity.ErrInvalidCredentials) {
		t.Fatalf("expired challenge must fail: %v", err)
	}
	// Save duplicate & Consume missing.
	if err := chStore.SaveChallenge(ctx, "k1", identity.MFAChallenge{TenantID: "t1", AccountID: acc.ID, Revision: acc.Revision, ExpiresAt: clk.Now().Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := chStore.SaveChallenge(ctx, "k1", identity.MFAChallenge{TenantID: "t1", AccountID: acc.ID, Revision: acc.Revision, ExpiresAt: clk.Now().Add(time.Minute)}); !errors.Is(err, identity.ErrInvalid) {
		t.Fatal("duplicate challenge key must fail")
	}
	if err := chStore.ConsumeChallenge(ctx, "missing"); !errors.Is(err, identity.ErrInvalidCredentials) {
		t.Fatal("missing consume must fail")
	}

	// ValidatePasswordHash & ImportIdentifiers.
	if err := identity.ValidatePasswordHash(acc.PasswordHash); err != nil {
		t.Fatalf("ValidatePasswordHash valid: %v", err)
	}
	if err := identity.ValidatePasswordHash("not-a-hash"); err == nil {
		t.Fatal("ValidatePasswordHash invalid should fail")
	}
	email, uname, key, err := identity.ImportIdentifiers(baseStore, "Alice@Example.com", "alice", false)
	if err != nil || email != "alice@example.com" || uname != "alice" || key == "" {
		t.Fatalf("ImportIdentifiers: %q %q %q %v", email, uname, key, err)
	}
	if _, _, _, err := identity.ImportIdentifiers(baseStore, "bad", "alice", false); err == nil {
		t.Fatal("ImportIdentifiers invalid email should fail")
	}
}

type barrierIdentityStore struct {
	*spyIdentityStore
	entered     chan struct{}
	release     chan struct{}
	pauseGetAcc atomic.Bool
	forceRev0   atomic.Bool
}

func (b *barrierIdentityStore) GetAccount(ctx context.Context, tid, aid string) (identity.Account, error) {
	acc, err := b.spyIdentityStore.GetAccount(ctx, tid, aid)
	if b.pauseGetAcc.CompareAndSwap(true, false) {
		close(b.entered)
		<-b.release
	}
	return acc, err
}

func (b *barrierIdentityStore) GetSession(ctx context.Context, tid, sid string) (identity.Session, error) {
	sess, err := b.spyIdentityStore.GetSession(ctx, tid, sid)
	if err == nil && b.forceRev0.Load() {
		sess.AccountRevision = 0
	}
	return sess, err
}

func (b *barrierIdentityStore) GetSessionByTokenHash(ctx context.Context, h string) (identity.Session, error) {
	sess, err := b.spyIdentityStore.GetSessionByTokenHash(ctx, h)
	if err == nil && b.forceRev0.Load() {
		sess.AccountRevision = 0
	}
	return sess, err
}

func TestIdentitySlowReaderBarrierMaybeTouchAndLegacyRevision(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	baseStore := identity.NewMemoryStore()
	spy := &spyIdentityStore{Store: baseStore}
	bs := &barrierIdentityStore{
		spyIdentityStore: spy,
		entered:          make(chan struct{}),
		release:          make(chan struct{}),
	}
	memRing, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(memRing, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519); err != nil {
		t.Fatal(err)
	}
	cacheStore, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := identity.NewService(identity.Config{
		Store:                bs,
		KeyRing:              kr,
		Issuer:               "https://issuer.test",
		Audience:             "api",
		Clock:                clk,
		Cache:                cacheStore,
		CacheTTL:             time.Minute,
		SessionTouchInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := svc.Register(ctx, identity.RegisterRequest{
		TenantID: "t1",
		Email:    "barrier@example.com",
		Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := svc.Login(ctx, identity.LoginRequest{
		TenantID:   "t1",
		Identifier: "barrier@example.com",
		Password:   "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Slow-reader barrier: pause inside GetAccount while SuspendAccount commits.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	admCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	bs.pauseGetAcc.Store(true)
	errCh := make(chan error, 1)
	go func() {
		_, _, verr := svc.VerifySession(ctx, tok.SessionToken)
		errCh <- verr
	}()
	<-bs.entered
	if _, err := svc.SuspendAccount(admCtx, allowAll{}, acc.ID, "compromised"); err != nil {
		t.Fatal(err)
	}
	close(bs.release)
	if err := <-errCh; err != nil {
		t.Fatalf("in-flight read before commit unexpectedly failed: %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, tok.SessionToken); err == nil {
		t.Fatal("slow reader poisoned acc cache after SuspendAccount")
	}

	// Reactivate account and test maybeTouchSession evicting sesshashver.
	if _, err := svc.ActivateAccount(admCtx, allowAll{}, acc.ID); err != nil {
		t.Fatal(err)
	}
	tok2, err := svc.Login(ctx, identity.LoginRequest{
		TenantID:   "t1",
		Identifier: "barrier@example.com",
		Password:   "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tok2.SessionToken); err != nil {
		t.Fatal(err)
	}
	// Advance past SessionTouchInterval so JWT check triggers maybeTouchSession (with empty tokenHash arg).
	clk.Advance(31 * time.Second)
	verifier := svc.AccessTokenVerifier()
	if _, err := verifier.Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tok2.AccessToken}); err != nil {
		t.Fatalf("JWT verify triggering maybeTouchSession failed: %v", err)
	}
	shBefore := spy.sessHashReads.Load()
	sessAfter, _, err := svc.VerifySession(ctx, tok2.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if spy.sessHashReads.Load() != shBefore+1 {
		t.Fatalf("expected maybeTouchSession to evict sesshashver so VerifySession reloads DB: %d->%d", shBefore, spy.sessHashReads.Load())
	}
	if !sessAfter.LastSeenAt.Equal(clk.Now().UTC()) {
		t.Fatalf("expected updated LastSeenAt %v, got %v", clk.Now().UTC(), sessAfter.LastSeenAt)
	}

	// 2. Legacy AccountRevision == 0 sessions must be rejected immediately via accsessver
	// after ResetPasswordSystem, ChangePassword, and DeleteAccount.
	// MemoryStore coerces <=0 to 1 on insert, so bs.forceRev0 returns AccountRevision == 0
	// on reads to faithfully simulate a pre-revision legacy row.
	bs.forceRev0.Store(true)
	hashToken := func(raw string) string {
		sum := sha256.Sum256([]byte(raw))
		return hex.EncodeToString(sum[:])
	}
	seedLegacy := func(id, raw string) {
		if err := baseStore.CreateSession(ctx, identity.Session{
			ID:              id,
			TenantID:        "t1",
			AccountID:       acc.ID,
			TokenHash:       hashToken(raw),
			AccountRevision: 0,
			ExpiresAt:       clk.Now().Add(time.Hour),
			CreatedAt:       clk.Now(),
			LastSeenAt:      clk.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := svc.VerifySession(ctx, raw); err != nil {
			t.Fatalf("seed legacy session %s VerifySession: %v", id, err)
		}
	}

	const rawLegacyReset = "pgs_legacy_rev0_reset"
	seedLegacy("sess-legacy-reset", rawLegacyReset)
	if _, err := svc.ResetPasswordSystem(ctx, "t1", acc.ID, "ResetStrongPass!789"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, rawLegacyReset); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("legacy rev-0 session survived ResetPasswordSystem: %v", err)
	}

	const rawLegacyChange = "pgs_legacy_rev0_change"
	seedLegacy("sess-legacy-change", rawLegacyChange)
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "ResetStrongPass!789", "ChangedPass!987", "", "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, rawLegacyChange); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("legacy rev-0 session survived ChangePassword: %v", err)
	}

	const rawLegacyDel = "pgs_legacy_rev0_delete"
	seedLegacy("sess-legacy-del", rawLegacyDel)
	if err := svc.DeleteAccount(admCtx, allowAll{}, acc.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, rawLegacyDel); err == nil {
		t.Fatal("legacy rev-0 session survived DeleteAccount")
	}
}

type partialFailIdentityStore struct {
	*spyIdentityStore
	failRevokeAll     atomic.Bool
	failRevokeRefresh atomic.Bool
	err               error
}

func (p *partialFailIdentityStore) RevokeAllAccountSessions(ctx context.Context, tid, aid string) error {
	if p.failRevokeAll.Load() {
		return p.err
	}
	return p.spyIdentityStore.RevokeAllAccountSessions(ctx, tid, aid)
}

func (p *partialFailIdentityStore) RevokeAccountRefreshTokens(ctx context.Context, tid, aid, keep string) error {
	if p.failRevokeRefresh.Load() {
		return p.err
	}
	return p.spyIdentityStore.RevokeAccountRefreshTokens(ctx, tid, aid, keep)
}

func TestIdentityPartialFailureInvalidationAndShortNegCacheTTL(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	baseStore := identity.NewMemoryStore()
	spy := &spyIdentityStore{Store: baseStore}
	pf := &partialFailIdentityStore{
		spyIdentityStore: spy,
		err:              errors.New("revoke step failed"),
	}
	memRing, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(memRing, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519); err != nil {
		t.Fatal(err)
	}
	cacheStore, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := identity.NewService(identity.Config{
		Store:    pf,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Cache:    cacheStore,
		CacheTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	admCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := svc.Register(ctx, identity.RegisterRequest{
		TenantID: "t1",
		Email:    "partial@example.com",
		Password: "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := svc.Login(ctx, identity.LoginRequest{
		TenantID:   "t1",
		Identifier: "partial@example.com",
		Password:   "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. SuspendAccount fails at RevokeAllAccountSessions after UpdateAccountState -> account cache must already be invalidated.
	if err := svc.CheckAccountActive(ctx, "t1", acc.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tok.SessionToken); err != nil {
		t.Fatal(err)
	}
	pf.failRevokeAll.Store(true)
	if _, err := svc.SuspendAccount(admCtx, allowAll{}, acc.ID, "partial"); !errors.Is(err, pf.err) {
		t.Fatalf("expected RevokeAllAccountSessions error, got %v", err)
	}
	if err := svc.CheckAccountActive(ctx, "t1", acc.ID); !errors.Is(err, identity.ErrAccountSuspended) {
		t.Fatalf("expected immediate ErrAccountSuspended after partial SuspendAccount failure, got %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, tok.SessionToken); !errors.Is(err, identity.ErrAccountSuspended) {
		t.Fatalf("expected VerifySession to reject suspended account after partial failure, got %v", err)
	}
	pf.failRevokeAll.Store(false)

	// 2. ChangePassword fails at RevokeAccountRefreshTokens after UpdateAccountPassword + RevokeOtherSessions -> caches invalidated.
	if _, err := svc.ActivateAccount(admCtx, allowAll{}, acc.ID); err != nil {
		t.Fatal(err)
	}
	tok2, err := svc.Login(ctx, identity.LoginRequest{
		TenantID:   "t1",
		Identifier: "partial@example.com",
		Password:   "StrongPassword!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tok2.SessionToken); err != nil {
		t.Fatal(err)
	}
	pf.failRevokeRefresh.Store(true)
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "StrongPassword!123", "NewStrongPass!456", "", "127.0.0.1"); !errors.Is(err, pf.err) {
		t.Fatalf("expected RevokeAccountRefreshTokens error, got %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, tok2.SessionToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("expected revoked session after partial ChangePassword failure, got %v", err)
	}
	pf.failRevokeRefresh.Store(false)

	// 3. ResetPasswordSystem fails at RevokeAllAccountSessions after UpdateAccountPassword -> account cache invalidated immediately.
	tok3, err := svc.Login(ctx, identity.LoginRequest{
		TenantID:   "t1",
		Identifier: "partial@example.com",
		Password:   "NewStrongPass!456",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.VerifySession(ctx, tok3.SessionToken); err != nil {
		t.Fatal(err)
	}
	pf.failRevokeAll.Store(true)
	if _, err := svc.ResetPasswordSystem(ctx, "t1", acc.ID, "ResetStrongPass!789"); !errors.Is(err, pf.err) {
		t.Fatalf("expected ResetPasswordSystem revoke error, got %v", err)
	}
	// Revision bumped from 3 -> 4, so cached session with old rev must be rejected even though RevokeAll failed.
	if _, _, err := svc.VerifySession(ctx, tok3.SessionToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("expected ErrSessionRevoked after partial ResetPasswordSystem failure, got %v", err)
	}
	pf.failRevokeAll.Store(false)

	// 4. Negative cache TTL is capped at 5s even when CacheTTL is 1m.
	if err := svc.CheckAccountActive(ctx, "t1", "missing-usr"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	readsAfterMiss := spy.accReads.Load()
	clk.Advance(4 * time.Second)
	if err := svc.CheckAccountActive(ctx, "t1", "missing-usr"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("expected cached ErrNotFound at 4s, got %v", err)
	}
	if spy.accReads.Load() != readsAfterMiss {
		t.Fatalf("expected negative cache hit at 4s: %d->%d", readsAfterMiss, spy.accReads.Load())
	}
	clk.Advance(2 * time.Second)
	if err := svc.CheckAccountActive(ctx, "t1", "missing-usr"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("expected reloaded ErrNotFound at 6s, got %v", err)
	}
	if spy.accReads.Load() != readsAfterMiss+1 {
		t.Fatalf("expected negative cache expiry after 5s (<1m CacheTTL): %d->%d", readsAfterMiss, spy.accReads.Load())
	}
}
