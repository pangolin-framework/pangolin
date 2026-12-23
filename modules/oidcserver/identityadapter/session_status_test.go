package identityadapter_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/identityadapter"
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
