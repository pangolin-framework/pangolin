package settings_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type rtAllowAll struct{}

func (rtAllowAll) Authorize(context.Context, string) error { return nil }

type countingSettingsProvider struct {
	*settings.MemoryProvider
	reads atomic.Int32
}

func (c *countingSettingsProvider) Read(ctx context.Context, layers []settings.Layer, key string) (settings.Snapshot, error) {
	c.reads.Add(1)
	return c.MemoryProvider.Read(ctx, layers, key)
}

type basicOnlyProvider struct {
	inner *settings.MemoryProvider
}

func (b basicOnlyProvider) Read(ctx context.Context, layers []settings.Layer, key string) (settings.Snapshot, error) {
	return b.inner.Read(ctx, layers, key)
}

func TestResolveTenantIsolationCachingLockAndEncryption(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	dist, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	memCache, err := cache.NewMemory("settings-test", "v1", 64)
	if err != nil {
		t.Fatal(err)
	}
	memProv := settings.NewMemoryProvider(nil)
	spyProv := &countingSettingsProvider{MemoryProvider: memProv}

	ringStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(ringStore, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kr.EnsureActive(ctx, keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM); err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(kr, false)
	if err != nil {
		t.Fatal(err)
	}

	// Validate WithDistributedCacheEpochTTL option guards.
	if _, err := settings.NewWithOptions(spyProv, memCache, nil, time.Minute,
		settings.WithDistributedCache(dist, settings.WithDistributedCacheEpochTTL(0)),
	); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("zero WithDistributedCacheEpochTTL expected ErrInvalid, got %v", err)
	}

	cfgReader, err := config.NewLoader(nil).Load([]config.Source{{
		Name:   "environment",
		Values: map[string]string{"Settings:auth.locked_policy": "locked-cfg"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	lockedProv, err := settings.WithLockedConfiguration(memProv, cfgReader, nil, "auth.locked_policy")
	if err != nil {
		t.Fatal(err)
	}

	defs := []settings.Definition{
		{Key: "auth.ttl", Default: json.RawMessage(`"15m"`), Inherit: true, DisallowUserLayer: true},
		{Key: "auth.local_only", Default: json.RawMessage(`"def-local"`), Inherit: false, DisallowUserLayer: true},
		{Key: "auth.locked_policy", Default: json.RawMessage(`"def-lock"`), Inherit: true, DisallowUserLayer: true},
		{Key: "auth.secret", Default: json.RawMessage(`""`), Inherit: true, DisallowUserLayer: true, Encrypted: true},
		{Key: "ui.theme", Default: json.RawMessage(`"light"`), Inherit: true, DisallowUserLayer: false},
	}

	// Non-detailed provider path: verify ResolveTenant works without scope.Current,
	// rejects unregistered and DisallowUserLayer:false keys, inherits Global->Tenant,
	// and hits dist cache with 0 DB reads + O(1) invalidation.
	svc, err := settings.NewWithOptions(spyProv, memCache, nil, time.Minute,
		settings.WithDistributedCache(dist,
			settings.WithDistributedCacheTTL(time.Minute),
			settings.WithDistributedCacheEpochTTL(10*time.Minute),
		),
		settings.WithDefinitions(defs...),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResolveTenant(ctx, "t-alpha", "missing.key"); !errors.Is(err, settings.ErrInvalid) || !errors.Is(err, settings.ErrNotDefined) {
		t.Fatalf("unregistered key expected ErrInvalid+ErrNotDefined, got %v", err)
	}
	if _, err := svc.ResolveTenant(ctx, "t-alpha", "ui.theme"); !errors.Is(err, settings.ErrInvalid) || errors.Is(err, settings.ErrNotDefined) {
		t.Fatalf("DisallowUserLayer=false key expected ErrInvalid (not ErrNotDefined), got %v", err)
	}
	if _, err := svc.ResolveTenant(ctx, "", "auth.ttl"); !errors.Is(err, settings.ErrInvalid) || errors.Is(err, settings.ErrNotDefined) {
		t.Fatalf("empty tenant expected ErrInvalid (not ErrNotDefined), got %v", err)
	}
	svcBasic, err := settings.NewWithOptions(basicOnlyProvider{inner: memProv}, memCache, nil, time.Minute, settings.WithDefinitions(defs...))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcBasic.ResolveTenant(ctx, "t-alpha", "auth.secret"); !errors.Is(err, settings.ErrEncryptorRequired) {
		t.Fatalf("encrypted key without encryptor on non-detailed provider expected ErrEncryptorRequired, got %v", err)
	}

	// Seed Global + Tenant layers.
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "t-alpha", true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	alphaCtx, err := reg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateLayer(alphaCtx, rtAllowAll{}, settings.LayerGlobal, "auth.ttl", json.RawMessage(`"30m"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateLayer(alphaCtx, rtAllowAll{}, settings.LayerGlobal, "auth.local_only", json.RawMessage(`"global-local"`)); err != nil {
		t.Fatal(err)
	}
	// ResolveTenant with NO scope binding in ctx succeeds and honors Inherit=true/false.
	if got, err := svc.ResolveTenant(context.Background(), "t-alpha", "auth.ttl"); err != nil || string(got.Value) != `"30m"` {
		t.Fatalf("expected global inherit 30m, got %s err=%v", got.Value, err)
	}
	readsAfterMiss := spyProv.reads.Load()
	if got, err := svc.ResolveTenant(context.Background(), "t-alpha", "auth.ttl"); err != nil || string(got.Value) != `"30m"` {
		t.Fatalf("expected cached 30m, got %s err=%v", got.Value, err)
	}
	if spyProv.reads.Load() != readsAfterMiss {
		t.Fatalf("expected 0 DB reads on warm dist cache: %d->%d", readsAfterMiss, spyProv.reads.Load())
	}
	if got, err := svc.ResolveTenant(context.Background(), "t-alpha", "auth.local_only"); err != nil || string(got.Value) != `"def-local"` {
		t.Fatalf("Inherit=false must ignore Global layer, got %s err=%v", got.Value, err)
	}
	// Tenant update invalidates dist cache in O(1) and keeps t-beta isolated.
	if _, err := svc.UpdateLayer(alphaCtx, rtAllowAll{}, settings.LayerTenant, "auth.ttl", json.RawMessage(`"45m"`)); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.ResolveTenant(context.Background(), "t-alpha", "auth.ttl"); err != nil || string(got.Value) != `"45m"` {
		t.Fatalf("t-alpha expected 45m after update, got %s err=%v", got.Value, err)
	}
	if got, err := svc.ResolveTenant(context.Background(), "t-beta", "auth.ttl"); err != nil || string(got.Value) != `"30m"` {
		t.Fatalf("t-beta expected global 30m, got %s err=%v", got.Value, err)
	}

	// DetailedProvider path: locked config wins and Encrypted setting decrypts without caching.
	svcDetailed, err := settings.NewWithOptions(lockedProv, memCache, nil, time.Minute,
		settings.WithEncryptor(enc, keyring.PurposeSettingsEncryption),
		settings.WithDistributedCache(dist, settings.WithDistributedCacheTTL(time.Minute)),
		settings.WithDefinitions(defs...),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcDetailed.UpdateLayer(alphaCtx, rtAllowAll{}, settings.LayerTenant, "auth.secret", json.RawMessage(`"top-secret"`)); err != nil {
		t.Fatal(err)
	}
	if got, err := svcDetailed.ResolveTenant(context.Background(), "t-alpha", "auth.locked_policy"); err != nil || string(got.Value) != `"locked-cfg"` {
		t.Fatalf("locked key expected locked-cfg, got %s err=%v", got.Value, err)
	}
	if got, err := svcDetailed.ResolveTenant(context.Background(), "t-alpha", "auth.secret"); err != nil || string(got.Value) != `"top-secret"` {
		t.Fatalf("encrypted secret decrypt failed: %s err=%v", got.Value, err)
	}
}
