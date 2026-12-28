package identity_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func TestIdentityV012PasskeyAndSystemLifecycleSeams(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC))
	krStore, _ := keyring.NewMemoryStore()
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning: keyring.AlgEd25519,
	}))
	if err != nil {
		t.Fatal(err)
	}
	var revokedCount int
	svc, err := modid.NewService(modid.Config{
		Store:    modid.NewMemoryStore(),
		KeyRing:  krMgr,
		Issuer:   "https://issuer.test",
		Audience: "api.test",
		Clock:    clk,
		OnSessionRevoked: func(context.Context, string, string, string) {
			revokedCount++
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := svc.CreateExternalAccount(ctx, "t-1", "passkey@example.com", "pkuser", "PK User")
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := svc.IssueTokensForPasskeyLogin(ctx, "t-1", acc.ID, nil, true, "127.0.0.1", "ua")
	if err != nil {
		t.Fatalf("IssueTokensForPasskeyLogin: %v", err)
	}
	if tokens.SessionToken == "" || tokens.RefreshToken == "" || tokens.AccessToken == "" {
		t.Fatalf("missing tokens: %+v", tokens)
	}
	sess, _, err := svc.VerifySession(ctx, tokens.SessionToken)
	if err != nil || !sess.MFAVerified {
		t.Fatalf("VerifySession = (%+v, %v), want MFAVerified=true", sess, err)
	}

	// SuspendAccountSystem bumps revision, revokes sessions/refresh tokens, and is idempotent.
	susp, err := svc.SuspendAccountSystem(ctx, "t-1", acc.ID, "scim.deprovision")
	if err != nil || susp.State != modid.StateSuspended || susp.Revision != acc.Revision+1 {
		t.Fatalf("SuspendAccountSystem = (%+v, %v)", susp, err)
	}
	if _, _, err := svc.VerifySession(ctx, tokens.SessionToken); err == nil {
		t.Fatal("expected suspended session verification to fail")
	}
	if _, err := svc.IssueTokensForPasskeyLogin(ctx, "t-1", acc.ID, []string{"webauthn"}, true, "", ""); !errors.Is(err, modid.ErrAccountSuspended) {
		t.Fatalf("passkey login on suspended = %v, want ErrAccountSuspended", err)
	}
	if _, err := svc.SuspendAccountSystem(ctx, "t-1", acc.ID, "repeat"); err != nil {
		t.Fatalf("idempotent suspend failed: %v", err)
	}
	if revokedCount != 2 {
		t.Fatalf("OnSessionRevoked count = %d, want 2", revokedCount)
	}

	// ActivateAccountSystem restores active state and is idempotent.
	act, err := svc.ActivateAccountSystem(ctx, "t-1", acc.ID)
	if err != nil || act.State != modid.StateActive {
		t.Fatalf("ActivateAccountSystem = (%+v, %v)", act, err)
	}
	if act2, err := svc.ActivateAccountSystem(ctx, "t-1", acc.ID); err != nil || act2.Revision != act.Revision {
		t.Fatalf("idempotent activate = (%+v, %v)", act2, err)
	}
}
