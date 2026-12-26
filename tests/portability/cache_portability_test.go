package portability_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	i18ndb "github.com/pangolin-framework/pangolin/platform/i18n/database"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type cachePortAllowAll struct{}

func (cachePortAllowAll) Authorize(context.Context, string) error { return nil }

type cachePortDummyRes struct{ key string }

func (cachePortDummyRes) Capabilities() dbport.Capabilities { return dbport.Capabilities{} }
func (d cachePortDummyRes) DatabaseKey() string             { return d.key }
func (d cachePortDummyRes) RequiresTransaction() bool       { return false }
func (d cachePortDummyRes) Dialect() dbport.Dialect         { return dbport.SQLiteDialect }
func (d cachePortDummyRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, nil, nil
}

// runCachePortabilityChecks exercises database-backed distributed cache integration
// across PostgreSQL (incl. FORCE RLS system grant read), MySQL, and SQLite.
func runCachePortabilityChecks(
	t *testing.T,
	h engineHarness,
	dialect dbport.Dialect,
	mgr uow.UnitOfWorkManager,
	aliceCtx context.Context,
) {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	sharedCache, err := kcache.NewMemory(256, clk)
	if err != nil {
		t.Fatalf("[%s] kcache.NewMemory: %v", h.Name, err)
	}
	b, ok := scope.Current(aliceCtx)
	if !ok {
		t.Fatalf("[%s] CachePortability requires bound aliceCtx", h.Name)
	}
	target := b.Ref
	alice := b.Principal

	// 1. policy.CachedGrantStore + ListGrantsForPermission (incl. PG FORCE RLS system grants & DeleteRoleCascade).
	polStore, err := policydb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] policydb.NewStore: %v", h.Name, err)
	}
	cachedPol, err := policy.NewCachedGrantStore(polStore, sharedCache, policy.WithGrantCacheTTL(time.Minute))
	if err != nil {
		t.Fatalf("[%s] policy.NewCachedGrantStore: %v", h.Name, err)
	}
	authz := &policy.GrantAuthorizer{Store: cachedPol}
	const roleID = "cache-port-editor"
	const permCode = "cacheport.doc.write"
	const sysPerm = "cacheport.sys.read"
	otherTarget := scope.ScopeRef{TenantID: "cache-port-other", Kind: "tenant", ID: "cache-port-other"}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, rerr := cachedPol.CreateRole(txCtx, policy.Role{Scope: target, ID: roleID, Name: "CachePortEditor"}); rerr != nil {
			return rerr
		}
		if aerr := cachedPol.AssignRole(txCtx, policy.RoleAssignment{Scope: target, Principal: alice, RoleID: roleID}); aerr != nil {
			return aerr
		}
		if gerr := cachedPol.SetGrant(txCtx, policy.Grant{Scope: target, Provider: policy.ProviderRole, ProviderKey: roleID, Permission: permCode, Decision: policy.Allow}); gerr != nil {
			return gerr
		}
		if gerr := cachedPol.SetGrant(txCtx, policy.Grant{Scope: scope.ScopeRef{}, Provider: policy.ProviderSystem, ProviderKey: "system", Permission: sysPerm, Decision: policy.Allow}); gerr != nil {
			return gerr
		}
		return cachedPol.SetGrant(txCtx, policy.Grant{Scope: otherTarget, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: permCode, Decision: policy.Deny})
	}); err != nil {
		t.Fatalf("[%s] policy seed tx: %v", h.Name, err)
	}
	// Verify ListGrantsForPermission isolates target+system grants cleanly.
	gotTarget, err := polStore.ListGrantsForPermission(ctx, target, permCode)
	if err != nil {
		t.Fatalf("[%s] ListGrantsForPermission(target): %v", h.Name, err)
	}
	if len(gotTarget) != 1 || gotTarget[0].Scope != target || gotTarget[0].Decision != policy.Allow {
		t.Fatalf("[%s] unexpected ListGrantsForPermission(target): %+v", h.Name, gotTarget)
	}
	gotSys, err := polStore.ListGrantsForPermission(ctx, target, sysPerm)
	if err != nil {
		t.Fatalf("[%s] ListGrantsForPermission(sys): %v", h.Name, err)
	}
	if len(gotSys) != 1 || gotSys[0].Provider != policy.ProviderSystem || gotSys[0].Decision != policy.Allow {
		t.Fatalf("[%s] unexpected ListGrantsForPermission(sys): %+v", h.Name, gotSys)
	}
	// Warm CachedGrantStore and verify immediate O(1) denial after DeleteRoleCascade.
	if err := authz.AuthorizePrincipal(ctx, target, alice, permCode); err != nil {
		t.Fatalf("[%s] expected allow before cascade delete: %v", h.Name, err)
	}
	if err := authz.AuthorizePrincipal(ctx, target, alice, sysPerm); err != nil {
		t.Fatalf("[%s] expected system allow: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return cachedPol.DeleteRoleCascade(txCtx, target, roleID)
	}); err != nil {
		t.Fatalf("[%s] DeleteRoleCascade: %v", h.Name, err)
	}
	if err := authz.AuthorizePrincipal(ctx, target, alice, permCode); err == nil {
		t.Fatalf("[%s] DeleteRoleCascade must immediately revoke cached allow", h.Name)
	}

	// 2. settings/database.Store.Cache + settings.WithDistributedCache.
	setStore, err := settingsdb.NewStore(h.AuthorityDB, dialect, nil)
	if err != nil {
		t.Fatalf("[%s] settingsdb.NewStore: %v", h.Name, err)
	}
	setStore.Cache = sharedCache
	setCache, err := cache.NewMemory("cache-port", "v1", 32)
	if err != nil {
		t.Fatalf("[%s] cache.NewMemory: %v", h.Name, err)
	}
	setSvc, err := settings.NewWithOptions(setStore, setCache, nil, time.Minute,
		settings.WithDistributedCache(sharedCache, settings.WithDistributedCacheTTL(time.Minute)),
		settings.WithDefinitions(
			settings.Definition{Key: "cacheport.theme", Default: json.RawMessage(`"light"`), Inherit: true},
		),
	)
	if err != nil {
		t.Fatalf("[%s] settings.NewWithOptions: %v", h.Name, err)
	}
	if _, err := setSvc.UpdateLayer(aliceCtx, cachePortAllowAll{}, settings.LayerGlobal, "cacheport.theme", json.RawMessage(`"solar"`)); err != nil {
		t.Fatalf("[%s] settings UpdateLayer solar: %v", h.Name, err)
	}
	if got, err := setSvc.Resolve(aliceCtx, "cacheport.theme"); err != nil || string(got.Value) != `"solar"` {
		t.Fatalf("[%s] settings Resolve solar = (%q, %v)", h.Name, got.Value, err)
	}
	if _, err := setSvc.UpdateLayer(aliceCtx, cachePortAllowAll{}, settings.LayerGlobal, "cacheport.theme", json.RawMessage(`"dark"`)); err != nil {
		t.Fatalf("[%s] settings UpdateLayer dark: %v", h.Name, err)
	}
	if got, err := setSvc.Resolve(aliceCtx, "cacheport.theme"); err != nil || string(got.Value) != `"dark"` {
		t.Fatalf("[%s] settings Resolve after invalidation = (%q, %v)", h.Name, got.Value, err)
	}

	// 3. i18n/database.Store.Cache + i18n.NewCachedOverrideStore.
	i18nStore, err := i18ndb.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] i18ndb.NewStore: %v", h.Name, err)
	}
	i18nStore.Cache = sharedCache
	cachedI18n, err := i18n.NewCachedOverrideStore(i18nStore, sharedCache, i18n.WithOverrideCacheTTL(time.Minute))
	if err != nil {
		t.Fatalf("[%s] i18n.NewCachedOverrideStore: %v", h.Name, err)
	}
	v0, err := cachedI18n.Version(ctx)
	if err != nil {
		t.Fatalf("[%s] cachedI18n.Version: %v", h.Name, err)
	}
	if err := cachedI18n.SetOverride(ctx, i18n.Override{
		TenantID: target.TenantID, Resource: "cacheport", Locale: "en", Key: "hello", Value: "world",
	}); err != nil {
		t.Fatalf("[%s] cachedI18n.SetOverride: %v", h.Name, err)
	}
	v1, err := cachedI18n.Version(ctx)
	if err != nil || v1 <= v0 {
		t.Fatalf("[%s] expected i18n version bump after invalidation: v0=%d v1=%d err=%v", h.Name, v0, v1, err)
	}
	if err := cachedI18n.SetTenantTimezone(ctx, target.TenantID, "Asia/Tokyo"); err != nil {
		t.Fatalf("[%s] SetTenantTimezone Tokyo: %v", h.Name, err)
	}
	if tz, found, err := cachedI18n.GetTenantTimezone(ctx, target.TenantID); err != nil || !found || tz != "Asia/Tokyo" {
		t.Fatalf("[%s] GetTenantTimezone Tokyo: %q %v %v", h.Name, tz, found, err)
	}
	if err := cachedI18n.SetTenantTimezone(ctx, target.TenantID, "UTC"); err != nil {
		t.Fatalf("[%s] SetTenantTimezone UTC: %v", h.Name, err)
	}
	if tz, found, err := cachedI18n.GetTenantTimezone(ctx, target.TenantID); err != nil || !found || tz != "UTC" {
		t.Fatalf("[%s] GetTenantTimezone UTC after invalidation: %q %v %v", h.Name, tz, found, err)
	}

	// 4. tenantdb.RouteCache + keyring/database WithCache + revoked key fail-closed on warm pool.
	krStore, err := keyringdb.NewStore(h.AuthorityDB, dialect, nil)
	if err != nil {
		t.Fatalf("[%s] keyringdb.NewStore: %v", h.Name, err)
	}
	kr, err := keyring.NewManager(krStore, keyring.WithClock(clk), keyring.WithCache(sharedCache))
	if err != nil {
		t.Fatalf("[%s] keyring.NewManager: %v", h.Name, err)
	}
	dsnKey, err := kr.EnsureActive(ctx, tenantdb.PurposeDSNEncryption, keyring.AlgAES256GCM)
	if err != nil {
		t.Fatalf("[%s] kr.EnsureActive: %v", h.Name, err)
	}
	enc, err := keyring.NewAESGCMEncryptor(kr, false)
	if err != nil {
		t.Fatalf("[%s] keyring.NewAESGCMEncryptor: %v", h.Name, err)
	}
	tdbRepo, err := tdbstore.NewStore(h.AuthorityDB, dialect)
	if err != nil {
		t.Fatalf("[%s] tdbstore.NewStore: %v", h.Name, err)
	}
	poolCache, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{
		MaxPools: 8,
		IdleTTL:  time.Minute,
		Clock:    clk,
		Opener: func(_ context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
			return cachePortDummyRes{key: dsn}, func() error { return nil }, nil
		},
	})
	if err != nil {
		t.Fatalf("[%s] tenantdb.NewPoolCache: %v", h.Name, err)
	}
	defer func() {
		if cerr := poolCache.Close(); cerr != nil {
			t.Errorf("[%s] poolCache.Close: %v", h.Name, cerr)
		}
	}()
	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource:  cachePortDummyRes{key: "shared"},
		Store:            tdbRepo,
		Encryptor:        enc,
		Cache:            poolCache,
		Clock:            clk,
		RouteCache:       sharedCache,
		RouteCacheTTL:    time.Minute,
		RouteNegativeTTL: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("[%s] tenantdb.NewTenantResourceRouter: %v", h.Name, err)
	}
	if _, err := router.SetTenantDatabase(ctx, target.TenantID, dbport.EnginePostgres, "postgres://u:p@db/cacheport", tenantdb.StateActive); err != nil {
		t.Fatalf("[%s] SetTenantDatabase: %v", h.Name, err)
	}
	warmRes, err := router.Resolve(aliceCtx)
	if err != nil {
		t.Fatalf("[%s] warm Resolve: %v", h.Name, err)
	}
	warmRes.(interface{ Release() }).Release()
	if err := kr.Revoke(ctx, tenantdb.PurposeDSNEncryption, dsnKey.ID); err != nil {
		t.Fatalf("[%s] kr.Revoke: %v", h.Name, err)
	}
	if _, err := router.Resolve(aliceCtx); err == nil {
		t.Fatalf("[%s] warm PoolCache Resolve must fail closed after PurposeDSNEncryption key revoke", h.Name)
	}
	if err := router.RemoveTenantDatabase(ctx, target.TenantID); err != nil {
		t.Fatalf("[%s] RemoveTenantDatabase: %v", h.Name, err)
	}
}

func TestCachePortabilitySQLite(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "cache-port.db")
	res, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := res.Pool().Close(); cerr != nil {
			t.Errorf("sqlite close: %v", cerr)
		}
	}()
	dialect := res.Dialect()
	sources := migration.JoinFS(map[string]fs.FS{
		"tenant":      tenancydb.MigrationsFor(dialect.Engine),
		"permissions": policydb.MigrationsFor(dialect.Engine),
		"settings":    settingsdb.MigrationsFor(dialect.Engine),
		"i18n":        i18ndb.MigrationsFor(dialect.Engine),
		"keyring":     keyringdb.MigrationsFor(dialect.Engine),
		"tenantdb":    tdbstore.MigrationsFor(dialect.Engine),
	})
	mods := []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "permissions", DependsOn: []string{"tenant"}, Directory: "permissions"},
		{Module: "settings", DependsOn: []string{"tenant"}, Directory: "settings"},
		{Module: "i18n", DependsOn: []string{"tenant"}, Directory: "i18n"},
		{Module: "keyring", DependsOn: []string{"tenant"}, Directory: "keyring"},
		{Module: "tenantdb", DependsOn: []string{"tenant"}, Directory: "tenantdb"},
	}
	runner, err := migration.New(res.Pool(), dialect, sources, 4960012, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) { return alice, "cache-port-t1", true }
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx, err := reg.Bind(ctx, scope.ScopeRef{TenantID: "cache-port-t1", Kind: "tenant", ID: "cache-port-t1"})
	if err != nil {
		t.Fatal(err)
	}
	runCachePortabilityChecks(t, engineHarness{
		Name:        "sqlite",
		Config:      configMap{"database.driver": "sqlite"},
		AdminDB:     res.Pool(),
		AuthorityDB: res.Pool(),
		Resource:    res,
	}, dialect, mgr, aliceCtx)
}
