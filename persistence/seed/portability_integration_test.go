//go:build integration

package seed_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// portableCategoryRepo uses ONLY neutral database.Current(ctx), EntityMeta[*Category],
// and the configured database.Dialect. Zero lines change across PostgreSQL, MySQL, and SQLite.
type portableCategoryRepo struct {
	dialect database.Dialect
}

func (r *portableCategoryRepo) ExistsByKey(ctx context.Context, code string) (bool, error) {
	sqlStr, args, err := categoryMeta.BuildCount(ctx, r.dialect, func(w *database.WhereBuilder) {
		w.Eq("code", code)
	})
	if err != nil {
		return false, err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return false, err
	}
	var count int
	if err := exec.QueryRow(ctx, sqlStr, args...).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *portableCategoryRepo) Create(ctx context.Context, c *Category) error {
	sqlStr, args, err := categoryMeta.BuildInsert(ctx, r.dialect, []database.ColumnValue{
		{Column: "code", Value: c.Code},
		{Column: "name", Value: c.Name},
		{Column: "version", Value: c.Version},
		{Column: "deleted_at", Value: c.DeletedAt},
		{Column: "deleted_by", Value: c.DeletedBy},
	})
	if err != nil {
		return err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return err
	}
	_, err = exec.Exec(ctx, sqlStr, args...)
	return err
}

func (r *portableCategoryRepo) InsertIgnore(ctx context.Context, c *Category) error {
	sqlStr, args, err := categoryMeta.BuildInsertIgnore(ctx, r.dialect, []database.ColumnValue{
		{Column: "code", Value: c.Code},
		{Column: "name", Value: c.Name},
		{Column: "version", Value: c.Version},
		{Column: "deleted_at", Value: c.DeletedAt},
		{Column: "deleted_by", Value: c.DeletedBy},
	})
	if err != nil {
		return err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return err
	}
	_, err = exec.Exec(ctx, sqlStr, args...)
	return err
}

func (r *portableCategoryRepo) ListCodes(ctx context.Context) ([]string, error) {
	sqlStr, args, err := categoryMeta.Select("code").
		OrderBy("code", false).
		Page(50, 0).
		Build(ctx, r.dialect)
	if err != nil {
		return nil, err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := exec.Query(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, rows.Err()
}

func (r *portableCategoryRepo) UpdateName(ctx context.Context, code, newName string, expectedVersion int64) error {
	sqlStr, args, err := categoryMeta.BuildOptimisticUpdate(
		ctx,
		r.dialect,
		[]database.ColumnValue{{Column: "name", Value: newName}},
		expectedVersion,
		func(w *database.WhereBuilder) { w.Eq("code", code) },
	)
	if err != nil {
		return err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return err
	}
	res, err := exec.Exec(ctx, sqlStr, args...)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return domain.ErrVersionConflict
	}
	return nil
}

func (r *portableCategoryRepo) SoftDelete(ctx context.Context, code string, at time.Time, actor string, expectedVersion int64) error {
	sqlStr, args, err := categoryMeta.BuildSoftDelete(
		ctx,
		r.dialect,
		at,
		actor,
		expectedVersion,
		func(w *database.WhereBuilder) { w.Eq("code", code) },
	)
	if err != nil {
		return err
	}
	exec, err := database.Current(ctx)
	if err != nil {
		return err
	}
	res, err := exec.Exec(ctx, sqlStr, args...)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return domain.ErrVersionConflict
	}
	return nil
}

// openConfiguredBackend opens PostgreSQL, MySQL, or SQLite purely from config.Reader.
func openConfiguredBackend(t *testing.T, ctx context.Context, cfg config.Reader) (database.Resource, database.Dialect, uow.Isolation, func()) {
	t.Helper()
	dialect, err := database.DialectFromConfig(cfg, "database.driver")
	if err != nil {
		t.Fatalf("DialectFromConfig: %v", err)
	}
	dsn, _ := cfg.Lookup("database.dsn")

	switch dialect.Engine {
	case database.EnginePostgres:
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Fatalf("pgxpool.New: %v", err)
		}
		if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS categories`); err != nil {
			pool.Close()
			t.Fatalf("pg drop table: %v", err)
		}
		if _, err := pool.Exec(ctx, `
			CREATE TABLE categories (
				tenant_id TEXT NOT NULL,
				scope_kind TEXT NOT NULL,
				scope_id TEXT NOT NULL,
				code TEXT NOT NULL,
				name TEXT NOT NULL,
				version BIGINT NOT NULL,
				deleted_at TIMESTAMPTZ,
				deleted_by TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (tenant_id, scope_kind, scope_id, code)
			)
		`); err != nil {
			pool.Close()
			t.Fatalf("pg create table: %v", err)
		}
		res := &postgres.Resource{Pool: pool, Key: "real-pg"}
		return res, dialect, uow.ReadCommitted, func() {
			_, _ = pool.Exec(context.Background(), `DROP TABLE IF EXISTS categories`)
			pool.Close()
		}

	case database.EngineMySQL:
		res, err := mysql.Open(mysql.Config{DSN: dsn, MaxOpen: 4, Key: "real-mysql"})
		if err != nil {
			t.Fatalf("mysql.Open: %v", err)
		}
		if _, err := res.Pool().ExecContext(ctx, `DROP TABLE IF EXISTS categories`); err != nil {
			_ = res.Pool().Close()
			t.Fatalf("mysql drop table: %v", err)
		}
		if _, err := res.Pool().ExecContext(ctx, `
			CREATE TABLE categories (
				tenant_id VARCHAR(64) NOT NULL,
				scope_kind VARCHAR(32) NOT NULL,
				scope_id VARCHAR(64) NOT NULL,
				code VARCHAR(64) NOT NULL,
				name VARCHAR(128) NOT NULL,
				version BIGINT NOT NULL,
				deleted_at DATETIME(6) NULL,
				deleted_by VARCHAR(64) NOT NULL DEFAULT '',
				PRIMARY KEY (tenant_id, scope_kind, scope_id, code)
			)
		`); err != nil {
			_ = res.Pool().Close()
			t.Fatalf("mysql create table: %v", err)
		}
		return res, dialect, uow.RepeatableRead, func() {
			_, _ = res.Pool().ExecContext(context.Background(), `DROP TABLE IF EXISTS categories`)
			_ = res.Pool().Close()
		}

	case database.EngineSQLite:
		res, err := sqlite.Open(sqlite.Config{Path: dsn, MaxOpen: 2, Key: "real-sqlite"})
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		if _, err := res.Pool().ExecContext(ctx, `
			CREATE TABLE categories (
				tenant_id TEXT NOT NULL,
				scope_kind TEXT NOT NULL,
				scope_id TEXT NOT NULL,
				code TEXT NOT NULL,
				name TEXT NOT NULL,
				version INTEGER NOT NULL,
				deleted_at TEXT,
				deleted_by TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (tenant_id, scope_kind, scope_id, code)
			)
		`); err != nil {
			_ = res.Pool().Close()
			t.Fatalf("sqlite create table: %v", err)
		}
		return res, dialect, uow.Serializable, func() {
			_ = res.Pool().Close()
		}
	default:
		t.Fatalf("unsupported engine %q", dialect.Engine)
		return nil, database.Dialect{}, uow.IsolationDefault, nil
	}
}

// TestRealThreeDatabasesConfigDrivenPortability executes the exact same
// Entity-First Repository, EntityMeta[*Category], typed datafilter, and
// seed.EnsureEntities workflow against REAL PostgreSQL 18.7, MySQL 8.4, and
// SQLite instances, switched purely via config.Reader.
func TestRealThreeDatabasesConfigDrivenPortability(t *testing.T) {
	pgDSN := os.Getenv("PANGOLIN_TEST_PG_DSN")
	if pgDSN == "" {
		pgDSN = os.Getenv("PANGOLIN_M1_ADMIN_DSN")
	}
	if pgDSN == "" {
		pgDSN = "postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15542/pangolin_m0?sslmode=disable"
	}
	mysqlDSN := os.Getenv("PANGOLIN_TEST_MYSQL_DSN")
	if mysqlDSN == "" {
		mysqlDSN = os.Getenv("PANGOLIN_DATABASE_MYSQL_DSN")
	}
	if mysqlDSN == "" {
		mysqlDSN = "pangolin_database:local-database-only@tcp(127.0.0.1:15543)/pangolin_db_contracts?parseTime=true"
	} else if !strings.Contains(mysqlDSN, "parseTime=") {
		if strings.Contains(mysqlDSN, "?") {
			mysqlDSN += "&parseTime=true"
		} else {
			mysqlDSN += "?parseTime=true"
		}
	}
	sqlitePath := filepath.Join(t.TempDir(), "real_portability.db")

	engines := []struct {
		driver string
		dsn    string
	}{
		{driver: "postgres", dsn: pgDSN},
		{driver: "mysql", dsn: mysqlDSN},
		{driver: "sqlite", dsn: sqlitePath},
	}

	reg := module.NewRegistry()
	if err := reg.Register(module.Module{Name: "core", Version: "0.7.1-dev"}); err != nil {
		t.Fatalf("register core: %v", err)
	}
	if err := reg.Register(module.Module{Name: "catalog", Version: "0.7.1-dev", DependsOn: []module.Dependency{{Name: "core", VersionConstraint: "=0.7.1-dev"}}}); err != nil {
		t.Fatalf("register catalog: %v", err)
	}
	plan, err := reg.Plan()
	if err != nil {
		t.Fatalf("plan: %v", err)
	}

	for _, eng := range engines {
		t.Run(eng.driver, func(t *testing.T) {
			ctx := context.Background()
			cfg, err := config.NewLoader(nil).Load([]config.Source{
				{Name: "environment", Values: map[string]string{
					"database.driver": eng.driver,
					"database.dsn":    eng.dsn,
				}},
			})
			if err != nil {
				t.Fatalf("config load: %v", err)
			}

			res, dialect, iso, cleanup := openConfiguredBackend(t, ctx, cfg)
			defer cleanup()

			if res.Dialect().Engine != dialect.Engine {
				t.Fatalf("resource dialect engine %q != config dialect engine %q", res.Dialect().Engine, dialect.Engine)
			}

			mgr, err := uow.NewManager(res, uow.DefaultOptions{
				DefaultTimeout:      10 * time.Second,
				CleanupTimeout:      3 * time.Second,
				HookTimeout:         2 * time.Second,
				MaxRequiresNewDepth: 2,
				DefaultIsolation:    iso,
			})
			if err != nil {
				t.Fatalf("uow.NewManager: %v", err)
			}

			binder := scopeBinderFunc(func(c context.Context, ref scope.ScopeRef) (context.Context, error) {
				r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
					return scope.PrincipalRef{ID: "system-seeder", Kind: "service"}, ref.TenantID, true
				})
				return r.Bind(c, ref)
			})

			repo := &portableCategoryRepo{dialect: dialect}
			fixedNow := time.Date(2026, 11, 29, 16, 0, 0, 0, time.UTC)

			runner := seed.NewRunner(seed.Options{
				Plan:    &plan,
				Binder:  binder,
				UOW:     mgr,
				Dialect: dialect,
				Clock:   clock.NewFake(fixedNow),
			})
			if err := runner.Register(seed.Contributor{
				Name:   "core.default-category",
				Module: "core",
				Seed: func(sctx seed.Context) error {
					_, err := seed.EnsureEntities(sctx.Context(), repo, []*Category{
						newCategory("general", "General", "system", sctx.Now()),
					}, func(c *Category) string { return c.Code })
					return err
				},
			}); err != nil {
				t.Fatalf("register core seed: %v", err)
			}
			if err := runner.Register(seed.Contributor{
				Name:   "catalog.extra-category",
				Module: "catalog",
				Seed: func(sctx seed.Context) error {
					_, err := seed.EnsureEntities(sctx.Context(), repo, []*Category{
						newCategory("tech", "Technology", "system", sctx.Now()),
					}, func(c *Category) string { return c.Code })
					return err
				},
			}); err != nil {
				t.Fatalf("register catalog seed: %v", err)
			}

			// 1. Seed two tenants and verify idempotent re-run.
			targets := []seed.Target{seed.TenantTarget("tenant-alpha"), seed.TenantTarget("tenant-beta")}
			if _, err := runner.Run(ctx, targets...); err != nil {
				t.Fatalf("seed Run #1 (%s): %v", eng.driver, err)
			}
			if _, err := runner.Run(ctx, targets...); err != nil {
				t.Fatalf("seed Run #2 idempotent (%s): %v", eng.driver, err)
			}

			alphaCtx, err := binder.Bind(ctx, seed.TenantTarget("tenant-alpha").Scope)
			if err != nil {
				t.Fatalf("bind alpha: %v", err)
			}

			// 2. Verify owner isolation, optimistic lock update, and BuildInsertIgnore idempotency.
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
				codes, err := repo.ListCodes(txCtx)
				if err != nil {
					return err
				}
				if len(codes) != 2 || codes[0] != "general" || codes[1] != "tech" {
					t.Fatalf("unexpected alpha codes: %v", codes)
				}

				// Reject expectedVersion == 0
				if err := repo.UpdateName(txCtx, "general", "Bad", 0); !errors.Is(err, domain.ErrInvalidVersion) {
					t.Fatalf("expected ErrInvalidVersion for v=0, got %v", err)
				}
				// Succeed with expectedVersion == 1 (advances to 2)
				if err := repo.UpdateName(txCtx, "general", "General Updated", 1); err != nil {
					t.Fatalf("UpdateName(v=1): %v", err)
				}
				// Reject stale expectedVersion == 1
				if err := repo.UpdateName(txCtx, "general", "Stale", 1); !errors.Is(err, domain.ErrVersionConflict) {
					t.Fatalf("expected ErrVersionConflict for stale v=1, got %v", err)
				}

				// BuildInsertIgnore must be idempotent on real PG, MySQL, and SQLite.
				if err := repo.InsertIgnore(txCtx, newCategory("general", "Dup", "system", fixedNow)); err != nil {
					t.Fatalf("InsertIgnore duplicate failed on %s: %v", eng.driver, err)
				}

				// Soft-delete "general" at version 2.
				if err := repo.SoftDelete(txCtx, "general", fixedNow.Add(time.Minute), "admin", 2); err != nil {
					t.Fatalf("SoftDelete(v=2): %v", err)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("ReadWrite operations (%s): %v", eng.driver, err)
			}

			// 3. Verify typed SoftDeleteEntity datafilter hides deleted row by default,
			// reveals it under datafilter.Disable[domain.SoftDeleteEntity], and still isolates tenant-beta.
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
				visible, err := repo.ListCodes(txCtx)
				if err != nil {
					return err
				}
				if len(visible) != 1 || visible[0] != "tech" {
					t.Fatalf("expected only [tech] with SoftDelete enabled, got %v", visible)
				}
				return datafilter.Disable[domain.SoftDeleteEntity](txCtx, func(allCtx context.Context) error {
					all, err := repo.ListCodes(allCtx)
					if err != nil {
						return err
					}
					if len(all) != 2 || all[0] != "general" || all[1] != "tech" {
						t.Fatalf("expected [general tech] with SoftDelete disabled, got %v", all)
					}
					return nil
				})
			})
			if err != nil {
				t.Fatalf("ReadOnly datafilter verification (%s): %v", eng.driver, err)
			}

			// 4. Re-running seed after soft-delete must NOT resurrect "general" or fail with unique violation.
			if _, err := runner.Run(ctx, targets...); err != nil {
				t.Fatalf("seed Run #3 after soft-delete (%s): %v", eng.driver, err)
			}
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
				visible, err := repo.ListCodes(txCtx)
				if err != nil {
					return err
				}
				if len(visible) != 1 || visible[0] != "tech" {
					t.Fatalf("soft-deleted entity was resurrected after re-seeding on %s: %v", eng.driver, visible)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("post-reseed check (%s): %v", eng.driver, err)
			}

			// 5. Verify tenant-beta remained completely unaffected (still has both general and tech).
			betaCtx, err := binder.Bind(ctx, seed.TenantTarget("tenant-beta").Scope)
			if err != nil {
				t.Fatalf("bind beta: %v", err)
			}
			err = mgr.Within(betaCtx, uow.Options{Mode: uow.ReadOnly}, func(txCtx context.Context) error {
				codes, err := repo.ListCodes(txCtx)
				if err != nil {
					return err
				}
				if len(codes) != 2 || codes[0] != "general" || codes[1] != "tech" {
					t.Fatalf("tenant-beta should still see [general tech], got %v", codes)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("beta verification (%s): %v", eng.driver, err)
			}
		})
	}
}
