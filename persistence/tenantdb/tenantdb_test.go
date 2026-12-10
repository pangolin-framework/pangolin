package tenantdb_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtx(t *testing.T, tenantID string) context.Context {
	t.Helper()
	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenantID, true
	})
	ctx, err := resolver.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestHybridRoutingUOWPoolCacheAndMigrateSeedAll(t *testing.T) {
	if tenantdb.ErrTenantDisabled.Code() != "TENANTDB_DISABLED" || tenantdb.ErrTenantDisabled.HTTPStatus() != 403 {
		t.Fatal("err meta")
	}
	if _, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{}); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{}); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}

	tmp := t.TempDir()
	sharedPath := filepath.Join(tmp, "shared.db")
	sharedRes, err := sqlite.Open(sqlite.Config{Path: sharedPath, MaxOpen: 2, Key: "shared-db"})
	if err != nil {
		t.Fatal(err)
	}
	defer sharedRes.Pool().Close()

	// Create a marker table in shared DB and migrate tenantdb catalog table there.
	d := sharedRes.Dialect()
	mig, err := migration.New(sharedRes.Pool(), d, migration.JoinFS(map[string]fs.FS{"tdb": tdbstore.MigrationsFor(d.Engine)}), 4800014, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mig.Apply(context.Background(), []migration.ModuleMigrations{{Module: "tdb", Directory: "tdb"}}); err != nil {
		t.Fatal(err)
	}
	_, _ = sharedRes.Pool().Exec(`CREATE TABLE items (id TEXT PRIMARY KEY, db_tag TEXT NOT NULL)`)

	// Dedicated DBs for t-vip1 and t-vip2!
	vip1Path := filepath.Join(tmp, "vip1.db")
	vip2Path := filepath.Join(tmp, "vip2.db")
	for _, p := range []string{vip1Path, vip2Path} {
		r, err := sqlite.Open(sqlite.Config{Path: p, MaxOpen: 2})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = r.Pool().Exec(`CREATE TABLE items (id TEXT PRIMARY KEY, db_tag TEXT NOT NULL)`)
		_ = r.Pool().Close()
	}

	ms, _ := keyring.NewMemoryStore()
	ring, _ := keyring.NewManager(ms)
	enc, _ := keyring.NewAESGCMEncryptor(ring, true)
	st, _ := tdbstore.NewStore(sharedRes.Pool(), d)

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	curNow := now
	var closedCount atomic.Int64

	cache, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{
		MaxPools: 1, // forces LRU eviction when second tenant opens!
		IdleTTL:  5 * time.Minute,
		Clock:    clock.Func(func() time.Time { return curNow }),
		Opener: func(_ context.Context, driver dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
			if driver != dbport.EngineSQLite {
				return nil, nil, tenantdb.ErrInvalid
			}
			r, err := sqlite.Open(sqlite.Config{Path: dsn, MaxOpen: 2, Key: "dedicated:" + filepath.Base(dsn)})
			if err != nil {
				return nil, nil, err
			}
			return r, func() error {
				closedCount.Add(1)
				return r.Pool().Close()
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()

	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: sharedRes,
		DefaultDriver:   dbport.EngineSQLite,
		DefaultDSN:      sharedPath,
		Store:           st,
		Encryptor:       enc,
		Cache:           cache,
		Clock:           clock.Func(func() time.Time { return curNow }),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Register dedicated DBs: t-vip1 (active), t-vip2 (active), t-shared-alias (same DSN as default to test dedup), t-disabled (disabled).
	ctx := context.Background()
	rec1, err := router.SetTenantDatabase(ctx, "t-vip1", dbport.EngineSQLite, vip1Path, tenantdb.StateActive)
	if err != nil || rec1.EncryptedDSN == vip1Path {
		t.Fatalf("expected encrypted DSN, got %+v %v", rec1, err)
	}
	if _, err := router.SetTenantDatabase(ctx, "t-vip2", dbport.EngineSQLite, vip2Path, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := router.SetTenantDatabase(ctx, "t-alias", dbport.EngineSQLite, sharedPath, tenantdb.StateActive); err != nil {
		t.Fatal(err)
	}
	if _, err := router.SetTenantDatabase(ctx, "t-off", dbport.EngineSQLite, vip2Path, tenantdb.StateDisabled); err != nil {
		t.Fatal(err)
	}

	// Wire TenantResourceRouter into uow.NewRoutingManager!
	mgr, err := uow.NewRoutingManager(router, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Standard tenant ("t-std") transparently falls back to shared DB!
	if err := mgr.Within(scopedCtx(t, "t-std"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		exec, err := dbport.Current(uctx)
		if err != nil {
			return err
		}
		if exec.DatabaseKey() != "shared-db" {
			t.Fatalf("expected shared-db, got %s", exec.DatabaseKey())
		}
		_, err = exec.Exec(uctx, "INSERT INTO items (id, db_tag) VALUES (?, ?)", "i-std", "shared")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Dedicated tenant ("t-vip1") transparently routes to vip1.db!
	// Also test active-tx protection: while t-vip1 has an active UOW, acquiring t-vip2
	// evicts t-vip1 from LRU (MaxPools=1) WITHOUT closing t-vip1's pool until t-vip1 commits!
	if err := mgr.Within(scopedCtx(t, "t-vip1"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
		exec, err := dbport.Current(uctx)
		if err != nil {
			return err
		}
		if exec.DatabaseKey() != "dedicated:vip1.db" {
			t.Fatalf("expected vip1.db, got %s", exec.DatabaseKey())
		}
		if _, err := exec.Exec(uctx, "INSERT INTO items (id, db_tag) VALUES (?, ?)", "i-vip1", "vip1"); err != nil {
			return err
		}
		// Trigger LRU eviction of vip1 while vip1 tx is still active!
		if err := mgr.Within(scopedCtx(t, "t-vip2"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(u2 context.Context) error {
			e2, err := dbport.Current(u2)
			if err != nil {
				return err
			}
			_, err = e2.Exec(u2, "INSERT INTO items (id, db_tag) VALUES (?, ?)", "i-vip2", "vip2")
			return err
		}); err != nil {
			return err
		}
		// vip1 MUST NOT be closed yet because its UOW is still open!
		if closedCount.Load() != 0 {
			t.Fatalf("active pool closed prematurely! closed=%d", closedCount.Load())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Once vip1's UOW committed, the evicted pool closes cleanly!
	if closedCount.Load() != 1 {
		t.Fatalf("expected evicted pool to close on commit, closed=%d", closedCount.Load())
	}

	// 3. Disabled tenant fails closed!
	if err := mgr.Within(scopedCtx(t, "t-off"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error {
		return nil
	}); !errors.Is(err, tenantdb.ErrTenantDisabled) {
		t.Fatalf("expected ErrTenantDisabled, got %v", err)
	}

	// 4. IdleTTL reaping closes idle vip2 pool!
	curNow = curNow.Add(10 * time.Minute)
	if reaped := cache.ReapIdle(); reaped != 1 || cache.Size() != 0 {
		t.Fatalf("expected 1 reaped idle pool, got reaped=%d size=%d", reaped, cache.Size())
	}

	// 5. MigrateAll deduplicates sharedPath (default + t-alias) => 3 unique DBs (shared, vip1, vip2) + 1 deduplicated!
	var migrated []string
	mRep, err := router.MigrateAll(ctx, func(_ context.Context, target tenantdb.TargetDB) error {
		migrated = append(migrated, filepath.Base(target.DSN))
		return nil
	})
	if err != nil || mRep.TargetsExecuted != 3 || mRep.Deduplicated != 1 {
		t.Fatalf("MigrateAll: %+v %v migrated=%v", mRep, err, migrated)
	}

	// 6. SeedAll routes each active tenant to its own target DB and skips disabled t-off!
	seeded := map[string]string{}
	sRep, err := router.SeedAll(ctx, []string{"t-std", "t-vip1", "t-off", ""}, func(_ context.Context, tid string, target tenantdb.TargetDB) error {
		seeded[tid] = filepath.Base(target.DSN)
		return nil
	})
	if err != nil || sRep.TargetsExecuted != 2 || seeded["t-std"] != "shared.db" || seeded["t-vip1"] != "vip1.db" {
		t.Fatalf("SeedAll: %+v %v seeded=%v", sRep, err, seeded)
	}

	// 7. RemoveTenantDatabase returns t-vip1 to shared DB.
	if err := router.RemoveTenantDatabase(ctx, "t-vip1"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(scopedCtx(t, "t-vip1"), uow.Options{Mode: uow.ReadOnly}, func(uctx context.Context) error {
		exec, err := dbport.Current(uctx)
		if err != nil {
			return err
		}
		if exec.DatabaseKey() != "shared-db" {
			t.Fatalf("expected fallback to shared-db, got %s", exec.DatabaseKey())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 8. Additional validation & NewManager direct routing check + rollback handle release.
	mgrDirect, err := uow.NewManager(router, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = mgrDirect.Within(scopedCtx(t, "t-vip2"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error {
		return errors.New("force-rollback")
	})
	if _, err := router.SetTenantDatabase(ctx, "", dbport.EngineSQLite, vip1Path, tenantdb.StateActive); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := router.SetTenantDatabase(ctx, "x", "oracle", vip1Path, tenantdb.StateActive); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := router.SetTenantDatabase(ctx, "x", dbport.EngineSQLite, vip1Path, "bogus"); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	if err := router.RemoveTenantDatabase(ctx, ""); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := router.Resolve(context.Background()); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := router.MigrateAll(ctx, nil); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := router.SeedAll(ctx, nil, nil); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := uow.NewRoutingManager(nil, uow.DefaultOptions{}); err == nil {
		t.Fatal("expected error for nil resolver")
	}

	// PoolCache hit, default bounds, immediate idle eviction, EvictTenant, Close error, and router Begin/error propagation.
	var closeErrCount int
	c2, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{
		Opener: func(_ context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
			if dsn == "fail-open" {
				return nil, nil, errors.New("open-boom")
			}
			r, err := sqlite.Open(sqlite.Config{Path: dsn, MaxOpen: 1, Key: "k:" + filepath.Base(dsn)})
			if err != nil {
				return nil, nil, err
			}
			return r, func() error {
				_ = r.Pool().Close()
				closeErrCount++
				if closeErrCount == 2 {
					return errors.New("close-err")
				}
				return nil
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Acquire(ctx, "t1", dbport.EngineSQLite, "fail-open"); err == nil {
		t.Fatal("expected open error")
	}
	// Cache hit path.
	h1, err := c2.Acquire(ctx, "t1", dbport.EngineSQLite, vip1Path)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := c2.Acquire(ctx, "t1", dbport.EngineSQLite, vip1Path)
	if err != nil {
		t.Fatal(err)
	}
	h1.Release()
	h2.Release()
	c2.EvictTenant("t1") // immediate idle close
	h3, err := c2.Acquire(ctx, "t2", dbport.EngineSQLite, vip2Path)
	if err != nil {
		t.Fatal(err)
	}
	h3.Release()
	if err := c2.Close(); err == nil {
		t.Fatal("expected close error on second pool close")
	}

	// Idle LRU eviction when MaxPools=1 and prior entry has activeTx == 0.
	c3, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
		MaxPools: 1,
		IdleTTL:  time.Hour,
		Opener: func(_ context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
			r, err := sqlite.Open(sqlite.Config{Path: dsn, MaxOpen: 1})
			if err != nil {
				return nil, nil, err
			}
			return r, r.Pool().Close, nil
		},
	})
	defer c3.Close()
	ha, _ := c3.Acquire(ctx, "a", dbport.EngineSQLite, vip1Path)
	ha.Release()
	hb, _ := c3.Acquire(ctx, "b", dbport.EngineSQLite, vip2Path)
	hb.Release()
	if c3.Size() != 1 {
		t.Fatalf("expected LRU size 1, got %d", c3.Size())
	}

	// Non-transactional ReadOnly Release + direct Begin + MigrateAll/SeedAll callback errors.
	if err := mgrDirect.Within(scopedCtx(t, "t-vip2"), uow.Options{Mode: uow.ReadOnly, Transaction: uow.NonTransactional}, func(uctx context.Context) error {
		_, err := dbport.Current(uctx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := router.Begin(context.Background(), uow.EffectiveOptions{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, tx, err := router.Begin(scopedCtx(t, "t-std"), uow.EffectiveOptions{Mode: uow.ReadOnly, DatabaseKey: "shared-db"}); err != nil {
		t.Fatal(err)
	} else {
		_ = tx.Rollback(ctx)
	}
	// Trigger Begin error on leasedResource (wrong DatabaseKey -> releases handle cleanly).
	if _, _, err := router.Begin(scopedCtx(t, "t-vip2"), uow.EffectiveOptions{Mode: uow.ReadOnly, DatabaseKey: "wrong-key"}); err == nil {
		t.Fatal("expected mismatch error on Begin")
	}
	// Host-scope falls back to DefaultResource.
	hostReg, _ := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "admin"}, "host", true
	}, hostProvider{})
	hostCtx, _ := hostReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "host", ID: "host"})
	if resH, err := router.Resolve(hostCtx); err != nil || resH.(interface{ DatabaseKey() string }).DatabaseKey() != "shared-db" {
		t.Fatalf("host resolve: %v %v", resH, err)
	}
	// Closed store error propagation.
	closedRes, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(tmp, "closed.db"), MaxOpen: 1})
	closedSt, _ := tdbstore.NewStore(closedRes.Pool(), closedRes.Dialect())
	_ = closedRes.Pool().Close()
	rBadStore, _ := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: sharedRes, Store: closedSt, Encryptor: enc, Cache: c3,
	})
	if _, err := rBadStore.SetTenantDatabase(ctx, "t1", dbport.EngineSQLite, vip1Path, tenantdb.StateActive); err == nil {
		t.Fatal("expected store upsert err")
	}
	if err := rBadStore.RemoveTenantDatabase(ctx, "t1"); err == nil {
		t.Fatal("expected store delete err")
	}
	if _, err := rBadStore.Resolve(scopedCtx(t, "t1")); err == nil {
		t.Fatal("expected store get err")
	}
	if _, err := rBadStore.MigrateAll(ctx, func(context.Context, tenantdb.TargetDB) error { return nil }); err == nil {
		t.Fatal("expected store list err")
	}
	if _, err := rBadStore.SeedAll(ctx, []string{"t1"}, func(context.Context, string, tenantdb.TargetDB) error { return nil }); err == nil {
		t.Fatal("expected store get err")
	}
	// Encryptor error propagation.
	rBadEnc, _ := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: sharedRes, Store: st, Encryptor: failingEncryptor{}, Cache: c3,
	})
	if _, err := rBadEnc.SetTenantDatabase(ctx, "t1", dbport.EngineSQLite, vip1Path, tenantdb.StateActive); err == nil {
		t.Fatal("expected encrypt err")
	}
	if _, err := rBadEnc.Resolve(scopedCtx(t, "t-vip2")); err == nil {
		t.Fatal("expected decrypt err")
	}
	if _, err := rBadEnc.MigrateAll(ctx, func(context.Context, tenantdb.TargetDB) error { return nil }); err == nil {
		t.Fatal("expected migrate decrypt err")
	}
	if _, err := rBadEnc.SeedAll(ctx, []string{"t-vip2"}, func(context.Context, string, tenantdb.TargetDB) error { return nil }); err == nil {
		t.Fatal("expected seed decrypt err")
	}
	boom := errors.New("boom")
	if _, err := router.MigrateAll(ctx, func(context.Context, tenantdb.TargetDB) error { return boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := router.SeedAll(ctx, []string{"t-std"}, func(context.Context, string, tenantdb.TargetDB) error { return boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := router.Resolve(nil); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatal(err)
	}
	// Router with default driver auto-detected & default clock.
	rAuto, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: sharedRes, Store: st, Encryptor: enc, Cache: c3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rAuto.MigrateAll(ctx, func(context.Context, tenantdb.TargetDB) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

type hostProvider struct{}

func (hostProvider) Kinds() []string { return []string{"host"} }
func (hostProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "r1"}, nil
}
func (hostProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type failingEncryptor struct{}

func (failingEncryptor) Encrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return nil, errors.New("enc-fail")
}
func (failingEncryptor) Decrypt(context.Context, string, []byte, []byte) ([]byte, error) {
	return nil, errors.New("dec-fail")
}

// --- Regression tests for v0.5.1 audit fixes (UOW-1, TDB-1..TDB-6) ---

type hookTrackingTx struct {
	mu            sync.Mutex
	events        []string
	commitErr     error
	commitOutcome uow.Outcome
	withHooks     bool
}

func (t *hookTrackingTx) record(ev string) {
	t.mu.Lock()
	t.events = append(t.events, ev)
	t.mu.Unlock()
}

func (t *hookTrackingTx) Commit(context.Context) error {
	t.record("commit")
	return t.commitErr
}
func (t *hookTrackingTx) Rollback(context.Context) error {
	t.record("rollback")
	return nil
}
func (t *hookTrackingTx) Release(context.Context) error {
	t.record("release")
	return nil
}

type hookFullTx struct {
	*hookTrackingTx
}

func (t *hookFullTx) Flush(context.Context) error {
	t.record("flush")
	return nil
}
func (t *hookFullTx) BeforeCommit(context.Context) error {
	t.record("before_commit")
	return nil
}
func (t *hookFullTx) Prepare(context.Context) error {
	t.record("prepare")
	return nil
}
func (t *hookFullTx) CommitFailureOutcome(error) uow.Outcome {
	t.record("commit_failure_outcome")
	return t.commitOutcome
}

type fakeDBResource struct {
	key      string
	rls      bool
	txFn     func() uow.Transaction
	beginErr error
}

func (r *fakeDBResource) DatabaseKey() string               { return r.key }
func (r *fakeDBResource) RequiresTransaction() bool         { return r.rls }
func (r *fakeDBResource) Capabilities() dbport.Capabilities { return dbport.Capabilities{} }
func (r *fakeDBResource) Dialect() dbport.Dialect           { return dbport.SQLiteDialect }
func (r *fakeDBResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	if r.beginErr != nil {
		return nil, r.txFn(), r.beginErr
	}
	return ctx, r.txFn(), nil
}

type mismatchStore struct {
	rec tenantdb.Record
}

func (s *mismatchStore) Upsert(context.Context, tenantdb.Record) error { return nil }
func (s *mismatchStore) Delete(context.Context, string) error          { return nil }
func (s *mismatchStore) List(context.Context) ([]tenantdb.Record, error) {
	return []tenantdb.Record{s.rec}, nil
}
func (s *mismatchStore) Get(_ context.Context, _ string) (tenantdb.Record, bool, error) {
	return s.rec, true, nil
}

func TestV051AuditRegressions(t *testing.T) {
	ctx := context.Background()
	ms, _ := keyring.NewMemoryStore()
	ring, _ := keyring.NewManager(ms)
	enc, _ := keyring.NewAESGCMEncryptor(ring, true)

	t.Run("TDB-1_TDB-2_LeasedTxOrderingAndOptionalHooks", func(t *testing.T) {
		var order []string
		var mu sync.Mutex
		recEv := func(s string) {
			mu.Lock()
			order = append(order, s)
			mu.Unlock()
		}

		// Sub-case 1: Commit succeeds on evicted pool — pool close must happen AFTER tx.Release, never inside tx.Commit!
		fullTx := &hookFullTx{hookTrackingTx: &hookTrackingTx{commitOutcome: uow.RolledBack}}
		cache, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 1,
			Opener: func(_ context.Context, _ dbport.Engine, _ string) (dbport.Resource, func() error, error) {
				res := &fakeDBResource{
					key: "fake-vip",
					rls: true,
					txFn: func() uow.Transaction {
						return fullTx
					},
				}
				return res, func() error {
					recEv("pool_close")
					return nil
				}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer cache.Close()

		tmp := t.TempDir()
		sharedRes, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(tmp, "shared.db"), MaxOpen: 1, Key: "shared"})
		defer sharedRes.Pool().Close()
		mig, _ := migration.New(sharedRes.Pool(), sharedRes.Dialect(), migration.JoinFS(map[string]fs.FS{"tdb": tdbstore.MigrationsFor(sharedRes.Dialect().Engine)}), 4800014, 5000000)
		_ = mig.Apply(ctx, []migration.ModuleMigrations{{Module: "tdb", Directory: "tdb"}})
		st, _ := tdbstore.NewStore(sharedRes.Pool(), sharedRes.Dialect())

		router, _ := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
			DefaultResource: sharedRes, DefaultDSN: "shared.db", Store: st, Encryptor: enc, Cache: cache,
		})
		_, _ = router.SetTenantDatabase(ctx, "t-hook", dbport.EngineSQLite, "vip-hook.db", tenantdb.StateActive)

		mgr, _ := uow.NewRoutingManager(router, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4,
		})
		err = mgr.Within(scopedCtx(t, "t-hook"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uctx context.Context) error {
			// UOW-1: nested Required inside routing manager works!
			if err := mgr.Within(uctx, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Required}, func(inner context.Context) error {
				s, _ := mgr.Current(inner)
				return s.SaveChanges(inner)
			}); err != nil {
				return err
			}
			// Evict tenant while tx is active; pool MUST NOT close yet!
			cache.EvictTenant("t-hook")
			mu.Lock()
			closedDuringTx := len(order)
			mu.Unlock()
			if closedDuringTx != 0 {
				t.Fatalf("pool closed during active tx")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Verify all optional hooks were forwarded AND release happened before pool_close!
		wantTxEvents := []string{"flush", "flush", "before_commit", "prepare", "commit", "release"}
		if len(fullTx.events) != len(wantTxEvents) {
			t.Fatalf("unexpected tx events: got %v want %v", fullTx.events, wantTxEvents)
		}
		for i, w := range wantTxEvents {
			if fullTx.events[i] != w {
				t.Fatalf("tx event[%d] = %s, want %s (all=%v)", i, fullTx.events[i], w, fullTx.events)
			}
		}
		if len(order) != 1 || order[0] != "pool_close" {
			t.Fatalf("expected pool_close once after release, got %v", order)
		}

		// Sub-case 2: Commit fails with RolledBack CommitFailureOutcome on evicted pool -> Rollback runs BEFORE pool_close!
		order = nil
		commitFailTx := &hookFullTx{hookTrackingTx: &hookTrackingTx{commitErr: errors.New("commit-fail"), commitOutcome: uow.RolledBack}}
		cache2, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 1,
			Opener: func(_ context.Context, _ dbport.Engine, _ string) (dbport.Resource, func() error, error) {
				return &fakeDBResource{key: "fake-fail", rls: true, txFn: func() uow.Transaction { return commitFailTx }}, func() error {
					recEv("pool_close_after_rollback")
					return nil
				}, nil
			},
		})
		defer cache2.Close()
		router2, _ := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
			DefaultResource: sharedRes, DefaultDSN: "shared.db", Store: st, Encryptor: enc, Cache: cache2,
		})
		mgr2, _ := uow.NewRoutingManager(router2, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4,
		})
		err = mgr2.Within(scopedCtx(t, "t-hook"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error {
			cache2.EvictTenant("t-hook")
			return nil
		})
		var uowErr uow.Error
		if !errors.As(err, &uowErr) || uowErr.Outcome() != uow.RolledBack {
			t.Fatalf("expected RolledBack outcome from forwarded CommitFailureOutcome, got err=%v", err)
		}
		if len(order) != 1 || order[0] != "pool_close_after_rollback" {
			t.Fatalf("expected pool close after rollback, got %v", order)
		}
		// Also test CommitFailureOutcome fallback to uow.Unknown when inner doesn't implement optional hooks.
		plainTx := &hookTrackingTx{commitErr: errors.New("plain-commit-fail")}
		cache3, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 1,
			Opener: func(_ context.Context, _ dbport.Engine, _ string) (dbport.Resource, func() error, error) {
				return &fakeDBResource{key: "fake-plain", rls: true, txFn: func() uow.Transaction { return plainTx }}, func() error { return nil }, nil
			},
		})
		defer cache3.Close()
		router3, _ := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
			DefaultResource: sharedRes, DefaultDSN: "shared.db", Store: st, Encryptor: enc, Cache: cache3,
		})
		mgr3, _ := uow.NewRoutingManager(router3, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4,
		})
		err = mgr3.Within(scopedCtx(t, "t-hook"), uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error { return nil })
		if !errors.As(err, &uowErr) || uowErr.Outcome() != uow.Unknown {
			t.Fatalf("expected Unknown fallback when inner lacks CommitFailureOutcome, got %v", err)
		}

		// TDB-3: pre-Begin rejection (NonTransactional on RLS resource) must release leasedResource handle!
		var preBeginClosed atomic.Int32
		cache4, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 1,
			Opener: func(_ context.Context, _ dbport.Engine, _ string) (dbport.Resource, func() error, error) {
				return &fakeDBResource{key: "fake-rls", rls: true, txFn: func() uow.Transaction { return &hookTrackingTx{} }}, func() error {
					preBeginClosed.Add(1)
					return nil
				}, nil
			},
		})
		defer cache4.Close()
		router4, _ := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
			DefaultResource: sharedRes, DefaultDSN: "shared.db", Store: st, Encryptor: enc, Cache: cache4,
		})
		mgr4, _ := uow.NewRoutingManager(router4, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 4,
		})
		err = mgr4.Within(scopedCtx(t, "t-hook"), uow.Options{Mode: uow.ReadOnly, Transaction: uow.NonTransactional}, func(context.Context) error {
			t.Fatal("should fail pre-Begin")
			return nil
		})
		if !errors.Is(err, uow.ErrOptionsInvalid) {
			t.Fatalf("expected ErrOptionsInvalid, got %v", err)
		}
		// EvictTenant must close the pool immediately because activeTx dropped back to 0!
		cache4.EvictTenant("t-hook")
		if preBeginClosed.Load() != 1 {
			t.Fatalf("expected leasedResource handle released on pre-Begin error, closed=%d", preBeginClosed.Load())
		}
	})

	t.Run("TDB-4_TenantIDMismatchFailClosed", func(t *testing.T) {
		tmp := t.TempDir()
		sharedRes, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(tmp, "shared.db"), MaxOpen: 1, Key: "shared"})
		defer sharedRes.Pool().Close()
		cache, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			Opener: func(_ context.Context, _ dbport.Engine, _ string) (dbport.Resource, func() error, error) {
				return sharedRes, func() error { return nil }, nil
			},
		})
		defer cache.Close()
		sealed, _ := enc.Encrypt(ctx, tenantdb.PurposeDSNEncryption, []byte("other.db"), []byte("tenantdb:tenanta:sqlite"))
		badStore := &mismatchStore{rec: tenantdb.Record{
			TenantID: "tenanta", Driver: dbport.EngineSQLite, EncryptedDSN: string(sealed), State: tenantdb.StateActive,
		}}
		router, _ := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
			DefaultResource: sharedRes, DefaultDSN: "shared.db", Store: badStore, Encryptor: enc, Cache: cache,
		})
		if _, err := router.Resolve(scopedCtx(t, "TenantA")); !errors.Is(err, tenantdb.ErrInvalid) {
			t.Fatalf("expected fail-closed ErrInvalid on Resolve mismatch, got %v", err)
		}
		if _, err := router.SeedAll(ctx, []string{"TenantA"}, func(context.Context, string, tenantdb.TargetDB) error { return nil }); !errors.Is(err, tenantdb.ErrInvalid) {
			t.Fatalf("expected fail-closed ErrInvalid on SeedAll mismatch, got %v", err)
		}
	})

	t.Run("TDB-5_PoolCacheEpochCloseRaceAndIdleFirstLRU", func(t *testing.T) {
		// 1. Concurrent EvictTenant while Opener is in flight: must NOT insert into cache, closes on Release.
		opening := make(chan struct{})
		proceed := make(chan struct{})
		var closedCount atomic.Int32
		cache, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 4,
			Opener: func(_ context.Context, _ dbport.Engine, _ string) (dbport.Resource, func() error, error) {
				close(opening)
				<-proceed
				return &fakeDBResource{key: "k1"}, func() error {
					closedCount.Add(1)
					return nil
				}, nil
			},
		})
		var h *tenantdb.PoolHandle
		var acqErr error
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, acqErr = cache.Acquire(ctx, "t-race", dbport.EngineSQLite, "race.db")
		}()
		<-opening
		cache.EvictTenant("t-race")
		close(proceed)
		wg.Wait()
		if acqErr != nil || h == nil {
			t.Fatalf("expected evicted handle, got err=%v h=%v", acqErr, h)
		}
		if cache.Size() != 0 {
			t.Fatalf("stale pool must not be inserted into cache, size=%d", cache.Size())
		}
		if closedCount.Load() != 0 {
			t.Fatalf("handle not yet released, closed=%d", closedCount.Load())
		}
		h.Release()
		if closedCount.Load() != 1 {
			t.Fatalf("evicted handle must close immediately on Release, closed=%d", closedCount.Load())
		}

		// 2. Concurrent Close while Opener is in flight: closes pool and returns error; subsequent Acquire errors.
		opening2 := make(chan struct{})
		proceed2 := make(chan struct{})
		var closedCount2 atomic.Int32
		cache2, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 4,
			Opener: func(_ context.Context, _ dbport.Engine, _ string) (dbport.Resource, func() error, error) {
				close(opening2)
				<-proceed2
				return &fakeDBResource{key: "k2"}, func() error {
					closedCount2.Add(1)
					return nil
				}, nil
			},
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, acqErr = cache2.Acquire(ctx, "t-close", dbport.EngineSQLite, "close.db")
		}()
		<-opening2
		_ = cache2.Close()
		close(proceed2)
		wg.Wait()
		if !errors.Is(acqErr, tenantdb.ErrInvalid) || closedCount2.Load() != 1 {
			t.Fatalf("expected ErrInvalid + close on concurrent Close, err=%v closed=%d", acqErr, closedCount2.Load())
		}
		if _, err := cache2.Acquire(ctx, "t-after", dbport.EngineSQLite, "after.db"); !errors.Is(err, tenantdb.ErrInvalid) {
			t.Fatalf("expected ErrInvalid on closed cache, got %v", err)
		}

		// 3. Idle-first LRU eviction: MaxPools=2, A (oldest, active), B (newer, idle), C arrives -> evicts B, keeps A!
		closedMap := map[string]bool{}
		var cmMu sync.Mutex
		cache3, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 2,
			Opener: func(_ context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
				return &fakeDBResource{key: dsn}, func() error {
					cmMu.Lock()
					closedMap[dsn] = true
					cmMu.Unlock()
					return nil
				}, nil
			},
		})
		defer cache3.Close()
		hA, _ := cache3.Acquire(ctx, "tA", dbport.EngineSQLite, "A.db")
		hB, _ := cache3.Acquire(ctx, "tB", dbport.EngineSQLite, "B.db")
		hB.Release() // B is now idle; A is older but active!
		hC, _ := cache3.Acquire(ctx, "tC", dbport.EngineSQLite, "C.db")
		cmMu.Lock()
		bClosed := closedMap["B.db"]
		aClosed := closedMap["A.db"]
		cmMu.Unlock()
		if !bClosed || aClosed {
			t.Fatalf("expected idle B evicted and active A retained, closed=%v", closedMap)
		}
		hA.Release()
		hC.Release()
	})

	t.Run("TDB-6_NullByteDriverNormalizationAndEmptyDefaultDSNSeedAll", func(t *testing.T) {
		tmp := t.TempDir()
		sharedRes, _ := sqlite.Open(sqlite.Config{Path: filepath.Join(tmp, "shared.db"), MaxOpen: 1, Key: "shared"})
		defer sharedRes.Pool().Close()
		mig, _ := migration.New(sharedRes.Pool(), sharedRes.Dialect(), migration.JoinFS(map[string]fs.FS{"tdb": tdbstore.MigrationsFor(sharedRes.Dialect().Engine)}), 4800014, 5000000)
		_ = mig.Apply(ctx, []migration.ModuleMigrations{{Module: "tdb", Directory: "tdb"}})
		st, _ := tdbstore.NewStore(sharedRes.Pool(), sharedRes.Dialect())
		cache, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			Opener: func(_ context.Context, _ dbport.Engine, _ string) (dbport.Resource, func() error, error) {
				return sharedRes, func() error { return nil }, nil
			},
		})
		defer cache.Close()
		router, _ := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
			DefaultResource: sharedRes, Store: st, Encryptor: enc, Cache: cache, // DefaultDSN intentionally empty!
		})

		// Reject NUL byte in tenantID.
		if _, err := router.SetTenantDatabase(ctx, "bad\x00tenant", dbport.EngineSQLite, "x.db", tenantdb.StateActive); !errors.Is(err, tenantdb.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for NUL byte in SetTenantDatabase, got %v", err)
		}
		if err := router.RemoveTenantDatabase(ctx, "bad\x00tenant"); !errors.Is(err, tenantdb.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for NUL byte in RemoveTenantDatabase, got %v", err)
		}

		// Normalize driver alias ("sqlite3" -> "sqlite", "PostgreSQL" -> "postgres").
		rec, err := router.SetTenantDatabase(ctx, "t-norm", dbport.Engine("sqlite3"), filepath.Join(tmp, "norm.db"), tenantdb.StateActive)
		if err != nil || rec.Driver != dbport.EngineSQLite {
			t.Fatalf("expected normalized driver sqlite, got rec=%+v err=%v", rec, err)
		}
		recPG, err := router.SetTenantDatabase(ctx, "t-pg", dbport.Engine("PostgreSQL"), "postgres://u:p@h/db", tenantdb.StateActive)
		if err != nil || recPG.Driver != dbport.EnginePostgres {
			t.Fatalf("expected normalized driver postgres, got rec=%+v err=%v", recPG, err)
		}
		// Decrypting via Resolve must work with normalized AAD.
		if _, err := router.Resolve(scopedCtx(t, "t-norm")); err != nil {
			t.Fatalf("Resolve normalized tenant failed: %v", err)
		}

		// SeedAll with empty DefaultDSN fails closed when a tenant falls back to default.
		if _, err := router.SeedAll(ctx, []string{"t-default-only"}, func(context.Context, string, tenantdb.TargetDB) error {
			t.Fatal("seedFn must not receive empty DSN")
			return nil
		}); !errors.Is(err, tenantdb.ErrInvalid) {
			t.Fatalf("expected ErrInvalid on empty DefaultDSN in SeedAll, got %v", err)
		}
		// SeedAll still succeeds for tenants that DO have a dedicated DB even when DefaultDSN is empty!
		rep, err := router.SeedAll(ctx, []string{"t-norm"}, func(_ context.Context, tid string, target tenantdb.TargetDB) error {
			if tid != "t-norm" || target.DSN == "" || target.Driver != dbport.EngineSQLite {
				t.Fatalf("unexpected target: %s %+v", tid, target)
			}
			return nil
		})
		if err != nil || rep.TargetsExecuted != 1 {
			t.Fatalf("expected dedicated SeedAll success, rep=%+v err=%v", rep, err)
		}
	})

	t.Run("UC_TDB_03_SingleflightDedupCancelAndPanicSafety", func(t *testing.T) {
		// Nil context rejected.
		pcNil, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 4,
			Opener: func(context.Context, dbport.Engine, string) (dbport.Resource, func() error, error) {
				return &fakeDBResource{key: "k"}, func() error { return nil }, nil
			},
		})
		defer pcNil.Close()
		if _, err := pcNil.Acquire(nil, "t1", dbport.EngineSQLite, "d"); !errors.Is(err, tenantdb.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for nil ctx, got %v", err)
		}

		// 16 concurrent opens share a single in-flight opener call.
		var opens atomic.Int64
		gate := make(chan struct{})
		entered := make(chan struct{}, 1)
		pc, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 4,
			Opener: func(_ context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
				if opens.Add(1) == 1 {
					entered <- struct{}{}
					<-gate
				}
				return &fakeDBResource{key: dsn}, func() error { return nil }, nil
			},
		})
		defer pc.Close()

		// Waiter with canceled context unblocks immediately without failing healthy callers.
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, err := pc.Acquire(ctx, "t-sf", dbport.EngineSQLite, "sf.db")
			if err != nil {
				t.Errorf("leader Acquire: %v", err)
				return
			}
			h.Release()
		}()
		<-entered
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := pc.Acquire(cancelCtx, "t-sf", dbport.EngineSQLite, "sf.db"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled for canceled waiter, got %v", err)
		}
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				h, err := pc.Acquire(ctx, "t-sf", dbport.EngineSQLite, "sf.db")
				if err != nil {
					t.Errorf("waiter Acquire: %v", err)
					return
				}
				h.Release()
			}()
		}
		close(gate)
		wg.Wait()
		if opens.Load() != 1 {
			t.Fatalf("singleflight opens=%d, want 1", opens.Load())
		}

		// Leader context canceled while healthy waiter retries and succeeds.
		var attempt atomic.Int64
		leaderEntered := make(chan struct{})
		pcRetry, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 4,
			Opener: func(octx context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
				if attempt.Add(1) == 1 {
					close(leaderEntered)
					<-octx.Done()
					return nil, nil, octx.Err()
				}
				return &fakeDBResource{key: dsn}, func() error { return nil }, nil
			},
		})
		defer pcRetry.Close()
		lCtx, lCancel := context.WithCancel(ctx)
		var retryWG sync.WaitGroup
		retryWG.Add(1)
		go func() {
			defer retryWG.Done()
			_, _ = pcRetry.Acquire(lCtx, "t-retry", dbport.EngineSQLite, "r.db")
		}()
		<-leaderEntered
		waiterStarted := make(chan struct{})
		waiterErr := make(chan error, 1)
		retryWG.Add(1)
		go func() {
			defer retryWG.Done()
			close(waiterStarted)
			h, err := pcRetry.Acquire(ctx, "t-retry", dbport.EngineSQLite, "r.db")
			if err == nil {
				h.Release()
			}
			waiterErr <- err
		}()
		<-waiterStarted
		runtime.Gosched()
		lCancel()
		retryWG.Wait()
		if err := <-waiterErr; err != nil {
			t.Fatalf("healthy waiter should retry after leader cancel, got %v", err)
		}

		// Opener panic cleans up inflight slot cleanly.
		pcPanic, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 4,
			Opener: func(context.Context, dbport.Engine, string) (dbport.Resource, func() error, error) {
				panic("opener boom")
			},
		})
		defer pcPanic.Close()
		func() {
			defer func() { _ = recover() }()
			_, _ = pcPanic.Acquire(ctx, "t-panic", dbport.EngineSQLite, "p.db")
		}()
	})
}

func TestRouterRequireDedicatedFailClosed(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dedPath := filepath.Join(tmp, "ded.db")
	if r, err := sqlite.Open(sqlite.Config{Path: dedPath, MaxOpen: 1}); err != nil {
		t.Fatal(err)
	} else {
		_ = r.Pool().Close()
	}

	ms, _ := keyring.NewMemoryStore()
	ring, _ := keyring.NewManager(ms)
	enc, _ := keyring.NewAESGCMEncryptor(ring, true)
	memStore := &dedMemStore{recs: map[string]tenantdb.Record{}}
	pc, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{
		MaxPools: 4,
		Opener: func(_ context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
			r, err := sqlite.Open(sqlite.Config{Path: dsn, MaxOpen: 1, Key: "ded:" + filepath.Base(dsn)})
			if err != nil {
				return nil, nil, err
			}
			return r, func() error { return r.Pool().Close() }, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	// Without RequireDedicated, missing DefaultResource is rejected.
	if _, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		Store: memStore, Encryptor: enc, Cache: pc,
	}); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatalf("expected ErrInvalid without DefaultResource in hybrid mode, got %v", err)
	}

	// Setting DefaultDSN without DefaultResource and without DefaultDriver is rejected.
	if _, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		Store:            memStore,
		Encryptor:        enc,
		Cache:            pc,
		RequireDedicated: true,
		DefaultDSN:       "postgres://shared/db",
	}); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatalf("expected ErrInvalid when DefaultDSN set without DefaultDriver, got %v", err)
	}

	// With RequireDedicated=true, DefaultResource may be nil and unknown tenants fail closed.
	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		Store:            memStore,
		Encryptor:        enc,
		Cache:            pc,
		RequireDedicated: true,
	})
	if err != nil {
		t.Fatalf("NewTenantResourceRouter(RequireDedicated): %v", err)
	}

	if _, err := router.Resolve(scopedCtx(t, "t-missing")); !errors.Is(err, tenantdb.ErrNotFound) {
		t.Fatalf("Resolve unknown tenant in dedicated mode expected ErrNotFound, got %v", err)
	}
	if _, err := router.SeedAll(ctx, []string{"t-missing"}, func(context.Context, string, tenantdb.TargetDB) error {
		t.Fatal("seedFn must not run for missing dedicated tenant")
		return nil
	}); !errors.Is(err, tenantdb.ErrNotFound) {
		t.Fatalf("SeedAll unknown tenant in dedicated mode expected ErrNotFound, got %v", err)
	}

	// Host scope without DefaultResource also fails closed with ErrNotFound.
	hostReg, err := scope.NewRegistry(
		func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "service", ID: "ops"}, "host", true
		},
		hostProvider{},
	)
	if err != nil {
		t.Fatal(err)
	}
	hostCtx, err := hostReg.Bind(ctx, scope.ScopeRef{TenantID: "host", Kind: "host", ID: "host"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := router.Resolve(hostCtx); !errors.Is(err, tenantdb.ErrNotFound) {
		t.Fatalf("Resolve host without DefaultResource expected ErrNotFound, got %v", err)
	}

	// Provisioned tenant succeeds cleanly.
	if _, err := router.SetTenantDatabase(ctx, "t-ded", dbport.EngineSQLite, dedPath, tenantdb.StateActive); err != nil {
		t.Fatal(err)
	}
	res, err := router.Resolve(scopedCtx(t, "t-ded"))
	if err != nil {
		t.Fatalf("Resolve configured dedicated tenant failed: %v", err)
	}
	if rel, ok := res.(interface{ Release() }); ok {
		rel.Release()
	}
}

type dedMemStore struct {
	mu   sync.Mutex
	recs map[string]tenantdb.Record
}

func (s *dedMemStore) Upsert(_ context.Context, rec tenantdb.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recs[rec.TenantID] = rec
	return nil
}
func (s *dedMemStore) Get(_ context.Context, tenantID string) (tenantdb.Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.recs[tenantID]
	return r, ok, nil
}
func (s *dedMemStore) Delete(_ context.Context, tenantID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.recs, tenantID)
	return nil
}
func (s *dedMemStore) List(_ context.Context) ([]tenantdb.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]tenantdb.Record, 0, len(s.recs))
	for _, r := range s.recs {
		out = append(out, r)
	}
	return out, nil
}
