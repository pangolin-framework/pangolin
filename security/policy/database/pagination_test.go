package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSQLiteGrantStorePagination(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "polpg.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	runner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"permissions": policydb.MigrationsFor(d.Engine),
	}), 4300001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "permissions", Directory: "permissions"}}); err != nil {
		t.Fatal(err)
	}
	store, err := policydb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	for _, r := range []policy.Role{
		{Scope: t1, ID: "r1", Name: "Alpha"},
		{Scope: t1, ID: "r2", Name: "Beta"},
		{Scope: t1, ID: "r3", Name: "Gamma"},
	} {
		if _, err := store.CreateRole(ctx, r); err != nil {
			t.Fatal(err)
		}
		if err := store.AssignRole(ctx, policy.RoleAssignment{
			Scope: t1, Principal: scope.PrincipalRef{Kind: "user", ID: "u-" + r.ID}, RoleID: r.ID,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Invalid inputs fail closed.
	for _, q := range []policy.RolePageQuery{
		{Target: t1, Limit: 0},
		{Target: t1, Limit: 1, Offset: -1},
		{Target: scope.ScopeRef{}, Limit: 1},
	} {
		if _, _, err := store.ListRolesPage(ctx, q); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("invalid role query %+v: got %v", q, err)
		}
	}
	for _, q := range []policy.RoleAssignmentPageQuery{
		{Target: t1, Limit: 0},
		{Target: t1, Limit: 1, Offset: -1},
		{Target: scope.ScopeRef{}, Limit: 1},
	} {
		if _, _, err := store.ListRoleAssignmentsPage(ctx, q); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("invalid assignment query %+v: got %v", q, err)
		}
	}

	rp1, rTot, err := store.ListRolesPage(ctx, policy.RolePageQuery{Target: t1, Limit: 2})
	if err != nil || rTot != 3 || len(rp1) != 2 || rp1[0].ID != "r1" || rp1[1].ID != "r2" {
		t.Fatalf("rp1: %+v tot=%d err=%v", rp1, rTot, err)
	}
	rp2, _, err := store.ListRolesPage(ctx, policy.RolePageQuery{
		Target: t1, Limit: 2, After: &policy.RoleCursor{Name: rp1[1].Name, ID: rp1[1].ID},
	})
	if err != nil || len(rp2) != 1 || rp2[0].ID != "r3" {
		t.Fatalf("rp2: %+v err=%v", rp2, err)
	}
	rpOff, _, err := store.ListRolesPage(ctx, policy.RolePageQuery{Target: t1, Limit: 2, Offset: 1})
	if err != nil || len(rpOff) != 2 || rpOff[0].ID != "r2" {
		t.Fatalf("rpOff: %+v err=%v", rpOff, err)
	}

	ap1, aTot, err := store.ListRoleAssignmentsPage(ctx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2})
	if err != nil || aTot != 3 || len(ap1) != 2 || ap1[0].RoleID != "r1" || ap1[1].RoleID != "r2" {
		t.Fatalf("ap1: %+v tot=%d err=%v", ap1, aTot, err)
	}
	ap2, _, err := store.ListRoleAssignmentsPage(ctx, policy.RoleAssignmentPageQuery{
		Target: t1, Limit: 2,
		After: &policy.RoleAssignmentCursor{
			RoleID: ap1[1].RoleID, PrincipalKind: ap1[1].Principal.Kind, PrincipalID: ap1[1].Principal.ID, Origin: ap1[1].Origin,
		},
	})
	if err != nil || len(ap2) != 1 || ap2[0].RoleID != "r3" {
		t.Fatalf("ap2: %+v err=%v", ap2, err)
	}
	apOff, _, err := store.ListRoleAssignmentsPage(ctx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2, Offset: 2})
	if err != nil || len(apOff) != 1 || apOff[0].RoleID != "r3" {
		t.Fatalf("apOff: %+v err=%v", apOff, err)
	}
	// Invalid timestamp in role_assignments triggers ParseTimestamp error path cleanly.
	if _, err := res.Pool().ExecContext(ctx, "UPDATE "+d.Table("pangolin_security", "role_assignments")+" SET assigned_at = 'not-a-time'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ListRoleAssignmentsPage(ctx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected error for malformed assigned_at")
	}
	// Corrupt role row (updated_at) triggers scanRole error path cleanly.
	if _, err := res.Pool().ExecContext(ctx, "UPDATE "+d.Table("pangolin_security", "roles")+" SET updated_at = 'not-a-time'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ListRolesPage(ctx, policy.RolePageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected error for malformed role updated_at")
	}
	// Error paths when tables are missing or context is cancelled.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.ListRolesPage(cancelCtx, policy.RolePageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected error for cancelled ListRolesPage")
	}
	if _, _, err := store.ListRoleAssignmentsPage(cancelCtx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected error for cancelled ListRoleAssignmentsPage")
	}
	if _, err := res.Pool().ExecContext(ctx, "DROP TABLE "+d.Table("pangolin_security", "role_assignments")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ListRoleAssignmentsPage(ctx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected error for missing role_assignments table")
	}
	if _, err := res.Pool().ExecContext(ctx, "DROP TABLE "+d.Table("pangolin_security", "roles")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ListRolesPage(ctx, policy.RolePageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected error for missing roles table")
	}
	// Trigger rows.Scan error path cleanly via nullable test table.
	resScan, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "polscan.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer resScan.Pool().Close()
	_, _ = resScan.Pool().ExecContext(ctx, "CREATE TABLE pangolin_security_role_assignments (tenant_id TEXT, scope_kind TEXT, scope_id TEXT, principal_kind TEXT, principal_id TEXT, role_id TEXT, origin TEXT, assigned_at TEXT); INSERT INTO pangolin_security_role_assignments VALUES ('t1','tenant','t1','user','u1',NULL,'direct','2027-01-01T00:00:00Z');")
	scanSt, _ := policydb.NewStore(resScan.Pool(), resScan.Dialect())
	if _, _, err := scanSt.ListRoleAssignmentsPage(ctx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected scan error for NULL role_id")
	}
	_, _ = resScan.Pool().ExecContext(ctx, "CREATE TABLE pangolin_security_roles (tenant_id TEXT, scope_kind TEXT, scope_id TEXT, role_id TEXT, name TEXT, description TEXT, is_static INTEGER, version INTEGER, created_at TEXT, updated_at TEXT); INSERT INTO pangolin_security_roles VALUES ('t1','tenant','t1',NULL,'n','',0,1,'2027-01-01T00:00:00Z','2027-01-01T00:00:00Z');")
	if _, _, err := scanSt.ListRolesPage(ctx, policy.RolePageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected scan error for NULL role_id")
	}
	// Missing projection columns pass COUNT(*) and trigger exec.query error path cleanly.
	resQ, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "polqerr.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer resQ.Pool().Close()
	_, _ = resQ.Pool().ExecContext(ctx, "CREATE TABLE pangolin_security_roles (tenant_id TEXT, scope_kind TEXT, scope_id TEXT);")
	_, _ = resQ.Pool().ExecContext(ctx, "CREATE TABLE pangolin_security_role_assignments (tenant_id TEXT, scope_kind TEXT, scope_id TEXT);")
	qErrSt, _ := policydb.NewStore(resQ.Pool(), resQ.Dialect())
	if _, _, err := qErrSt.ListRolesPage(ctx, policy.RolePageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected query error for missing role columns")
	}
	if _, _, err := qErrSt.ListRoleAssignmentsPage(ctx, policy.RoleAssignmentPageQuery{Target: t1, Limit: 2}); err == nil {
		t.Fatal("expected query error for missing assignment columns")
	}
}
