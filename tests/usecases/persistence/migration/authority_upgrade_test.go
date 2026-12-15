package migration_test

import (
	h "github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	"testing"
)

func TestPostgresOrganizationAuthorityUpgrade(t *testing.T) {
	env := h.OpenEngine(t, h.Postgres)
	tenant, scope, org := h.TenancyMigration(h.Postgres), h.ScopeMigration(h.Postgres), h.OrganizationMigration(h.Postgres)
	old := legacySource(t, org, "3100002_organization.sql", "3100004_owner_qualification.sql")
	h.Migrate(t, env, tenant, scope, old)
	db := env.MigrationDB()
	if _, err := db.Exec(`INSERT INTO pangolin.resource_scopes(tenant_id,scope_kind,scope_id) VALUES ('a','tenant','a'),('a','org.enterprise','e'),('a','org.organization','o')`); err != nil {
		t.Fatal(err)
	}
	access := func(want bool) {
		t.Helper()
		var ok bool
		err := db.QueryRow(`SELECT has_schema_privilege('pangolin_scope_authority','pangolin','USAGE')
 AND has_schema_privilege('pangolin_scope_authority','pangolin_security','USAGE')
 AND has_table_privilege('pangolin_scope_authority','pangolin.resource_scopes','SELECT')
 AND has_table_privilege('pangolin_scope_authority','pangolin_security.tenant_memberships','SELECT')`).Scan(&ok)
		if err != nil || ok != want {
			t.Fatalf("metadata grants: got %v want %v: %v", ok, want, err)
		}
	}
	access(false)
	for range 2 {
		h.Migrate(t, env, tenant, scope, org)
		h.AssertMigrationLedger(t, env, tenant, scope, org)
		access(true)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("SET LOCAL ROLE pangolin_scope_authority"); err != nil {
		t.Fatal(err)
	}
	var total, tenantRows int
	if err = tx.QueryRow("SELECT count(*), count(*) FILTER (WHERE scope_kind='tenant') FROM pangolin.resource_scopes").Scan(&total, &tenantRows); err != nil || total != 2 || tenantRows != 0 {
		t.Fatalf("catalog isolation: %d/%d: %v", total, tenantRows, err)
	}
}
