package identity_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type countingProv struct {
	*settings.MemoryProvider
	reads atomic.Int32
}

func (c *countingProv) Read(ctx context.Context, layers []settings.Layer, key string) (settings.Snapshot, error) {
	c.reads.Add(1)
	return c.MemoryProvider.Read(ctx, layers, key)
}

type failingTenantSettings struct {
	err error
	val json.RawMessage
}

func (f failingTenantSettings) ResolveTenant(context.Context, string, string) (settings.Result, error) {
	if f.err != nil {
		return settings.Result{}, f.err
	}
	return settings.Result{Value: f.val}, nil
}

func TestIdentitySettingsDefinitionsRuntimePrecedenceAndFailClosed(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))

	// Option validation on SettingDefinitions & NewService.
	for _, badOpt := range []identity.SettingOption{
		identity.WithDefaultAccessTTL(0),
		identity.WithDefaultRefreshTTL(0),
		identity.WithDefaultSessionTTL(0),
		identity.WithDefaultIdleTimeout(-time.Second),
		identity.WithDefaultSessionTouchInterval(0),
		identity.WithDefaultImpersonationTTL(0),
	} {
		if _, err := identity.SettingDefinitions(badOpt); !errors.Is(err, identity.ErrInvalid) {
			t.Fatalf("expected ErrInvalid from bad SettingOption, got %v", err)
		}
	}
	defs, err := identity.SettingDefinitions(
		nil,
		identity.WithDefaultAccessTTL(10*time.Minute),
		identity.WithDefaultRefreshTTL(48*time.Hour),
		identity.WithDefaultSessionTTL(24*time.Hour),
		identity.WithDefaultIdleTimeout(5*time.Minute),
		identity.WithDefaultSessionTouchInterval(20*time.Second),
		identity.WithDefaultImpersonationTTL(5*time.Minute),
		identity.WithDefaultRequireApproval(false),
	)
	if err != nil || len(defs) != 7 {
		t.Fatalf("SettingDefinitions = (%d, %v)", len(defs), err)
	}
	for _, d := range defs {
		if !d.Inherit || !d.DisallowUserLayer {
			t.Fatalf("setting %s must have Inherit=true and DisallowUserLayer=true", d.Key)
		}
	}
	convs := identity.SettingConverters()
	if raw, err := convs[identity.SettingKeyIdleTimeout]("0s"); err != nil || string(raw) != `"0s"` {
		t.Fatalf("idle timeout converter = (%s, %v)", raw, err)
	}
	if _, err := convs[identity.SettingKeyAccessTTL]("0s"); !errors.Is(err, identity.ErrInvalid) {
		t.Fatalf("zero access_ttl converter expected ErrInvalid, got %v", err)
	}
	if raw, err := convs[identity.SettingKeyRequireApproval]("true"); err != nil || string(raw) != "true" {
		t.Fatalf("bool converter = (%s, %v)", raw, err)
	}
	if _, err := convs[identity.SettingKeyRequireApproval]("yes"); !errors.Is(err, identity.ErrInvalid) {
		t.Fatalf("bad bool converter expected ErrInvalid, got %v", err)
	}
	for _, badJSON := range []string{``, `null`, `123`, `"bad"`, `"0s"`, `"-1s"`, `"1m" "2m"`} {
		if err := defs[0].Validate(json.RawMessage(badJSON)); !errors.Is(err, identity.ErrInvalid) {
			t.Fatalf("duration Validate(%s) expected ErrInvalid, got %v", badJSON, err)
		}
	}
	for _, badBool := range []string{``, `null`, `"true"`, `1`, `true false`} {
		if err := defs[6].Validate(json.RawMessage(badBool)); !errors.Is(err, identity.ErrInvalid) {
			t.Fatalf("bool Validate(%s) expected ErrInvalid, got %v", badBool, err)
		}
	}

	baseStore := identity.NewMemoryStore()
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
	if _, err := identity.NewService(identity.Config{
		Store: baseStore, KeyRing: kr, Issuer: "iss", Audience: "aud", CacheEpochTTL: -time.Second,
	}); !errors.Is(err, identity.ErrInvalid) {
		t.Fatalf("negative CacheEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := identity.NewService(identity.Config{
		Store: baseStore, KeyRing: kr, Issuer: "iss", Audience: "aud", NegativeCacheTTL: -time.Second,
	}); !errors.Is(err, identity.ErrInvalid) {
		t.Fatalf("negative NegativeCacheTTL expected ErrInvalid, got %v", err)
	}

	// Real settings.Service with distributed cache.
	memProv := settings.NewMemoryProvider(nil)
	spyProv := &countingProv{MemoryProvider: memProv}
	scopedCache, err := cache.NewMemory("id-set-test", "v1", 64)
	if err != nil {
		t.Fatal(err)
	}
	distCache, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
	setSvc, err := settings.NewWithOptions(spyProv, scopedCache, nil, time.Minute,
		settings.WithDistributedCache(distCache, settings.WithDistributedCacheTTL(time.Minute)),
		settings.WithDefinitions(defs...),
	)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := identity.NewService(identity.Config{
		Store:            baseStore,
		KeyRing:          kr,
		Issuer:           "https://issuer.test",
		Audience:         "api",
		Clock:            clk,
		Cache:            distCache,
		CacheTTL:         time.Minute,
		CacheEpochTTL:    10 * time.Minute,
		NegativeCacheTTL: 2 * time.Second,
		Settings:         setSvc,
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t-alpha", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	alphaCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	if err != nil {
		t.Fatal(err)
	}

	// DisallowUserLayer blocks user overrides.
	if _, err := setSvc.UpdateLayer(alphaCtx, allowAll{}, settings.LayerUser, identity.SettingKeyAccessTTL, json.RawMessage(`"99h"`)); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("LayerUser override expected ErrInvalid, got %v", err)
	}
	// Set tenant policy: require approval = true, access TTL = 2m, idle timeout = 3m.
	for k, v := range map[string]string{
		identity.SettingKeyRequireApproval: `true`,
		identity.SettingKeyAccessTTL:       `"2m"`,
		identity.SettingKeyIdleTimeout:     `"3m"`,
		identity.SettingKeyImpersonationTTL: `"4m"`,
	} {
		if _, err := setSvc.UpdateLayer(alphaCtx, allowAll{}, settings.LayerTenant, k, json.RawMessage(v)); err != nil {
			t.Fatal(err)
		}
	}
	// t-alpha Register enters StatePending; t-beta remains StateActive.
	pendingAcc, err := svc.Register(ctx, identity.RegisterRequest{TenantID: "t-alpha", Email: "pend@example.com", Password: "StrongPassword!123"})
	if err != nil || pendingAcc.State != identity.StatePending {
		t.Fatalf("expected t-alpha pending account, got %+v err=%v", pendingAcc, err)
	}
	activeBeta, err := svc.Register(ctx, identity.RegisterRequest{TenantID: "t-beta", Email: "beta@example.com", Password: "StrongPassword!123"})
	if err != nil || activeBeta.State != identity.StateActive {
		t.Fatalf("expected t-beta active account, got %+v err=%v", activeBeta, err)
	}
	// Approve and login: ExpiresAt reflects 2m setting, and warm VerifySession uses 0 settings DB reads.
	if _, err := svc.ApproveAccount(alphaCtx, allowAll{}, pendingAcc.ID); err != nil {
		t.Fatal(err)
	}
	toks, err := svc.Login(ctx, identity.LoginRequest{TenantID: "t-alpha", Identifier: "pend@example.com", Password: "StrongPassword!123"})
	if err != nil {
		t.Fatal(err)
	}
	if gotDur := toks.ExpiresAt.Sub(clk.Now()); gotDur != 2*time.Minute {
		t.Fatalf("expected 2m access TTL from settings, got %v", gotDur)
	}
	if _, _, err := svc.VerifySession(ctx, toks.SessionToken); err != nil {
		t.Fatal(err)
	}
	reads0 := spyProv.reads.Load()
	if _, _, err := svc.VerifySession(ctx, toks.SessionToken); err != nil {
		t.Fatal(err)
	}
	if spyProv.reads.Load() != reads0 {
		t.Fatalf("expected 0 settings DB reads on warm dist cache: %d->%d", reads0, spyProv.reads.Load())
	}
	// Impersonate honors SettingKeyImpersonationTTL in signed JWT claims.
	impTok, err := svc.Impersonate(alphaCtx, allowAll{}, pendingAcc.ID, "support")
	if err != nil || impTok == "" {
		t.Fatalf("Impersonate failed: %v", err)
	}
	parts := strings.Split(impTok, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3-part JWT, got %d parts", len(parts))
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode JWT payload: %v", err)
	}
	var claims struct {
		IssuedAt  int64 `json:"iat"`
		ExpiresAt int64 `json:"exp"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		t.Fatalf("unmarshal JWT claims: %v", err)
	}
	if got := time.Duration(claims.ExpiresAt-claims.IssuedAt) * time.Second; got != 4*time.Minute {
		t.Fatalf("expected impersonation JWT exp-iat = 4m, got %v (iat=%d exp=%d)", got, claims.IssuedAt, claims.ExpiresAt)
	}

	// Idle timeout triggers at +3m.
	clk.Advance(3 * time.Minute)
	if _, _, err := svc.VerifySession(ctx, toks.SessionToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("expected idle timeout ErrSessionRevoked at 3m, got %v", err)
	}

	// Precedence: TTLResolver overrides Settings.
	precSvc, err := identity.NewService(identity.Config{
		Store:    baseStore,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Settings: setSvc,
		TTLResolver: func(context.Context, string) identity.TTLPolicy {
			return identity.TTLPolicy{AccessTTL: 90 * time.Second}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	toks2, err := precSvc.Login(ctx, identity.LoginRequest{TenantID: "t-alpha", Identifier: "pend@example.com", Password: "StrongPassword!123"})
	if err != nil {
		t.Fatal(err)
	}
	if gotDur := toks2.ExpiresAt.Sub(clk.Now()); gotDur != 90*time.Second {
		t.Fatalf("expected TTLResolver 90s to override Settings 2m, got %v", gotDur)
	}

	// Fail-closed on settings store outage / corrupt JSON across Register, Login, Refresh, VerifySession, Impersonate.
	outageErr := errors.New("settings store unavailable")
	var failAuditCalls atomic.Int32
	failSvc, err := identity.NewService(identity.Config{
		Store:    baseStore,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Settings: failingTenantSettings{err: outageErr},
		ImpersonationAudit: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error {
			failAuditCalls.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := failSvc.Register(ctx, identity.RegisterRequest{TenantID: "t-alpha", Email: "fail@example.com", Password: "StrongPassword!123"}); !errors.Is(err, outageErr) {
		t.Fatalf("Register must fail closed on settings outage: %v", err)
	}
	if _, err := failSvc.Login(ctx, identity.LoginRequest{TenantID: "t-alpha", Identifier: "pend@example.com", Password: "StrongPassword!123"}); !errors.Is(err, outageErr) {
		t.Fatalf("Login must fail closed on settings outage: %v", err)
	}
	if _, err := failSvc.Refresh(ctx, toks2.RefreshToken, "127.0.0.1"); !errors.Is(err, outageErr) {
		t.Fatalf("Refresh must fail closed on settings outage: %v", err)
	}
	if _, _, err := failSvc.VerifySession(ctx, toks2.SessionToken); !errors.Is(err, outageErr) {
		t.Fatalf("VerifySession must fail closed on settings outage: %v", err)
	}
	if _, err := failSvc.AccessTokenVerifier().Verify(ctx, secid.Credential{Kind: secid.BearerKind, Value: toks2.AccessToken}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("AccessTokenVerifier must fail closed on settings outage with ErrUnauthenticated: %v", err)
	}
	if _, err := failSvc.Impersonate(alphaCtx, allowAll{}, pendingAcc.ID, "support"); !errors.Is(err, outageErr) {
		t.Fatalf("Impersonate must fail closed on settings outage: %v", err)
	}
	if got := failAuditCalls.Load(); got != 0 {
		t.Fatalf("ImpersonationAudit must not be called when settings resolution fails, got %d calls", got)
	}
	// Real *settings.Service: unregistered key (ErrNotDefined) falls back cleanly to Config.
	emptyScoped, err := cache.NewMemory("id-set-empty", "v1", 16)
	if err != nil {
		t.Fatal(err)
	}
	emptySetSvc, err := settings.NewWithOptions(settings.NewMemoryProvider(nil), emptyScoped, nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	fallbackSvc, err := identity.NewService(identity.Config{
		Store:     baseStore,
		KeyRing:   kr,
		Issuer:    "https://issuer.test",
		Audience:  "api",
		Clock:     clk,
		AccessTTL: 7 * time.Minute,
		Settings:  emptySetSvc,
	})
	if err != nil {
		t.Fatal(err)
	}
	fbToks, err := fallbackSvc.Login(ctx, identity.LoginRequest{TenantID: "t-alpha", Identifier: "pend@example.com", Password: "StrongPassword!123"})
	if err != nil {
		t.Fatalf("unregistered settings key must fall back to Config: %v", err)
	}
	if gotDur := fbToks.ExpiresAt.Sub(clk.Now()); gotDur != 7*time.Minute {
		t.Fatalf("expected Config fallback AccessTTL 7m, got %v", gotDur)
	}
	// Real *settings.Service: corrupt JSON stored directly in provider MUST fail closed (not treated as ErrNotDefined).
	corruptProv := settings.NewMemoryProvider(nil)
	alphaLayer := settings.Layer{Ref: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}}
	for _, k := range []string{identity.SettingKeyAccessTTL, identity.SettingKeyIdleTimeout} {
		if _, err := corruptProv.Put(ctx, alphaLayer, k, json.RawMessage(`"not-a-duration"`)); err != nil {
			t.Fatal(err)
		}
	}
	corruptScoped, err := cache.NewMemory("id-set-corrupt", "v1", 16)
	if err != nil {
		t.Fatal(err)
	}
	corruptSetSvc, err := settings.NewWithOptions(corruptProv, corruptScoped, nil, time.Minute,
		settings.WithDefinitions(defs...),
	)
	if err != nil {
		t.Fatal(err)
	}
	corruptRealSvc, err := identity.NewService(identity.Config{
		Store:    baseStore,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Settings: corruptSetSvc,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := corruptRealSvc.Login(ctx, identity.LoginRequest{TenantID: "t-alpha", Identifier: "pend@example.com", Password: "StrongPassword!123"}); !errors.Is(err, settings.ErrInvalid) || errors.Is(err, settings.ErrNotDefined) {
		t.Fatalf("real settings.Service corrupt access_ttl on Login must fail closed with ErrInvalid (not ErrNotDefined), got %v", err)
	}
	if _, _, err := corruptRealSvc.VerifySession(ctx, fbToks.SessionToken); !errors.Is(err, settings.ErrInvalid) || errors.Is(err, settings.ErrNotDefined) {
		t.Fatalf("real settings.Service corrupt idle_timeout on VerifySession must fail closed with ErrInvalid (not ErrNotDefined), got %v", err)
	}
	// Real *settings.Service: definition with DisallowUserLayer=false MUST fail closed (not treated as ErrNotDefined).
	weakScoped, err := cache.NewMemory("id-set-weak", "v1", 16)
	if err != nil {
		t.Fatal(err)
	}
	weakSetSvc, err := settings.NewWithOptions(settings.NewMemoryProvider(nil), weakScoped, nil, time.Minute,
		settings.WithDefinitions(settings.Definition{
			Key:               identity.SettingKeyAccessTTL,
			Default:           json.RawMessage(`"15m"`),
			Inherit:           true,
			DisallowUserLayer: false,
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	weakSvc, err := identity.NewService(identity.Config{
		Store:    baseStore,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Settings: weakSetSvc,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := weakSvc.Login(ctx, identity.LoginRequest{TenantID: "t-alpha", Identifier: "pend@example.com", Password: "StrongPassword!123"}); !errors.Is(err, settings.ErrInvalid) || errors.Is(err, settings.ErrNotDefined) {
		t.Fatalf("DisallowUserLayer=false definition must fail closed with ErrInvalid (not ErrNotDefined), got %v", err)
	}
	// Corrupt JSON value from stub also fails closed.
	corruptSvc, err := identity.NewService(identity.Config{
		Store:    baseStore,
		KeyRing:  kr,
		Issuer:   "https://issuer.test",
		Audience: "api",
		Clock:    clk,
		Settings: failingTenantSettings{val: json.RawMessage(`"not-a-duration"`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := corruptSvc.VerifySession(ctx, toks2.SessionToken); !errors.Is(err, identity.ErrInvalid) {
		t.Fatalf("corrupt setting JSON must fail closed with ErrInvalid, got %v", err)
	}
}
