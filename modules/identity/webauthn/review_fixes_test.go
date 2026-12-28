package webauthn_test

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func TestWebAuthnReviewFixes(t *testing.T) {
	ctx := context.Background()
	svc, idSvc, clk, _ := newTestEnv(t, webauthn.UserVerificationPreferred)
	const rp = "app.example.com"
	const origin = "https://app.example.com"

	// Registration Name > 128 rejected without consuming challenge.
	acc, err := idSvc.CreateExternalAccount(ctx, "t-1", "long@example.com", "longname", "Long")
	if err != nil {
		t.Fatal(err)
	}
	regOpts, err := svc.BeginRegistration(ctx, "t-1", acc.ID, "longname", "Long")
	if err != nil {
		t.Fatal(err)
	}
	auth := newTestAuth(t, webauthn.AlgES256)
	badName := auth.regResponse(t, rp, origin, regOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 0)
	badName.Name = strings.Repeat("a", 129)
	if _, err := svc.FinishRegistration(ctx, "t-1", acc.ID, badName); !errors.Is(err, webauthn.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for long name, got %v", err)
	}
	// Challenge must still be usable.
	okReg := auth.regResponse(t, rp, origin, regOpts.Challenge, webauthn.FlagUP|webauthn.FlagUV, 0)
	okReg.Name = strings.Repeat("a", 128)
	cred, err := svc.FinishRegistration(ctx, "t-1", acc.ID, okReg)
	if err != nil {
		t.Fatalf("expected valid 128-char name to succeed, got %v", err)
	}

	// UserHandle: exact match, base64url match succeed; mismatch rejected.
	mfa1, err := svc.BeginMFA(ctx, "t-1", acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	rBadUH := auth.assertResponse(t, rp, origin, mfa1.Challenge, webauthn.FlagUP|webauthn.FlagUV, 1)
	rBadUH.UserHandle = "wrong-account"
	if _, err := svc.FinishMFA(ctx, "t-1", acc.ID, rBadUH); !errors.Is(err, webauthn.ErrVerificationFailed) {
		t.Fatalf("expected ErrVerificationFailed for bad userHandle, got %v", err)
	}
	mfa2, err := svc.BeginMFA(ctx, "t-1", acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	rB64UH := auth.assertResponse(t, rp, origin, mfa2.Challenge, webauthn.FlagUP|webauthn.FlagUV, 2)
	rB64UH.UserHandle = base64.RawURLEncoding.EncodeToString([]byte(acc.ID))
	if _, err := svc.FinishMFA(ctx, "t-1", acc.ID, rB64UH); err != nil {
		t.Fatalf("expected base64url userHandle to pass, got %v", err)
	}
	mfa3, err := svc.BeginMFA(ctx, "t-1", acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	rExactUH := auth.assertResponse(t, rp, origin, mfa3.Challenge, webauthn.FlagUP|webauthn.FlagUV, 3)
	rExactUH.UserHandle = acc.ID
	if _, err := svc.FinishMFA(ctx, "t-1", acc.ID, rExactUH); err != nil {
		t.Fatalf("expected exact userHandle to pass, got %v", err)
	}

	// !BackupEligible && BackupState rejected.
	mfa4, err := svc.BeginMFA(ctx, "t-1", acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	rBS := auth.assertResponse(t, rp, origin, mfa4.Challenge, webauthn.FlagUP|webauthn.FlagUV|webauthn.FlagBS, 4)
	if _, err := svc.FinishMFA(ctx, "t-1", acc.ID, rBS); !errors.Is(err, webauthn.ErrVerificationFailed) {
		t.Fatalf("expected ErrVerificationFailed for BackupState without BackupEligible, got %v", err)
	}

	// DeleteCredential protects last passkey when passwordless + TOTPEnabled.
	memStore := identity.NewMemoryStore()
	pwLess := identity.Account{ID: acc.ID, TenantID: "t-1", Email: "pwless@example.com", Username: "pwless", State: identity.StateActive, TOTPEnabled: true}
	if err := memStore.CreateAccount(ctx, pwLess, "t-1"); err != nil {
		t.Fatal(err)
	}
	ks, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}))
	if err != nil {
		t.Fatal(err)
	}
	idSvc2, err := identity.NewService(identity.Config{Store: memStore, KeyRing: kr, Issuer: "https://t", Audience: "api", Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	eph, err := cache.NewMemoryEphemeral(16, cache.WithEphemeralClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	st := webauthn.NewMemoryStore()
	svc2, err := webauthn.NewService(webauthn.Config{
		RPID: rp, AllowedOrigins: []string{origin}, Store: st, Challenges: eph, Identity: idSvc2, Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	ro, err := svc2.BeginRegistration(ctx, "t-1", acc.ID, "pwless", "")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := svc2.FinishRegistration(ctx, "t-1", acc.ID, auth.regResponse(t, rp, origin, ro.Challenge, webauthn.FlagUP, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc2.DeleteCredential(ctx, "t-1", acc.ID, c2.ID, false); !errors.Is(err, webauthn.ErrLastFactorProtected) {
		t.Fatalf("expected ErrLastFactorProtected for passwordless+TOTP account, got %v", err)
	}
	if err := svc2.DeleteCredential(ctx, "t-1", acc.ID, c2.ID, true); err != nil {
		t.Fatalf("expected adminOverride delete to succeed, got %v", err)
	}
	_ = cred
}
