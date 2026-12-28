package identityadapter_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/webauthn"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/identityadapter"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func TestSessionStatusDoesNotExtendIdleDeadline(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	ks, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256, keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM}))
	enc, _ := keyring.NewAESGCMEncryptor(kr, true)
	requireMFA := false
	cfg := identity.Config{Store: identity.NewMemoryStore(), KeyRing: kr, Encryptor: enc, Issuer: "https://test", Audience: "api", Clock: clock.Func(func() time.Time { return now }), IdleTimeout: 5 * time.Minute, TTLResolver: func(context.Context, string) identity.TTLPolicy { return identity.TTLPolicy{IdleTimeout: time.Minute} }, RequireTOTP: func(context.Context, string) bool { return requireMFA }}
	s, e := identity.NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.Register(ctx, identity.RegisterRequest{TenantID: "a", Username: "reader", Email: "reader@example.com", Password: "Test-Safe-12345!"})
	if e != nil {
		t.Fatal(e)
	}
	l, e := s.Login(ctx, identity.LoginRequest{TenantID: "a", Identifier: "reader", Password: "Test-Safe-12345!"})
	if e != nil {
		t.Fatal(e)
	}
	adapter := identityadapter.New(s, cfg)
	invalidLogin := op.LoginRequest{TenantID: "a", Identifier: "reader", Password: "wrong"}
	if _, e := adapter.Login(ctx, invalidLogin); !errors.Is(e, identity.ErrInvalidCredentials) {
		t.Fatal(e)
	}
	if _, _, e := adapter.BeginLogin(ctx, invalidLogin); !errors.Is(e, identity.ErrInvalidCredentials) {
		t.Fatal(e)
	}
	if _, e := adapter.CompleteLogin(ctx, op.FactorRequest{TenantID: "a", Challenge: "missing", Code: "000000"}); e == nil {
		t.Fatal("missing MFA challenge")
	}
	if _, err := adapter.VerifySession(ctx, "invalid"); err == nil {
		t.Fatal("invalid cookie")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := adapter.CheckSession(cancelled, "a", a.ID, l.SessionID); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if adapter.CheckSession(ctx, "", a.ID, l.SessionID) == nil || adapter.CheckSession(ctx, "a", a.ID, "unknown") == nil {
		t.Fatal("invalid session accepted")
	}
	other, err := adapter.Login(ctx, op.LoginRequest{TenantID: "a", Identifier: "reader", Password: "Test-Safe-12345!"})
	if err != nil {
		t.Fatal(err)
	}
	extra, err := adapter.VerifySession(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if err = adapter.RevokeSession(ctx, "a", a.ID, extra.ID); err != nil {
		t.Fatal(err)
	}
	if adapter.CheckSession(ctx, "a", a.ID, extra.ID) == nil {
		t.Fatal("revoked session accepted")
	}
	now = now.Add(45 * time.Second)
	if e = adapter.CheckSession(ctx, "a", a.ID, l.SessionID); e != nil {
		t.Fatal(e)
	}
	if adapter.CheckSession(ctx, "b", a.ID, l.SessionID) == nil || adapter.CheckSession(ctx, "a", "other", l.SessionID) == nil {
		t.Fatal("wrong owner")
	}
	requireMFA = true
	if _, err := adapter.Login(ctx, op.LoginRequest{TenantID: "a", Identifier: "reader", Password: "Test-Safe-12345!"}); !errors.Is(err, op.ErrFactorRequired) {
		t.Fatal(err)
	}

	if !errors.Is(adapter.CheckSession(ctx, "a", a.ID, l.SessionID), identity.ErrTOTPRequired) {
		t.Fatal("stale MFA policy")
	}
	requireMFA = false
	now = now.Add(15 * time.Second)
	if e = adapter.CheckSession(ctx, "a", a.ID, l.SessionID); !errors.Is(e, identity.ErrSessionRevoked) {
		t.Fatal(e)
	}
}

func TestWebAuthnACRBoundToVerifiedSession(t *testing.T) {
	ctx := t.Context()
	ks, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}))
	if err != nil {
		t.Fatal(err)
	}
	ids, err := identity.NewService(identity.Config{Store: identity.NewMemoryStore(), KeyRing: kr, Issuer: "https://test", Audience: "api"})
	if err != nil {
		t.Fatal(err)
	}
	acc, err := ids.CreateExternalAccount(ctx, "tenant", "reader@example.com", "reader", "Reader")
	if err != nil {
		t.Fatal(err)
	}
	credentials := webauthn.NewMemoryStore()
	if err := credentials.InsertCredential(ctx, webauthn.Credential{ID: "id", TenantID: "tenant", AccountID: acc.ID, CredentialID: "cred"}); err != nil {
		t.Fatal(err)
	}
	challenges, err := cache.NewMemoryEphemeral(16)
	if err != nil {
		t.Fatal(err)
	}
	wa, err := webauthn.NewService(webauthn.Config{RPID: "example.com", AllowedOrigins: []string{"https://example.com"}, Store: credentials, Challenges: challenges, Identity: ids})
	if err != nil {
		t.Fatal(err)
	}
	var empty identityadapter.WebAuthnACR
	if len(empty.SupportedACRs("tenant")) != 0 {
		t.Fatal("ACR without provider")
	}
	if got, e := empty.ResolveACR(ctx, op.ACRRequest{Tenant: "tenant", Subject: acc.ID, MFAVerified: true}); got != "" || e != nil {
		t.Fatal(got, e)
	}
	adapter := identityadapter.WebAuthnACR{Provider: webauthn.NewACRProvider(wa)}
	if got := adapter.SupportedACRs("tenant"); len(got) != 1 || got[0] != webauthn.ACRLevelAAL3 {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		amr  []string
		want string
	}{{[]string{"pwd", "totp"}, ""}, {[]string{"webauthn"}, webauthn.ACRLevelAAL3}} {
		tok, err := ids.IssueTokensForPasskeyLogin(ctx, "tenant", acc.ID, tc.amr, true, "", "")
		if err != nil {
			t.Fatal(err)
		}
		req := op.ACRRequest{Tenant: "tenant", Subject: acc.ID, SessionID: tok.SessionID, MFAVerified: true}
		if got, err := adapter.ResolveACR(ctx, req); err != nil || got != tc.want {
			t.Errorf("amr=%v acr=%q err=%v", tc.amr, got, err)
		}
		if err := ids.RevokeSession(ctx, "tenant", acc.ID, tok.SessionID); err != nil {
			t.Fatal(err)
		}
		if got, err := adapter.ResolveACR(ctx, req); err != nil || got != "" {
			t.Errorf("revoked acr=%q err=%v", got, err)
		}
	}
}

func TestRevokeSessionReturnsNotFound(t *testing.T) {
	ctx := t.Context()
	ks, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256}))
	if err != nil {
		t.Fatal(err)
	}
	cfg := identity.Config{Store: identity.NewMemoryStore(), KeyRing: kr, Issuer: "https://test", Audience: "api"}
	ids, err := identity.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	adapter := identityadapter.New(ids, cfg)
	if err := adapter.RevokeSession(ctx, "t-1", "acc-1", "does-not-exist"); !errors.Is(err, identity.ErrNotFound) || !adapter.IsSessionNotFound(err) {
		t.Fatalf("expected missing session, got %v", err)
	}
	if adapter.IsSessionNotFound(errors.Join(identity.ErrNotFound, context.Canceled)) {
		t.Fatal("suppressed independent failure")
	}
}
