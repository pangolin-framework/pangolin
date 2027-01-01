package database_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestSQLiteTemplateTenantIsolation(t *testing.T) {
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

	tctx, err := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}).Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	ts := store
	for _, id := range []string{"t2", ""} {
		tpl := policy.RoleTemplate{TenantID: id, TargetScopeKind: "git.repo", ID: "git.writer", Name: "Writer"}
		_, create := ts.CreateRoleTemplate(tctx, tpl)
		_, update := ts.UpdateRoleTemplate(tctx, tpl, 1)
		remove := ts.DeleteRoleTemplate(tctx, id, tpl.TargetScopeKind, tpl.ID)
		grant := ts.SetTemplateGrant(tctx, policy.RoleTemplateGrant{TenantID: id, TargetScopeKind: tpl.TargetScopeKind, RoleID: tpl.ID, Permission: "ci.build.trigger", Decision: policy.Allow})
		for op, e := range map[string]error{"create": create, "update": update, "delete": remove, "grant": grant} {
			if !errors.Is(e, scope.ErrDenied) {
				t.Errorf("%s tenant %q: %v", op, id, e)
			}
		}
	}
	if _, err := ts.ListRoleTemplates(tctx, "", "git.repo"); err != nil {
		t.Fatalf("system read: %v", err)
	}
	if _, err := ts.ListRoleTemplates(tctx, "t2", "git.repo"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("list: %v", err)
	}
	if _, err := ts.ListTemplateGrants(tctx, "t2", "git.repo", "git.writer"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("grants: %v", err)
	}
	if _, err := ts.SnapshotTemplateRules(tctx, "t2", "git.repo", []string{"git.writer"}, "ci.build.trigger"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("snapshot: %v", err)
	}
	_, err = store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t2", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Writer"})
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := store.GetRoleTemplate(tctx, "t2", "git.repo", "git.writer")
	if !errors.Is(err, scope.ErrDenied) {
		t.Error("read t2 as t1", tpl.Name)
	}
	err = store.SetTemplateGrant(tctx, policy.RoleTemplateGrant{TenantID: "t2", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.build.trigger", Decision: policy.Allow})
	if !errors.Is(err, scope.ErrDenied) {
		t.Error("wrote t2 as t1")
	}
	got, err := store.ListTemplateGrants(ctx, "t2", "git.repo", "git.writer")
	if err != nil || len(got) != 0 {
		t.Fatalf("foreign mutation %+v err=%v", got, err)
	}
}
