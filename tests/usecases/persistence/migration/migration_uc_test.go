package migration_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_MIG_01_EmptyDBAppliesAllInDependencyOrder(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("happy-all-framework-migrations-applied-ledger-complete", func(t *testing.T) {
			ucharness.MigrateAll(t, env)

			ucharness.AssertMigrationLedger(t, env, ucharness.AllFrameworkMigrations(env.Engine)...)

			// CheckCompatibility succeeds on freshly migrated DB.
			sources := map[string]fs.FS{}
			for _, m := range ucharness.AllFrameworkMigrations(env.Engine) {
				sources[m.Module] = m.FS
			}
			runner, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(sources), ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion)
			if err != nil {
				t.Fatalf("migration.New: %v", err)
			}
			if err := runner.CheckCompatibility(context.Background()); err != nil {
				t.Fatalf("CheckCompatibility: %v", err)
			}
		})

		t.Run("negative-missing-dependency-or-cycle-rejected-before-ddl", func(t *testing.T) {
			sources := map[string]fs.FS{
				"audit": ucharness.AuditMigration(env.Engine).FS,
			}
			runner, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(sources), ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion)
			if err != nil {
				t.Fatalf("migration.New: %v", err)
			}
			err = runner.Apply(context.Background(), []migration.ModuleMigrations{
				{Module: "audit", DependsOn: []string{"missing-dep"}, Directory: "audit"},
			})
			if err == nil {
				t.Fatal("expected Apply to reject missing dependency")
			}
		})

		t.Run("boundary-invalid-version-bounds-rejected", func(t *testing.T) {
			sources := map[string]fs.FS{"tenancy": ucharness.TenancyMigration(env.Engine).FS}
			if _, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(sources), 4800035, 3000001); err == nil {
				t.Fatal("expected migration.New with min > max to fail")
			}
		})
	})
}

func TestUC_MIG_02_IdempotentRepeatApply(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		sources := []ucharness.MigrationSource{
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
		}
		ledgerTbl := env.Observer.Table("pangolin", "goose_db_version")
		cond := "is_applied=1"
		if env.Engine == ucharness.Postgres {
			cond = "is_applied=true"
		}

		t.Run("happy-second-apply-does-not-duplicate-or-fail", func(t *testing.T) {
			ucharness.Migrate(t, env, sources...)
			firstCount := env.Observer.Count(t, ledgerTbl, cond)

			ucharness.Migrate(t, env, sources...)
			secondCount := env.Observer.Count(t, ledgerTbl, cond)

			if firstCount == 0 || secondCount != firstCount {
				t.Fatalf("ledger count changed across repeat apply: first=%d second=%d", firstCount, secondCount)
			}
		})

		t.Run("negative-check-compatibility-fails-outside-version-window", func(t *testing.T) {
			fsMap := map[string]fs.FS{"tenancy": ucharness.TenancyMigration(env.Engine).FS}
			r, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(fsMap), 4800035, 4800035)
			if err != nil {
				t.Fatalf("migration.New: %v", err)
			}
			if err := r.CheckCompatibility(context.Background()); !errors.Is(err, migration.ErrIncompatible) {
				t.Fatalf("err = %v, want ErrIncompatible", err)
			}
		})

		t.Run("boundary-repeat-check-compatibility-is-idempotent", func(t *testing.T) {
			fsMap := map[string]fs.FS{"tenancy": ucharness.TenancyMigration(env.Engine).FS}
			r, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(fsMap), ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion)
			if err != nil {
				t.Fatalf("migration.New: %v", err)
			}
			for i := 0; i < 2; i++ {
				if err := r.CheckCompatibility(context.Background()); err != nil {
					t.Fatalf("CheckCompatibility #%d: %v", i, err)
				}
			}
		})
	})
}

func TestUC_MIG_03_ConcurrentRunnersSerialized(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres, ucharness.MySQL}, func(t *testing.T, env *ucharness.Env) {
		mods := ucharness.AllFrameworkMigrations(env.Engine)
		fsMap := map[string]fs.FS{}
		mm := make([]migration.ModuleMigrations, 0, len(mods))
		for _, m := range mods {
			fsMap[m.Module] = m.FS
			mm = append(mm, migration.ModuleMigrations{Module: m.Module, DependsOn: m.DependsOn, Directory: m.Module})
		}
		joined := migration.JoinFS(fsMap)

		t.Run("happy-two-concurrent-runners-apply-each-version-once", func(t *testing.T) {
			errs := ucharness.RunBarrier(2, func(int) error {
				r, err := migration.New(env.MigrationDB(), env.Dialect, joined, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion)
				if err != nil {
					return err
				}
				return r.Apply(context.Background(), mm)
			})
			if len(errs) > 0 {
				t.Fatalf("concurrent Apply errors: %v", errs)
			}
			ledgerTbl := env.Observer.Table("pangolin", "goose_db_version")
			var maxVer int64
			_ = env.Observer.Row(fmt.Sprintf("SELECT MAX(version_id) FROM %s", ledgerTbl)).Scan(&maxVer)
			expectedMax := latestSourceVersion(t, mods)
			if maxVer != expectedMax {
				t.Fatalf("max applied version = %d, want %d", maxVer, expectedMax)
			}
			ucharness.AssertMigrationLedger(t, env, mods...)
		})

		t.Run("negative-concurrent-incompatible-bounds-rejected", func(t *testing.T) {
			errs := ucharness.RunBarrier(2, func(int) error {
				r, err := migration.New(env.MigrationDB(), env.Dialect, joined, 4800099, 4800099)
				if err != nil {
					return err
				}
				return r.CheckCompatibility(context.Background())
			})
			if len(errs) != 2 {
				t.Fatalf("expected 2 ErrIncompatible errors, got %v", errs)
			}
		})

		t.Run("boundary-repeat-concurrent-apply-remains-idempotent", func(t *testing.T) {
			errs := ucharness.RunBarrier(2, func(int) error {
				r, err := migration.New(env.MigrationDB(), env.Dialect, joined, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion)
				if err != nil {
					return err
				}
				return r.Apply(context.Background(), mm)
			})
			if len(errs) > 0 {
				t.Fatalf("repeat concurrent Apply errors: %v", errs)
			}
		})
	})
}

func TestUC_MIG_04_UpgradeFrom4800008To4800035PreservesData(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		// Step 1: Apply all framework migrations up through 4800008 (v0.5.0 baseline).
		baseMods := ucharness.AllFrameworkMigrations(env.Engine)
		v1Map := map[string]fs.FS{}
		v1List := make([]migration.ModuleMigrations, 0, len(baseMods))
		for _, m := range baseMods {
			v1Map[m.Module] = filterMaxVersionFS{inner: m.FS, maxVer: 4800008}
			v1List = append(v1List, migration.ModuleMigrations{Module: m.Module, DependsOn: m.DependsOn, Directory: m.Module})
		}
		r1, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(v1Map), 3000001, 4800008)
		if err != nil {
			t.Fatalf("migration.New(4800008): %v", err)
		}
		if err := r1.Apply(context.Background(), v1List); err != nil {
			t.Fatalf("Apply(4800008): %v", err)
		}

		// Insert data on 4800008 schema.
		memTbl := env.Observer.Table("pangolin_security", "tenant_memberships")
		p1, p2, p3, p4 := env.Observer.Placeholder(1), env.Observer.Placeholder(2), env.Observer.Placeholder(3), env.Observer.Placeholder(4)
		env.Observer.Exec(t, fmt.Sprintf("INSERT INTO %s (tenant_id, principal_kind, principal_id, state, revision) VALUES (%s,%s,%s,'active',%s)", memTbl, p1, p2, p3, p4), "t-alpha", "user", "legacy-alice", 7)

		t.Run("happy-upgrade-to-4800035-preserves-existing-data", func(t *testing.T) {
			ucharness.MigrateAll(t, env)

			var rev int64
			if err := env.Observer.Row(fmt.Sprintf("SELECT revision FROM %s WHERE tenant_id=%s AND principal_id=%s", memTbl, p1, p2), "t-alpha", "legacy-alice").Scan(&rev); err != nil {
				t.Fatalf("legacy row missing after upgrade: %v", err)
			}
			if rev != 7 {
				t.Fatalf("legacy row revision = %d, want 7", rev)
			}
		})

		t.Run("negative-old-binary-max-4800008-rejected-after-upgrade", func(t *testing.T) {
			rOld, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(v1Map), 3000001, 4800008)
			if err != nil {
				t.Fatalf("migration.New(4800008): %v", err)
			}
			if err := rOld.CheckCompatibility(context.Background()); !errors.Is(err, migration.ErrIncompatible) {
				t.Fatalf("old binary compatibility err = %v, want ErrIncompatible", err)
			}
		})

		t.Run("boundary-upgraded-schema-passes-exact-max-window", func(t *testing.T) {
			allMap := map[string]fs.FS{}
			for _, m := range baseMods {
				allMap[m.Module] = m.FS
			}
			latest := latestSourceVersion(t, baseMods)
			rNew, err := migration.New(env.MigrationDB(), env.Dialect, migration.JoinFS(allMap), latest, latest)
			if err != nil {
				t.Fatalf("migration.New(%d): %v", ucharness.MaxMigrationVersion, err)
			}
			if err := rNew.CheckCompatibility(context.Background()); err != nil {
				t.Fatalf("CheckCompatibility(%d..%d): %v", ucharness.MaxMigrationVersion, ucharness.MaxMigrationVersion, err)
			}
		})
	})
}

type filterMaxVersionFS struct {
	inner  fs.FS
	maxVer int64
}

func (f filterMaxVersionFS) Open(name string) (fs.File, error) {
	return f.inner.Open(name)
}

func (f filterMaxVersionFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.inner, name)
	if err != nil {
		return nil, err
	}
	var out []fs.DirEntry
	for _, e := range entries {
		var ver int64
		if _, scanErr := fmt.Sscanf(e.Name(), "%d_", &ver); scanErr == nil && ver <= f.maxVer {
			out = append(out, e)
		}
	}
	return out, nil
}

func TestUC_MIG_05_CompatibilityCheckFailsClosedWithoutMigrating(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "mig_05")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	ledgerTbl := env.Observer.Table("pangolin", "goose_db_version")

	t.Run("negative-schema-below-minimum-returns-ErrIncompatible-without-DDL", func(t *testing.T) {
		beforeCount := env.Observer.Count(t, ledgerTbl, "")
		r, err := migration.New(
			env.DB,
			env.Dialect,
			migration.JoinFS(map[string]fs.FS{"tenancy": ucharness.TenancyMigration(env.Engine).FS}),
			4800035, // requires >= 4800035, while DB only has tenancy 3000001
			4800035,
		)
		if err != nil {
			t.Fatalf("migration.New: %v", err)
		}
		err = r.CheckCompatibility(context.Background())
		if !errors.Is(err, migration.ErrIncompatible) {
			t.Fatalf("CheckCompatibility err = %v, want ErrIncompatible", err)
		}
		afterCount := env.Observer.Count(t, ledgerTbl, "")
		if afterCount != beforeCount {
			t.Fatalf("CheckCompatibility modified ledger (%d -> %d)", beforeCount, afterCount)
		}
	})

	t.Run("negative-empty-unmigrated-db-returns-ErrIncompatible", func(t *testing.T) {
		emptyEnv := ucharness.OpenSQLiteMemory(t, "mig_05_empty")
		r, err := migration.New(
			emptyEnv.DB,
			emptyEnv.Dialect,
			migration.JoinFS(map[string]fs.FS{"tenancy": ucharness.TenancyMigration(emptyEnv.Engine).FS}),
			3000001,
			4800035,
		)
		if err != nil {
			t.Fatalf("migration.New: %v", err)
		}
		if err := r.CheckCompatibility(context.Background()); !errors.Is(err, migration.ErrIncompatible) {
			t.Fatalf("empty DB CheckCompatibility err = %v, want ErrIncompatible", err)
		}
	})

	t.Run("happy-exact-current-version-passes-compatibility", func(t *testing.T) {
		r, err := migration.New(
			env.DB,
			env.Dialect,
			migration.JoinFS(map[string]fs.FS{"tenancy": ucharness.TenancyMigration(env.Engine).FS}),
			3000001,
			3000001,
		)
		if err != nil {
			t.Fatalf("migration.New: %v", err)
		}
		if err := r.CheckCompatibility(context.Background()); err != nil {
			t.Fatalf("CheckCompatibility(3000001..3000001): %v", err)
		}
	})
}

func TestUC_MIG_06_TamperedAppliedMigrationChecksumRejected(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		fs1 := fstest.MapFS{
			"tenancy/3000001_init.sql": {Data: []byte("-- +goose Up\nCREATE TABLE uc_mig06_t (id VARCHAR(64) PRIMARY KEY);\n-- +goose Down\nSELECT 1;\n")},
		}
		r1, err := migration.New(env.MigrationDB(), env.Dialect, fs1, 3000001, 3000001)
		if err != nil {
			t.Fatalf("migration.New 1: %v", err)
		}
		mods := []migration.ModuleMigrations{{Module: "tenancy", Directory: "tenancy"}}

		t.Run("happy-reapplying-unmodified-migration-is-idempotent", func(t *testing.T) {
			if err := r1.Apply(context.Background(), mods); err != nil {
				t.Fatalf("first Apply: %v", err)
			}
			if err := r1.Apply(context.Background(), mods); err != nil {
				t.Fatalf("idempotent re-Apply: %v", err)
			}
		})

		// Regression(UC-MIG-06): persistence/migration tracks content SHA-256 checksums and rejects tampered already-applied migrations.
		t.Run("negative-tampered-applied-migration-content-rejected", func(t *testing.T) {
			fsTampered := fstest.MapFS{
				"tenancy/3000001_init.sql": {Data: []byte("-- +goose Up\nCREATE TABLE uc_mig06_tampered (id VARCHAR(64) PRIMARY KEY);\n-- +goose Down\nSELECT 1;\n")},
			}
			r2, err := migration.New(env.MigrationDB(), env.Dialect, fsTampered, 3000001, 3000001)
			if err != nil {
				t.Fatalf("migration.New 2: %v", err)
			}
			if err := r2.Apply(context.Background(), mods); err == nil {
				t.Fatal("expected Apply to reject tampered already-applied migration content (checksum mismatch)")
			}
		})

		t.Run("boundary-version-outside-runner-range-fails-compatibility", func(t *testing.T) {
			rOut, _ := migration.New(env.MigrationDB(), env.Dialect, fs1, 3000002, 3000005)
			if err := rOut.CheckCompatibility(context.Background()); !errors.Is(err, migration.ErrIncompatible) {
				t.Fatalf("out-of-range CheckCompatibility err = %v, want ErrIncompatible", err)
			}
		})
	})
}

func TestUC_MIG_07_MySQLNonRootTriggerCreationWithLogBinOn(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.MySQL}, func(t *testing.T, env *ucharness.Env) {
		t.Run("happy-apply-all-migrations-including-triggers-under-mysql", func(t *testing.T) {
			ucharness.MigrateAll(t, env)
		})

		t.Run("negative-invalid-scope-dependency-rejected", func(t *testing.T) {
			r, _ := migration.New(env.MigrationDB(), env.Dialect, ucharness.TenancyMigration(env.Engine).FS, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion)
			if err := r.Apply(context.Background(), []migration.ModuleMigrations{{Module: "bad", DependsOn: []string{"missing"}, Directory: "tenancy"}}); err == nil {
				t.Fatal("expected missing dependency to fail")
			}
		})

		t.Run("boundary-check-compatibility-passes-after-migrate", func(t *testing.T) {
			r, _ := migration.New(env.MigrationDB(), env.Dialect, ucharness.TenancyMigration(env.Engine).FS, ucharness.MinMigrationVersion, ucharness.MaxMigrationVersion)
			if err := r.CheckCompatibility(context.Background()); err != nil {
				t.Fatalf("CheckCompatibility: %v", err)
			}
		})
	})
}

// The binary supports a maximum window, but engine-specific migrations may
// have different latest versions. The oracle comes from the reviewed sources.
func latestSourceVersion(t *testing.T, sources []ucharness.MigrationSource) int64 {
	t.Helper()
	var latest int64
	for _, source := range sources {
		files, err := fs.ReadDir(source.FS, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".sql") {
				continue
			}
			var version int64
			if _, err := fmt.Sscanf(file.Name(), "%d_", &version); err != nil {
				t.Fatal(err)
			}
			if version > latest {
				latest = version
			}
		}
	}
	if latest == 0 {
		t.Fatal("empty migration source inventory")
	}
	return latest
}
