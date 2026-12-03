package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSQLiteGrantStore(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "policy.db"),
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"permissions": policydb.MigrationsFor(dialect.Engine),
	}), 4300001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "permissions", Directory: "permissions"}}); err != nil {
		t.Fatal(err)
	}

	store, err := policydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	role, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-editor", Name: "Editor", Description: "d1"})
	if err != nil || role.Version != 1 {
		t.Fatalf("CreateRole = (%+v, %v)", role, err)
	}
	if _, err := store.CreateRole(ctx, policy.Role{Scope: t1, ID: "r-dup-name", Name: "editor"}); !errors.Is(err, policy.ErrConflict) {
		t.Fatalf("case-insensitive duplicate role name = %v, want ErrConflict", err)
	}
	role, err = store.UpdateRole(ctx, policy.Role{Scope: t1, ID: "r-editor", Name: "Senior Editor", Description: "d2"}, 1)
	if err != nil || role.Version != 2 {
		t.Fatalf("UpdateRole = (%+v, %v)", role, err)
	}
	if err := store.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-editor"}); err != nil {
		t.Fatal(err)
	}
	// Idempotent duplicate assignment succeeds.
	if err := store.AssignRole(ctx, policy.RoleAssignment{Scope: t1, Principal: alice, RoleID: "r-editor"}); err != nil {
		t.Fatal(err)
	}
	roles, err := store.PrincipalRoleIDs(ctx, t1, alice)
	if err != nil || !slices.Equal(roles, []string{"r-editor"}) {
		t.Fatalf("PrincipalRoleIDs = (%v, %v)", roles, err)
	}
	if err := store.DeleteRole(ctx, t1, "r-editor"); !errors.Is(err, policy.ErrRoleInUse) {
		t.Fatalf("DeleteRole while assigned = %v, want ErrRoleInUse", err)
	}

	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderRole, ProviderKey: "r-editor", Permission: "books.write", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetGrant(ctx, policy.Grant{Scope: scope.ScopeRef{}, Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "books.read", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}
	rules, err := store.SnapshotRules(ctx, t1, alice, roles, "books.write")
	if err != nil || !policy.Allowed(rules) {
		t.Fatalf("SnapshotRules(books.write) = (%+v, %v)", rules, err)
	}
	// User explicit deny overrides role allow.
	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "books.write", Decision: policy.Deny}); err != nil {
		t.Fatal(err)
	}
	rules, err = store.SnapshotRules(ctx, t1, alice, roles, "books.write")
	if err != nil || policy.Allowed(rules) {
		t.Fatalf("SnapshotRules(user deny) = (%+v, %v), want denied", rules, err)
	}
	// Abstain deletes the grant.
	if err := store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "books.write", Decision: policy.Abstain}); err != nil {
		t.Fatal(err)
	}
	rules, err = store.SnapshotRules(ctx, t1, alice, roles, "books.write")
	if err != nil || !policy.Allowed(rules) {
		t.Fatalf("SnapshotRules after abstain = (%+v, %v), want allowed", rules, err)
	}

	// System grant applies across scopes.
	sysRules, err := store.SnapshotRules(ctx, t1, alice, roles, "books.read")
	if err != nil || !policy.Allowed(sysRules) {
		t.Fatalf("SnapshotRules(system) = (%+v, %v)", sysRules, err)
	}

	if err := store.UnassignRole(ctx, t1, alice, "r-editor"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteRole(ctx, t1, "r-editor"); err != nil {
		t.Fatalf("DeleteRole after unassign: %v", err)
	}
	grants, err := store.ListGrants(ctx, t1, policy.ProviderRole, "r-editor")
	if err != nil || len(grants) != 0 {
		t.Fatalf("role grants must be cleaned up on role deletion: %+v err=%v", grants, err)
	}
}

func TestMigrationsForReturnsAllEngines(t *testing.T) {
	for _, eng := range []dbport.Engine{dbport.EnginePostgres, dbport.EngineMySQL, dbport.EngineSQLite} {
		entries, err := fs.ReadDir(policydb.MigrationsFor(eng), ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("MigrationsFor(%s) = (%v, %v)", eng, entries, err)
		}
	}
}
