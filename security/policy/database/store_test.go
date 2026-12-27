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

func TestSQLiteListGrantsForPermission(t *testing.T) {
	ctx := t.Context()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "policy-list.db"),
		MaxOpen: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := res.Pool().Close(); cerr != nil {
			t.Errorf("close sqlite: %v", cerr)
		}
	}()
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
	t2 := scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	if _, err := store.ListGrantsForPermission(ctx, t1, ""); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("empty permission should return ErrInvalid, got %v", err)
	}
	if _, err := store.ListGrantsForPermission(ctx, scope.ScopeRef{}, "books.write"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("invalid scope should return ErrInvalid, got %v", err)
	}
	if _, err := store.ListGrantsForPermission(nil, t1, "books.write"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatalf("nil ctx should return ErrInvalid, got %v", err)
	}
	if _, err := store.ListGrantsForPermission(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}, "books.none"); err != nil {
		t.Fatalf("empty grant list failed: %v", err)
	}
	for _, g := range []policy.Grant{
		{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "books.write", Decision: policy.Allow},
		{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "books.read", Decision: policy.Allow},
		{Scope: t2, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "books.write", Decision: policy.Deny},
		{Scope: scope.ScopeRef{}, Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "books.write", Decision: policy.Deny},
		{Scope: scope.ScopeRef{}, Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "books.read", Decision: policy.Allow},
	} {
		if err := store.SetGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ListGrantsForPermission(ctx, t1, "books.write")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected exactly 2 grants (t1 + system for books.write), got %+v", got)
	}
	var sawTarget, sawSystem bool
	for _, g := range got {
		if g.Permission != "books.write" {
			t.Fatalf("unexpected permission returned: %+v", g)
		}
		if g.Scope == t1 && g.Provider == policy.ProviderUser && g.Decision == policy.Allow {
			sawTarget = true
		} else if g.Scope == (scope.ScopeRef{}) && g.Provider == policy.ProviderSystem && g.Decision == policy.Deny {
			sawSystem = true
		} else {
			t.Fatalf("unexpected grant leakage: %+v", g)
		}
	}
	if !sawTarget || !sawSystem {
		t.Fatalf("missing expected grants: target=%v system=%v got=%+v", sawTarget, sawSystem, got)
	}
	// Error path coverage: canceled context & invalid stored decision value.
	cCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.ListGrantsForPermission(cCtx, t1, "books.write"); err == nil {
		t.Fatal("expected canceled context error from ListGrantsForPermission")
	}
	if _, err := res.Pool().ExecContext(ctx, `INSERT INTO pangolin_security_permission_grants (tenant_id, scope_kind, scope_id, provider, provider_key, permission, decision, updated_at) VALUES ('t1','tenant','t1','user','user:bad','books.bad','allow','not-a-ts')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ListGrantsForPermission(ctx, t1, "books.bad"); err == nil {
		t.Fatal("expected ParseTimestamp error from ListGrantsForPermission on corrupt timestamp")
	}
	if _, err := res.Pool().ExecContext(ctx, `DELETE FROM pangolin_security_permission_grants WHERE permission='books.bad'`); err != nil {
		t.Fatal(err)
	}
	// Also cover effectiveRLSMode with RLSAppOnly on a fresh Store instance.
	appOnlyStore := &policydb.Store{DB: res.Pool(), Dialect: dialect, RLSMode: dbport.RLSAppOnly}
	if _, err := appOnlyStore.ListGrantsForPermission(ctx, t1, "books.write"); err != nil {
		t.Fatalf("RLSAppOnly ListGrantsForPermission failed: %v", err)
	}
}
