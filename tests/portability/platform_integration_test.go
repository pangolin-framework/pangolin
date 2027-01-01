//go:build integration

package portability_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

func replacePGDatabase(rawDSN, dbName string) (string, error) {
	u, err := url.Parse(rawDSN)
	if err != nil {
		return "", err
	}
	u.Path = "/" + dbName
	return u.String(), nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func ensureMySQLParseTime(dsn string) string {
	if strings.Contains(dsn, "parseTime=") {
		return dsn
	}
	if strings.Contains(dsn, "?") {
		return dsn + "&parseTime=true"
	}
	return dsn + "?parseTime=true"
}

// TestRealThreeDatabasesFullPlatformPortability verifies EVERY neutralized
// platform module (migration, tenancy, audit, idempotency, events Outbox/Inbox,
// jobs, and modules/organization) against live PostgreSQL, MySQL, and SQLite
// instances using identical code driven solely by config ("database.driver").
func TestRealThreeDatabasesFullPlatformPortability(t *testing.T) {
	if os.Getenv("PANGOLIN_IMPORT_PEER") != "" {
		importPeerProcess(t)
		return
	}
	t.Run("postgres", func(t *testing.T) {
		ctx := context.Background()
		explicitDSN := os.Getenv("PANGOLIN_TEST_POSTGRES_DSN")
		if explicitDSN == "" {
			explicitDSN = os.Getenv("PANGOLIN_TEST_PG_DSN")
		}
		targetDSN := explicitDSN
		if targetDSN == "" {
			adminDSN := os.Getenv("PANGOLIN_M1_ADMIN_DSN")
			if adminDSN == "" {
				adminDSN = "postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15542/pangolin_m0?sslmode=disable"
			}
			// Create an isolated temporary database so we never interfere with pangolin_m0.
			bootstrapPool, err := pgxpool.New(ctx, adminDSN)
			if err != nil {
				t.Fatalf("pgxpool.New(admin): %v", err)
			}
			dbName := "portability_" + randomHex(8)
			if _, err := bootstrapPool.Exec(ctx, fmt.Sprintf(`CREATE DATABASE %q`, dbName)); err != nil {
				bootstrapPool.Close()
				t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
			}
			t.Cleanup(func() {
				_, _ = bootstrapPool.Exec(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, dbName))
				bootstrapPool.Close()
			})
			targetDSN, err = replacePGDatabase(adminDSN, dbName)
			if err != nil {
				t.Fatalf("replacePGDatabase: %v", err)
			}
		}

		pool, err := pgxpool.New(ctx, targetDSN)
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
DROP SCHEMA IF EXISTS pangolin_externalcred CASCADE;
DROP SCHEMA IF EXISTS pangolin_scim CASCADE;
DROP SCHEMA IF EXISTS pangolin_decisions_stateful CASCADE;
DROP SCHEMA IF EXISTS pangolin_decisions_cel CASCADE;
DROP SCHEMA IF EXISTS pangolin_decisions CASCADE;
DROP SCHEMA IF EXISTS pangolin_tenantmanagement CASCADE;
DROP SCHEMA IF EXISTS pangolin_approval CASCADE;
DROP SCHEMA IF EXISTS pangolin_filemanagement CASCADE;
DROP SCHEMA IF EXISTS pangolin_notification CASCADE;
DROP SCHEMA IF EXISTS pangolin_objectlocking CASCADE;
DROP SCHEMA IF EXISTS pangolin_objectmetadata CASCADE;
DROP SCHEMA IF EXISTS pangolin_scopes CASCADE;
DROP SCHEMA IF EXISTS pangolin_aiworkspace CASCADE;
DROP SCHEMA IF EXISTS pangolin_tenantdb CASCADE;
DROP SCHEMA IF EXISTS pangolin_definitions CASCADE;
DROP SCHEMA IF EXISTS pangolin_processmanager CASCADE;
DROP SCHEMA IF EXISTS pangolin_workflow CASCADE;
DROP SCHEMA IF EXISTS pangolin_objectversioning CASCADE;
DROP SCHEMA IF EXISTS pangolin_objecttags CASCADE;
DROP SCHEMA IF EXISTS pangolin_sequence CASCADE;
DROP SCHEMA IF EXISTS pangolin_statemachine CASCADE;
DROP SCHEMA IF EXISTS pangolin_sharelink CASCADE;
DROP SCHEMA IF EXISTS pangolin_webhook CASCADE;
DROP SCHEMA IF EXISTS pangolin_blob CASCADE;
DROP SCHEMA IF EXISTS pangolin_features CASCADE;
DROP SCHEMA IF EXISTS pangolin_i18n CASCADE;
DROP SCHEMA IF EXISTS pangolin_pubkeyauth CASCADE;
DROP SCHEMA IF EXISTS pangolin_deviceauth CASCADE;
DROP SCHEMA IF EXISTS pangolin_apikey CASCADE;
DROP SCHEMA IF EXISTS pangolin_identity CASCADE;
DROP SCHEMA IF EXISTS pangolin_settings CASCADE;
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
		t.Run("ImportStress", func(t *testing.T) { stressImport(t, "postgres", targetDSN) })
	})

	t.Run("mysql", func(t *testing.T) {
		dsn := os.Getenv("PANGOLIN_TEST_MYSQL_DSN")
		if dsn == "" {
			dsn = os.Getenv("PANGOLIN_DATABASE_MYSQL_DSN")
		}
		if dsn == "" {
			dsn = "pangolin_database:local-database-only@tcp(127.0.0.1:15543)/pangolin_db_contracts?parseTime=true"
		}
		dsn = ensureMySQLParseTime(dsn)

		res, err := mysql.Open(mysql.Config{DSN: dsn, MaxOpen: 8, Key: "mysql-platform"})
		if err != nil {
			t.Fatalf("mysql.Open: %v", err)
		}
		db := res.Pool()
		defer db.Close()

		tables := []string{
			"pangolin_externalcred_oauth_generations",
			"pangolin_externalcred_principal_tokens",
			"pangolin_externalcred_connections",
			"pangolin_scim_group_members",
			"pangolin_scim_groups",
			"pangolin_scim_users",
			"pangolin_decisions_stateful_group_states",
			"pangolin_decisions_stateful_subject_states",
			"pangolin_decisions_cel_test_cases",
			"pangolin_decisions_cel_ruleset_versions",
			"pangolin_decisions_decision_logs",
			"pangolin_identity_webauthn_credentials",
			"pangolin_tenantmanagement_tenants",
			"pangolin_approval_delegations",
			"pangolin_approval_tasks",
			"pangolin_approval_requests",
			"pangolin_workflow_definitions",
			"pangolin_filemanagement_reservations",
			"pangolin_filemanagement_quotas",
			"pangolin_filemanagement_entries",
			"pangolin_notification_preferences",
			"pangolin_notification_messages",
			"pangolin_objectlocking_locks",
			"pangolin_objectmetadata_entries",
			"pangolin_scopes_memberships",
			"pangolin_scopes_nodes",
			"pangolin_aiworkspace_mcp_connections",
			"pangolin_aiworkspace_tool_policies",
			"pangolin_aiworkspace_workspaces",
			"pangolin_jobs_cron_manual_triggers",
			"pangolin_jobs_cron_owner_controls",
			"pangolin_jobs_cron_controls",
			"pangolin_tenantdb_databases",
			"pangolin_definitions_entries",
			"pangolin_processmanager_instances",
			"pangolin_workflow_errors",
			"pangolin_workflow_subscriptions",
			"pangolin_workflow_events",
			"pangolin_workflow_instances",
			"pangolin_objectversioning_pins",
			"pangolin_objectversioning_labels",
			"pangolin_objectversioning_versions",
			"pangolin_objecttags_links",
			"pangolin_objecttags_tags",
			"pangolin_sequence_sequences",
			"pangolin_statemachine_history",
			"pangolin_sharelink_links",
			"pangolin_webhook_deliveries",
			"pangolin_webhook_subscriptions",
			"pangolin_jobs_cron_dispatches",
			"pangolin_jobs_cron_states",
			"pangolin_audit_record_attributes",
			"pangolin_audit_archives",
			"pangolin_audit_chain_links",
			"pangolin_audit_chain_heads",
			"pangolin_blob_quotas",
			"pangolin_blob_objects",
			"pangolin_features_tenant_overrides",
			"pangolin_features_tenant_editions",
			"pangolin_features_edition_features",
			"pangolin_features_editions",
			"pangolin_i18n_tenant_timezones",
			"pangolin_i18n_overrides",
			"pangolin_i18n_meta",
			"pangolin_pubkeyauth_rotation_proofs",
			"pangolin_pubkeyauth_challenges",
			"pangolin_pubkeyauth_keys",
			"pangolin_pubkeyauth_enrollments",
			"pangolin_deviceauth_request_nonces",
			"pangolin_deviceauth_challenges",
			"pangolin_deviceauth_devices",
			"pangolin_deviceauth_registrations",
			"pangolin_security_api_keys",
			"pangolin_identity_oidc_links",
			"pangolin_identity_oidc_providers",
			"pangolin_identity_security_events",
			"pangolin_identity_refresh_tokens",
			"pangolin_identity_session_authentications",
			"pangolin_identity_sessions",
			"pangolin_identity_totp_recovery_codes",
			"pangolin_identity_accounts",
			"pangolin_identity_username_policy",
			"pangolin_settings_entries",
			"pangolin_settings_meta",
			"pangolin_security_role_template_grants",
			"pangolin_security_role_templates",
			"pangolin_security_role_origin_locks",
			"pangolin_security_legacy_role_origins",
			"pangolin_security_origin_upgrade_guard",
			"pangolin_security_permission_grants",
			"pangolin_security_role_assignments",
			"pangolin_security_roles",
			"pangolin_security_keyring_keys",
			"pangolin_jobs_queue_counters",
			"pangolin_jobs_jobs",
			"pangolin_idempotency_results",
			"pangolin_events_inbox",
			"pangolin_events_outbox",
			"pangolin_events_queue_counters",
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
			"pangolin_migration_checksums",
			"pangolin_goose_db_version",
		}
		dropAll := func(ctx context.Context) error {
			if _, err := db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 0"); err != nil {
				return err
			}
			for _, tbl := range tables {
				if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS `"+tbl+"`"); err != nil {
					return err
				}
			}
			_, err := db.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS = 1")
			return err
		}

		ctx := context.Background()
		if err := dropAll(ctx); err != nil {
			t.Fatalf("mysql clean tables: %v", err)
		}
		t.Cleanup(func() { _ = dropAll(context.Background()) })

		runFullPlatformPortability(t, engineHarness{
			Name:        "mysql",
			Config:      configMap{"database.driver": "mysql"},
			AdminDB:     db,
			AuthorityDB: db,
			Resource:    res,
		})
		t.Run("ImportStress", func(t *testing.T) { stressImport(t, "mysql", dsn) })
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
		t.Run("ImportStress", func(t *testing.T) { stressImport(t, "sqlite", dbPath) })
	})
}
