package identity_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func TestSessionStatusDoesNotExtendIdleDeadline(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	ks, _ := keyring.NewMemoryStore()
	kr, _ := keyring.NewManager(ks, keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256, keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM}))
	enc, _ := keyring.NewAESGCMEncryptor(kr, true)
	requireMFA := false
	s, e := identity.NewService(identity.Config{Store: identity.NewMemoryStore(), KeyRing: kr, Encryptor: enc, Issuer: "https://test", Audience: "api", Clock: clock.Func(func() time.Time { return now }), IdleTimeout: time.Minute, RequireTOTP: func(context.Context, string) bool { return requireMFA }})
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
	now = now.Add(45 * time.Second)
	if e = s.CheckSession(ctx, "a", a.ID, l.SessionID); e != nil {
		t.Fatal(e)
	}
	if s.CheckSession(ctx, "b", a.ID, l.SessionID) == nil || s.CheckSession(ctx, "a", "other", l.SessionID) == nil {
		t.Fatal("wrong owner")
	}
	requireMFA = true
	if !errors.Is(s.CheckSession(ctx, "a", a.ID, l.SessionID), identity.ErrTOTPRequired) {
		t.Fatal("stale MFA policy")
	}
	requireMFA = false
	now = now.Add(15 * time.Second)
	if e = s.CheckSession(ctx, "a", a.ID, l.SessionID); !errors.Is(e, identity.ErrSessionRevoked) {
		t.Fatal(e)
	}
}
