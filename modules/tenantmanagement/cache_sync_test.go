package tenantmanagement_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	tm "github.com/pangolin-framework/pangolin/modules/tenantmanagement"
	tmdb "github.com/pangolin-framework/pangolin/modules/tenantmanagement/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestTenantManagementMultiNodeSharedCacheSync(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tm-sync.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"tm": tmdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960011, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tm", Directory: "tm"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := tmdb.NewStore(db, dbport.SQLiteDialect)
	clk := clock.NewSentinelFake()
	sharedCache, _ := kcache.NewMemory(64, clk)

	nodeA, err := tm.NewService(store, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache))
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := tm.NewService(store, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache))
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	hCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})

	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, cErr := nodeA.Create(txCtx, "t-1", "Acme", "", domain.ExtraProperties{})
		return cErr
	}); err != nil {
		t.Fatal(err)
	}
	// Warm nodeB cache.
	if _, err := nodeB.CheckActive(ctx, "acme"); err != nil {
		t.Fatalf("nodeB should see active tenant: %v", err)
	}
	// Suspend on nodeA -> nodeB must immediately reject!
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return nodeA.Suspend(txCtx, "t-1", 1)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nodeB.CheckActive(ctx, "acme"); err == nil {
		t.Fatal("nodeB must immediately reject tenant suspended on nodeA via shared cache")
	}
}

type barrierTMStore struct {
	tm.Store
	entered chan struct{}
	release chan struct{}
	pause   atomic.Bool
}

func (b *barrierTMStore) GetByNormalizedName(ctx context.Context, norm string) (tm.Tenant, bool, error) {
	t, ok, err := b.Store.GetByNormalizedName(ctx, norm)
	if b.pause.CompareAndSwap(true, false) {
		close(b.entered)
		<-b.release
	}
	return t, ok, err
}

func TestTenantManagementSlowReaderBarrierDSNCiphertextAndLifecycleSync(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tm-barrier.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"tm": tmdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960011, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tm", Directory: "tm"}}); err != nil {
		t.Fatal(err)
	}
	baseStore, err := tmdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	bs := &barrierTMStore{
		Store:   baseStore,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	clk := clock.NewSentinelFake()
	sharedCache, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	memRing, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(memRing, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kr.EnsureActive(ctx, tm.PurposeTenantDSN, keyring.AlgAES256GCM); err != nil {
		t.Fatal(err)
	}
	nodeA, err := tm.NewService(baseStore, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache), tm.WithKeyRing(kr))
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := tm.NewService(bs, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache), tm.WithKeyRing(kr))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	hCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})
	if err != nil {
		t.Fatal(err)
	}

	var created tm.Tenant
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var cerr error
		created, cerr = nodeA.Create(txCtx, "t-dsn", "BetaCorp", "postgres://secret@db/beta", domain.ExtraProperties{})
		return cerr
	}); err != nil {
		t.Fatal(err)
	}
	// DSNCiphertext hit/miss parity (#9): miss and hit must both carry identical non-empty DSNCiphertext.
	missFound, found, err := nodeB.FindByIDOrName(ctx, "betacorp")
	if err != nil || !found || missFound.DSNCiphertext == "" || missFound.DSNCiphertext != created.DSNCiphertext {
		t.Fatalf("cache miss DSNCiphertext mismatch: found=%v err=%v", found, err)
	}
	hitFound, found, err := nodeB.FindByIDOrName(ctx, "betacorp")
	if err != nil || !found || hitFound.DSNCiphertext != created.DSNCiphertext {
		t.Fatalf("cache hit dropped DSNCiphertext: got len=%d want len=%d", len(hitFound.DSNCiphertext), len(created.DSNCiphertext))
	}

	// Dual-instance Rename sync: old name gone, new name active immediately on nodeB.
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return nodeA.Rename(txCtx, "t-dsn", "GammaCorp", 1)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nodeB.CheckActive(ctx, "betacorp"); err == nil {
		t.Fatal("old name betacorp must stop resolving immediately after Rename on nodeA")
	}
	if _, err := nodeB.CheckActive(ctx, "gammacorp"); err != nil {
		t.Fatalf("new name gammacorp must resolve immediately on nodeB: %v", err)
	}

	// Slow-reader barrier: expire cached gammacorp entry so nodeB reloads DB and pauses mid-read while nodeA commits Suspend.
	clk.Advance(6 * time.Minute)
	bs.pause.Store(true)
	errCh := make(chan error, 1)
	go func() {
		_, aerr := nodeB.CheckActive(ctx, "gammacorp")
		errCh <- aerr
	}()
	<-bs.entered
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return nodeA.Suspend(txCtx, "t-dsn", 2)
	}); err != nil {
		t.Fatal(err)
	}
	close(bs.release)
	if err := <-errCh; err != nil {
		t.Fatalf("in-flight CheckActive failed unexpectedly: %v", err)
	}
	if _, err := nodeB.CheckActive(ctx, "gammacorp"); err == nil {
		t.Fatal("slow reader poisoned tenantmanagement cache after Suspend")
	}

	// Dual-instance SoftDelete sync: tenant must fail CheckActive immediately on nodeB.
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return nodeA.SoftDelete(txCtx, "t-dsn", 3)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := nodeB.CheckActive(ctx, "gammacorp"); err == nil {
		t.Fatal("nodeB must immediately reject soft-deleted tenant")
	}

	// Cover FindByIDOrName UUID miss/hit, RotateDSN invalidation, and custom epochTTL > 5m.
	nodeC, err := tm.NewService(baseStore, func(context.Context) bool { return true },
		tm.WithClock(clk),
		tm.WithCache(sharedCache),
		tm.WithKeyRing(kr),
		tm.WithCacheTTLs(2*time.Minute, 10*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := nodeC.FindByIDOrName(ctx, "t-dsn"); err != nil || !found {
		t.Fatalf("FindByIDOrName by ID miss failed: found=%v err=%v", found, err)
	}
	if _, found, err := nodeC.FindByIDOrName(ctx, "t-dsn"); err != nil || !found {
		t.Fatalf("FindByIDOrName by ID hit failed: found=%v err=%v", found, err)
	}
	if _, found, err := nodeC.FindByIDOrName(ctx, "missing-tenant-name"); err != nil || found {
		t.Fatalf("FindByIDOrName missing name negative cache failed: found=%v err=%v", found, err)
	}
	if _, found, err := nodeC.FindByIDOrName(ctx, "missing-tenant-name"); err != nil || found {
		t.Fatalf("FindByIDOrName missing name hit failed: found=%v err=%v", found, err)
	}
	if _, found, err := nodeC.FindByIDOrName(ctx, "00000000-0000-4000-8000-000000000099"); err != nil || found {
		t.Fatalf("FindByIDOrName missing UUID failed: found=%v err=%v", found, err)
	}
	if _, found, err := nodeC.FindByIDOrName(ctx, "   "); err == nil || found {
		t.Fatalf("FindByIDOrName blank should fail: found=%v err=%v", found, err)
	}
	if _, _, err := nodeC.FindByIDOrName(ctx, "t-dsn"); err != nil {
		t.Fatal(err)
	}
	// Cache outage fallback for FindByIDOrName.
	nodeBad, err := tm.NewService(baseStore, func(context.Context) bool { return true },
		tm.WithClock(clk),
		tm.WithCache(failingTMCache{}),
		tm.WithKeyRing(kr),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := nodeBad.FindByIDOrName(ctx, "t-dsn"); err != nil || !found {
		t.Fatalf("FindByIDOrName outage fallback failed: found=%v err=%v", found, err)
	}

	// Custom WithCacheEpochTTL & WithCacheCapacity options + invalid option rejection.
	if _, err := tm.NewService(baseStore, func(context.Context) bool { return true }, tm.WithCacheEpochTTL(0)); !errors.Is(err, tm.ErrInvalid) {
		t.Fatalf("zero WithCacheEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := tm.NewService(baseStore, func(context.Context) bool { return true }, tm.WithCacheCapacity(0)); !errors.Is(err, tm.ErrInvalid) {
		t.Fatalf("zero WithCacheCapacity expected ErrInvalid, got %v", err)
	}
	nodeCap, err := tm.NewService(baseStore, func(context.Context) bool { return true },
		tm.WithClock(clk),
		tm.WithCacheCapacity(64),
		tm.WithCacheEpochTTL(10*time.Minute),
	)
	if err != nil {
		t.Fatalf("custom capacity/epoch service failed: %v", err)
	}
	if _, found, err := nodeCap.FindByIDOrName(ctx, "t-dsn"); err != nil || !found {
		t.Fatalf("nodeCap lookup failed: found=%v err=%v", found, err)
	}
}

type failingTMCache struct{}

func (failingTMCache) Backend() string { return "redis" }
func (failingTMCache) Get(context.Context, kcache.Key) ([]byte, bool, error) {
	return nil, false, tm.ErrConflict
}
func (failingTMCache) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return tm.ErrConflict
}
func (failingTMCache) Delete(context.Context, kcache.Key) error               { return tm.ErrConflict }
func (failingTMCache) DeleteMany(context.Context, ...kcache.Key) error        { return tm.ErrConflict }
func (failingTMCache) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, tm.ErrConflict
}
func (failingTMCache) SetMany(context.Context, []kcache.Item, time.Duration) error {
	return tm.ErrConflict
}
func (failingTMCache) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, tm.ErrConflict
}

func TestTenantManagementExactIDPrecedenceOverWarmedNameAlias(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tm-alias.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"tm": tmdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960011, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tm", Directory: "tm"}}); err != nil {
		t.Fatal(err)
	}
	store, err := tmdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewSentinelFake()
	sharedCache, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	nodeA, err := tm.NewService(store, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache))
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := tm.NewService(store, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	hCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, cErr := nodeA.Create(txCtx, "t-1", "Acme", "", domain.ExtraProperties{}); cErr != nil {
			return cErr
		}
		_, cErr := nodeA.Create(txCtx, "acme", "Second", "", domain.ExtraProperties{})
		return cErr
	}); err != nil {
		t.Fatal(err)
	}
	a, err := nodeB.CheckActive(ctx, "Acme")
	if err != nil || a.ID != "t-1" {
		t.Fatalf("expected Acme -> t-1, got %q err=%v", a.ID, err)
	}
	got, err := nodeB.CheckActive(ctx, "acme")
	if err != nil || got.ID != "acme" {
		t.Fatalf("exact ID acme must override warmed name Acme, got %q err=%v", got.ID, err)
	}
}

type errGetByIDStore struct{ tm.Store }

func (errGetByIDStore) GetByID(context.Context, string) (tm.Tenant, bool, error) {
	return tm.Tenant{}, false, errors.New("temporary read error")
}

func TestTenantManagementRotateDSNFailsClosedAndLegacyCacheBypassed(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tm-rotate-legacy.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("db.Close: %v", cerr)
		}
	})
	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"tm": tmdb.MigrationsFor(dbport.EngineSQLite),
	}), 4960011, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "tm", Directory: "tm"}}); err != nil {
		t.Fatal(err)
	}
	baseStore, err := tmdb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewSentinelFake()
	sharedCache, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	memRing, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(memRing, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kr.EnsureActive(ctx, tm.PurposeTenantDSN, keyring.AlgAES256GCM); err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	hCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"})
	if err != nil {
		t.Fatal(err)
	}
	nodeA, err := tm.NewService(baseStore, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache), tm.WithKeyRing(kr))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, cErr := nodeA.Create(txCtx, "t-1", "Acme", "postgres://secret@db/v1", domain.ExtraProperties{})
		return cErr
	}); err != nil {
		t.Fatal(err)
	}
	// Warm name cache.
	if got, found, err := nodeA.FindByIDOrName(ctx, "acme"); err != nil || !found || got.DSNVersion != 1 {
		t.Fatalf("warmup = (%+v, %v, %v)", got, found, err)
	}
	// RotateDSN must fail closed BEFORE UpdateDSN when GetByID errors.
	errNode, err := tm.NewService(errGetByIDStore{baseStore}, func(context.Context) bool { return true }, tm.WithClock(clk), tm.WithCache(sharedCache), tm.WithKeyRing(kr))
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, rErr := errNode.RotateDSN(txCtx, "t-1", "postgres://secret@db/v2", 1)
		return rErr
	}); err == nil {
		t.Fatal("expected RotateDSN to fail closed when GetByID errors")
	}
	live, ok, err := baseStore.GetByID(ctx, "t-1")
	if err != nil || !ok || live.DSNVersion != 1 {
		t.Fatalf("RotateDSN must not mutate DB when GetByID fails: (%+v, %v, %v)", live, ok, err)
	}
	// Missing tenant on RotateDSN returns ErrNotFound.
	if err := mgr.Within(hCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, rErr := nodeA.RotateDSN(txCtx, "missing-tenant", "postgres://secret@db/v2", 1)
		return rErr
	}); !errors.Is(err, tm.ErrNotFound) {
		t.Fatalf("RotateDSN missing = %v, want ErrNotFound", err)
	}
	// Legacy {"f":true,"t":{...}} cache entry under old "id" key is bypassed,
	// and malformed {"f":true} under "idv2" / "namev2" falls back cleanly to DB.
	idvk, err := kcache.HostKey("tenantmgmt", "idver", "t-1")
	if err != nil {
		t.Fatal(err)
	}
	idver, err := kcache.LoadEpoch(ctx, sharedCache, idvk, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	oldIDKey, err := kcache.HostKey("tenantmgmt", "id", "t-1", idver)
	if err != nil {
		t.Fatal(err)
	}
	if err := sharedCache.Set(ctx, oldIDKey, []byte(`{"f":true,"t":{"id":"t-1","name":"Acme","state":"active"}}`), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, found, err := nodeA.FindByIDOrName(ctx, "t-1"); err != nil || !found || got.ID != "t-1" {
		t.Fatalf("legacy id cache = (%+v, %v, %v)", got, found, err)
	}
	v2IDKey, err := kcache.HostKey("tenantmgmt", "idv2", "t-1", idver)
	if err != nil {
		t.Fatal(err)
	}
	if err := sharedCache.Set(ctx, v2IDKey, []byte(`{"f":true}`), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, found, err := nodeA.FindByIDOrName(ctx, "t-1"); err != nil || !found || got.ID != "t-1" {
		t.Fatalf("incomplete idv2 cache = (%+v, %v, %v)", got, found, err)
	}
	nvk, err := kcache.HostKey("tenantmgmt", "namever", "acme")
	if err != nil {
		t.Fatal(err)
	}
	nver, err := kcache.LoadEpoch(ctx, sharedCache, nvk, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	v2NameKey, err := kcache.HostKey("tenantmgmt", "namev2", "acme", nver)
	if err != nil {
		t.Fatal(err)
	}
	if err := sharedCache.Set(ctx, v2NameKey, []byte(`{"f":true}`), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, found, err := nodeA.FindByIDOrName(ctx, "acme"); err != nil || !found || got.ID != "t-1" {
		t.Fatalf("incomplete namev2 cache = (%+v, %v, %v)", got, found, err)
	}
}
