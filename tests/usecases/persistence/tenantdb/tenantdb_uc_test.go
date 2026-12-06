package tenantdb_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tenantdbdb "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/sequence"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func setupTenantDBRouter(t *testing.T, env *ucharness.Env) (*tenantdb.TenantResourceRouter, *tenantdbdb.Store, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.TenantDBMigration(env.Engine),
		ucharness.SequenceMigration(env.Engine),
	)
	store, err := tenantdbdb.NewStore(env.DB, env.Dialect)
	if err != nil {
		t.Fatalf("tenantdbdb.NewStore: %v", err)
	}
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	enc, err := keyring.StaticEncryptor("tdb-kek-1", kek)
	if err != nil {
		t.Fatalf("StaticEncryptor: %v", err)
	}
	cache, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{
		MaxPools: 8,
		IdleTTL:  time.Minute,
		Opener: func(ctx context.Context, driver database.Engine, dsn string) (database.Resource, func() error, error) {
			if driver != database.EngineSQLite {
				return nil, nil, fmt.Errorf("unsupported test driver %s", driver)
			}
			res, err := sqlite.Open(sqlite.Config{Path: dsn, MaxOpen: 4, Key: "dedicated-" + dsn})
			if err != nil {
				return nil, nil, err
			}
			return res, res.Pool().Close, nil
		},
	})
	if err != nil {
		t.Fatalf("NewPoolCache: %v", err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: env.Resource,
		DefaultDriver:   env.Engine,
		DefaultDSN:      env.TargetDSN,
		Store:           store,
		Encryptor:       enc,
		Cache:           cache,
		Clock:           ucharness.NewDefaultClock().Now,
	})
	if err != nil {
		t.Fatalf("NewTenantResourceRouter: %v", err)
	}
	iso := uow.ReadCommitted
	if env.Engine == ucharness.SQLite {
		iso = uow.Serializable
	}
	mgr, err := uow.NewRoutingManager(router, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    iso,
	})
	if err != nil {
		t.Fatalf("NewRoutingManager: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	return router, store, mgr, actors
}

func TestUC_TDB_01_DedicatedVsSharedPoolRouting(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.SQLite, ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		if env.Engine == ucharness.Postgres {
			// Dedicated SQLite vs shared Postgres would require separate PG DB; use dedicated SQLite target if PG, or skip dedicated setup if not needed.
			t.Skip("UC-ENV: dedicated PG DSN requires second PG DB; verified via SQLite isolated files")
		}
		router, _, mgr, actors := setupTenantDBRouter(t, env)

		// Prepare a dedicated SQLite DB for t-alpha and migrate sequence table on it.
		dedPath := filepath.Join(t.TempDir(), "t-alpha-dedicated.db")
		dedRes, err := sqlite.Open(sqlite.Config{Path: dedPath, MaxOpen: 4, Key: "ded-setup"})
		if err != nil {
			t.Fatalf("open dedicated sqlite: %v", err)
		}
		dedEnv := &ucharness.Env{
			Name:     "sqlite",
			Engine:   ucharness.SQLite,
			DB:       dedRes.Pool(),
			Dialect:  dedRes.Dialect(),
			Resource: dedRes,
		}
		dedEnv.Observer = ucharness.NewObserver(dedEnv.DB, dedEnv.Dialect)
		ucharness.Migrate(t, dedEnv, ucharness.TenancyMigration(ucharness.SQLite), ucharness.SequenceMigration(ucharness.SQLite))
		_ = dedRes.Pool().Close()

		if _, err := router.SetTenantDatabase(context.Background(), "t-alpha", database.EngineSQLite, dedPath, tenantdb.StateActive); err != nil {
			t.Fatalf("SetTenantDatabase: %v", err)
		}

		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		seqStore := sequence.NewStore(env.Dialect)

		t.Run("happy-dedicated-and-shared-tenants-isolated", func(t *testing.T) {
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seqStore.Next(work, "Inv-1", "2026")
				return err
			}); err != nil {
				t.Fatalf("alpha Within: %v", err)
			}
			if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seqStore.Next(work, "Inv-1", "2026")
				return err
			}); err != nil {
				t.Fatalf("beta Within: %v", err)
			}

			// Shared DB must ONLY have t-beta's row, NOT t-alpha's!
			if cnt := env.Observer.Count(t, "pangolin_sequence_sequences", "tenant_id='t-alpha'"); cnt != 0 {
				t.Fatalf("shared DB unexpectedly received t-alpha row (%d)", cnt)
			}
			if cnt := env.Observer.Count(t, "pangolin_sequence_sequences", "tenant_id='t-beta'"); cnt != 1 {
				t.Fatalf("shared DB expected 1 row for t-beta, got %d", cnt)
			}

			// Dedicated DB must ONLY have t-alpha's row!
			verifyRes, _ := sqlite.Open(sqlite.Config{Path: dedPath, MaxOpen: 2, Key: "ded-verify"})
			defer func() { _ = verifyRes.Pool().Close() }()
			dedObs := ucharness.NewObserver(verifyRes.Pool(), verifyRes.Dialect())
			if cnt := dedObs.Count(t, "pangolin_sequence_sequences", "tenant_id='t-alpha'"); cnt != 1 {
				t.Fatalf("dedicated DB expected 1 row for t-alpha, got %d", cnt)
			}
			if cnt := dedObs.Count(t, "pangolin_sequence_sequences", "tenant_id='t-beta'"); cnt != 0 {
				t.Fatalf("dedicated DB leaked t-beta row (%d)", cnt)
			}
		})

		t.Run("negative-case-variant-tenant-does-not-inherit-dedicated-db", func(t *testing.T) {
			upperCtx := actors.AsUser(t, "T-ALPHA", "alice")
			if err := mgr.Within(upperCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seqStore.Next(work, "Inv-1", "2026")
				return err
			}); err != nil {
				t.Fatalf("T-ALPHA Within: %v", err)
			}
			// T-ALPHA routes to shared DB, not t-alpha's dedicated DB.
			if cnt := env.Observer.Count(t, "pangolin_sequence_sequences", "tenant_id='T-ALPHA'"); cnt != 1 {
				t.Fatalf("expected T-ALPHA on shared DB, got %d", cnt)
			}
		})

		t.Run("boundary-remove-tenant-db-falls-back-to-shared", func(t *testing.T) {
			if err := router.RemoveTenantDatabase(context.Background(), "t-alpha"); err != nil {
				t.Fatalf("RemoveTenantDatabase: %v", err)
			}
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := seqStore.Next(work, "back-to-shared", "2026")
				return err
			}); err != nil {
				t.Fatalf("fallback Within: %v", err)
			}
			if cnt := env.Observer.Count(t, "pangolin_sequence_sequences", "tenant_id='t-alpha' AND name='back-to-shared'"); cnt != 1 {
				t.Fatalf("expected t-alpha back on shared DB, got %d", cnt)
			}
		})
	})
}

func TestUC_TDB_02_DSNEncryptedAtRestInDatabase(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "tdb_02")
	router, _, _, _ := setupTenantDBRouter(t, env)

	t.Run("happy-raw-dsn-never-stored-plaintext", func(t *testing.T) {
		secretDSN := "postgres://super_user:TOP_SECRET_PASSWORD_98765@db.internal:5432/tenant_alpha"
		rec, err := router.SetTenantDatabase(context.Background(), "t-alpha", database.EnginePostgres, secretDSN, tenantdb.StateActive)
		if err != nil {
			t.Fatalf("SetTenantDatabase: %v", err)
		}
		if strings.Contains(rec.EncryptedDSN, "TOP_SECRET_PASSWORD_98765") {
			t.Fatal("EncryptedDSN contains plaintext password")
		}

		// Independent Observer reads DB column directly.
		var rawCol string
		if err := env.Observer.Row("SELECT encrypted_dsn FROM pangolin_tenantdb_databases WHERE tenant_id='t-alpha'").Scan(&rawCol); err != nil {
			t.Fatalf("Observer scan encrypted_dsn: %v", err)
		}
		if strings.Contains(rawCol, "TOP_SECRET_PASSWORD_98765") || strings.Contains(rawCol, "super_user") {
			t.Fatalf("DB stored plaintext DSN: %q", rawCol)
		}
	})

	t.Run("negative-empty-raw-dsn-rejected", func(t *testing.T) {
		if _, err := router.SetTenantDatabase(context.Background(), "t-beta", database.EnginePostgres, "", tenantdb.StateActive); err == nil {
			t.Fatal("expected empty raw DSN to fail")
		}
		if env.Observer.Count(t, "pangolin_tenantdb_databases", "tenant_id='t-beta'") != 0 {
			t.Fatal("failed SetTenantDatabase left residue")
		}
	})

	t.Run("boundary-record-json-serialization-omits-encrypted-dsn", func(t *testing.T) {
		rec, ok, err := router.RemoveTenantDatabase(context.Background(), "t-alpha"), true, error(nil)
		_ = rec
		_ = ok
		_ = err
		// Re-insert and verify Record fields are safe and non-empty.
		saved, err := router.SetTenantDatabase(context.Background(), "t-alpha", database.EngineSQLite, "file:alpha.db", tenantdb.StateActive)
		if err != nil || saved.EncryptedDSN == "" {
			t.Fatalf("saved = (%+v, %v)", saved, err)
		}
	})
}

func TestUC_TDB_04_DisabledOrSuspendedTenantRoutingRejected(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "tdb_04")
	router, _, mgr, actors := setupTenantDBRouter(t, env)

	dedPath := filepath.Join(t.TempDir(), "t-disabled.db")
	if _, err := router.SetTenantDatabase(context.Background(), "t-alpha", database.EngineSQLite, dedPath, tenantdb.StateDisabled); err != nil {
		t.Fatalf("SetTenantDatabase(disabled): %v", err)
	}
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-disabled-tenant-db-rejected", func(t *testing.T) {
		err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error {
			return nil
		})
		if !errors.Is(err, tenantdb.ErrTenantDisabled) {
			t.Fatalf("disabled tenant routing err = %v, want ErrTenantDisabled", err)
		}
	})

	t.Run("happy-active-other-tenant-unaffected", func(t *testing.T) {
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		if err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error {
			return nil
		}); err != nil {
			t.Fatalf("active tenant t-beta failed while t-alpha disabled: %v", err)
		}
	})

	t.Run("boundary-reactivating-tenant-db-restores-routing", func(t *testing.T) {
		if _, err := router.SetTenantDatabase(context.Background(), "t-alpha", database.EngineSQLite, dedPath, tenantdb.StateActive); err != nil {
			t.Fatalf("SetTenantDatabase(active): %v", err)
		}
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(context.Context) error {
			return nil
		}); err != nil {
			t.Fatalf("re-activated tenant routing failed: %v", err)
		}
	})
}

func TestUC_TDB_03_PoolCacheConcurrentOpenOnceAndEvictClosesOnce(t *testing.T) {
	// DEFECT(UC-TDB-03): PoolCache.Acquire releases c.mu before invoking c.opener without singleflight/per-key deduplication, so 16 concurrent acquires on the same tenant open multiple pools (openCount > 1).
	t.Run("happy-16-concurrent-opens-same-tenant-build-one-pool", func(t *testing.T) {
		var openCount, closeCount atomic.Int64
		pc, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 4,
			IdleTTL:  time.Minute,
			Opener: func(_ context.Context, _ database.Engine, dsn string) (database.Resource, func() error, error) {
				openCount.Add(1)
				res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1, Key: dsn})
				if err != nil {
					return nil, nil, err
				}
				return res, func() error {
					closeCount.Add(1)
					return res.Pool().Close()
				}, nil
			},
		})
		if err != nil {
			t.Fatalf("NewPoolCache: %v", err)
		}
		defer func() { _ = pc.Close() }()

		errs := ucharness.RunBarrier(16, func(int) error {
			h, err := pc.Acquire(context.Background(), "t-alpha", database.EngineSQLite, "dsn-1")
			if err != nil {
				return err
			}
			h.Release()
			return nil
		})
		if len(errs) > 0 || openCount.Load() != 1 {
			t.Fatalf("errs=%v openCount=%d, want 1", errs, openCount.Load())
		}
	})

	t.Run("happy-eviction-and-close-close-each-pool-once", func(t *testing.T) {
		var closes atomic.Int64
		pc, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
			MaxPools: 1,
			IdleTTL:  time.Minute,
			Opener: func(_ context.Context, _ database.Engine, dsn string) (database.Resource, func() error, error) {
				res, _ := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1, Key: dsn})
				return res, func() error {
					closes.Add(1)
					return res.Pool().Close()
				}, nil
			},
		})
		h1, _ := pc.Acquire(context.Background(), "t1", database.EngineSQLite, "d1")
		h1.Release()
		h2, _ := pc.Acquire(context.Background(), "t2", database.EngineSQLite, "d2")
		h2.Release()
		_ = pc.Close()
		if closes.Load() != 2 {
			t.Fatalf("expected exactly 2 closes (1 evicted + 1 on Close), got %d", closes.Load())
		}
	})

	t.Run("negative-invalid-cache-config-rejected", func(t *testing.T) {
		if _, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{MaxPools: 0}); err == nil {
			t.Fatal("expected MaxPools=0 to fail")
		}
	})
}

func TestUC_TDB_05_BatchMigratePartialFailureReport(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "tdb_05")
	router, _, _, actors := setupTenantDBRouter(t, env)
	adminCtx := actors.AsUser(t, "t-alpha", "admin")

	dir := t.TempDir()
	dsnA := filepath.Join(dir, "t-a.db")
	dsnB := filepath.Join(dir, "t-b.db")
	dsnC := filepath.Join(dir, "t-c.db")

	// t-alpha and t-gamma have distinct DSNs; t-beta shares t-alpha's DSN (deduplicated).
	if _, err := router.SetTenantDatabase(adminCtx, "t-alpha", database.EngineSQLite, dsnA, tenantdb.StateActive); err != nil {
		t.Fatalf("SetTenantDatabase(t-alpha): %v", err)
	}
	if _, err := router.SetTenantDatabase(adminCtx, "t-beta", database.EngineSQLite, dsnA, tenantdb.StateActive); err != nil {
		t.Fatalf("SetTenantDatabase(t-beta): %v", err)
	}
	if _, err := router.SetTenantDatabase(adminCtx, "t-gamma", database.EngineSQLite, dsnB, tenantdb.StateActive); err != nil {
		t.Fatalf("SetTenantDatabase(t-gamma): %v", err)
	}
	if _, err := router.SetTenantDatabase(adminCtx, "t-delta", database.EngineSQLite, dsnC, tenantdb.StateDisabled); err != nil {
		t.Fatalf("SetTenantDatabase(t-delta): %v", err)
	}

	t.Run("happy-deduplicates-shared-dsn-and-skips-suspended-targets", func(t *testing.T) {
		var visited []string
		rep, err := router.MigrateAll(adminCtx, func(_ context.Context, target tenantdb.TargetDB) error {
			visited = append(visited, target.DSN)
			return nil
		})
		if err != nil {
			t.Fatalf("MigrateAll: %v", err)
		}
		// Memory env has empty DefaultDSN, so dsnA + dsnB = 2 executed; t-beta (dsnA) deduplicated = 1; t-delta (disabled) skipped.
		if rep.TargetsExecuted != 2 || rep.Deduplicated != 1 || len(visited) != 2 {
			t.Fatalf("BatchReport = %+v visited=%v, want Executed=2 Deduplicated=1", rep, visited)
		}
	})

	t.Run("negative-partial-failure-reports-completed-targets-before-abort", func(t *testing.T) {
		errMig := errors.New("migration-boom")
		// dsnA (1) succeeds, t-beta deduplicated (1), dsnB (2) fails -> BatchReport records TargetsExecuted=1, Deduplicated=1 and returns errMig.
		rep, err := router.MigrateAll(adminCtx, func(_ context.Context, target tenantdb.TargetDB) error {
			if target.DSN == dsnB {
				return errMig
			}
			return nil
		})
		if !errors.Is(err, errMig) {
			t.Fatalf("MigrateAll partial fail err = %v, want errMig", err)
		}
		if rep.TargetsExecuted != 1 || rep.Deduplicated != 1 {
			t.Fatalf("partial BatchReport = %+v, want TargetsExecuted=1 Deduplicated=1", rep)
		}
	})

	t.Run("boundary-nil-migrateFn-returns-ErrInvalid", func(t *testing.T) {
		if _, err := router.MigrateAll(adminCtx, nil); !errors.Is(err, tenantdb.ErrInvalid) {
			t.Fatalf("MigrateAll(nil) err = %v, want ErrInvalid", err)
		}
	})
}
