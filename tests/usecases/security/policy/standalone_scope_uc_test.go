package policy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

// UC-POL-11: policy.Manager and its HTTP adapter mounted without a business
// UOW run every store read and write as the application role. On PostgreSQL
// FORCE RLS must follow the trusted binding for each standalone operation:
// the bound tenant is fully manageable, other tenants and unbound callers see
// and write nothing.
func TestUC_POL_11_StandaloneManagementFollowsBoundScope(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.PolicyMigration(env.Engine),
		)
		seed, err := policydb.NewStore(env.MigrationDB(), env.Dialect)
		if err != nil {
			t.Fatalf("policydb.NewStore(seed): %v", err)
		}
		store, err := policydb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatalf("policydb.NewStore: %v", err)
		}
		b := policy.NewDefinitionBuilder()
		_ = policy.RegisterManagementPermissions(b)
		b.Add(policy.PermissionDefinition{Code: "orders.read", Group: "orders"})
		reg, err := b.Build()
		if err != nil {
			t.Fatalf("Build registry: %v", err)
		}
		mgr, err := policy.NewManager(store, reg, nil)
		if err != nil {
			t.Fatalf("policy.NewManager: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		alpha := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		beta := scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"}
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		adminCtx := actors.AsUser(t, "t-alpha", "admin")
		betaAdminCtx := actors.AsUser(t, "t-beta", "admin-b")
		aliceCtx := actors.AsUser(t, "t-alpha", "alice")
		for _, g := range []struct {
			ref scope.ScopeRef
			id  string
		}{{alpha, "admin"}, {beta, "admin-b"}} {
			for _, perm := range []string{policy.PermissionPermissionsManage, policy.PermissionPermissionsRead} {
				if err := seed.SetGrant(context.Background(), policy.Grant{
					Scope: g.ref, Provider: policy.ProviderUser,
					ProviderKey: policy.PrincipalKey(scope.PrincipalRef{Kind: "user", ID: g.id}),
					Permission:  perm, Decision: policy.Allow,
				}); err != nil {
					t.Fatalf("seed grant %s/%s: %v", g.id, perm, err)
				}
			}
		}
		if _, err := seed.CreateRole(context.Background(), policy.Role{Scope: beta, ID: "r-beta", Name: "BetaRole"}); err != nil {
			t.Fatalf("seed beta role: %v", err)
		}

		// The adapter is mounted standalone: no UOW wraps any route.
		serve := func(ctx context.Context, method, path string, body any) *httptest.ResponseRecorder {
			t.Helper()
			h, err := policyhttp.NewHandler(policyhttp.Options{
				Manager:        mgr,
				ResolveContext: func(*http.Request) (context.Context, error) { return ctx, nil },
			})
			if err != nil {
				t.Fatalf("policyhttp.NewHandler: %v", err)
			}
			var raw []byte
			if body != nil {
				raw, _ = json.Marshal(body)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(raw)))
			return rec
		}
		expect := func(rec *httptest.ResponseRecorder, status int, what string) {
			t.Helper()
			if rec.Code != status {
				t.Fatalf("%s status=%d want=%d body=%s", what, rec.Code, status, rec.Body.String())
			}
		}
		roleIDs := func(rec *httptest.ResponseRecorder) []string {
			t.Helper()
			var out struct {
				Roles []policy.Role `json:"roles"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode roles: %v", err)
			}
			ids := make([]string, 0, len(out.Roles))
			for _, r := range out.Roles {
				ids = append(ids, r.ID)
			}
			return ids
		}
		assignments := env.Observer.Table("pangolin_security", "role_assignments")
		roles := env.Observer.Table("pangolin_security", "roles")

		t.Run("happy-standalone-http-management-reads-and-writes-bound-tenant", func(t *testing.T) {
			expect(serve(adminCtx, http.MethodPost, "/roles", map[string]string{"id": "r1", "name": "OrderReader"}), http.StatusCreated, "POST /roles")
			expect(serve(adminCtx, http.MethodPut, "/roles/r1", map[string]any{"name": "OrderViewer", "description": "reads orders", "expected_version": 1}), http.StatusOK, "PUT /roles/r1")
			expect(serve(adminCtx, http.MethodPost, "/roles/r1/assignments", map[string]any{"principal": map[string]string{"kind": "user", "id": "alice"}}), http.StatusOK, "POST assignment")
			expect(serve(adminCtx, http.MethodPut, "/permissions/grants", map[string]any{"provider": "role", "provider_key": "r1", "permission": "orders.read", "decision": "allow"}), http.StatusOK, "PUT grant")

			listed := serve(adminCtx, http.MethodGet, "/roles", nil)
			expect(listed, http.StatusOK, "GET /roles")
			if ids := roleIDs(listed); !slices.Equal(ids, []string{"r1"}) {
				t.Fatalf("GET /roles = %v, want exactly the bound tenant's [r1]", ids)
			}
			grants := serve(adminCtx, http.MethodGet, "/permissions/grants?provider=role&provider_key=r1", nil)
			expect(grants, http.StatusOK, "GET grants")
			var granted struct {
				Grants []policy.Grant `json:"grants"`
			}
			if err := json.Unmarshal(grants.Body.Bytes(), &granted); err != nil || len(granted.Grants) != 1 || granted.Grants[0].Permission != "orders.read" || granted.Grants[0].Scope != alpha {
				t.Fatalf("GET grants = %+v (%v)", granted.Grants, err)
			}

			// Every standalone read of the Manager port sees the bound tenant.
			if r, err := mgr.GetRoleByName(adminCtx, "orderviewer"); err != nil || r.ID != "r1" || r.Version != 2 {
				t.Fatalf("GetRoleByName = %+v, %v", r, err)
			}
			if holders, err := mgr.RoleHolders(adminCtx, "r1"); err != nil || !slices.Equal(holders, []scope.PrincipalRef{alice}) {
				t.Fatalf("RoleHolders = %v, %v", holders, err)
			}
			if counts, err := mgr.RoleHolderCounts(adminCtx); err != nil || counts["r1"] != 1 {
				t.Fatalf("RoleHolderCounts = %v, %v", counts, err)
			}
			if list, err := mgr.ListRoleAssignments(adminCtx); err != nil || len(list) != 1 || list[0].Principal != alice {
				t.Fatalf("ListRoleAssignments = %+v, %v", list, err)
			}
			if err := mgr.Authorizer().Authorize(aliceCtx, "orders.read"); err != nil {
				t.Fatalf("role grant not effective at entry authorization: %v", err)
			}

			expect(serve(adminCtx, http.MethodDelete, "/roles/r1/assignments", map[string]any{"principal": map[string]string{"kind": "user", "id": "alice"}}), http.StatusOK, "DELETE assignment")
			if err := mgr.Authorizer().Authorize(aliceCtx, "orders.read"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("Authorize after unassign = %v, want ErrDenied", err)
			}
			if cnt := env.Observer.Count(t, assignments, "tenant_id='t-alpha' AND role_id='r1'"); cnt != 0 {
				t.Fatalf("standalone unassign left %d rows", cnt)
			}
			expect(serve(adminCtx, http.MethodDelete, "/roles/r1", nil), http.StatusOK, "DELETE /roles/r1")
			if cnt := env.Observer.Count(t, roles, "tenant_id='t-alpha' AND role_id='r1'"); cnt != 0 {
				t.Fatalf("standalone delete left %d role rows", cnt)
			}
		})

		t.Run("negative-other-tenant-and-unbound-callers-see-and-write-nothing", func(t *testing.T) {
			expect(serve(adminCtx, http.MethodPost, "/roles", map[string]string{"id": "r-alpha", "name": "AlphaOnly"}), http.StatusCreated, "POST /roles")
			betaList := serve(betaAdminCtx, http.MethodGet, "/roles", nil)
			expect(betaList, http.StatusOK, "beta GET /roles")
			if ids := roleIDs(betaList); !slices.Equal(ids, []string{"r-beta"}) {
				t.Fatalf("beta GET /roles = %v, want [r-beta]", ids)
			}
			expect(serve(betaAdminCtx, http.MethodPut, "/roles/r-alpha", map[string]any{"name": "Stolen", "expected_version": 1}), http.StatusNotFound, "beta PUT alpha role")

			if env.Engine != ucharness.Postgres {
				return
			}
			// FORCE RLS follows the binding, never the target argument.
			if list, err := store.ListRoles(adminCtx, beta); err != nil || len(list) != 0 {
				t.Fatalf("alpha binding listed beta roles: %+v %v", list, err)
			}
			if _, err := store.CreateRole(adminCtx, policy.Role{Scope: beta, ID: "r-forged", Name: "Forged"}); err == nil {
				t.Fatal("alpha binding created a role inside t-beta")
			}
			if err := store.AssignRole(adminCtx, policy.RoleAssignment{Scope: beta, Principal: alice, RoleID: "r-beta"}); !errors.Is(err, policy.ErrNotFound) {
				t.Fatalf("alpha binding assigned a t-beta role: %v", err)
			}
			// Without a binding the application role sees and writes nothing.
			if list, err := store.ListRoles(context.Background(), alpha); err != nil || len(list) != 0 {
				t.Fatalf("unbound read saw tenant roles: %+v %v", list, err)
			}
			if _, err := store.CreateRole(context.Background(), policy.Role{Scope: alpha, ID: "r-unbound", Name: "Unbound"}); err == nil {
				t.Fatal("unbound application-role write succeeded")
			}
			if cnt := env.Observer.Count(t, roles, "role_id IN ('r-forged','r-unbound')"); cnt != 0 {
				t.Fatalf("forged or unbound roles persisted: %d", cnt)
			}
			if cnt := env.Observer.Count(t, assignments, "tenant_id='t-beta'"); cnt != 0 {
				t.Fatalf("cross-tenant assignment persisted: %d", cnt)
			}
		})

		t.Run("boundary-uow-participation-and-failed-standalone-write-leaves-no-change", func(t *testing.T) {
			if _, err := seed.CreateRole(context.Background(), policy.Role{Scope: alpha, ID: "r-keep", Name: "Keep"}); err != nil {
				t.Fatal(err)
			}
			if _, err := mgr.UpdateRole(adminCtx, "r-keep", "Renamed", "", 7); !errors.Is(err, policy.ErrConflict) {
				t.Fatalf("stale UpdateRole = %v, want ErrConflict", err)
			}
			if err := mgr.AssignRole(adminCtx, alice, "missing-role"); !errors.Is(err, policy.ErrNotFound) {
				t.Fatalf("AssignRole missing role = %v, want ErrNotFound", err)
			}
			if name, ok := env.Observer.StringVal(t, "SELECT name FROM "+roles+" WHERE tenant_id='t-alpha' AND role_id='r-keep'"); !ok || name != "Keep" {
				t.Fatalf("failed standalone update changed role: %q %v", name, ok)
			}
			if cnt := env.Observer.Count(t, assignments, "role_id='missing-role'"); cnt != 0 {
				t.Fatalf("failed standalone assign persisted %d rows", cnt)
			}
			// Inside a business UOW the store joins the UOW executor instead.
			work := env.NewUOW()
			listed, err := ucharness.InQuery(work, adminCtx, func(c context.Context) ([]policy.Role, error) { return mgr.ListRoles(c) })
			if err != nil || !slices.ContainsFunc(listed, func(r policy.Role) bool { return r.ID == "r-keep" }) {
				t.Fatalf("ListRoles in Query UOW = %+v, %v", listed, err)
			}
			if _, err := ucharness.InQuery(work, adminCtx, func(c context.Context) (struct{}, error) {
				return struct{}{}, mgr.DeleteRole(c, "r-keep")
			}); !errors.Is(err, uow.ErrReadOnly) {
				t.Fatalf("DeleteRole in Query UOW = %v, want ErrReadOnly", err)
			}
			if cnt := env.Observer.Count(t, roles, "tenant_id='t-alpha' AND role_id='r-keep'"); cnt != 1 {
				t.Fatalf("read-only UOW deleted role: %d", cnt)
			}
		})
	})
}
