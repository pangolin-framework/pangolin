package identity_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type errInjectStore struct {
	*modid.MemoryStore
	revokeSessionErr        error
	revokeOtherSessionsErr  error
	revokeAllSessionsErr    error
	revokeFamilyErr         error
	revokeAccountRefreshErr error
	updateTOTPStepErr       error
	advanceRevErr           error
	lastLookupTenant        string
}

func (e *errInjectStore) FindAccountByIdentifier(ctx context.Context, tenantID, identifier string) (modid.Account, error) {
	e.lastLookupTenant = tenantID
	return e.MemoryStore.FindAccountByIdentifier(ctx, tenantID, identifier)
}

func (e *errInjectStore) RevokeSession(ctx context.Context, tenantID, sessionID string) error {
	if e.revokeSessionErr != nil {
		return e.revokeSessionErr
	}
	return e.MemoryStore.RevokeSession(ctx, tenantID, sessionID)
}

func (e *errInjectStore) RevokeOtherSessions(ctx context.Context, tenantID, accountID, keepSessionID string) error {
	if e.revokeOtherSessionsErr != nil {
		return e.revokeOtherSessionsErr
	}
	return e.MemoryStore.RevokeOtherSessions(ctx, tenantID, accountID, keepSessionID)
}

func (e *errInjectStore) RevokeAllAccountSessions(ctx context.Context, tenantID, accountID string) error {
	if e.revokeAllSessionsErr != nil {
		return e.revokeAllSessionsErr
	}
	return e.MemoryStore.RevokeAllAccountSessions(ctx, tenantID, accountID)
}

func (e *errInjectStore) RevokeRefreshFamily(ctx context.Context, familyID string) error {
	if e.revokeFamilyErr != nil {
		return e.revokeFamilyErr
	}
	return e.MemoryStore.RevokeRefreshFamily(ctx, familyID)
}

func (e *errInjectStore) RevokeAccountRefreshTokens(ctx context.Context, tenantID, accountID, keepSessionID string) error {
	if e.revokeAccountRefreshErr != nil {
		return e.revokeAccountRefreshErr
	}
	return e.MemoryStore.RevokeAccountRefreshTokens(ctx, tenantID, accountID, keepSessionID)
}

func (e *errInjectStore) UpdateLastTOTPStep(ctx context.Context, tenantID, accountID string, step int64) error {
	if e.updateTOTPStepErr != nil {
		return e.updateTOTPStepErr
	}
	return e.MemoryStore.UpdateLastTOTPStep(ctx, tenantID, accountID, step)
}

func (e *errInjectStore) AdvanceSessionRevision(ctx context.Context, tenantID, accountID, sessionID string, expectedRev, newRev int64) error {
	if e.advanceRevErr != nil {
		return e.advanceRevErr
	}
	return e.MemoryStore.AdvanceSessionRevision(ctx, tenantID, accountID, sessionID, expectedRev, newRev)
}

func TestConcurrentTOTPReplayRace(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	krMgr, enc := newKeyRing(t)
	mem := modid.NewMemoryStore()

	svc, err := modid.NewService(modid.Config{
		Store:          mem,
		KeyRing:        krMgr,
		Encryptor:      enc,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}

	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "race@example.com", Username: "raceuser", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	enr, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin")
	if err != nil {
		t.Fatal(err)
	}
	initCode, _, err := modid.GenerateTOTPCode(enr.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, initCode); err != nil {
		t.Fatal(err)
	}

	now = now.Add(30 * time.Second)
	loginCode, _, err := modid.GenerateTOTPCode(enr.Secret, now)
	if err != nil {
		t.Fatal(err)
	}

	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount atomic.Int32
	var replayCount atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.Login(ctx, modid.LoginRequest{
				TenantID:   "t1",
				Identifier: "raceuser",
				Password:   "Password123!",
				TOTPCode:   loginCode,
			})
			if err == nil {
				okCount.Add(1)
			} else if errors.Is(err, modid.ErrInvalidTOTP) {
				replayCount.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 1 || replayCount.Load() != workers-1 {
		t.Fatalf("concurrent TOTP replay: ok=%d replay=%d, want 1 and %d", okCount.Load(), replayCount.Load(), workers-1)
	}
}

func TestTOTPLiveOverwriteBlockedAndPendingPromotion(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	krMgr, enc := newKeyRing(t)
	inj := &errInjectStore{MemoryStore: modid.NewMemoryStore()}

	svc, err := modid.NewService(modid.Config{
		Store:          inj,
		KeyRing:        krMgr,
		Encryptor:      enc,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "totp@example.com", Username: "totpuser", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Enroll stores only PendingTOTPSecretEnc; live TOTPSecretEnc stays empty until confirmed.
	enr, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := svc.GetAccount(ctx, "t1", acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.TOTPEnabled || stored.TOTPSecretEnc != "" || stored.PendingTOTPSecretEnc == "" {
		t.Fatalf("pending TOTP state unexpected: enabled=%v live=%q pending=%q", stored.TOTPEnabled, stored.TOTPSecretEnc, stored.PendingTOTPSecretEnc)
	}

	code1, _, err := modid.GenerateTOTPCode(enr.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, code1); err != nil {
		t.Fatal(err)
	}
	stored, _ = svc.GetAccount(ctx, "t1", acc.ID)
	if !stored.TOTPEnabled || stored.TOTPSecretEnc == "" || stored.PendingTOTPSecretEnc != "" {
		t.Fatalf("confirmed TOTP state unexpected: enabled=%v live=%q pending=%q", stored.TOTPEnabled, stored.TOTPSecretEnc, stored.PendingTOTPSecretEnc)
	}

	// Re-enrolling or re-confirming while active must fail closed with ErrConflict.
	if _, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin"); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("EnrollTOTP while enabled = %v, want ErrConflict", err)
	}
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, code1); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("ConfirmTOTP while enabled = %v, want ErrConflict", err)
	}

	// Store DB error from UpdateLastTOTPStep fails closed during Login.
	now = now.Add(30 * time.Second)
	code2, _, _ := modid.GenerateTOTPCode(enr.Secret, now)
	dbErr := errors.New("totp step db failure")
	inj.updateTOTPStepErr = dbErr
	if _, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "totpuser", Password: "Password123!", TOTPCode: code2,
	}); !errors.Is(err, dbErr) {
		t.Fatalf("Login UpdateLastTOTPStep DB error = %v, want %v", err, dbErr)
	}
	inj.updateTOTPStepErr = nil
}

func TestUsernameEmailCollisionAndGlobalTenantLookup(t *testing.T) {
	ctx := context.Background()
	krMgr, _ := newKeyRing(t)
	inj := &errInjectStore{MemoryStore: modid.NewMemoryStore()}

	svc, err := modid.NewService(modid.Config{
		Store:          inj,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		Uniqueness:     modid.UniquenessGlobal,
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Reject username containing '@' unless equal to email (Register & CreateExternalAccount).
	if _, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "attacker@example.com", Username: "victim@example.com", Password: "Password123!",
	}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("Register mismatched @ username = %v, want ErrInvalid", err)
	}
	if _, err := svc.CreateExternalAccount(ctx, "t1", "attacker@example.com", "victim@example.com", "Bad"); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("CreateExternalAccount mismatched @ username = %v, want ErrInvalid", err)
	}
	if _, err := svc.CreateExternalAccount(ctx, "t1", "not-an-email", "okuser", "Bad"); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("CreateExternalAccount invalid email = %v, want ErrInvalid", err)
	}
	if _, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "user@example.com", Username: strings.Repeat("u", 256), Password: "Password123!",
	}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("Register long username = %v, want ErrInvalid", err)
	}

	// Allowed when username matches email case-insensitively.
	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "same@example.com", Username: "SAME@EXAMPLE.COM", Password: "Password123!",
	})
	if err != nil || acc.ID == "" {
		t.Fatalf("Register username==email = (%+v, %v)", acc, err)
	}

	// Explicit TenantID in UniquenessGlobal must be preserved in Store lookup.
	if _, err := svc.Login(ctx, modid.LoginRequest{
		TenantID: "t1", Identifier: "same@example.com", Password: "Password123!",
	}); err != nil {
		t.Fatalf("global login with explicit tenant = %v", err)
	}
	if inj.lastLookupTenant != "t1" {
		t.Fatalf("lastLookupTenant = %q, want t1", inj.lastLookupTenant)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{
		Identifier: "same@example.com", Password: "Password123!",
	}); err != nil {
		t.Fatalf("global login without tenant = %v", err)
	}
	if inj.lastLookupTenant != "" {
		t.Fatalf("lastLookupTenant = %q, want empty", inj.lastLookupTenant)
	}

	// Empty identifier in FindAccountByIdentifier returns ErrNotFound.
	if _, err := inj.FindAccountByIdentifier(ctx, "t1", "   "); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("FindAccountByIdentifier blank = %v, want ErrNotFound", err)
	}
}

func TestSessionRefreshRevisionRevocationErrorsAndMFAAssurance(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	krMgr, enc := newKeyRing(t)
	inj := &errInjectStore{MemoryStore: modid.NewMemoryStore()}
	race := &raceRefreshStore{MemoryStore: inj.MemoryStore}
	_ = race

	var hookedSessions []string
	svc, err := modid.NewService(modid.Config{
		Store:          inj,
		KeyRing:        krMgr,
		Encryptor:      enc,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
		OnSessionRevoked: func(_ context.Context, _, _, sid string) {
			hookedSessions = append(hookedSessions, sid)
		},
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	adminAcc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "admin@example.com", Username: "admin", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	adminCtx := bindAdmin(t, "t1", adminAcc.ID)

	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "mfa@example.com", Username: "mfauser", Password: "Password123!",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Medium #14: Session created BEFORE enabling TOTP must NOT gain "mfa" assurance after TOTP enrollment!
	preMFATok, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "mfauser", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	enr, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin")
	if err != nil {
		t.Fatal(err)
	}
	code1, _, _ := modid.GenerateTOTPCode(enr.Secret, now)
	if _, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, code1); err != nil {
		t.Fatal(err)
	}
	sv := svc.SessionVerifier()
	preRes, err := sv.Verify(ctx, secid.Credential{Kind: secid.SessionKind, Value: preMFATok.SessionToken})
	if err != nil {
		t.Fatalf("pre-MFA session verify failed: %v", err)
	}
	if slices.Contains(preRes.Assurances, "mfa") {
		t.Fatalf("pre-MFA session must NOT gain mfa assurance: %v", preRes.Assurances)
	}
	preRefreshed, err := svc.Refresh(ctx, preMFATok.RefreshToken, "1.1.1.1")
	if err != nil {
		t.Fatalf("pre-MFA refresh failed: %v", err)
	}
	preJWTRes, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: preRefreshed.AccessToken})
	if err != nil {
		t.Fatalf("pre-MFA refreshed JWT verify failed: %v", err)
	}
	if slices.Contains(preJWTRes.Assurances, "mfa") {
		t.Fatalf("pre-MFA refreshed JWT must NOT gain mfa assurance: %v", preJWTRes.Assurances)
	}

	// High #6: RevokeSession must also revoke that session's refresh tokens.
	if err := svc.RevokeSession(ctx, "t1", acc.ID, preMFATok.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(ctx, preRefreshed.RefreshToken, "1.1.1.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("refresh after RevokeSession = %v, want ErrSessionRevoked", err)
	}

	// Login WITH MFA -> session and refreshed JWT both include "mfa".
	now = now.Add(30 * time.Second)
	code2, _, _ := modid.GenerateTOTPCode(enr.Secret, now)
	mfaTok, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "mfauser", Password: "Password123!", TOTPCode: code2})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := svc.WebAuthnSessionVerified(ctx, "t1", acc.ID, mfaTok.SessionID); err != nil || ok {
		t.Fatal("TOTP upgraded to WebAuthn", err)
	}
	mfaRes, err := sv.Verify(ctx, secid.Credential{Kind: secid.SessionKind, Value: mfaTok.SessionToken})
	if err != nil || !slices.Contains(mfaRes.Assurances, "mfa") {
		t.Fatalf("MFA session assurances = (%+v, %v), want mfa", mfaRes, err)
	}
	mfaRefreshed, err := svc.Refresh(ctx, mfaTok.RefreshToken, "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	mfaJWTRes, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: mfaRefreshed.AccessToken})
	if err != nil || !slices.Contains(mfaJWTRes.Assurances, "mfa") {
		t.Fatalf("MFA refreshed JWT assurances = (%+v, %v), want mfa", mfaJWTRes, err)
	}

	// High #6: Revocation errors in ChangePassword / SuspendAccount / Refresh are never discarded.
	boom := errors.New("revocation store boom")
	inj.advanceRevErr = boom
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "Password123!", "Password456!", mfaTok.SessionID, "1.1.1.1"); !errors.Is(err, boom) {
		t.Fatalf("ChangePassword advanceRevErr = %v, want %v", err, boom)
	}
	inj.advanceRevErr = nil

	// Password was updated to Password456! and revision incremented to 2; mfaTok still had revision 1 -> stale revision rejected!
	if _, _, err := svc.VerifySession(ctx, mfaTok.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("VerifySession with stale account_revision = %v, want ErrSessionRevoked", err)
	}
	if _, err := svc.Refresh(ctx, mfaRefreshed.RefreshToken, "1.1.1.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("Refresh with stale account_revision = %v, want ErrSessionRevoked", err)
	}

	// ChangePassword propagates RevokeOtherSessions and RevokeAccountRefreshTokens errors.
	inj.revokeOtherSessionsErr = boom
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "Password456!", "Password789!", "", "1.1.1.1"); !errors.Is(err, boom) {
		t.Fatalf("ChangePassword revokeOtherSessionsErr = %v, want %v", err, boom)
	}
	inj.revokeOtherSessionsErr = nil

	inj.revokeAccountRefreshErr = boom
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "Password789!", "Password999!", "", "1.1.1.1"); !errors.Is(err, boom) {
		t.Fatalf("ChangePassword revokeAccountRefreshErr = %v, want %v", err, boom)
	}
	inj.revokeAccountRefreshErr = nil

	// SuspendAccount propagates revocation errors and enforces strict state transitions (Medium #17).
	inj.revokeAllSessionsErr = boom
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, acc.ID, "test"); !errors.Is(err, boom) {
		t.Fatalf("SuspendAccount revokeAllSessionsErr = %v, want %v", err, boom)
	}
	inj.revokeAllSessionsErr = nil

	// Already suspended -> second SuspendAccount must fail with ErrInvalid.
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, acc.ID, "again"); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("SuspendAccount on suspended = %v, want ErrInvalid", err)
	}
	// Reactivate succeeds, second ActivateAccount must fail with ErrInvalid.
	if _, err := svc.ActivateAccount(adminCtx, allowAll{}, acc.ID); err != nil {
		t.Fatalf("ActivateAccount = %v", err)
	}
	if _, err := svc.ActivateAccount(adminCtx, allowAll{}, acc.ID); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("ActivateAccount on active = %v, want ErrInvalid", err)
	}

	// SuspendAccount propagates RevokeAccountRefreshTokens error too.
	inj.revokeAccountRefreshErr = boom
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, acc.ID, "test2"); !errors.Is(err, boom) {
		t.Fatalf("SuspendAccount revokeAccountRefreshErr = %v, want %v", err, boom)
	}
	inj.revokeAccountRefreshErr = nil
	_, _ = svc.ActivateAccount(adminCtx, allowAll{}, acc.ID)

	// Replay branch joins revocation error with ErrRefreshReplay.
	now = now.Add(30 * time.Second)
	code3, _, _ := modid.GenerateTOTPCode(enr.Secret, now)
	tokR, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "mfauser", Password: "Password999!", TOTPCode: code3})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(ctx, tokR.RefreshToken, "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	inj.revokeFamilyErr = boom
	_, err = svc.Refresh(ctx, tokR.RefreshToken, "1.1.1.1")
	if !errors.Is(err, modid.ErrRefreshReplay) || !errors.Is(err, boom) {
		t.Fatalf("Refresh replay with revoke error = %v, want both ErrRefreshReplay and boom", err)
	}
	inj.revokeFamilyErr = nil

	// Concurrent !rotated branch invokes OnSessionRevoked hook AND joins revocation errors.
	var raceHooked []string
	raceMem := &raceRefreshStore{MemoryStore: modid.NewMemoryStore(), forceNotRotated: true}
	raceSvc, err := modid.NewService(modid.Config{
		Store:          raceMem,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
		OnSessionRevoked: func(_ context.Context, _, _, sid string) {
			raceHooked = append(raceHooked, sid)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raceSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "race2@example.com", Username: "race2", Password: "Password123!",
	}); err != nil {
		t.Fatal(err)
	}
	rtok, err := raceSvc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "race2", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raceSvc.Refresh(ctx, rtok.RefreshToken, "1.1.1.1"); !errors.Is(err, modid.ErrRefreshReplay) {
		t.Fatalf("race Refresh = %v, want ErrRefreshReplay", err)
	}
	if !slices.Contains(raceHooked, rtok.SessionID) {
		t.Fatalf("concurrent !rotated branch did not invoke OnSessionRevoked, got %v", raceHooked)
	}
}

func TestImpersonationMandatoryAuditAndActorSuspension(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	krMgr, _ := newKeyRing(t)
	mem := modid.NewMemoryStore()

	// Service with nil ImpersonationAudit must fail closed!
	noAuditSvc, err := modid.NewService(modid.Config{
		Store:          mem,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	adminAcc, _ := noAuditSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "adm@example.com", Username: "adm", Password: "Password123!",
	})
	targetAcc, _ := noAuditSvc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1", Email: "usr@example.com", Username: "usr", Password: "Password123!",
	})
	adminCtx := bindAdmin(t, "t1", adminAcc.ID)
	if _, err := noAuditSvc.Impersonate(adminCtx, allowAll{}, targetAcc.ID, "ticket #1"); !errors.Is(err, secid.ErrImpersonationAuditFailed) {
		t.Fatalf("Impersonate with nil ImpersonationAudit = %v, want ErrImpersonationAuditFailed", err)
	}

	// With ImpersonationAudit configured: suspending actor immediately invalidates impersonation JWT!
	svc, err := modid.NewService(modid.Config{
		Store:          mem,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	impTok, err := svc.Impersonate(adminCtx, allowAll{}, targetAcc.ID, "ticket #2")
	if err != nil {
		t.Fatalf("Impersonate: %v", err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: impTok}); err != nil {
		t.Fatalf("impersonation JWT verify before actor suspend: %v", err)
	}
	// Suspend the acting admin -> impersonation JWT must immediately fail!
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, adminAcc.ID, "compromised admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: impTok}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("impersonation JWT must fail after actor suspension, got %v", err)
	}
}

func TestVerifyPasswordCapsAndPasswordlessLoginTimingGuard(t *testing.T) {
	ctx := context.Background()
	krMgr, _ := newKeyRing(t)
	mem := modid.NewMemoryStore()

	// Oversized password in VerifyPassword -> ErrInvalid (even when encoded hash is empty).
	if ok, err := modid.VerifyPassword(strings.Repeat("a", 1025), "$argon2id$v=19$m=8192,t=1,p=1$c2FsdA$a2V5"); ok || !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("VerifyPassword oversized password = (%v, %v), want (false, ErrInvalid)", ok, err)
	}
	if ok, err := modid.VerifyPassword(strings.Repeat("a", 1025), ""); ok || !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("VerifyPassword oversized password with empty hash = (%v, %v), want (false, ErrInvalid)", ok, err)
	}
	// Parallelism > 255 (previously truncated uint8(257)==1!) -> ErrInvalid.
	badPHCs := []string{
		"$argon2id$v=19$m=8192,t=1,p=256$c2FsdA$a2V5",
		"$argon2id$v=19$m=8192,t=1,p=257$c2FsdA$a2V5",
		"$argon2id$v=19junk$m=8192,t=1,p=1$c2FsdA$a2V5",
		"$argon2id$v=19$m=8192,m=8192,t=1,p=1$c2FsdA$a2V5",
		"$argon2id$v=19$m=8192,t=1$c2FsdA$a2V5",
		"$argon2id$v=19$m=99999999,t=1,p=1$c2FsdA$a2V5",
		"$argon2id$v=19$m=8192,t=999,p=1$c2FsdA$a2V5",
		"prefix$argon2id$v=19$m=8192,t=1,p=1$c2FsdA$a2V5",
	}
	for i, phc := range badPHCs {
		if ok, err := modid.VerifyPassword("Password123!", phc); ok || !errors.Is(err, modid.ErrInvalid) {
			t.Fatalf("badPHCs[%d] %q = (%v, %v), want (false, ErrInvalid)", i, phc, ok, err)
		}
	}

	// Passwordless external account login fails with ErrInvalidCredentials (and runs dummy Argon2id check).
	svc, err := modid.NewService(modid.Config{
		Store:          mem,
		KeyRing:        krMgr,
		Issuer:         "https://id.test",
		Audience:       "api",
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateExternalAccount(ctx, "t1", "extonly@example.com", "extonly", "Ext"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "extonly", Password: "Password123!"}); !errors.Is(err, modid.ErrInvalidCredentials) {
		t.Fatalf("passwordless Login = %v, want ErrInvalidCredentials", err)
	}
}
