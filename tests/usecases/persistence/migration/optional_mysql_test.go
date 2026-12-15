package migration_test

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	h "github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

// Preserve the exact legacy SQL and let Goose produce the original ledger and
// partial DDL. Never simulate an upgrade by inserting version rows.
func legacySource(t *testing.T, src h.MigrationSource, names ...string) h.MigrationSource {
	t.Helper()
	files := fstest.MapFS{}
	for _, name := range names {
		raw, err := fs.ReadFile(src.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: raw}
	}
	src.FS = files
	return src
}

func TestMySQLOptionalModuleUpgrade(t *testing.T) {
	tenant, scope := h.TenancyMigration(h.MySQL), h.ScopeMigration(h.MySQL)
	org, jobs := h.OrganizationMigration(h.MySQL), h.JobsMigration(h.MySQL)
	oldOrg := legacySource(t, org, "3100002_organization.sql", "4800017_organization_v051.sql")
	oldJobs := legacySource(t, jobs, "4000001_jobs.sql", "4000002_jobs_capacity.sql", "4800020_jobs_v051.sql")
	for _, tc := range []string{"fresh", "late", "partial", "interrupted", "ambiguous", "installed", "jobs-only", "tenant-first"} {
		t.Run(tc, func(t *testing.T) {
			env := h.OpenEngine(t, h.MySQL)
			db := env.MigrationDB()
			exec := func(q string) {
				t.Helper()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			want := func(q, expected string) {
				t.Helper()
				var v string
				if err := db.QueryRow(q).Scan(&v); err != nil || v != expected {
					t.Fatalf("%s got %q, want %q: %v", q, v, expected, err)
				}
			}
			all := []h.MigrationSource{tenant, scope, org, jobs}
			if tc != "fresh" {
				// The harness creates a disposable unicode_ci database by default.
				exec("ALTER DATABASE CHARACTER SET utf8mb4 COLLATE utf8mb4_bin")
			}
			switch tc {
			case "installed":
				h.Migrate(t, env, tenant, scope, oldOrg, oldJobs)
			case "tenant-first":
				h.Migrate(t, env, tenant)
			case "fresh":
			default:
				h.Migrate(t, env, tenant, scope)
			}
			if tc == "jobs-only" {
				all = []h.MigrationSource{tenant, scope, jobs}
			}
			if tc != "fresh" {
				exec("INSERT INTO pangolin_security_tenant_memberships VALUES ('a','user','alice','active',7)")
			}
			if tc == "partial" || tc == "ambiguous" || tc == "interrupted" {
				err := h.ApplyMigrations(t.Context(), env, tenant, scope, oldOrg)
				if err == nil || !strings.Contains(err.Error(), "3780") {
					t.Fatalf("legacy failure: %v", err)
				}
				h.AssertMigrationLedger(t, env, tenant, scope)
				exec("INSERT INTO pangolin_organization_enterprises(tenant_id,id,slug) VALUES ('a','Parent','parent')")
				id := "Parent"
				if tc == "ambiguous" {
					id = "parent"
				}
				exec("INSERT INTO pangolin_organization_organizations(tenant_id,id,slug,enterprise_id) VALUES ('a','child','child','" + id + "')")
				if tc == "interrupted" {
					// MySQL persists both DDL statements even if deployment stops here.
					exec("ALTER TABLE pangolin_organization_organizations DROP FOREIGN KEY fk_org_enterprise")
					exec("ALTER TABLE pangolin_organization_enterprises CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_bin")
				}
				if tc == "ambiguous" {
					err = h.ApplyMigrations(t.Context(), env, all...)
					if err == nil || !strings.Contains(err.Error(), "utf8mb4_bin") {
						t.Fatalf("expected data conflict: %v", err)
					}
					want("SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE() AND constraint_name='fk_org_enterprise'", "1")
					want("SELECT table_collation FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='pangolin_organization_enterprises'", "utf8mb4_unicode_ci")
					h.AssertMigrationLedger(t, env, tenant, scope)
					return
				}
			}
			for range 2 {
				h.Migrate(t, env, all...)
				h.AssertMigrationLedger(t, env, all...)
			}
			if tc != "fresh" {
				want("SELECT revision FROM pangolin_security_tenant_memberships WHERE principal_id='alice'", "7")
			}
			if tc == "partial" || tc == "interrupted" {
				want("SELECT enterprise_id FROM pangolin_organization_organizations WHERE id='child'", "Parent")
				if _, err := db.Exec("UPDATE pangolin_organization_organizations SET enterprise_id='parent' WHERE id='child'"); err == nil || !strings.Contains(err.Error(), "1452") {
					t.Fatalf("parent FK lost: %v", err)
				}
			}
			want("SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE() AND constraint_name='fk_jobs_scope'", "1")
			want("SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='pangolin_jobs_jobs' AND index_name='jobs_due'", "3")
			if tc == "jobs-only" {
				want("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name LIKE 'pangolin_organization_%'", "0")
				return
			}
			want("SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE() AND table_name LIKE 'pangolin_organization_%'", "8")
			want("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name LIKE 'pangolin_organization_%' AND table_collation='utf8mb4_bin'", "7")
			want("SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema=DATABASE() AND trigger_name='organization_tenant_owner_qualification'", "1")
			if _, err := db.Exec("INSERT INTO pangolin_organization_owners VALUES ('a','org.organization','missing','user','alice','active')"); err == nil || !strings.Contains(err.Error(), "1452") {
				t.Fatalf("invalid owner FK: %v", err)
			}
		})
	}
}
