package identity_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/security/authn"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type touchSpyStore struct {
	*modid.MemoryStore
	touchCalls atomic.Int64
}

func (s *touchSpyStore) TouchSession(ctx context.Context, tenantID, sessionID string, lastSeenAt time.Time) error {
	s.touchCalls.Add(1)
	return s.MemoryStore.TouchSession(ctx, tenantID, sessionID, lastSeenAt)
}

func (s *touchSpyStore) resetTouches() { s.touchCalls.Store(0) }

func TestIdleTimeoutExclusiveBoundaryWithFakeClock(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	t0 := clk.Now()
	krMgr, _ := newTestKeyRing(t)
	spy := &touchSpyStore{MemoryStore: modid.NewMemoryStore()}

	svc, err := modid.NewService(modid.Config{
		Store:                spy,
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
		TenantID: "t1",
		Email:    "boundary@example.com",
		Password: "Password123!",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Exact reproduction: create session at T0, advance exactly IdleTimeout (30m).
	tokExact, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "boundary@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(30 * time.Minute)

	if _, _, err := svc.VerifySession(ctx, tokExact.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("VerifySession at exact IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	if _, err := svc.SessionVerifier().Verify(ctx, secid.Credential{Kind: secid.SessionKind, Value: tokExact.SessionToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("SessionVerifier at exact IdleTimeout = %v, want ErrUnauthenticated", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokExact.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AccessTokenVerifier at exact IdleTimeout = %v, want ErrUnauthenticated", err)
	}
	if _, err := svc.Refresh(ctx, tokExact.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("Refresh at exact IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	if got := spy.touchCalls.Load(); got != 0 {
		t.Fatalf("TouchSession called %d times on exact-boundary rejections, want 0", got)
	}
	storedExact, err := spy.GetSession(ctx, "t1", tokExact.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !storedExact.LastSeenAt.Equal(t0) {
		t.Fatalf("LastSeenAt mutated on rejection: got %v, want %v", storedExact.LastSeenAt, t0)
	}

	// 2. 1ns before IdleTimeout is accepted and extends LastSeenAt; advancing exactly
	//    IdleTimeout from the new LastSeenAt is then rejected without touching.
	loginAt := clk.Now()
	tokSlide, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "boundary@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	spy.resetTouches()

	clk.Advance(30*time.Minute - time.Nanosecond)
	expectedTouchedAt := loginAt.Add(30*time.Minute - time.Nanosecond)
	if _, _, err := svc.VerifySession(ctx, tokSlide.SessionToken); err != nil {
		t.Fatalf("VerifySession at IdleTimeout-1ns: %v", err)
	}
	if got := spy.touchCalls.Load(); got != 1 {
		t.Fatalf("TouchSession calls at IdleTimeout-1ns = %d, want 1", got)
	}
	storedSlide, err := spy.GetSession(ctx, "t1", tokSlide.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !storedSlide.LastSeenAt.Equal(expectedTouchedAt) {
		t.Fatalf("LastSeenAt after valid touch = %v, want %v", storedSlide.LastSeenAt, expectedTouchedAt)
	}
	// AccessTokenVerifier also succeeds immediately after the touch (within throttle interval).
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokSlide.AccessToken}); err != nil {
		t.Fatalf("AccessTokenVerifier after valid touch: %v", err)
	}

	// Advance exactly IdleTimeout from the updated LastSeenAt -> rejected, no touch.
	spy.resetTouches()
	clk.Advance(30 * time.Minute)
	if _, _, err := svc.VerifySession(ctx, tokSlide.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("VerifySession at slid IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokSlide.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AccessTokenVerifier at slid IdleTimeout = %v, want ErrUnauthenticated", err)
	}
	if _, err := svc.Refresh(ctx, tokSlide.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("Refresh at slid IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	if got := spy.touchCalls.Load(); got != 0 {
		t.Fatalf("TouchSession called %d times at slid exact boundary, want 0", got)
	}
	storedAfterSlidReject, _ := spy.GetSession(ctx, "t1", tokSlide.SessionID)
	if !storedAfterSlidReject.LastSeenAt.Equal(expectedTouchedAt) {
		t.Fatalf("LastSeenAt mutated at slid exact boundary: got %v, want %v", storedAfterSlidReject.LastSeenAt, expectedTouchedAt)
	}

	// 3. Dynamic TTLResolver IdleTimeout uses the same exclusive boundary semantics.
	dynSpy := &touchSpyStore{MemoryStore: modid.NewMemoryStore()}
	dynSvc, err := modid.NewService(modid.Config{
		Store:                dynSpy,
		KeyRing:              krMgr,
		Issuer:               "https://id.test",
		Audience:             "api",
		AccessTTL:            1 * time.Hour,
		RefreshTTL:           4 * time.Hour,
		SessionTTL:           2 * time.Hour,
		SessionTouchInterval: 30 * time.Second,
		TTLResolver: func(context.Context, string) modid.TTLPolicy {
			return modid.TTLPolicy{IdleTimeout: 10 * time.Minute}
		},
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dynSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "dyn@example.com", Password: "Password123!",
	}); err != nil {
		t.Fatal(err)
	}
	dynTok, err := dynSvc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "dyn@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(10*time.Minute - time.Nanosecond)
	if _, _, err := dynSvc.VerifySession(ctx, dynTok.SessionToken); err != nil {
		t.Fatalf("dynamic VerifySession at IdleTimeout-1ns: %v", err)
	}
	dynTouchedAt := clk.Now()
	dynSpy.resetTouches()
	clk.Advance(10 * time.Minute)
	if _, _, err := dynSvc.VerifySession(ctx, dynTok.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("dynamic VerifySession at exact IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	if _, err := dynSvc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: dynTok.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("dynamic AccessTokenVerifier at exact IdleTimeout = %v, want ErrUnauthenticated", err)
	}
	if _, err := dynSvc.Refresh(ctx, dynTok.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("dynamic Refresh at exact IdleTimeout = %v, want ErrSessionRevoked", err)
	}
	if got := dynSpy.touchCalls.Load(); got != 0 {
		t.Fatalf("dynamic TouchSession calls on exact boundary = %d, want 0", got)
	}
	dynSess, _ := dynSpy.GetSession(ctx, "t1", dynTok.SessionID)
	if !dynSess.LastSeenAt.Equal(dynTouchedAt) {
		t.Fatalf("dynamic LastSeenAt mutated: got %v, want %v", dynSess.LastSeenAt, dynTouchedAt)
	}
}

func TestVerificationRejectionNeverTouchesSession(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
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

	var cancelInTTLResolver func()
	spy := &touchSpyStore{MemoryStore: modid.NewMemoryStore()}
	svc, err := modid.NewService(modid.Config{
		Store:                spy,
		KeyRing:              krMgr,
		Issuer:               "https://id.test",
		Audience:             "api",
		AccessTTL:            1 * time.Hour,
		RefreshTTL:           4 * time.Hour,
		SessionTTL:           2 * time.Hour,
		IdleTimeout:          30 * time.Minute,
		SessionTouchInterval: 30 * time.Second,
		TTLResolver: func(context.Context, string) modid.TTLPolicy {
			if cancelInTTLResolver != nil {
				cancelInTTLResolver()
			}
			return modid.TTLPolicy{}
		},
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clk,
	})
	if err != nil {
		t.Fatal(err)
	}

	adminCtx := bindTenantUser(t, "t1", "admin-1")
	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "notouch@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}

	assertUntouched := func(t *testing.T, label, sessionID string, wantLastSeen time.Time) {
		t.Helper()
		if got := spy.touchCalls.Load(); got != 0 {
			t.Fatalf("%s: TouchSession called %d times, want 0", label, got)
		}
		sess, err := spy.GetSession(ctx, "t1", sessionID)
		if err != nil {
			t.Fatalf("%s: GetSession: %v", label, err)
		}
		if !sess.LastSeenAt.Equal(wantLastSeen) {
			t.Fatalf("%s: LastSeenAt = %v, want unchanged %v", label, sess.LastSeenAt, wantLastSeen)
		}
	}

	// 1. Pre-canceled context never touches (VerifySession, AccessTokenVerifier, Refresh).
	tokCtx, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "notouch@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	createdAt := clk.Now()
	clk.Advance(5 * time.Minute) // past SessionTouchInterval (30s), well inside IdleTimeout (30m)
	spy.resetTouches()

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := svc.VerifySession(canceledCtx, tokCtx.SessionToken); !errors.Is(err, context.Canceled) {
		t.Fatalf("VerifySession canceled ctx = %v, want context.Canceled", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(canceledCtx, secid.Credential{Kind: secid.BearerKind, Value: tokCtx.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AccessTokenVerifier canceled ctx = %v, want ErrUnauthenticated", err)
	}
	if _, err := svc.Refresh(canceledCtx, tokCtx.RefreshToken, "127.0.0.1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Refresh canceled ctx = %v, want context.Canceled", err)
	}
	assertUntouched(t, "pre-canceled ctx", tokCtx.SessionID, createdAt)

	// 2. Context canceled mid-verification (inside TTLResolver) rejects BEFORE touching.
	midCtx, midCancel := context.WithCancel(ctx)
	cancelInTTLResolver = midCancel
	if _, _, err := svc.VerifySession(midCtx, tokCtx.SessionToken); !errors.Is(err, context.Canceled) {
		t.Fatalf("VerifySession mid-canceled = %v, want context.Canceled", err)
	}
	midCtx2, midCancel2 := context.WithCancel(ctx)
	cancelInTTLResolver = midCancel2
	if _, err := svc.AccessTokenVerifier().Verify(midCtx2, secid.Credential{Kind: secid.BearerKind, Value: tokCtx.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AccessTokenVerifier mid-canceled = %v, want ErrUnauthenticated", err)
	}
	cancelInTTLResolver = nil
	assertUntouched(t, "mid-canceled ctx", tokCtx.SessionID, createdAt)

	// 3. JWT with invalid Actor alongside a live SessionID rejects BEFORE touching.
	now := clk.Now()
	invalidActors := []*scope.PrincipalRef{
		{Kind: secid.PrincipalUser, ID: ""},
		{Kind: "bogus", ID: "actor-1"},
		{Kind: secid.PrincipalUser, ID: acc.ID}, // self-impersonation
	}
	for i, actor := range invalidActors {
		badJWT, err := svc.AccessTokenVerifier().Sign(ctx, authn.TokenClaims{
			Subject:         acc.ID,
			TenantID:        acc.TenantID,
			SessionID:       tokCtx.SessionID,
			AccountRevision: acc.Revision,
			Actor:           actor,
			IssuedAt:        now.Unix(),
			ExpiresAt:       now.Add(15 * time.Minute).Unix(),
		})
		if err != nil {
			t.Fatalf("sign bad actor JWT[%d]: %v", i, err)
		}
		if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: badJWT}); !errors.Is(err, secid.ErrUnauthenticated) {
			t.Fatalf("bad actor JWT[%d] = %v, want ErrUnauthenticated", i, err)
		}
	}
	assertUntouched(t, "invalid actor JWT", tokCtx.SessionID, createdAt)

	// 4. Stale account revision after password change rejects BEFORE touching.
	tokStale, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "notouch@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	staleCreatedAt := clk.Now()
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "Password123!", "Password456!", "", "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	// Re-insert an unrevoked session with stale AccountRevision to isolate the revision check.
	staleSess, _ := spy.GetSession(ctx, "t1", tokStale.SessionID)
	staleSess.Revoked = false
	_ = spy.CreateSession(ctx, staleSess)
	clk.Advance(5 * time.Minute)
	spy.resetTouches()

	if _, _, err := svc.VerifySession(ctx, tokStale.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("VerifySession stale rev = %v, want ErrSessionRevoked", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokStale.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AccessTokenVerifier stale rev = %v, want ErrUnauthenticated", err)
	}
	assertUntouched(t, "stale account revision", tokStale.SessionID, staleCreatedAt)

	// 5. Suspended account rejects BEFORE touching (even on an unrevoked session row).
	tokSusp, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "notouch@example.com", Password: "Password456!",
	})
	if err != nil {
		t.Fatal(err)
	}
	suspCreatedAt := clk.Now()
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, acc.ID, "policy"); err != nil {
		t.Fatal(err)
	}
	suspSess, _ := spy.GetSession(ctx, "t1", tokSusp.SessionID)
	suspSess.Revoked = false
	_ = spy.CreateSession(ctx, suspSess)
	clk.Advance(5 * time.Minute)
	spy.resetTouches()

	if _, _, err := svc.VerifySession(ctx, tokSusp.SessionToken); !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("VerifySession suspended = %v, want ErrAccountSuspended", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tokSusp.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AccessTokenVerifier suspended = %v, want ErrUnauthenticated", err)
	}
	assertUntouched(t, "suspended account", tokSusp.SessionID, suspCreatedAt)

	// Reactivate account for remaining checks.
	if _, err := svc.ActivateAccount(adminCtx, allowAll{}, acc.ID); err != nil {
		t.Fatal(err)
	}

	// 6. Absolute session expiry at exact now == ExpiresAt rejects without touching (IdleTimeout disabled).
	noIdleSpy := &touchSpyStore{MemoryStore: modid.NewMemoryStore()}
	noIdleSvc, err := modid.NewService(modid.Config{
		Store:                noIdleSpy,
		KeyRing:              krMgr,
		Issuer:               "https://id.test",
		Audience:             "api",
		AccessTTL:            2 * time.Hour,
		RefreshTTL:           2 * time.Hour,
		SessionTTL:           1 * time.Hour,
		IdleTimeout:          0,
		SessionTouchInterval: 30 * time.Second,
		PasswordParams:       modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:                clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noIdleSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "absexp@example.com", Password: "Password123!",
	}); err != nil {
		t.Fatal(err)
	}
	absTok, err := noIdleSvc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "absexp@example.com", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	absCreatedAt := clk.Now()
	clk.Advance(1 * time.Hour) // exact ExpiresAt
	noIdleSpy.resetTouches()
	if _, _, err := noIdleSvc.VerifySession(ctx, absTok.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("VerifySession exact ExpiresAt = %v, want ErrSessionRevoked", err)
	}
	if _, err := noIdleSvc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: absTok.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AccessTokenVerifier exact ExpiresAt = %v, want ErrUnauthenticated", err)
	}
	if _, err := noIdleSvc.Refresh(ctx, absTok.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("Refresh exact ExpiresAt = %v, want ErrSessionRevoked", err)
	}
	if got := noIdleSpy.touchCalls.Load(); got != 0 {
		t.Fatalf("TouchSession calls at exact ExpiresAt = %d, want 0", got)
	}
	absSess, _ := noIdleSpy.GetSession(ctx, "t1", absTok.SessionID)
	if !absSess.LastSeenAt.Equal(absCreatedAt) {
		t.Fatalf("LastSeenAt mutated at exact ExpiresAt: got %v, want %v", absSess.LastSeenAt, absCreatedAt)
	}

	// 7. Refresh does not call TouchSession if JWT signing fails after rotation.
	noAutoKey, err := keyring.GenerateKey(keyring.PurposeJWTSigning, keyring.AlgEd25519, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	noAutoStore, err := keyring.NewMemoryStore(noAutoKey)
	if err != nil {
		t.Fatal(err)
	}
	noAutoKR, err := keyring.NewManager(noAutoStore)
	if err != nil {
		t.Fatal(err)
	}
	refSpy := &touchSpyStore{MemoryStore: modid.NewMemoryStore()}
	refSvc, err := modid.NewService(modid.Config{
		Store:                refSpy,
		KeyRing:              noAutoKR,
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
	if _, err := refSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "refsign@example.com", Password: "Password456!",
	}); err != nil {
		t.Fatal(err)
	}
	tokRef, err := refSvc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "refsign@example.com", Password: "Password456!",
	})
	if err != nil {
		t.Fatal(err)
	}
	refCreatedAt := clk.Now()
	clk.Advance(5 * time.Minute)
	if err := noAutoKR.Revoke(ctx, keyring.PurposeJWTSigning, noAutoKey.ID); err != nil {
		t.Fatal(err)
	}
	refSpy.resetTouches()
	if _, err := refSvc.Refresh(ctx, tokRef.RefreshToken, "127.0.0.1"); err == nil {
		t.Fatal("expected Refresh to fail when JWT signing key is revoked")
	}
	if got := refSpy.touchCalls.Load(); got != 0 {
		t.Fatalf("refresh sign failure: TouchSession called %d times, want 0", got)
	}
	refSess, _ := refSpy.GetSession(ctx, "t1", tokRef.SessionID)
	if !refSess.LastSeenAt.Equal(refCreatedAt) {
		t.Fatalf("refresh sign failure: LastSeenAt = %v, want unchanged %v", refSess.LastSeenAt, refCreatedAt)
	}
}
