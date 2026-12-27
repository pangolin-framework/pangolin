package apikey_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func isBase62(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

func assertKeyFormat(t *testing.T, issued apikey.IssuedKey, wantPrefix string, wantSecretLen int) {
	t.Helper()
	if !strings.HasPrefix(issued.Secret, wantPrefix) {
		t.Fatalf("secret %q does not start with %q", issued.Secret, wantPrefix)
	}
	body := strings.TrimPrefix(issued.Secret, wantPrefix)
	if len(body) != wantSecretLen {
		t.Fatalf("secret random body length = %d, want %d (secret=%q)", len(body), wantSecretLen, issued.Secret)
	}
	if !isBase62(body) {
		t.Fatalf("secret random body %q contains non-Base62 characters", body)
	}
	wantDisplayPrefix := wantPrefix + body[:apikey.DisplayHintLength]
	if issued.Key.Prefix != wantDisplayPrefix {
		t.Fatalf("Key.Prefix = %q, want %q", issued.Key.Prefix, wantDisplayPrefix)
	}
	if !strings.HasPrefix(issued.Secret, issued.Key.Prefix) {
		t.Fatalf("Secret %q does not start with Key.Prefix %q", issued.Secret, issued.Key.Prefix)
	}
}

type staticSettingsResolver struct {
	vals map[string]settings.Result
	errs map[string]error
}

func (r staticSettingsResolver) Resolve(_ context.Context, key string) (settings.Result, error) {
	if err := r.errs[key]; err != nil {
		return settings.Result{}, err
	}
	return r.vals[key], nil
}

type multiScopeProv struct {
	kinds []string
}

func (p multiScopeProv) Kinds() []string { return p.kinds }
func (p multiScopeProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "1"}, nil
}
func (multiScopeProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func bindScopeRef(t *testing.T, p scope.PrincipalRef, ref scope.ScopeRef) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return p, ref.TenantID, true
	}, multiScopeProv{kinds: []string{"tenant", "org.enterprise", "org.organization"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type staticAncestry struct {
	parents map[scope.ScopeRef]scope.ScopeRef
}

func (a staticAncestry) Parent(_ context.Context, b scope.ScopeBinding) (scope.ScopeRef, bool, error) {
	p, ok := a.parents[b.Ref]
	return p, ok, nil
}

func TestValidatePrefixAndSecretLengthAndStaticConfig(t *testing.T) {
	validPrefixes := []string{
		apikey.DefaultPrefix,
		"a",
		"9",
		"acme_",
		"sk_live_",
		"sk-proj-",
		"acme",
		"v2_Tenant-Key_",
		"a" + strings.Repeat("b", apikey.MaxPrefixLength-1),
	}
	for _, p := range validPrefixes {
		if err := apikey.ValidatePrefix(p); err != nil {
			t.Fatalf("ValidatePrefix(%q) = %v, want nil", p, err)
		}
	}

	invalidPrefixes := []string{
		"",
		" ",
		"_leading",
		"-leading",
		"acme ",
		" acme",
		"acme:1",
		"acme/1",
		"acme.1",
		"acme\r\nX-Evil: 1",
		"acme\x00",
		"аcme_", // Cyrillic 'а' homoglyph
		"a" + strings.Repeat("b", apikey.MaxPrefixLength),
	}
	for _, p := range invalidPrefixes {
		if err := apikey.ValidatePrefix(p); !errors.Is(err, apikey.ErrInvalid) {
			t.Fatalf("ValidatePrefix(%q) = %v, want ErrInvalid", p, err)
		}
	}

	for _, n := range []int{apikey.MinSecretLength, apikey.DefaultSecretLength, 48, 64, apikey.MaxSecretLength} {
		if err := apikey.ValidateSecretLength(n); err != nil {
			t.Fatalf("ValidateSecretLength(%d) = %v, want nil", n, err)
		}
	}
	for _, n := range []int{-1, 0, 16, apikey.MinSecretLength - 1, apikey.MaxSecretLength + 1, 1024} {
		if err := apikey.ValidateSecretLength(n); !errors.Is(err, apikey.ErrInvalid) {
			t.Fatalf("ValidateSecretLength(%d) = %v, want ErrInvalid", n, err)
		}
	}

	store := newTestSQLiteStore(t)
	// Invalid static Config fails closed at NewService.
	if _, err := apikey.NewService(apikey.Config{Store: store, DefaultMode: apikey.AuthorityModeIndependentService, DefaultPrefix: "_bad"}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("NewService invalid DefaultPrefix = %v, want ErrInvalid", err)
	}
	if _, err := apikey.NewService(apikey.Config{Store: store, DefaultMode: apikey.AuthorityModeIndependentService, DefaultSecretLength: apikey.MinSecretLength - 1}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("NewService short DefaultSecretLength = %v, want ErrInvalid", err)
	}
	if _, err := apikey.NewService(apikey.Config{Store: store, DefaultMode: apikey.AuthorityModeIndependentService, DefaultSecretLength: apikey.MaxSecretLength + 1}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("NewService long DefaultSecretLength = %v, want ErrInvalid", err)
	}

	// Default static Config produces standard pgak_<32 Base62> format.
	defaultSvc, err := apikey.NewService(apikey.Config{Store: store, DefaultMode: apikey.AuthorityModeIndependentService})
	if err != nil {
		t.Fatal(err)
	}
	ctx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	authz := fixedAuthz{allowed: []string{apikey.PermissionManage, "books.read"}}
	defIssued, err := defaultSvc.Create(ctx, authz, apikey.CreateRequest{Name: "default-fmt", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, defIssued, apikey.DefaultPrefix, apikey.DefaultSecretLength)

	// Custom static Config (max 32-char prefix + 128-char secret) works cleanly.
	maxPrefix := "acme_" + strings.Repeat("x", apikey.MaxPrefixLength-6) + "_"
	customSvc, err := apikey.NewService(apikey.Config{
		Store:               store,
		DefaultMode:         apikey.AuthorityModeIndependentService,
		DefaultPrefix:       maxPrefix,
		DefaultSecretLength: apikey.MaxSecretLength,
	})
	if err != nil {
		t.Fatal(err)
	}
	customIssued, err := customSvc.Create(ctx, authz, apikey.CreateRequest{Name: "max-fmt", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, customIssued, maxPrefix, apikey.MaxSecretLength)
	if _, err := customSvc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: customIssued.Secret}); err != nil {
		t.Fatalf("Verify max-fmt key: %v", err)
	}

	// Base62 distribution sanity check across multiple keys (every symbol reachable, strictly Base62).
	seen := make(map[byte]bool, 62)
	for i := 0; i < 40; i++ {
		k, err := customSvc.Create(ctx, authz, apikey.CreateRequest{Name: fmt.Sprintf("dist-%d", i), Permissions: []string{"books.read"}})
		if err != nil {
			t.Fatal(err)
		}
		body := strings.TrimPrefix(k.Secret, maxPrefix)
		if len(body) != apikey.MaxSecretLength || !isBase62(body) {
			t.Fatalf("bad Base62 body: %q", body)
		}
		for j := 0; j < len(body); j++ {
			seen[body[j]] = true
		}
	}
	if len(seen) != 62 {
		t.Fatalf("expected all 62 Base62 symbols across 5120 random chars, saw %d", len(seen))
	}
}

func TestLegacyFormatBackwardCompatibilityAndRotationUpgrade(t *testing.T) {
	store := newTestSQLiteStore(t)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	svc, err := apikey.NewService(apikey.Config{
		Store:               store,
		DefaultMode:         apikey.AuthorityModeIndependentService,
		Clock:               clock.Func(func() time.Time { return now }),
		DefaultPrefix:       "sk_live_",
		DefaultSecretLength: 40,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an existing pre-v0.7.0 key stored in DB with legacy pgak_<8hex>_<base64url> secret.
	legacySecret := "pgak_a1b2c3d4_AbCdEfGhIjKlMnOpQrStUvWxYz0123-_"
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	if err := store.Create(context.Background(), apikey.APIKey{
		ID:            "ak_legacy_1",
		Scope:         t1,
		Name:          "legacy-erp",
		Prefix:        "pgak_a1b2c3d4",
		SecretHash:    apikey.HashSecret(legacySecret),
		Creator:       scope.PrincipalRef{Kind: "user", ID: "alice"},
		AuthorityMode: apikey.AuthorityModeIndependentService,
		Permissions:   []string{"books.read"},
		CreatedAt:     now.Add(-24 * time.Hour),
		UpdatedAt:     now.Add(-24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	// Legacy secret still verifies cleanly.
	if _, err := svc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: legacySecret}); err != nil {
		t.Fatalf("legacy Verify failed: %v", err)
	}

	// Rotating upgrades to the new <prefix><random> format while keeping legacy secret valid during grace!
	ctx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	authz := fixedAuthz{allowed: []string{apikey.PermissionManage, "books.read"}}
	rotated, err := svc.Rotate(ctx, authz, "ak_legacy_1", time.Hour)
	if err != nil {
		t.Fatalf("Rotate legacy key: %v", err)
	}
	assertKeyFormat(t, rotated, "sk_live_", 40)
	if _, err := svc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: legacySecret}); err != nil {
		t.Fatalf("legacy secret failed during grace: %v", err)
	}
	if _, err := svc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: rotated.Secret}); err != nil {
		t.Fatalf("rotated secret failed: %v", err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := svc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: legacySecret}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("legacy secret accepted after grace: %v", err)
	}
	if _, err := svc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: rotated.Secret}); err != nil {
		t.Fatalf("rotated secret failed after grace: %v", err)
	}
}

func TestSettingDefinitionsConvertersAndLockedConfiguration(t *testing.T) {
	// Invalid SettingDefinitions options fail closed; nil option is safely ignored.
	if _, err := apikey.SettingDefinitions(apikey.WithDefaultPrefix("_bad")); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("WithDefaultPrefix invalid = %v, want ErrInvalid", err)
	}
	if _, err := apikey.SettingDefinitions(apikey.WithDefaultSecretLength(10)); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("WithDefaultSecretLength invalid = %v, want ErrInvalid", err)
	}
	if _, err := apikey.SettingDefinitions(apikey.WithDefaultLastUsedTouchInterval(-time.Second)); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("WithDefaultLastUsedTouchInterval negative = %v, want ErrInvalid", err)
	}
	defs, err := apikey.SettingDefinitions(
		nil,
		apikey.WithDefaultPrefix("custom_"),
		apikey.WithDefaultSecretLength(36),
		apikey.WithDefaultLastUsedTouchInterval(45*time.Second),
	)
	if err != nil || len(defs) != 3 {
		t.Fatalf("SettingDefinitions = (%d, %v)", len(defs), err)
	}
	for _, d := range defs {
		if !d.Inherit || !d.DisallowUserLayer {
			t.Fatalf("definition %s must set Inherit=true and DisallowUserLayer=true: %+v", d.Key, d)
		}
	}

	// Validate malformed/adversarial setting JSON values directly via Definition.Validate.
	prefixDef := defs[0]
	lenDef := defs[1]
	for _, bad := range []string{``, `null`, `123`, `"_bad"`, `"ok" "extra"`, `"bad\r\n"`, `""`} {
		if err := prefixDef.Validate(json.RawMessage(bad)); !errors.Is(err, apikey.ErrInvalid) {
			t.Fatalf("prefixDef.Validate(%s) = %v, want ErrInvalid", bad, err)
		}
	}
	for _, bad := range []string{``, `null`, `"32"`, `32.5`, `3.2e1`, `true`, `{}`, `29`, `129`, `32 64`, `9999999999999999999999999`} {
		if err := lenDef.Validate(json.RawMessage(bad)); !errors.Is(err, apikey.ErrInvalid) {
			t.Fatalf("lenDef.Validate(%s) = %v, want ErrInvalid", bad, err)
		}
	}
	touchDef := defs[2]
	if err := touchDef.Validate(json.RawMessage(`"0s"`)); err != nil {
		t.Fatalf("touchDef.Validate(0s) = %v", err)
	}
	if err := touchDef.Validate(json.RawMessage(`"24h"`)); err != nil {
		t.Fatalf("touchDef.Validate(24h) should have no upper cap: %v", err)
	}
	for _, bad := range []string{``, `null`, `30`, `"-1s"`, `"bad"`, `"30s" "1m"`} {
		if err := touchDef.Validate(json.RawMessage(bad)); !errors.Is(err, apikey.ErrInvalid) {
			t.Fatalf("touchDef.Validate(%s) = %v, want ErrInvalid", bad, err)
		}
	}

	// SettingConverters validation.
	convs := apikey.SettingConverters()
	if _, err := convs[apikey.SettingKeyPrefix]("_bad"); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("converter bad prefix = %v", err)
	}
	if raw, err := convs[apikey.SettingKeyPrefix]("env_"); err != nil || string(raw) != `"env_"` {
		t.Fatalf("converter valid prefix = (%s, %v)", raw, err)
	}
	if _, err := convs[apikey.SettingKeySecretLength]("abc"); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("converter non-int length = %v", err)
	}
	if _, err := convs[apikey.SettingKeySecretLength]("20"); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("converter short length = %v", err)
	}
	if raw, err := convs[apikey.SettingKeySecretLength](" 48 "); err != nil || string(raw) != `48` {
		t.Fatalf("converter valid length = (%s, %v)", raw, err)
	}

	// WithLockedConfiguration enforces Config prefix & length above Tenant mutations.
	mem := settings.NewMemoryProvider(nil)
	cfgReader, err := config.ParseJSON([]byte(`{"Settings":{"apikeys.prefix":"locked_","apikeys.secret_length":"44"}}`))
	if err != nil {
		t.Fatal(err)
	}
	prov, err := settings.WithLockedConfiguration(mem, cfgReader, apikey.SettingConverters(), apikey.SettingKeyPrefix, apikey.SettingKeySecretLength)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cache.NewMemory("app", "v", 32)
	setSvc, err := settings.NewWithOptions(prov, c, nil, time.Minute, settings.WithDefinitions(defs...))
	if err != nil {
		t.Fatal(err)
	}
	if !setSvc.IsLocked(apikey.SettingKeyPrefix) || !setSvc.IsLocked(apikey.SettingKeySecretLength) {
		t.Fatal("expected apikeys settings to report IsLocked == true")
	}

	store := newTestSQLiteStore(t)
	akSvc, err := apikey.NewService(apikey.Config{Store: store, DefaultMode: apikey.AuthorityModeIndependentService, Settings: setSvc})
	if err != nil {
		t.Fatal(err)
	}
	ctx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1")
	authz := fixedAuthz{allowed: []string{apikey.PermissionManage, settings.PermissionWrite, "books.read"}}

	// Attempting to mutate locked settings fails with settings.ErrLocked.
	if _, err := setSvc.Update(ctx, authz, apikey.SettingKeyPrefix, json.RawMessage(`"tenant_"`)); !errors.Is(err, settings.ErrLocked) {
		t.Fatalf("locked Update = %v, want ErrLocked", err)
	}
	issued, err := akSvc.Create(ctx, authz, apikey.CreateRequest{Name: "locked-key", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, issued, "locked_", 44)
}

func TestAPIKeySettingsMultiTenantOrgAncestryAndAdversarialFailClosed(t *testing.T) {
	defs, err := apikey.SettingDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	mem := settings.NewMemoryProvider(nil)
	c, _ := cache.NewMemory("app", "v", 128)
	entRef := scope.ScopeRef{TenantID: "t-org", Kind: "org.enterprise", ID: "ent-1"}
	org1Ref := scope.ScopeRef{TenantID: "t-org", Kind: "org.organization", ID: "org-1"}
	org2Ref := scope.ScopeRef{TenantID: "t-org", Kind: "org.organization", ID: "org-2"}
	ancestry := staticAncestry{parents: map[scope.ScopeRef]scope.ScopeRef{
		org1Ref: entRef,
		org2Ref: entRef,
	}}
	setSvc, err := settings.NewWithOptions(mem, c, ancestry, time.Minute, settings.WithDefinitions(defs...))
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	store := newTestSQLiteStore(t)
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Clock:       clock.Func(func() time.Time { return now }),
		Settings:    setSvc,
	})
	if err != nil {
		t.Fatal(err)
	}

	fullAuthz := fixedAuthz{allowed: []string{
		apikey.PermissionManage, apikey.PermissionRead,
		settings.PermissionWrite, settings.PermissionWriteGlobal, settings.PermissionWriteUser,
		"books.read",
	}}
	alphaCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha")
	betaCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "bob"}, "t-beta")
	gammaCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "carol"}, "t-gamma")

	// Global layer sets fallback "glob_" / 36; Tenant Alpha sets "alpha_" / 48; Tenant Beta sets "beta-" / 64; Tenant Gamma inherits Global.
	if _, err := setSvc.UpdateLayer(alphaCtx, fullAuthz, settings.LayerGlobal, apikey.SettingKeyPrefix, json.RawMessage(`"glob_"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setSvc.UpdateLayer(alphaCtx, fullAuthz, settings.LayerGlobal, apikey.SettingKeySecretLength, json.RawMessage(`36`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setSvc.Update(alphaCtx, fullAuthz, apikey.SettingKeyPrefix, json.RawMessage(`"alpha_"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setSvc.Update(alphaCtx, fullAuthz, apikey.SettingKeySecretLength, json.RawMessage(`48`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setSvc.Update(betaCtx, fullAuthz, apikey.SettingKeyPrefix, json.RawMessage(`"beta-"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setSvc.Update(betaCtx, fullAuthz, apikey.SettingKeySecretLength, json.RawMessage(`64`)); err != nil {
		t.Fatal(err)
	}

	kAlpha, err := svc.Create(alphaCtx, fullAuthz, apikey.CreateRequest{Name: "a1", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, kAlpha, "alpha_", 48)

	kBeta, err := svc.Create(betaCtx, fullAuthz, apikey.CreateRequest{Name: "b1", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, kBeta, "beta-", 64)

	kGamma, err := svc.Create(gammaCtx, fullAuthz, apikey.CreateRequest{Name: "g1", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, kGamma, "glob_", 36)

	// Adversarial T3: LayerUser override MUST be blocked via UpdateLayer AND ignored even if injected directly into storage!
	if _, err := setSvc.UpdateLayer(alphaCtx, fullAuthz, settings.LayerUser, apikey.SettingKeySecretLength, json.RawMessage(`30`)); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("LayerUser secret_length downgrade = %v, want ErrInvalid", err)
	}
	if _, err := setSvc.UpdateLayer(alphaCtx, fullAuthz, settings.LayerUser, apikey.SettingKeyPrefix, json.RawMessage(`"evil_"`)); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("LayerUser prefix spoof = %v, want ErrInvalid", err)
	}
	ab, _ := scope.Current(alphaCtx)
	_, _ = mem.Put(alphaCtx, settings.Layer{Ref: ab.Ref, User: ab.Principal}, apikey.SettingKeyPrefix, json.RawMessage(`"evil_"`))
	_, _ = mem.Put(alphaCtx, settings.Layer{Ref: ab.Ref, User: ab.Principal}, apikey.SettingKeySecretLength, json.RawMessage(`30`))
	kAlpha2, err := svc.Create(alphaCtx, fullAuthz, apikey.CreateRequest{Name: "a2", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, kAlpha2, "alpha_", 48)

	// Zero-downtime Rotate adopts updated Tenant settings while keeping old secret valid during grace.
	if _, err := setSvc.Update(alphaCtx, fullAuthz, apikey.SettingKeyPrefix, json.RawMessage(`"alpha_v2_"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setSvc.Update(alphaCtx, fullAuthz, apikey.SettingKeySecretLength, json.RawMessage(`56`)); err != nil {
		t.Fatal(err)
	}
	kAlphaRot, err := svc.Rotate(alphaCtx, fullAuthz, kAlpha.Key.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, kAlphaRot, "alpha_v2_", 56)
	if _, err := svc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: kAlpha.Secret}); err != nil {
		t.Fatalf("old alpha key failed during grace: %v", err)
	}
	if _, err := svc.Verify(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: kAlphaRot.Secret}); err != nil {
		t.Fatalf("rotated alpha key failed: %v", err)
	}

	// Enterprise -> Organization ancestry inheritance: org-1 inherits enterprise, org-2 overrides prefix only.
	entCtx := bindScopeRef(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, entRef)
	org1Ctx := bindScopeRef(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, org1Ref)
	org2Ctx := bindScopeRef(t, scope.PrincipalRef{Kind: "user", ID: "admin"}, org2Ref)
	if _, err := setSvc.Update(entCtx, fullAuthz, apikey.SettingKeyPrefix, json.RawMessage(`"corp_"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setSvc.Update(entCtx, fullAuthz, apikey.SettingKeySecretLength, json.RawMessage(`50`)); err != nil {
		t.Fatal(err)
	}
	if _, err := setSvc.Update(org2Ctx, fullAuthz, apikey.SettingKeyPrefix, json.RawMessage(`"corp_eu_"`)); err != nil {
		t.Fatal(err)
	}
	kOrg1, err := svc.Create(org1Ctx, fullAuthz, apikey.CreateRequest{Name: "o1", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, kOrg1, "corp_", 50)
	kOrg2, err := svc.Create(org2Ctx, fullAuthz, apikey.CreateRequest{Name: "o2", Permissions: []string{"books.read"}})
	if err != nil {
		t.Fatal(err)
	}
	assertKeyFormat(t, kOrg2, "corp_eu_", 50)

	// Adversarial T3: Settings resolver failure / corruption fails closed on both Create and Rotate (zero silent fallback).
	boom := errors.New("settings db unavailable")
	failCases := []struct {
		name     string
		resolver apikey.SettingsResolver
		wantErr  error
	}{
		{
			name:     "prefix-resolve-err",
			resolver: staticSettingsResolver{errs: map[string]error{apikey.SettingKeyPrefix: boom}},
			wantErr:  boom,
		},
		{
			name: "prefix-corrupt-json",
			resolver: staticSettingsResolver{vals: map[string]settings.Result{
				apikey.SettingKeyPrefix:       {Value: json.RawMessage(`"_bad"`)},
				apikey.SettingKeySecretLength: {Value: json.RawMessage(`32`)},
			}},
			wantErr: apikey.ErrInvalid,
		},
		{
			name: "length-resolve-err",
			resolver: staticSettingsResolver{
				vals: map[string]settings.Result{apikey.SettingKeyPrefix: {Value: json.RawMessage(`"ok_"`)}},
				errs: map[string]error{apikey.SettingKeySecretLength: boom},
			},
			wantErr: boom,
		},
		{
			name: "length-below-floor",
			resolver: staticSettingsResolver{vals: map[string]settings.Result{
				apikey.SettingKeyPrefix:       {Value: json.RawMessage(`"ok_"`)},
				apikey.SettingKeySecretLength: {Value: json.RawMessage(`20`)},
			}},
			wantErr: apikey.ErrInvalid,
		},
	}
	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			fSvc, err := apikey.NewService(apikey.Config{Store: store, DefaultMode: apikey.AuthorityModeIndependentService, Clock: clock.Func(func() time.Time { return now }), Settings: tc.resolver})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fSvc.Create(alphaCtx, fullAuthz, apikey.CreateRequest{Name: "should-not-create", Permissions: []string{"books.read"}}); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Create err = %v, want %v", err, tc.wantErr)
			}
			if _, err := fSvc.Rotate(alphaCtx, fullAuthz, kAlpha.Key.ID, time.Hour); !errors.Is(err, tc.wantErr) {
				t.Fatalf("Rotate err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestAPIKeyConcurrentMultiTenantSettingsCreateAndRotateRace(t *testing.T) {
	defs, err := apikey.SettingDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	mem := settings.NewMemoryProvider(nil)
	c, _ := cache.NewMemory("app", "v", 256)
	setSvc, err := settings.NewWithOptions(mem, c, nil, time.Minute, settings.WithDefinitions(defs...))
	if err != nil {
		t.Fatal(err)
	}
	store := newTestSQLiteStore(t)
	svc, err := apikey.NewService(apikey.Config{Store: store, DefaultMode: apikey.AuthorityModeIndependentService, Settings: setSvc})
	if err != nil {
		t.Fatal(err)
	}

	authz := fixedAuthz{allowed: []string{apikey.PermissionManage, settings.PermissionWrite, "books.read"}}
	tACtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-a")
	tBCtx := bindPrincipal(t, scope.PrincipalRef{Kind: "user", ID: "bob"}, "t-b")

	_, _ = setSvc.Update(tACtx, authz, apikey.SettingKeyPrefix, json.RawMessage(`"ta1_"`))
	_, _ = setSvc.Update(tACtx, authz, apikey.SettingKeySecretLength, json.RawMessage(`34`))
	_, _ = setSvc.Update(tBCtx, authz, apikey.SettingKeyPrefix, json.RawMessage(`"tb1-"`))
	_, _ = setSvc.Update(tBCtx, authz, apikey.SettingKeySecretLength, json.RawMessage(`46`))

	start := make(chan struct{})
	var wg sync.WaitGroup
	// Writer goroutine toggles Tenant A between ("ta1_", 34) and ("ta2_", 52) while workers create keys across both tenants.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 12; i++ {
			if i%2 == 0 {
				_, _ = setSvc.Update(tACtx, authz, apikey.SettingKeyPrefix, json.RawMessage(`"ta2_"`))
				_, _ = setSvc.Update(tACtx, authz, apikey.SettingKeySecretLength, json.RawMessage(`52`))
			} else {
				_, _ = setSvc.Update(tACtx, authz, apikey.SettingKeyPrefix, json.RawMessage(`"ta1_"`))
				_, _ = setSvc.Update(tACtx, authz, apikey.SettingKeySecretLength, json.RawMessage(`34`))
			}
		}
	}()

	for w := 0; w < 6; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 5; i++ {
				if w%2 == 0 {
					k, err := svc.Create(tACtx, authz, apikey.CreateRequest{Name: fmt.Sprintf("a-%d-%d", w, i), Permissions: []string{"books.read"}})
					if err != nil {
						t.Errorf("tenant A Create: %v", err)
						return
					}
					if !strings.HasPrefix(k.Secret, "ta1_") && !strings.HasPrefix(k.Secret, "ta2_") {
						t.Errorf("tenant A leaked unexpected prefix: %q", k.Secret)
					}
				} else {
					k, err := svc.Create(tBCtx, authz, apikey.CreateRequest{Name: fmt.Sprintf("b-%d-%d", w, i), Permissions: []string{"books.read"}})
					if err != nil {
						t.Errorf("tenant B Create: %v", err)
						return
					}
					body := strings.TrimPrefix(k.Secret, "tb1-")
					if !strings.HasPrefix(k.Secret, "tb1-") || len(body) != 46 || !isBase62(body) {
						t.Errorf("tenant B cross-tenant corruption: %q", k.Secret)
					}
				}
			}
		}()
	}
	close(start)
	wg.Wait()
}
