package database

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	_ "modernc.org/sqlite"
)

type stubRoleScanner struct {
	vals []any
	err  error
}

func (s stubRoleScanner) Scan(dest ...any) error {
	if s.err != nil {
		return s.err
	}
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = s.vals[i].(string)
		case *int64:
			*d = s.vals[i].(int64)
		case *any:
			*d = s.vals[i]
		}
	}
	return nil
}

func openPolicySQLite(t *testing.T, migrate bool) *sql.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "policy_cov.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if migrate {
		runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
			"permissions": MigrationsFor(dbport.EngineSQLite),
		}), 4300001, 5000000)
		if err != nil {
			t.Fatalf("migration.New: %v", err)
		}
		if err := runner.Apply(context.Background(), []migration.ModuleMigrations{{Module: "permissions", Directory: "permissions"}}); err != nil {
			t.Fatalf("Apply: %v", err)
		}
	}
	return db
}

func TestPolicyStoreGuardsClockAndHelpers(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()

	if _, err := NewStore(nil, dbport.SQLiteDialect); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("NewStore(nil): %v", err)
	}
	if v := boolParam(dbport.PostgresDialect, true); v != true {
		t.Fatalf("Postgres boolParam(true) = %#v", v)
	}
	if v := boolParam(dbport.PostgresDialect, false); v != false {
		t.Fatalf("Postgres boolParam(false) = %#v", v)
	}
	if v := boolParam(dbport.SQLiteDialect, true); v != 1 {
		t.Fatalf("SQLite boolParam(true) = %#v", v)
	}
	if v := boolParam(dbport.SQLiteDialect, false); v != 0 {
		t.Fatalf("SQLite boolParam(false) = %#v", v)
	}

	// scanRole error paths.
	boom := errors.New("scan failed")
	if _, err := scanRole(stubRoleScanner{err: boom}); !errors.Is(err, boom) {
		t.Fatalf("scanRole err: %v", err)
	}
	if _, err := scanRole(stubRoleScanner{err: sql.ErrNoRows}); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("scanRole ErrNoRows: %v", err)
	}
	if _, err := scanRole(stubRoleScanner{vals: []any{"t1", "tenant", "t1", "r1", "R", "", struct{}{}, int64(1), "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"}}); err == nil {
		t.Fatalf("scanRole bad bool expected error")
	}
	if _, err := scanRole(stubRoleScanner{vals: []any{"t1", "tenant", "t1", "r1", "R", "", int64(0), int64(1), "bad-ts", "2026-01-01T00:00:00Z"}}); err == nil {
		t.Fatalf("scanRole bad created_at expected error")
	}
	if _, err := scanRole(stubRoleScanner{vals: []any{"t1", "tenant", "t1", "r1", "R", "", int64(0), int64(1), "2026-01-01T00:00:00Z", "bad-ts"}}); err == nil {
		t.Fatalf("scanRole bad updated_at expected error")
	}

	db := openPolicySQLite(t, true)
	store, err := NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	fixed := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	store.Clock = clock.NewFake(fixed)
	if !store.now().Equal(fixed) {
		t.Fatalf("custom clock mismatch")
	}

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	u1 := scope.PrincipalRef{Kind: "user", ID: "u1"}
	validGrant := policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: "u1", Permission: "p.a", Decision: policy.Allow}
	validRole := policy.Role{Scope: t1, ID: "r1", Name: "Role1"}
	validAssign := policy.RoleAssignment{Scope: t1, Principal: u1, RoleID: "r1"}

	var nilStore *Store
	for name, fn := range map[string]func() error{
		"nilStore.SetGrant":         func() error { return nilStore.SetGrant(ctx, validGrant) },
		"nilCtx.SetGrant":           func() error { return store.SetGrant(nil, validGrant) },
		"badGrant.SetGrant":         func() error { return store.SetGrant(ctx, policy.Grant{}) },
		"nilStore.ListGrants":       func() error { _, err := nilStore.ListGrants(ctx, t1, "", ""); return err },
		"badProv.ListGrants":        func() error { _, err := store.ListGrants(ctx, t1, policy.ProviderKind("bad"), ""); return err },
		"nilStore.SnapshotRules":    func() error { _, err := nilStore.SnapshotRules(ctx, t1, u1, nil, "p"); return err },
		"nilStore.CreateRole":       func() error { _, err := nilStore.CreateRole(ctx, validRole); return err },
		"nilStore.UpdateRole":       func() error { _, err := nilStore.UpdateRole(ctx, validRole, 1); return err },
		"badVer.UpdateRole":         func() error { _, err := store.UpdateRole(ctx, validRole, 0); return err },
		"nilStore.DeleteRole":       func() error { return nilStore.DeleteRole(ctx, t1, "r1") },
		"nilStore.GetRole":          func() error { _, err := nilStore.GetRole(ctx, t1, "r1"); return err },
		"nilStore.ListRoles":        func() error { _, err := nilStore.ListRoles(ctx, t1); return err },
		"nilStore.AssignRole":       func() error { return nilStore.AssignRole(ctx, validAssign) },
		"nilStore.UnassignRole":     func() error { return nilStore.UnassignRole(ctx, t1, u1, "r1") },
		"nilStore.PrincipalRoleIDs": func() error { _, err := nilStore.PrincipalRoleIDs(ctx, t1, u1); return err },
	} {
		if err := fn(); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("%s: expected ErrInvalid, got %v", name, err)
		}
	}

	for name, fn := range map[string]func() error{
		"canceled.SetGrant":         func() error { return store.SetGrant(canceled, validGrant) },
		"canceled.ListGrants":       func() error { _, err := store.ListGrants(canceled, t1, "", ""); return err },
		"canceled.SnapshotRules":    func() error { _, err := store.SnapshotRules(canceled, t1, u1, nil, "p"); return err },
		"canceled.CreateRole":       func() error { _, err := store.CreateRole(canceled, validRole); return err },
		"canceled.UpdateRole":       func() error { _, err := store.UpdateRole(canceled, validRole, 1); return err },
		"canceled.DeleteRole":       func() error { return store.DeleteRole(canceled, t1, "r1") },
		"canceled.GetRole":          func() error { _, err := store.GetRole(canceled, t1, "r1"); return err },
		"canceled.ListRoles":        func() error { _, err := store.ListRoles(canceled, t1); return err },
		"canceled.AssignRole":       func() error { return store.AssignRole(canceled, validAssign) },
		"canceled.UnassignRole":     func() error { return store.UnassignRole(canceled, t1, u1, "r1") },
		"canceled.PrincipalRoleIDs": func() error { _, err := store.PrincipalRoleIDs(canceled, t1, u1); return err },
	} {
		if err := fn(); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: expected context.Canceled, got %v", name, err)
		}
	}
}

func TestPolicyStoreSQLiteLifecycleAndErrorPaths(t *testing.T) {
	ctx := context.Background()
	db := openPolicySQLite(t, true)
	store, err := NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	u1 := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// Create static role and two custom roles.
	staticRole, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-static", Name: "Admin", IsStatic: true})
	if err != nil || !staticRole.IsStatic {
		t.Fatalf("CreateRole static: %+v err=%v", staticRole, err)
	}
	rCustom1, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-c1", Name: "Beta"})
	if err != nil {
		t.Fatalf("CreateRole r-c1: %v", err)
	}
	_, err = store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-c2", Name: "Gamma"})
	if err != nil {
		t.Fatalf("CreateRole r-c2: %v", err)
	}

	// ListRoles returns all 3 ordered by name.
	roles, err := store.ListRoles(ctx, t1)
	if err != nil || len(roles) != 3 || roles[0].Name != "Admin" || roles[1].Name != "Beta" || roles[2].Name != "Gamma" {
		t.Fatalf("ListRoles: %+v err=%v", roles, err)
	}

	// UpdateRole errors: missing, static rename, wrong version, duplicate name.
	if _, err := store.UpdateRole(ctx, policy.Role{Scope: t1, ID: "missing", Name: "X"}, 1); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("UpdateRole missing: %v", err)
	}
	if _, err := store.UpdateRole(ctx, policy.Role{Scope: t1, ID: "r-static", Name: "Renamed"}, 1); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("UpdateRole static rename: %v", err)
	}
	if _, err := store.UpdateRole(ctx, policy.Role{Scope: t1, ID: "r-c1", Name: "Beta2"}, 99); !errors.Is(err, policy.ErrConflict) {
		t.Fatalf("UpdateRole stale version: %v", err)
	}
	if _, err := store.UpdateRole(ctx, policy.Role{Scope: t1, ID: "r-c1", Name: "gamma"}, rCustom1.Version); !errors.Is(err, policy.ErrConflict) {
		t.Fatalf("UpdateRole duplicate name: %v", err)
	}

	// DeleteRole errors: missing, static.
	if err := store.DeleteRole(ctx, t1, "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("DeleteRole missing: %v", err)
	}
	if err := store.DeleteRole(ctx, t1, "r-static"); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("DeleteRole static: %v", err)
	}

	// AssignRole missing role -> ErrNotFound.
	if err := store.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: u1, RoleID: "missing"}); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("AssignRole missing: %v", err)
	}

	// SetGrant insert, update existing (UPDATE affected==1 path), raw principal ID fallback, tenant grant, ListGrants with rows.
	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: "alice", Permission: "books.read", Decision: policy.Allow}); err != nil {
		t.Fatalf("SetGrant insert user raw ID: %v", err)
	}
	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: "alice", Permission: "books.read", Decision: policy.Deny}); err != nil {
		t.Fatalf("SetGrant update existing: %v", err)
	}
	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderTenant, ProviderKey: "t1", Permission: "books.read", Decision: policy.Allow}); err != nil {
		t.Fatalf("SetGrant tenant: %v", err)
	}
	rules, err := store.SnapshotRules(ctx, t1, u1, nil, "books.read")
	if err != nil || rules.User != policy.Deny || rules.Tenant != policy.Allow {
		t.Fatalf("SnapshotRules raw user + tenant: %+v err=%v", rules, err)
	}

	allGrants, err := store.ListGrants(ctx, t1, "", "")
	if err != nil || len(allGrants) != 2 {
		t.Fatalf("ListGrants all: %+v err=%v", allGrants, err)
	}
	filteredGrants, err := store.ListGrants(ctx, t1, policy.ProviderTenant, "t1")
	if err != nil || len(filteredGrants) != 1 || filteredGrants[0].Provider != policy.ProviderTenant {
		t.Fatalf("ListGrants filtered: %+v err=%v", filteredGrants, err)
	}

	// Corrupt updated_at in migrated DB to exercise ParseTimestamp error in ListGrants.
	grantsTbl := dbport.SQLiteDialect.Table("pangolin_security", "permission_grants")
	if _, err := db.ExecContext(ctx, "UPDATE "+grantsTbl+" SET updated_at = 'bad-ts' WHERE provider = 'tenant'"); err != nil {
		t.Fatalf("corrupt updated_at: %v", err)
	}
	if _, err := store.ListGrants(ctx, t1, policy.ProviderTenant, "t1"); err == nil {
		t.Fatalf("expected ListGrants timestamp parse error")
	}

	rolesTbl := dbport.SQLiteDialect.Table("pangolin_security", "roles")
	if _, err := db.ExecContext(ctx, "UPDATE "+rolesTbl+" SET created_at = 'bad-ts' WHERE role_id = 'r-c2'"); err != nil {
		t.Fatalf("corrupt role created_at: %v", err)
	}
	if _, err := store.ListRoles(ctx, t1); err == nil {
		t.Fatalf("expected ListRoles scanRole error")
	}

	// Unconstrained SQLite table exercises ParseDecision errors on corrupted decision values
	// and DeleteRole mid-transaction failures when child tables are missing.
	corruptDB := openPolicySQLite(t, false)
	if _, err := corruptDB.ExecContext(ctx, `
		CREATE TABLE `+grantsTbl+` (
			tenant_id TEXT, scope_kind TEXT, scope_id TEXT,
			provider TEXT, provider_key TEXT, permission TEXT,
			decision TEXT, updated_at TEXT
		);
		INSERT INTO `+grantsTbl+` VALUES ('t1','tenant','t1','tenant','t1','books.read','bogus','2026-01-01T00:00:00Z');
		CREATE TABLE `+rolesTbl+` (
			tenant_id TEXT, scope_kind TEXT, scope_id TEXT,
			role_id TEXT, name TEXT, name_norm TEXT, description TEXT,
			is_static BLOB, version INTEGER, created_at TEXT, updated_at TEXT
		);
		INSERT INTO `+rolesTbl+` VALUES ('t1','tenant','t1','r-ok','R','r','',0,1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
	`); err != nil {
		t.Fatalf("setup corruptDB: %v", err)
	}
	corruptStore, _ := NewStore(corruptDB, dbport.SQLiteDialect)
	if _, err := corruptStore.ListGrants(ctx, t1, policy.ProviderTenant, "t1"); err == nil {
		t.Fatalf("expected ListGrants decision parse error")
	}
	if _, err := corruptStore.SnapshotRules(ctx, t1, u1, nil, "books.read"); err == nil {
		t.Fatalf("expected SnapshotRules decision parse error")
	}
	// DeleteRole fails on missing role_assignments table.
	if err := corruptStore.DeleteRole(ctx, t1, "r-ok"); err == nil {
		t.Fatalf("expected DeleteRole error when assignments table missing")
	}
	// Add role_assignments and drop permission_grants to hit delGrantsSQL error.
	assignTbl := dbport.SQLiteDialect.Table("pangolin_security", "role_assignments")
	if _, err := corruptDB.ExecContext(ctx, `
		CREATE TABLE `+assignTbl+` (
			tenant_id TEXT, scope_kind TEXT, scope_id TEXT,
			principal_kind TEXT, principal_id TEXT, role_id TEXT, assigned_at TEXT
		);
		DROP TABLE `+grantsTbl+`;
	`); err != nil {
		t.Fatalf("setup assignments / drop grants: %v", err)
	}
	if err := corruptStore.DeleteRole(ctx, t1, "r-ok"); err == nil {
		t.Fatalf("expected DeleteRole error when grants table missing")
	}

	// Missing table DB exercises SQL error paths across all queries/execs.
	emptyDB := openPolicySQLite(t, false)
	emptyStore, _ := NewStore(emptyDB, dbport.SQLiteDialect)
	if err := emptyStore.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: "u1", Permission: "p", Decision: policy.Allow}); err == nil {
		t.Fatalf("SetGrant missing table expected error")
	}
	if _, err := emptyStore.ListGrants(ctx, t1, "", ""); err == nil {
		t.Fatalf("ListGrants missing table expected error")
	}
	if _, err := emptyStore.SnapshotRules(ctx, t1, u1, nil, "p"); err == nil {
		t.Fatalf("SnapshotRules missing table expected error")
	}
	if _, err := emptyStore.CreateRole(ctx, policy.Role{Scope: t1, ID: "r1", Name: "R1"}); err == nil {
		t.Fatalf("CreateRole missing table expected error")
	}
	if err := emptyStore.DeleteRole(ctx, t1, "r1"); err == nil {
		t.Fatalf("DeleteRole missing table expected error")
	}
	if _, err := emptyStore.ListRoles(ctx, t1); err == nil {
		t.Fatalf("ListRoles missing table expected error")
	}
	if _, err := emptyStore.PrincipalRoleIDs(ctx, t1, u1); err == nil {
		t.Fatalf("PrincipalRoleIDs missing table expected error")
	}

	// Closed DB exercises BeginTx errors.
	_ = emptyDB.Close()
	if err := emptyStore.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: "u1", Permission: "p", Decision: policy.Allow}); err == nil {
		t.Fatalf("SetGrant closed DB expected error")
	}
	if err := emptyStore.DeleteRole(ctx, t1, "r1"); err == nil {
		t.Fatalf("DeleteRole closed DB expected error")
	}
}
