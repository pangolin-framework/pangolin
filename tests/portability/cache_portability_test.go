package portability_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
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
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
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

	// 5. modules/apikey/database Touch throttle + immediate Revoke invalidation.
	akStore, err := apikeydb.NewStore(h.AdminDB, dialect)
	if err != nil {
		t.Fatalf("[%s] apikeydb.NewStore: %v", h.Name, err)
	}
	akSvc, err := apikey.NewService(apikey.Config{
		Store:                 akStore,
		Clock:                 clk,
		DefaultMode:           apikey.AuthorityModeIndependentService,
		Cache:                 sharedCache,
		CacheTTL:              time.Minute,
		LastUsedTouchInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("[%s] apikey.NewService: %v", h.Name, err)
	}
	var issued apikey.IssuedKey
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var cerr error
		issued, cerr = akSvc.Create(txCtx, cachePortAllowAll{}, apikey.CreateRequest{
			Name:        "cache-port-ak",
			Permissions: []string{"cacheport.doc.read"},
		})
		return cerr
	}); err != nil {
		t.Fatalf("[%s] apikey Create: %v", h.Name, err)
	}
	cred := secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}
	if _, err := akSvc.Verify(ctx, cred); err != nil {
		t.Fatalf("[%s] apikey first Verify: %v", h.Name, err)
	}
	firstKey, err := akStore.Get(ctx, target, issued.Key.ID)
	if err != nil || firstKey.LastUsedAt == nil {
		t.Fatalf("[%s] apikey expected LastUsedAt set after first Verify: %+v err=%v", h.Name, firstKey, err)
	}
	firstTouch := *firstKey.LastUsedAt
	clk.Advance(10 * time.Second)
	if _, err := akSvc.Verify(ctx, cred); err != nil {
		t.Fatalf("[%s] apikey second Verify (throttled): %v", h.Name, err)
	}
	if _, err := akSvc.Verify(ctx, cred); err != nil {
		t.Fatalf("[%s] apikey warm Verify: %v", h.Name, err)
	}
	secondKey, err := akStore.Get(ctx, target, issued.Key.ID)
	if err != nil || secondKey.LastUsedAt == nil || !secondKey.LastUsedAt.Equal(firstTouch) {
		t.Fatalf("[%s] apikey TouchLastUsed should be throttled inside 30s: %v -> %v err=%v", h.Name, firstTouch, secondKey.LastUsedAt, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return akSvc.Revoke(txCtx, cachePortAllowAll{}, issued.Key.ID)
	}); err != nil {
		t.Fatalf("[%s] apikey Revoke: %v", h.Name, err)
	}
	if _, err := akSvc.Verify(ctx, cred); err == nil {
		t.Fatalf("[%s] revoked apikey must fail Verify immediately", h.Name)
	}

	// 6. modules/tenantmanagement/database DSNCiphertext hit/miss parity + Suspend invalidation.
	if _, err := kr.EnsureActive(ctx, tm.PurposeTenantDSN, keyring.AlgAES256GCM); err != nil {
		t.Fatalf("[%s] kr.EnsureActive(PurposeTenantDSN): %v", h.Name, err)
	}
	tmStore, err := tmdb.NewStore(h.AdminDB, dialect)
	if err != nil {
		t.Fatalf("[%s] tmdb.NewStore: %v", h.Name, err)
	}
	tmNodeA, err := tm.NewService(tmStore, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache), tm.WithKeyRing(kr))
	if err != nil {
		t.Fatalf("[%s] tmNodeA: %v", h.Name, err)
	}
	tmNodeB, err := tm.NewService(tmStore, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache), tm.WithKeyRing(kr))
	if err != nil {
		t.Fatalf("[%s] tmNodeB: %v", h.Name, err)
	}
	const tmID = "t-cache-port-dsn"
	const tmName = "CachePortCorp"
	const tmNorm = "cacheportcorp"
	var tmCreated tm.Tenant
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var cerr error
		tmCreated, cerr = tmNodeA.Create(txCtx, tmID, tmName, "postgres://secret@db/cacheportcorp", domain.ExtraProperties{})
		return cerr
	}); err != nil {
		t.Fatalf("[%s] tmNodeA.Create: %v", h.Name, err)
	}
	tmMiss, found, err := tmNodeB.FindByIDOrName(ctx, tmNorm)
	if err != nil || !found || tmMiss.DSNCiphertext == "" || tmMiss.DSNCiphertext != tmCreated.DSNCiphertext {
		t.Fatalf("[%s] tm miss DSNCiphertext mismatch: found=%v err=%v", h.Name, found, err)
	}
	tmHit, found, err := tmNodeB.FindByIDOrName(ctx, tmNorm)
	if err != nil || !found || tmHit.DSNCiphertext != tmCreated.DSNCiphertext {
		t.Fatalf("[%s] tm hit DSNCiphertext mismatch: found=%v err=%v", h.Name, found, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return tmNodeA.Suspend(txCtx, tmID, 1)
	}); err != nil {
		t.Fatalf("[%s] tmNodeA.Suspend: %v", h.Name, err)
	}
	if _, err := tmNodeB.CheckActive(ctx, tmNorm); err == nil {
		t.Fatalf("[%s] tmNodeB must reject suspended tenant immediately", h.Name)
	}

	// 7. tenancy/database CachedAuthority + InvalidateTenantMembership.
	tenantAuth := tenancydb.Authority{DB: h.AuthorityDB, Dialect: dialect}
	cachedAuth, err := tenancy.NewCachedAuthority(tenantAuth, sharedCache, tenancy.WithAuthorityClock(clk))
	if err != nil {
		t.Fatalf("[%s] tenancy.NewCachedAuthority: %v", h.Name, err)
	}
	var rev1, rev2 string
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(roCtx context.Context) error {
		var cerr error
		rev1, cerr = cachedAuth.Check(roCtx, alice, target.TenantID)
		return cerr
	}); err != nil || rev1 == "" {
		t.Fatalf("[%s] cachedAuth.Check first: rev=%q err=%v", h.Name, rev1, err)
	}
	if err := tenancy.InvalidateTenantMembership(ctx, sharedCache, target.TenantID, alice); err != nil {
		t.Fatalf("[%s] InvalidateTenantMembership: %v", h.Name, err)
	}
	if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(roCtx context.Context) error {
		var cerr error
		rev2, cerr = cachedAuth.Check(roCtx, alice, target.TenantID)
		return cerr
	}); err != nil || rev2 != rev1 {
		t.Fatalf("[%s] cachedAuth.Check after invalidation: rev1=%q rev2=%q err=%v", h.Name, rev1, rev2, err)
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
		"tenant":           tenancydb.MigrationsFor(dialect.Engine),
		"permissions":      policydb.MigrationsFor(dialect.Engine),
		"settings":         settingsdb.MigrationsFor(dialect.Engine),
		"i18n":             i18ndb.MigrationsFor(dialect.Engine),
		"keyring":          keyringdb.MigrationsFor(dialect.Engine),
		"tenantdb":         tdbstore.MigrationsFor(dialect.Engine),
		"apikey":           apikeydb.MigrationsFor(dialect.Engine),
		"tenantmanagement": tmdb.MigrationsFor(dialect.Engine),
	})
	mods := []migration.ModuleMigrations{
		{Module: "tenant", Directory: "tenant"},
		{Module: "permissions", DependsOn: []string{"tenant"}, Directory: "permissions"},
		{Module: "settings", DependsOn: []string{"tenant"}, Directory: "settings"},
		{Module: "i18n", DependsOn: []string{"tenant"}, Directory: "i18n"},
		{Module: "keyring", DependsOn: []string{"tenant"}, Directory: "keyring"},
		{Module: "tenantdb", DependsOn: []string{"tenant"}, Directory: "tenantdb"},
		{Module: "apikey", DependsOn: []string{"tenant"}, Directory: "apikey"},
		{Module: "tenantmanagement", DependsOn: []string{"tenant"}, Directory: "tenantmanagement"},
	}
	runner, err := migration.New(res.Pool(), dialect, sources, 4960012, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx,
		fmt.Sprintf("INSERT INTO %s(tenant_id, principal_kind, principal_id, state, revision) VALUES('cache-port-t1', 'user', 'alice', 'active', 1)",
			dialect.Table("pangolin_security", "tenant_memberships"))); err != nil {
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
