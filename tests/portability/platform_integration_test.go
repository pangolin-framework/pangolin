//go:build integration

package portability_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

// TestRealThreeDatabasesFullPlatformPortability verifies EVERY neutralized
// platform module (migration, tenancy, audit, idempotency, events Outbox/Inbox,
// jobs, and modules/organization) against live PostgreSQL, MySQL, and SQLite
// instances using identical code driven solely by config ("database.driver").
func TestRealThreeDatabasesFullPlatformPortability(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("PANGOLIN_TEST_POSTGRES_DSN")
		if dsn == "" {
			dsn = os.Getenv("PANGOLIN_TEST_PG_DSN")
		}
		if dsn == "" {
			t.Skip("PANGOLIN_TEST_POSTGRES_DSN / PANGOLIN_TEST_PG_DSN not set")
		}
		ctx := context.Background()
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Fatalf("pgxpool.New: %v", err)
		}
		defer pool.Close()

		adminDB := stdlib.OpenDBFromPool(pool)
		defer adminDB.Close()

		// Ensure standard panGOlin PostgreSQL roles exist and reset schemas for a clean run.
		setupSQL := `
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_app') THEN
    CREATE ROLE pangolin_app NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pangolin_worker') THEN
    CREATE ROLE pangolin_worker NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
END $$;
DROP SCHEMA IF EXISTS pangolin_jobs CASCADE;
DROP SCHEMA IF EXISTS pangolin_idempotency CASCADE;
DROP SCHEMA IF EXISTS pangolin_events CASCADE;
DROP SCHEMA IF EXISTS pangolin_organization CASCADE;
DROP SCHEMA IF EXISTS pangolin_audit CASCADE;
DROP SCHEMA IF EXISTS pangolin_security CASCADE;
DROP SCHEMA IF EXISTS pangolin CASCADE;`
		if _, err := adminDB.ExecContext(ctx, setupSQL); err != nil {
			t.Fatalf("postgres setup: %v", err)
		}
		res := &postgres.Resource{Pool: pool, Key: "postgres-platform"}
		runFullPlatformPortability(t, engineHarness{
			Name:        "postgres",
			Config:      configMap{"database.driver": "postgres"},
			AdminDB:     adminDB,
			AuthorityDB: adminDB,
			Resource:    res,
		})
	})

	t.Run("mysql", func(t *testing.T) {
		dsn := os.Getenv("PANGOLIN_TEST_MYSQL_DSN")
		if dsn == "" {
			t.Skip("PANGOLIN_TEST_MYSQL_DSN not set")
		}
		db, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatalf("sql.Open mysql: %v", err)
		}
		defer db.Close()
		db.SetMaxOpenConns(8)

		ctx := context.Background()
		// Clean any previous tables for idempotent reruns.
		if _, err := db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 0"); err != nil {
			t.Fatalf("mysql disable fk checks: %v", err)
		}
		for _, tbl := range []string{
			"pangolin_jobs_jobs",
			"pangolin_idempotency_results",
			"pangolin_events_inbox",
			"pangolin_events_outbox",
			"pangolin_organization_restrictions",
			"pangolin_organization_scope_grants",
			"pangolin_organization_owners",
			"pangolin_organization_enterprise_roles",
			"pangolin_organization_organization_memberships",
			"pangolin_organization_organizations",
			"pangolin_organization_enterprises",
			"pangolin_resource_scopes",
			"pangolin_audit_records",
			"pangolin_security_tenant_memberships",
			"pangolin_goose_db_version",
		} {
			if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS `"+tbl+"`"); err != nil {
				t.Fatalf("mysql drop %s: %v", tbl, err)
			}
		}
		if _, err := db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 1"); err != nil {
			t.Fatalf("mysql enable fk checks: %v", err)
		}

		res, err := mysql.Wrap(db, "mysql-platform")
		if err != nil {
			t.Fatalf("mysql.Wrap: %v", err)
		}
		runFullPlatformPortability(t, engineHarness{
			Name:        "mysql",
			Config:      configMap{"database.driver": "mysql"},
			AdminDB:     db,
			AuthorityDB: db,
			Resource:    res,
		})
	})

	t.Run("sqlite", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "platform-integration.db")
		res, err := sqlite.Open(sqlite.Config{Path: dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", MaxOpen: 4})
		if err != nil {
			t.Fatalf("sqlite.Open: %v", err)
		}
		defer res.Pool().Close()

		runFullPlatformPortability(t, engineHarness{
			Name:        "sqlite",
			Config:      configMap{"database.driver": "sqlite"},
			AdminDB:     res.Pool(),
			AuthorityDB: res.Pool(),
			Resource:    res,
		})
	})
}
