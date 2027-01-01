package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSQLiteRoleTemplateStoreAndOverridePrecedence(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{
		Path:    filepath.Join(t.TempDir(), "policy_tpl.db"),
		MaxOpen: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()

	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"permissions": policydb.MigrationsFor(dialect.Engine),
	}), 4980001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	mods := []migration.ModuleMigrations{{Module: "permissions", Directory: "permissions"}}
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatal(err)
	}
	// Idempotent re-apply.
	if err := runner.Apply(ctx, mods); err != nil {
		t.Fatalf("second migration apply failed: %v", err)
	}

	store, err := policydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	store.Clock = clock.NewSentinelFake()

	// Create system and tenant templates.
	sysTpl, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Writer", IsStatic: true,
	})
	if err != nil || sysTpl.Version != 1 || !sysTpl.IsStatic {
		t.Fatalf("CreateRoleTemplate(system) = (%+v, %v)", sysTpl, err)
	}
	if _, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "", TargetScopeKind: "git.repo", ID: "dup", Name: "writer",
	}); !errors.Is(err, policy.ErrConflict) {
		t.Fatalf("duplicate name error = %v, want ErrConflict", err)
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
		TenantID: "", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.build.trigger", Decision: policy.Allow,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
		TenantID: "", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.deploy.prod", Decision: policy.Allow,
	}); err != nil {
		t.Fatal(err)
	}

	tenTpl, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "t1", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Writer", Description: "tenant override",
	})
	if err != nil || tenTpl.Version != 1 {
		t.Fatalf("CreateRoleTemplate(tenant) = (%+v, %v)", tenTpl, err)
	}
	tenTpl, err = store.UpdateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "t1", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Repo Writer", Description: "updated",
	}, 1)
	if err != nil || tenTpl.Version != 2 {
		t.Fatalf("UpdateRoleTemplate = (%+v, %v)", tenTpl, err)
	}
	if _, err := store.UpdateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "t1", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Stale",
	}, 1); !errors.Is(err, policy.ErrConflict) {
		t.Fatalf("stale UpdateRoleTemplate = %v, want ErrConflict", err)
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
		TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.deploy.prod", Decision: policy.Deny,
	}); err != nil {
		t.Fatal(err)
	}

	// Verify SnapshotTemplateRules merges tenant override > system default.
	gotBuild, err := store.SnapshotTemplateRules(ctx, "t1", "git.repo", []string{"git.writer"}, "ci.build.trigger")
	if err != nil || gotBuild["git.writer"] != policy.Allow {
		t.Fatalf("gotBuild = (%v, %v), want Allow", gotBuild, err)
	}
	gotDeploy, err := store.SnapshotTemplateRules(ctx, "t1", "git.repo", []string{"git.writer"}, "ci.deploy.prod")
	if err != nil || gotDeploy["git.writer"] != policy.Deny {
		t.Fatalf("gotDeploy = (%v, %v), want Deny", gotDeploy, err)
	}

	// Verify GrantAuthorizer integration with instance override.
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "repo-42"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	authz := &policy.GrantAuthorizer{
		Store: store,
		RoleResolvers: []policy.RoleResolver{
			policy.RoleResolverFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
				return []string{"git.writer"}, nil
			}),
		},
	}
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected denied via tenant template, got %v", err)
	}
	if err := store.SetGrant(ctx, policy.Grant{
		Scope: repo, Provider: policy.ProviderRole, ProviderKey: "git.writer", Permission: "ci.deploy.prod", Decision: policy.Allow,
	}); err != nil {
		t.Fatal(err)
	}
	if err := authz.AuthorizePrincipal(ctx, repo, alice, "ci.deploy.prod"); err != nil {
		t.Fatalf("instance role grant should override tenant template: %v", err)
	}

	// ListRoleTemplates & static role delete/rename guards + Abstain delete.
	list, err := store.ListRoleTemplates(ctx, "", "git.repo")
	if err != nil || len(list) != 1 {
		t.Fatalf("ListRoleTemplates(system) = (%+v, %v)", list, err)
	}
	if err := store.DeleteRoleTemplate(ctx, "", "git.repo", "git.writer"); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("delete static template = %v, want ErrStaticRole", err)
	}
	if _, err := store.UpdateRoleTemplate(ctx, policy.RoleTemplate{
		TenantID: "", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Renamed",
	}, 1); !errors.Is(err, policy.ErrStaticRole) {
		t.Fatalf("rename static template = %v, want ErrStaticRole", err)
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{
		TenantID: "", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.deploy.prod", Decision: policy.Abstain,
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.ListTemplateGrants(ctx, "", "git.repo", "git.writer"); err != nil || len(got) != 1 {
		t.Fatalf("ListTemplateGrants after abstain = (%+v, %v)", got, err)
	}
	// Deleting tenant template removes tenant grants and falls back to system default.
	if err := store.DeleteRoleTemplate(ctx, "t1", "git.repo", "git.writer"); err != nil {
		t.Fatal(err)
	}
	if grants, err := store.ListTemplateGrants(ctx, "t1", "git.repo", "git.writer"); err != nil || len(grants) != 0 {
		t.Fatalf("expected tenant grants deleted, got (%v, %v)", grants, err)
	}
	gotDeploy, err = store.SnapshotTemplateRules(ctx, "t1", "git.repo", []string{"git.writer"}, "ci.deploy.prod")
	if err != nil || gotDeploy["git.writer"] != policy.Abstain {
		t.Fatalf("expected Abstain after system grant deleted, got (%v, %v)", gotDeploy, err)
	}
}

func TestRoleTemplateMigration4980001PostgresRLSFilterCompatible(t *testing.T) {
	pgFS := policydb.MigrationsFor(dbport.EnginePostgres)
	raw, err := fs.ReadFile(pgFS, "4980001_policy_role_templates.sql")
	if err != nil {
		t.Fatal(err)
	}
	filteredSQL, rlsStmts, rlsTables, err := migration.ExtractPostgresRLS(raw)
	if err != nil {
		t.Fatalf("ExtractPostgresRLS failed: %v", err)
	}
	if len(filteredSQL) == 0 || len(rlsStmts) == 0 || len(rlsTables) != 2 {
		t.Fatalf("expected filteredSQL, rlsStmts, and 2 rlsTables, got sql=%d stmts=%d tables=%v", len(filteredSQL), len(rlsStmts), rlsTables)
	}
}

func TestSQLiteRoleTemplateStoreErrorAndEdgeBranches(t *testing.T) {
	ctx := context.Background()
	var nilStore *policydb.Store
	if _, err := nilStore.CreateRoleTemplate(ctx, policy.RoleTemplate{}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil store create must fail")
	}
	if _, err := nilStore.UpdateRoleTemplate(ctx, policy.RoleTemplate{}, 1); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil store update must fail")
	}
	if err := nilStore.DeleteRoleTemplate(ctx, "t1", "git.repo", "r1"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil store delete must fail")
	}
	if _, err := nilStore.GetRoleTemplate(ctx, "t1", "git.repo", "r1"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil store get must fail")
	}
	if _, err := nilStore.ListRoleTemplates(ctx, "t1", "git.repo"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil store list must fail")
	}
	if err := nilStore.SetTemplateGrant(ctx, policy.RoleTemplateGrant{}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil store set grant must fail")
	}
	if _, err := nilStore.ListTemplateGrants(ctx, "t1", "git.repo", ""); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil store list grants must fail")
	}
	if _, err := nilStore.SnapshotTemplateRules(ctx, "t1", "git.repo", []string{"r1"}, "p"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("nil store snapshot must fail")
	}

	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tpl_edge.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mrun, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"permissions": policydb.MigrationsFor(d.Engine)}), 4980001, 5000000)
	if err := mrun.Apply(ctx, []migration.ModuleMigrations{{Module: "permissions", Directory: "permissions"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := policydb.NewStore(res.Pool(), d)
	store.Clock = clock.NewSentinelFake()

	if _, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "*", TargetScopeKind: "git.repo", ID: "x", Name: "X"}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("invalid tenant")
	}
	if _, err := store.UpdateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "missing", Name: "M"}, 1); !errors.Is(err, policy.ErrNotFound) {
		t.Fatal("update missing")
	}
	if err := store.DeleteRoleTemplate(ctx, "t1", "git.repo", "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatal("delete missing")
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "missing", Permission: "ci.read", Decision: policy.Allow}); !errors.Is(err, policy.ErrNotFound) {
		t.Fatal("grant missing template")
	}
	_, _ = store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "a", Name: "Alpha"})
	_, _ = store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "b", Name: "Beta"})
	if _, err := store.UpdateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "b", Name: "alpha"}, 1); !errors.Is(err, policy.ErrConflict) {
		t.Fatal("duplicate name conflict on update")
	}
	// Upsert overwrite existing grant & ListTemplateGrants with empty roleID.
	_ = store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "a", Permission: "ci.read", Decision: policy.Allow})
	_ = store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "a", Permission: "ci.read", Decision: policy.Deny})
	if gs, err := store.ListTemplateGrants(ctx, "t1", "git.repo", ""); err != nil || len(gs) != 1 || gs[0].Decision != policy.Deny {
		t.Fatalf("ListTemplateGrants upsert = (%+v, %v)", gs, err)
	}
	// System-only SnapshotTemplateRules and empty roleIDs.
	_, _ = store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "", TargetScopeKind: "git.repo", ID: "sysa", Name: "SysAlpha"})
	_ = store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "", TargetScopeKind: "git.repo", RoleID: "sysa", Permission: "ci.read", Decision: policy.Allow})
	if resMap, err := store.SnapshotTemplateRules(ctx, "", "git.repo", []string{"sysa"}, "ci.read"); err != nil || resMap["sysa"] != policy.Allow {
		t.Fatalf("system snapshot = (%v, %v)", resMap, err)
	}
	if resMap, err := store.SnapshotTemplateRules(ctx, "t1", "git.repo", nil, "ci.read"); err != nil || resMap != nil {
		t.Fatalf("empty roleIDs snapshot = (%v, %v)", resMap, err)
	}
	if tpl, err := store.GetRoleTemplate(ctx, "t1", "git.repo", "a"); err != nil || tpl.Name != "Alpha" {
		t.Fatalf("GetRoleTemplate(a) = (%+v, %v)", tpl, err)
	}
	if _, err := store.GetRoleTemplate(ctx, "t1", "git.repo", "missing"); !errors.Is(err, policy.ErrNotFound) {
		t.Fatalf("GetRoleTemplate(missing) = %v, want ErrNotFound", err)
	}
	if _, err := store.ListRoleTemplates(ctx, "*", "git.repo"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("invalid tenant list templates")
	}
	if _, err := store.ListTemplateGrants(ctx, "*", "git.repo", ""); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("invalid tenant list template grants")
	}
	if _, err := store.SnapshotTemplateRules(ctx, "*", "git.repo", []string{"a"}, "ci.read"); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("invalid tenant snapshot rules")
	}
	if _, err := store.UpdateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "a", Name: "Alpha"}, 0); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("zero expectedVersion update")
	}
	if _, err := store.UpdateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "*", ID: "a", Name: "Alpha"}, 1); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("wildcard scope update")
	}
	if err := store.DeleteRoleTemplate(ctx, "t1", "git.repo", " "); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("blank role delete")
	}
	if _, err := store.GetRoleTemplate(ctx, "t1", "git.repo", " "); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("blank role get")
	}
	if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "a", Permission: "ci.read", Decision: policy.Decision(99)}); !errors.Is(err, policy.ErrInvalid) {
		t.Fatal("invalid decision grant")
	}
	// SnapshotTemplateRules skips role IDs not present in DB.
	if resMap, err := store.SnapshotTemplateRules(ctx, "t1", "git.repo", []string{"nonexistent"}, "ci.read"); err != nil || len(resMap) != 0 {
		t.Fatalf("expected empty snapshot map for unknown role, got (%v, %v)", resMap, err)
	}
}
