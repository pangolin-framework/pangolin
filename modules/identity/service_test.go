package identity_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type staticTenant struct{}

func (staticTenant) Kinds() []string { return []string{"tenant"} }
func (staticTenant) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (staticTenant) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindAdmin(t *testing.T, tenantID, adminID string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: adminID}, tenantID, true
	}, staticTenant{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestIdentityFullLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	krStore, _ := keyring.NewMemoryStore()
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := keyring.NewAESGCMEncryptor(krMgr, true)

	var impersonationAudited bool
	svc, err := modid.NewService(modid.Config{
		Store:           modid.NewMemoryStore(),
		KeyRing:         krMgr,
		Encryptor:       enc,
		Issuer:          "https://id.pangolin.local",
		Audience:        "pangolin-api",
		RequireApproval: true,
		PasswordParams:  modid.PasswordParams{MemoryKiB: 16 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:           clock.Func(func() time.Time { return now }),
		ImpersonationAudit: func(_ context.Context, actor, target scope.PrincipalRef, tenant, reason string) error {
			impersonationAudited = true
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Register enters pending approval queue.
	acc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID:    "t1",
		Email:       "alice@example.com",
		Username:    "alice",
		DisplayName: "Alice",
		Password:    "S3cur3P@ssword!",
	})
	if err != nil || acc.State != modid.StatePending {
		t.Fatalf("Register = (%+v, %v), want pending", acc, err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "S3cur3P@ssword!"}); !errors.Is(err, modid.ErrAccountPending) {
		t.Fatalf("pending Login = %v, want ErrAccountPending", err)
	}

	// 2. Admin approves account (create an active admin account so actor verification passes).
	adminAcc, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1",
		Email:    "admin@example.com",
		Username: "admin",
		Password: "AdminPassword123!",
	})
	if err != nil {
		t.Fatal(err)
	}
	bootstrapCtx := bindAdmin(t, "t1", "bootstrap-admin")
	if _, err := svc.ApproveAccount(bootstrapCtx, allowAll{}, adminAcc.ID); err != nil {
		t.Fatal(err)
	}
	adminCtx := bindAdmin(t, "t1", adminAcc.ID)
	acc, err = svc.ApproveAccount(adminCtx, allowAll{}, acc.ID)
	if err != nil || acc.State != modid.StateActive {
		t.Fatalf("ApproveAccount = (%+v, %v)", acc, err)
	}

	// 3. Login succeeds, minting JWT + Session + Refresh Token.
	toks1, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice@example.com", Password: "S3cur3P@ssword!", ClientIP: "198.51.100.1"})
	if err != nil || toks1.AccessToken == "" || toks1.RefreshToken == "" || toks1.SessionToken == "" {
		t.Fatalf("Login = (%+v, %v)", toks1, err)
	}

	// Both Access JWT and Session token verify via identity.Pipeline.
	pipe, err := secid.NewPipeline(svc.AccessTokenVerifier(), svc.SessionVerifier())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pipe.Authenticate(ctx, toks1.AccessToken); err != nil {
		t.Fatalf("Authenticate JWT: %v", err)
	}
	if _, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.SessionKind, Value: toks1.SessionToken}); err != nil {
		t.Fatalf("Authenticate Session: %v", err)
	}

	// 4. Refresh rotation + replay detection revokes entire family!
	toks2, err := svc.Refresh(ctx, toks1.RefreshToken, "198.51.100.1")
	if err != nil || toks2.RefreshToken == toks1.RefreshToken {
		t.Fatalf("Refresh = (%+v, %v)", toks2, err)
	}
	// Replay old toks1.RefreshToken -> triggers family revocation!
	if _, err := svc.Refresh(ctx, toks1.RefreshToken, "198.51.100.99"); !errors.Is(err, modid.ErrRefreshReplay) {
		t.Fatalf("replay Refresh = %v, want ErrRefreshReplay", err)
	}
	// Newly rotated toks2.RefreshToken AND session are now revoked too!
	if _, err := svc.Refresh(ctx, toks2.RefreshToken, "198.51.100.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("family token after replay = %v, want ErrSessionRevoked", err)
	}
	if _, err := pipe.Authenticate(ctx, toks2.AccessToken); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("JWT after session revocation = %v, want ErrUnauthenticated", err)
	}

	// 5. TOTP enrollment, confirmation, login with TOTP & recovery code, replay rejection.
	enr, err := svc.EnrollTOTP(ctx, "t1", acc.ID, "panGOlin")
	if err != nil || enr.Secret == "" {
		t.Fatalf("EnrollTOTP = (%+v, %v)", enr, err)
	}
	code1, _, err := modid.GenerateTOTPCode(enr.Secret, now)
	if err != nil {
		t.Fatal(err)
	}
	recoveryCodes, err := svc.ConfirmTOTP(ctx, "t1", acc.ID, code1)
	if err != nil || len(recoveryCodes) != 8 {
		t.Fatalf("ConfirmTOTP = (%v, %v)", recoveryCodes, err)
	}
	// Login without TOTP fails with ErrTOTPRequired.
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "S3cur3P@ssword!"}); !errors.Is(err, modid.ErrTOTPRequired) {
		t.Fatalf("Login without TOTP = %v, want ErrTOTPRequired", err)
	}
	// Reusing exact same TOTP code1 at same step fails replay check.
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "S3cur3P@ssword!", TOTPCode: code1}); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("TOTP replay = %v, want ErrInvalidTOTP", err)
	}
	// Next 30s window succeeds.
	now = now.Add(30 * time.Second)
	code2, _, _ := modid.GenerateTOTPCode(enr.Secret, now)
	sA, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "S3cur3P@ssword!", TOTPCode: code2})
	if err != nil {
		t.Fatalf("Login with TOTP: %v", err)
	}
	// Login with single-use recovery code succeeds once, fails second time.
	sB, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "S3cur3P@ssword!", RecoveryCode: recoveryCodes[0]})
	if err != nil {
		t.Fatalf("Login with recovery code: %v", err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "alice", Password: "S3cur3P@ssword!", RecoveryCode: recoveryCodes[0]}); !errors.Is(err, modid.ErrInvalidTOTP) {
		t.Fatalf("reused recovery code = %v, want ErrInvalidTOTP", err)
	}

	// 6. Password change revokes other sessions (sB) while keeping sA (both SessionToken and Access JWT)!
	if _, err := svc.ChangePassword(ctx, "t1", acc.ID, "S3cur3P@ssword!", "N3wS3cur3P@ss!", sA.SessionID, "198.51.100.1"); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, sA.SessionToken); err != nil {
		t.Fatalf("kept session sA revoked unexpectedly: %v", err)
	}
	if _, err := pipe.Authenticate(ctx, sA.AccessToken); err != nil {
		t.Fatalf("kept session sA access JWT revoked unexpectedly: %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, sB.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("other session sB still valid after password change: %v", err)
	}
	if _, err := pipe.Authenticate(ctx, sB.AccessToken); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("other session sB access JWT still valid after password change: %v", err)
	}

	// 7. Impersonation mints Actor+Subject JWT and audits.
	impTok, err := svc.Impersonate(adminCtx, allowAll{}, acc.ID, "debug ticket #99")
	if err != nil || !impersonationAudited {
		t.Fatalf("Impersonate = (%q, %v) audited=%v", impTok, err, impersonationAudited)
	}
	impCtx, err := pipe.Authenticate(ctx, impTok)
	if err != nil {
		t.Fatalf("Authenticate impersonation JWT: %v", err)
	}
	actor, ok := secid.Actor(impCtx)
	if !ok || actor.ID != adminAcc.ID {
		t.Fatalf("Actor = (%+v, %v)", actor, ok)
	}

	// 8. Instant suspension immediately invalidates existing JWTs & sessions.
	if _, err := svc.SuspendAccount(adminCtx, allowAll{}, acc.ID, "abuse"); err != nil {
		t.Fatalf("SuspendAccount: %v", err)
	}
	if _, err := pipe.Authenticate(ctx, impTok); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("JWT accepted after instant suspension: %v", err)
	}
	if _, _, err := svc.VerifySession(ctx, sA.SessionToken); err == nil {
		t.Fatal("Session accepted after instant suspension")
	}

	events, err := svc.ListSecurityEvents(ctx, "t1", acc.ID, 50)
	if err != nil || len(events) < 5 {
		t.Fatalf("ListSecurityEvents = (%d, %v)", len(events), err)
	}
}
