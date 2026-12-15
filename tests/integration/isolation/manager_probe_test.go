//go:build integration

package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pangolin-framework/pangolin/modules/organization"
	oc "github.com/pangolin-framework/pangolin/modules/organization/contracts"
	db "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	pd "github.com/pangolin-framework/pangolin/security/policy/database"
	ph "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func TestManagerScopeContract(t *testing.T) {
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	g := governanceFixture(t)
	a, b := g.newOrg(t, nil), g.newOrg(t, nil)
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	tc, _ := tenantContext(t, g.admin, g.app, g.tenant, bob)
	g.add(t, a, bob, "member", 1)
	g.add(t, b, bob, "member", 1)
	admin := stdlib.OpenDBFromPool(g.admin)
	defer admin.Close()
	app := stdlib.OpenDBFromPool(g.app)
	defer app.Close()
	src := migration.JoinFS(map[string]fs.FS{"policy": pd.MigrationsFor(db.EnginePostgres)})
	engine, e := migration.NewPostgres(admin, src, 4920006, 4920006, migration.WithTableNames("pangolin.probe_versions", "pangolin.probe_checksums"))
	must(e)
	must(engine.Apply(context.Background(), []migration.ModuleMigrations{{Module: "policy", Directory: "policy"}}))
	store, e := pd.NewStore(app, db.PostgresDialect)
	must(e)

	code := policy.PermissionPermissionsRead
	defs, e := policy.NewRegistry(policy.DefinitionProviderFunc(policy.RegisterManagementPermissions))
	must(e)
	must(defs.ValidateForScope(code, oc.OrganizationKind))
	ga := &policy.GrantAuthorizer{Store: store, Registry: defs}
	opts := g.options
	opts.Permissions = organization.PermissionFunc(func(ctx context.Context, s organization.Snapshot, action string) error {
		c, ok := scope.Current(ctx)
		if !ok || c.Ref != s.Ref || c.Principal != s.Principal {
			return scope.ErrDenied
		}
		return ga.Authorize(ctx, action)
	})
	os, e := organization.NewStore(opts)
	must(e)
	prov, e := organization.NewProvider(os)
	must(e)
	reg, e := scope.NewRegistry(tenancy.Identity, tenancy.Provider{Authority: opts.Tenants, Permission: func(c context.Context, _ scope.ScopeBinding, k string) error { return ga.Authorize(c, k) }}, prov)
	must(e)
	tx := manager(t, &postgres.Resource{Pool: g.app})
	bind := func(ref scope.ScopeRef) context.Context {
		t.Helper()
		c, err := reg.Bind(tc, ref)
		must(err)
		return c
	}
	user := func(ref scope.ScopeRef, d policy.Decision) {
		t.Helper()
		must(store.SetGrant(bind(ref), policy.Grant{Scope: ref, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(bob), Permission: code, Decision: d}))
	}

	mgr, e := policy.NewManager(store, defs, reg)
	must(e)
	if mgr.Authorizer() != reg {
		t.Fatal("configured registry not installed")
	}
	handler, e := ph.NewHandler(ph.Options{Manager: mgr})
	must(e)
	examine := func(name string, ref scope.ScopeRef, wantGrant, wantAllowed bool) {
		t.Helper()
		c := bind(ref)
		probe := func(w context.Context, mode string) error {
			gl, err := ga.EffectivePermissions(w)
			if err != nil {
				return err
			}
			direct := ga.Authorize(w, code)
			ml, err := mgr.EffectivePermissions(w)
			if err != nil {
				return err
			}
			verdict := policy.Require(w, mgr.Authorizer(), code, nil)
			_, _, operation := mgr.ListDefinitions(w)
			for _, result := range []error{direct, verdict, operation} {
				if result != nil && !errors.Is(result, scope.ErrDenied) {
					return result
				}
			}
			get := func(path string) (int, bool) {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequestWithContext(w, "GET", path, nil))
				if path == "/permissions/effective" {
					if rec.Code != 200 {
						t.Fatalf("unexpected list status %d", rec.Code)
					}
					var result struct {
						Permissions []string `json:"permissions"`
					}
					must(json.Unmarshal(rec.Body.Bytes(), &result))
					return rec.Code, slices.Contains(result.Permissions, code)
				}
				return rec.Code, false
			}
			_, listed := get("/permissions/effective")
			status, _ := get("/permissions/definitions")
			wantStatus := 403
			if wantAllowed {
				wantStatus = 200
			}
			if slices.Contains(gl, code) != wantGrant || (direct == nil) != wantGrant ||
				slices.Contains(ml, code) != wantAllowed || listed != wantAllowed ||
				(verdict == nil) != wantAllowed || (operation == nil) != wantAllowed || status != wantStatus {
				t.Errorf("%s %s: grants=%v direct=%v manager=%v require=%v operation=%v HTTP listed=%v status=%d, want grant=%t allowed=%t status=%d",
					name, mode, gl, direct, ml, verdict, operation, listed, status, wantGrant, wantAllowed, wantStatus)
			}
			return nil
		}
		must(probe(c, "standalone"))
		must(tx.Within(c, uow.Options{}, func(w context.Context) error { return probe(w, "UOW") }))
	}
	examine("no grant", a.Ref, false, false)
	user(a.Ref, policy.Allow)
	user(b.Ref, policy.Allow)
	examine("A allow", a.Ref, true, true)
	user(a.Ref, policy.Deny)
	examine("A grant deny", a.Ref, false, false)
	user(a.Ref, policy.Allow)
	examine("A restored", a.Ref, true, true)
	for _, action := range []string{code, "*"} {
		_, e = g.admin.Exec(context.Background(), "INSERT INTO pangolin_organization.restrictions VALUES($1,'tenant',$1,$2)", g.tenant, action)
		must(e)
		examine("A restricted "+action, a.Ref, true, false)
		examine("B restricted "+action, b.Ref, true, false)
		_, e = g.admin.Exec(context.Background(), "DELETE FROM pangolin_organization.restrictions WHERE tenant_id=$1 AND scope_kind='tenant' AND scope_id=$1 AND action=$2", g.tenant, action)
		must(e)
		examine("A restriction removed "+action, a.Ref, true, true)
	}
	user(a.Ref, policy.Abstain)
	examine("A revoked", a.Ref, false, false)
	examine("B still allowed", b.Ref, true, true)
}
