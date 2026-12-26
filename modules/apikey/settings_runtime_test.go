package apikey_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type emptyValueSettingsStub struct{}

func (emptyValueSettingsStub) Resolve(context.Context, string) (settings.Result, error) {
	return settings.Result{}, nil
}
func (emptyValueSettingsStub) ResolveTenant(context.Context, string, string) (settings.Result, error) {
	return settings.Result{}, nil
}

func TestAPIKeyRuntimeTouchIntervalAndCacheOptionValidation(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey-rt-settings.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := res.Pool().Close(); cerr != nil {
			t.Errorf("close sqlite: %v", cerr)
		}
	}()
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(dialect.Engine),
	}), 4500001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	dbStore, err := apikeydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyKeyRepo{Store: dbStore}

	// Negative CacheEpochTTL / NegativeCacheTTL fail closed at NewService.
	if _, err := apikey.NewService(apikey.Config{
		Store:         spy,
		DefaultMode:   apikey.AuthorityModeIndependentService,
		CacheEpochTTL: -time.Second,
	}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("negative CacheEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := apikey.NewService(apikey.Config{
		Store:            spy,
		DefaultMode:      apikey.AuthorityModeIndependentService,
		NegativeCacheTTL: -time.Second,
	}); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("negative NegativeCacheTTL expected ErrInvalid, got %v", err)
	}

	defs, err := apikey.SettingDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	memProv := settings.NewMemoryProvider(nil)
	scopedMem, err := cache.NewMemory("apikey-test", "v1", 64)
	if err != nil {
		t.Fatal(err)
	}
	distCache, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
	setSvc, err := settings.NewWithOptions(memProv, scopedMem, nil, time.Minute,
		settings.WithDistributedCache(distCache, settings.WithDistributedCacheTTL(time.Minute)),
		settings.WithDefinitions(defs...),
	)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:            spy,
		Clock:            clk,
		DefaultMode:      apikey.AuthorityModeIndependentService,
		Settings:         setSvc,
		Cache:            distCache,
		CacheTTL:         time.Minute,
		CacheEpochTTL:    10 * time.Minute,
		NegativeCacheTTL: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	admCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	// Verify DisallowUserLayer rejects user-layer override.
	if _, err := setSvc.UpdateLayer(admCtx, allowAuthz{}, settings.LayerUser, apikey.SettingKeyLastUsedTouchInterval, json.RawMessage(`"0s"`)); !errors.Is(err, settings.ErrInvalid) {
		t.Fatalf("LayerUser override on last_used_touch_interval expected ErrInvalid, got %v", err)
	}

	issued, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{Name: "dyn-touch", Permissions: []string{"doc.read"}})
	if err != nil {
		t.Fatal(err)
	}
	cred := secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}

	// Set tenant policy to "2m": second Verify at +45s must NOT touch DB.
	if _, err := setSvc.UpdateLayer(admCtx, allowAuthz{}, settings.LayerTenant, apikey.SettingKeyLastUsedTouchInterval, json.RawMessage(`"2m"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	touches0 := spy.touches.Load()
	clk.Advance(45 * time.Second)
	if _, err := svc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if spy.touches.Load() != touches0 {
		t.Fatalf("expected 0 touches within 2m setting window: %d->%d", touches0, spy.touches.Load())
	}

	// Dynamically switch tenant policy to "0s": next Verify immediately touches DB (O(1) invalidation).
	if _, err := setSvc.UpdateLayer(admCtx, allowAuthz{}, settings.LayerTenant, apikey.SettingKeyLastUsedTouchInterval, json.RawMessage(`"0s"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if spy.touches.Load() != touches0+1 {
		t.Fatalf("expected immediate touch after switching setting to 0s: %d->%d", touches0, spy.touches.Load())
	}

	// SettingConverters check for last_used_touch_interval.
	convs := apikey.SettingConverters()
	if raw, err := convs[apikey.SettingKeyLastUsedTouchInterval]("90s"); err != nil || string(raw) != `"1m30s"` {
		t.Fatalf("converter valid touch interval = (%s, %v)", raw, err)
	}
	if _, err := convs[apikey.SettingKeyLastUsedTouchInterval]("-5s"); !errors.Is(err, apikey.ErrInvalid) {
		t.Fatalf("converter negative touch interval expected ErrInvalid, got %v", err)
	}

	// Stub returning empty Value falls back cleanly to Config.LastUsedTouchInterval.
	stubSvc, err := apikey.NewService(apikey.Config{
		Store:                 spy,
		Clock:                 clk,
		DefaultMode:           apikey.AuthorityModeIndependentService,
		Settings:              emptyValueSettingsStub{},
		LastUsedTouchInterval: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	tStub := spy.touches.Load()
	clk.Advance(10 * time.Second)
	if _, err := stubSvc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if spy.touches.Load() != tStub {
		t.Fatalf("empty Value stub should fall back to 1m Config.LastUsedTouchInterval: %d->%d", tStub, spy.touches.Load())
	}

	// Real *settings.Service: unregistered key (ErrNotDefined) silently falls back,
	// and corrupt JSON stored directly in provider logs warning and falls back to Config.
	emptyScoped, err := cache.NewMemory("apikey-test-empty", "v1", 16)
	if err != nil {
		t.Fatal(err)
	}
	emptySetSvc, err := settings.NewWithOptions(settings.NewMemoryProvider(nil), emptyScoped, nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	undefSvc, err := apikey.NewService(apikey.Config{
		Store:                 spy,
		Clock:                 clk,
		DefaultMode:           apikey.AuthorityModeIndependentService,
		Settings:              emptySetSvc,
		LastUsedTouchInterval: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := undefSvc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if spy.touches.Load() != tStub {
		t.Fatalf("unregistered setting key should fall back to 1m Config.LastUsedTouchInterval: %d->%d", tStub, spy.touches.Load())
	}
	corruptProv := settings.NewMemoryProvider(nil)
	if _, err := corruptProv.Put(ctx, settings.Layer{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}, apikey.SettingKeyLastUsedTouchInterval, json.RawMessage(`"not-a-duration"`)); err != nil {
		t.Fatal(err)
	}
	corruptScoped, err := cache.NewMemory("apikey-test-corrupt", "v1", 16)
	if err != nil {
		t.Fatal(err)
	}
	corruptSetSvc, err := settings.NewWithOptions(corruptProv, corruptScoped, nil, time.Minute, settings.WithDefinitions(defs...))
	if err != nil {
		t.Fatal(err)
	}
	corruptSvc, err := apikey.NewService(apikey.Config{
		Store:                 spy,
		Clock:                 clk,
		DefaultMode:           apikey.AuthorityModeIndependentService,
		Settings:              corruptSetSvc,
		LastUsedTouchInterval: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := corruptSvc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if spy.touches.Load() != tStub {
		t.Fatalf("corrupt setting should warn and fall back to 1m Config.LastUsedTouchInterval: %d->%d", tStub, spy.touches.Load())
	}
}
