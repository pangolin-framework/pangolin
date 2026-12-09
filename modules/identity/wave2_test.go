package identity_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type mapAuthorizer map[string]bool

func (m mapAuthorizer) Authorize(_ context.Context, perm string) error {
	if m[perm] {
		return nil
	}
	return scope.ErrDenied
}

func bindTenantUser(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: userID}, tenantID, true
	})
	bctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	return bctx
}

func newTestKeyRing(t *testing.T) (keyring.KeyRing, keyring.EnvelopeEncryptor) {
	t.Helper()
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
	return krMgr, enc
}

func TestIdentityOptionalEmailInitialStateAndProfileLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	krMgr, enc := newTestKeyRing(t)

	var deletedHookCalled []string
	var revokedHookCalled []string
	var hookErr error
	store := modid.NewMemoryStore()

	svc, err := modid.NewService(modid.Config{
		Store:              store,
		KeyRing:            krMgr,
		Encryptor:          enc,
		Issuer:             "https://id.test",
		Audience:           "api",
		AllowOptionalEmail: true,
		RequireApproval:    true,
		Permissions: &modid.PermissionCodes{
			AccountsRead:   "users:read",
			AccountsManage: "users:write",
			Impersonate:    "users:impersonate",
		},
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			return nil
		},
		OnSessionRevoked: func(_ context.Context, tenantID, accountID, sessionID string) {
			revokedHookCalled = append(revokedHookCalled, tenantID+":"+accountID+":"+sessionID)
		},
		OnAccountDeleted: func(_ context.Context, tenantID, accountID string) error {
			if hookErr != nil {
				return hookErr
			}
			deletedHookCalled = append(deletedHookCalled, tenantID+":"+accountID)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Multiple empty-email accounts coexist with unique usernames; InitialState overrides RequireApproval.
	u1, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID:     "t1",
		Username:     "admin_local",
		DisplayName:  "Admin One",
		Password:     "Password123!",
		InitialState: modid.StateActive,
	})
	if err != nil || u1.Email != "" || u1.State != modid.StateActive {
		t.Fatalf("Register u1 = (%+v, %v)", u1, err)
	}
	u2, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID:     "t1",
		Username:     "ops_local",
		DisplayName:  "Ops Two",
		Password:     "Password123!",
		InitialState: modid.StateActive,
	})
	if err != nil || u2.Email != "" {
		t.Fatalf("Register u2 = (%+v, %v)", u2, err)
	}
	// Duplicate username rejected, '@' in empty-email username rejected, invalid InitialState rejected.
	if _, err := svc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Username: "admin_local", Password: "Password123!"}); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("dup username err = %v, want ErrConflict", err)
	}
	if _, err := svc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Username: "bad@name", Password: "Password123!"}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("username with @ err = %v, want ErrInvalid", err)
	}
	if _, err := svc.Register(ctx, modid.RegisterRequest{TenantID: "t1", Username: "badstate", Password: "Password123!", InitialState: modid.StateRejected}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("invalid InitialState err = %v, want ErrInvalid", err)
	}

	// CreateExternalAccountWithOptions supports empty email and InitialState override.
	ext1, err := svc.CreateExternalAccountWithOptions(ctx, modid.ExternalAccountRequest{
		TenantID:     "t1",
		Username:     "ext_no_email",
		DisplayName:  "Ext User",
		InitialState: modid.StateActive,
	})
	if err != nil || ext1.Email != "" || ext1.State != modid.StateActive {
		t.Fatalf("CreateExternalAccountWithOptions = (%+v, %v)", ext1, err)
	}
	if _, err := svc.CreateExternalAccountWithOptions(ctx, modid.ExternalAccountRequest{TenantID: "t1", Username: "ext_bad", InitialState: modid.StateSuspended}); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("ext invalid InitialState err = %v", err)
	}

	// EnrollTOTP falls back to Username when Email is empty.
	enr, err := svc.EnrollTOTP(ctx, "t1", u1.ID, "panGOlin")
	if err != nil || !strings.Contains(enr.URI, "admin_local") {
		t.Fatalf("EnrollTOTP empty email = (%+v, %v)", enr, err)
	}

	// 2. Login u1, then UpdateProfile does NOT invalidate active session/JWT!
	tok1, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "admin_local", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	newEmail := "admin1@example.com"
	updated, err := svc.UpdateProfile(ctx, "t1", u1.ID, "Admin Renamed", &newEmail)
	if err != nil || updated.DisplayName != "Admin Renamed" || updated.Email != "admin1@example.com" || updated.Revision != u1.Revision {
		t.Fatalf("UpdateProfile = (%+v, %v)", updated, err)
	}
	if _, _, err := svc.VerifySession(ctx, tok1.SessionToken); err != nil {
		t.Fatalf("session invalidated after UpdateProfile: %v", err)
	}
	// Duplicate email update fails with ErrConflict; invalid email fails with ErrInvalid.
	if _, err := svc.UpdateProfile(ctx, "t1", u2.ID, "Ops", &newEmail); !errors.Is(err, modid.ErrConflict) {
		t.Fatalf("dup email UpdateProfile err = %v, want ErrConflict", err)
	}
	badEmail := "not-an-email"
	if _, err := svc.UpdateProfile(ctx, "t1", u2.ID, "Ops", &badEmail); !errors.Is(err, modid.ErrInvalid) {
		t.Fatalf("invalid email UpdateProfile err = %v, want ErrInvalid", err)
	}
	// Clearing email back to empty is allowed when AllowOptionalEmail=true and username has no '@'.
	empty := ""
	cleared, err := svc.UpdateProfile(ctx, "t1", u1.ID, "Admin Back", &empty)
	if err != nil || cleared.Email != "" {
		t.Fatalf("clear email = (%+v, %v)", cleared, err)
	}
	// Nil email updates display name only.
	onlyName, err := svc.UpdateProfile(ctx, "t1", u1.ID, "Admin Final", nil)
	if err != nil || onlyName.DisplayName != "Admin Final" {
		t.Fatalf("nil email UpdateProfile = (%+v, %v)", onlyName, err)
	}

	// 3. Custom PermissionCodes enforced on ListAccounts, AdminUpdateAccount, ResetPassword, DeleteAccount, Impersonate.
	adminCtx := bindTenantUser(t, "t1", u1.ID)
	defaultPermAuthz := mapAuthorizer{modid.PermissionAccountsManage: true, modid.PermissionAccountsRead: true}
	if _, err := svc.ListAccounts(adminCtx, defaultPermAuthz, ""); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListAccounts should enforce overridden perm, got %v", err)
	}
	customAuthz := mapAuthorizer{"users:read": true, "users:write": true, "users:impersonate": true}
	if list, err := svc.ListAccounts(adminCtx, customAuthz, ""); err != nil || len(list) != 3 {
		t.Fatalf("ListAccounts custom perm = (%d, %v)", len(list), err)
	}
	u2Email := "ops2@example.com"
	if admUpd, err := svc.AdminUpdateAccount(adminCtx, customAuthz, u2.ID, "Ops Admin", &u2Email); err != nil || admUpd.Email != u2Email {
		t.Fatalf("AdminUpdateAccount = (%+v, %v)", admUpd, err)
	}
	impTok, err := svc.Impersonate(adminCtx, customAuthz, u2.ID, "support")
	if err != nil {
		t.Fatalf("Impersonate custom perm: %v", err)
	}
	pipe, err := secid.NewPipeline(svc.AccessTokenVerifier())
	if err != nil {
		t.Fatal(err)
	}
	impAuthCtx, err := pipe.Authenticate(ctx, impTok)
	if err != nil {
		t.Fatal(err)
	}
	impResolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: u2.ID}, "t1", true
	})
	impCtx, err := impResolver.Bind(impAuthCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	// 4. ResetPassword & ResetPasswordSystem revoke existing sessions and bump revision.
	tok2, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "ops_local", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	// Impersonated caller cannot ResetPassword or DeleteAccount.
	if _, err := svc.ResetPassword(impCtx, customAuthz, u2.ID, "BlockedPass123!"); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated ResetPassword = %v", err)
	}
	if err := svc.DeleteAccount(impCtx, customAuthz, u2.ID); !errors.Is(err, secid.ErrImpersonationDenied) {
		t.Fatalf("impersonated DeleteAccount = %v", err)
	}
	resetAcc, err := svc.ResetPassword(adminCtx, customAuthz, u2.ID, "NewStrongPass999!")
	if err != nil || resetAcc.Revision != u2.Revision+1 {
		t.Fatalf("ResetPassword = (%+v, %v)", resetAcc, err)
	}
	if _, _, err := svc.VerifySession(ctx, tok2.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("session after ResetPassword = %v, want ErrSessionRevoked", err)
	}
	if _, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "ops_local", Password: "NewStrongPass999!"}); err != nil {
		t.Fatalf("login with reset password: %v", err)
	}
	if _, err := svc.ResetPasswordSystem(ctx, "t1", u2.ID, "SystemReset888!"); err != nil {
		t.Fatalf("ResetPasswordSystem: %v", err)
	}

	// 5. DeleteAccount honors OnAccountDeleted error and deletes cleanly when hook succeeds.
	hookErr = errors.New("cleanup failed")
	if err := svc.DeleteAccount(adminCtx, customAuthz, u2.ID); !errors.Is(err, hookErr) {
		t.Fatalf("DeleteAccount hook fail = %v", err)
	}
	hookErr = nil
	if err := svc.DeleteAccount(adminCtx, customAuthz, u2.ID); err != nil {
		t.Fatalf("DeleteAccount = %v", err)
	}
	if _, err := svc.GetAccount(ctx, "t1", u2.ID); !errors.Is(err, modid.ErrNotFound) {
		t.Fatalf("deleted account still exists: %v", err)
	}
	if len(deletedHookCalled) != 1 || deletedHookCalled[0] != "t1:"+u2.ID {
		t.Fatalf("OnAccountDeleted = %v", deletedHookCalled)
	}
	if len(revokedHookCalled) == 0 {
		t.Fatal("expected OnSessionRevoked to fire")
	}
}

func TestIdentityDynamicTTLAndIdleTimeout(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	krMgr, _ := newTestKeyRing(t)
	store := modid.NewMemoryStore()

	dynPolicy := modid.TTLPolicy{
		AccessTTL:   5 * time.Minute,
		RefreshTTL:  2 * time.Hour,
		SessionTTL:  1 * time.Hour,
		IdleTimeout: 10 * time.Minute,
	}
	svc, err := modid.NewService(modid.Config{
		Store:                store,
		KeyRing:              krMgr,
		Issuer:               "https://id.test",
		Audience:             "api",
		SessionTouchInterval: 30 * time.Second,
		TTLResolver: func(_ context.Context, tenantID string) modid.TTLPolicy {
			return dynPolicy
		},
		PasswordParams: modid.PasswordParams{MemoryKiB: 8 * 1024, Iterations: 1, Parallelism: 1, MinLength: 8},
		Clock:          clock.Func(func() time.Time { return now }),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Register(ctx, modid.RegisterRequest{
		TenantID: "t1",
		Email:    "idle@example.com",
		Password: "Password123!",
	}); err != nil {
		t.Fatal(err)
	}

	tok, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "idle@example.com", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	if wantExp := now.Add(5 * time.Minute); !tok.ExpiresAt.Equal(wantExp) {
		t.Fatalf("Access ExpiresAt = %v, want %v", tok.ExpiresAt, wantExp)
	}

	// Within 20s (< 30s touch interval): VerifySession succeeds, LastSeenAt NOT touched yet.
	now = now.Add(20 * time.Second)
	if _, _, err := svc.VerifySession(ctx, tok.SessionToken); err != nil {
		t.Fatalf("VerifySession 20s: %v", err)
	}
	sessAfter20s, _ := store.GetSession(ctx, "t1", tok.SessionID)
	if !sessAfter20s.LastSeenAt.Equal(time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("LastSeenAt touched before throttle interval: %v", sessAfter20s.LastSeenAt)
	}

	// At +4m (> 30s, < 10m idle): VerifySession succeeds AND touches LastSeenAt.
	now = now.Add(4 * time.Minute)
	if _, _, err := svc.VerifySession(ctx, tok.SessionToken); err != nil {
		t.Fatalf("VerifySession +4m20s: %v", err)
	}
	sessTouched, _ := store.GetSession(ctx, "t1", tok.SessionID)
	if !sessTouched.LastSeenAt.Equal(now) {
		t.Fatalf("LastSeenAt = %v, want %v", sessTouched.LastSeenAt, now)
	}

	// AccessTokenVerifier also succeeds and respects sliding idle timeout.
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tok.AccessToken}); err != nil {
		t.Fatalf("AccessTokenVerifier active: %v", err)
	}

	// Refresh rotates and updates LastSeenAt.
	now = now.Add(3 * time.Minute)
	tok2, err := svc.Refresh(ctx, tok.RefreshToken, "127.0.0.1")
	if err != nil {
		t.Fatalf("Refresh active: %v", err)
	}

	// Idle for 11m (> 10m IdleTimeout, still < 1h SessionTTL): VerifySession, AccessTokenVerifier, and Refresh MUST all reject!
	now = now.Add(11 * time.Minute)
	if _, _, err := svc.VerifySession(ctx, tok.SessionToken); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("VerifySession idle expired = %v, want ErrSessionRevoked", err)
	}
	if _, err := svc.Refresh(ctx, tok2.RefreshToken, "127.0.0.1"); !errors.Is(err, modid.ErrSessionRevoked) {
		t.Fatalf("Refresh idle expired = %v, want ErrSessionRevoked", err)
	}
	// Also test AccessTokenVerifier with an unexpired JWT whose session is idle-expired.
	dynPolicy.AccessTTL = 30 * time.Minute
	tok3, err := svc.Login(ctx, modid.LoginRequest{TenantID: "t1", Identifier: "idle@example.com", Password: "Password123!"})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(12 * time.Minute)
	if _, err := svc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: tok3.AccessToken}); err == nil {
		t.Fatal("expected AccessTokenVerifier to reject idle-expired session")
	}
}
