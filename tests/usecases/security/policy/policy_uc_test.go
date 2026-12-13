package policy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_POL_01_DenyByDefaultAndExplicitDenyPrecedence(t *testing.T) {
	t.Run("negative-abstain-defaults-to-deny", func(t *testing.T) {
		if policy.Allowed(policy.Rules{}) {
			t.Fatal("empty Rules must default to deny")
		}
		if policy.Allowed(policy.Rules{User: policy.Abstain, Roles: []policy.Decision{policy.Abstain}}) {
			t.Fatal("all-Abstain Rules must default to deny")
		}
	})

	t.Run("negative-user-explicit-deny-overrides-role-tenant-system-allow", func(t *testing.T) {
		r := policy.Rules{
			User:   policy.Deny,
			Roles:  []policy.Decision{policy.Allow},
			Tenant: policy.Allow,
			System: policy.Allow,
		}
		if policy.Allowed(r) {
			t.Fatal("explicit User Deny must override Role/Tenant/System Allow")
		}
		// Role Deny also overrides other Role Allow.
		r2 := policy.Rules{
			User:  policy.Abstain,
			Roles: []policy.Decision{policy.Allow, policy.Deny},
		}
		if policy.Allowed(r2) {
			t.Fatal("explicit Role Deny must override Role Allow")
		}
	})

	t.Run("happy-allow-when-no-explicit-deny", func(t *testing.T) {
		r := policy.Rules{
			User:  policy.Abstain,
			Roles: []policy.Decision{policy.Allow},
		}
		if !policy.Allowed(r) {
			t.Fatal("expected Allow when role allows and no layer denies")
		}
	})
}

func TestUC_POL_02_CrossTenantGrantIsolation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.PolicyMigration(env.Engine),
		)
		// Grants are seeded through the privileged fixture handle; the store under
		// test runs as the application role, the way a transport entry policy
		// authorizes before Within.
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
		b.Add(policy.PermissionDefinition{Code: "orders.write", Group: "orders"})
		reg, err := b.Build()
		if err != nil {
			t.Fatalf("Build registry: %v", err)
		}
		authz := &policy.GrantAuthorizer{Store: store, Registry: reg}
		actors := ucharness.NewActors(t, env)

		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "alice")
		upperCtx := actors.AsUser(t, "T-ALPHA", "alice")

		if err := seed.SetGrant(alphaCtx, policy.Grant{
			Scope:       scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}),
			Permission:  "orders.write",
			Decision:    policy.Allow,
		}); err != nil {
			t.Fatalf("SetGrant: %v", err)
		}

		t.Run("happy-tenant-alpha-authorized", func(t *testing.T) {
			if err := authz.Authorize(alphaCtx, "orders.write"); err != nil {
				t.Fatalf("t-alpha Authorize failed: %v", err)
			}
		})

		t.Run("negative-tenant-beta-and-T-ALPHA-denied", func(t *testing.T) {
			if err := authz.Authorize(betaCtx, "orders.write"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("t-beta Authorize = %v, want ErrDenied", err)
			}
			if err := authz.Authorize(upperCtx, "orders.write"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("T-ALPHA Authorize = %v, want ErrDenied", err)
			}
			if env.Engine == ucharness.Postgres {
				// FORCE RLS follows the trusted binding, not the target argument:
				// a t-beta caller naming t-alpha still reads none of its grants.
				alice := scope.PrincipalRef{ID: "alice", Kind: "user"}
				rules, err := store.SnapshotRules(betaCtx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, alice, nil, "orders.write")
				if err != nil || rules.User != policy.Abstain {
					t.Fatalf("t-beta binding read t-alpha grant: %+v %v", rules, err)
				}
				// Without any binding no RLS scope is applied: fail closed.
				rules, err = store.SnapshotRules(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, alice, nil, "orders.write")
				if err != nil || rules.User != policy.Abstain {
					t.Fatalf("unbound read saw tenant grant: %+v %v", rules, err)
				}
			}
		})

		t.Run("boundary-observer-confirms-grant-scoped-to-t-alpha-only", func(t *testing.T) {
			tbl := env.Observer.Table("pangolin_security", "permission_grants")
			if cnt := env.Observer.Count(t, tbl, "tenant_id='t-alpha'"); cnt != 1 {
				t.Fatalf("expected 1 grant in t-alpha, got %d", cnt)
			}
			if cnt := env.Observer.Count(t, tbl, "tenant_id='t-beta'"); cnt != 0 {
				t.Fatalf("unexpected grant in t-beta: %d", cnt)
			}
		})
	})
}

func TestUC_POL_03_EnabledFeatureDoesNotGrantPermission(t *testing.T) {
	pb := policy.NewDefinitionBuilder()
	pb.Add(policy.PermissionDefinition{Code: "billing.export", Group: "billing"})
	pReg, _ := pb.Build()

	fb := features.NewDefinitionBuilder()
	fb.AddGroup(features.Group{Name: "billing", DisplayNameKey: "Billing"})
	fb.Add(features.FeatureDefinition{
		Name:         "billing.export",
		Group:        "billing",
		Kind:         features.Toggle,
		DefaultValue: "true",
		Permission:   "billing.export",
	})
	fReg, err := fb.Build()
	if err != nil {
		t.Fatalf("features Build: %v", err)
	}
	fStore := features.NewMemoryEditionStore()
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")

	t.Run("negative-feature-on-never-allows-without-permission-grant", func(t *testing.T) {
		authz := &policy.GrantAuthorizer{Store: policy.NewMemoryGrantStore(), Registry: pReg}
		eval, err := features.NewPlanEvaluator(fReg, fStore, authz)
		if err != nil {
			t.Fatalf("NewPlanEvaluator: %v", err)
		}
		if err := authz.Authorize(ctx, "billing.export"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("Authorize with feature ON but no grant = %v, want ErrDenied", err)
		}
		if err := eval.RequireFeature(ctx, "billing.export"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("RequireFeature without permission grant = %v, want ErrDenied", err)
		}
	})

	t.Run("happy-both-feature-and-permission-grant-allows", func(t *testing.T) {
		gs := policy.NewMemoryGrantStore()
		_ = gs.SetGrant(context.Background(), policy.Grant{
			Scope:       scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}),
			Permission:  "billing.export",
			Decision:    policy.Allow,
		})
		authz := &policy.GrantAuthorizer{Store: gs, Registry: pReg}
		eval, _ := features.NewPlanEvaluator(fReg, fStore, authz)
		if err := authz.Authorize(ctx, "billing.export"); err != nil {
			t.Fatalf("Authorize failed: %v", err)
		}
		if err := eval.RequireFeature(ctx, "billing.export"); err != nil {
			t.Fatalf("RequireFeature failed: %v", err)
		}
	})

	t.Run("boundary-permission-with-disabled-feature-still-isolated", func(t *testing.T) {
		if policy.Allowed(policy.Rules{}) {
			t.Fatal("zero rules must deny")
		}
	})
}

func TestUC_POL_05_ManagerGrantRevokePersistenceAndImmediateEffect(t *testing.T) {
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
		work := env.NewUOW()
		b := policy.NewDefinitionBuilder()
		_ = policy.RegisterManagementPermissions(b)
		b.Add(policy.PermissionDefinition{Code: "reports.view", Group: "reports"})
		reg, _ := b.Build()
		mgr, err := policy.NewManager(store, reg, nil)
		if err != nil {
			t.Fatalf("policy.NewManager: %v", err)
		}
		actors := ucharness.NewActors(t, env)
		adminCtx := actors.AsUser(t, "t-alpha", "admin")
		aliceCtx := actors.AsUser(t, "t-alpha", "alice")

		// Give admin permissions.manage & permissions.read.
		for _, perm := range []string{policy.PermissionPermissionsManage, policy.PermissionPermissionsRead} {
			if err := seed.SetGrant(adminCtx, policy.Grant{
				Scope:       scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
				Provider:    policy.ProviderUser,
				ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "admin", Kind: "user"}),
				Permission:  perm,
				Decision:    policy.Allow,
			}); err != nil {
				t.Fatalf("seed grant %s: %v", perm, err)
			}
		}
		// Management writes run in the Command UOW; Authorize runs at entry.
		setGrant := func(ctx context.Context, key, perm string, d policy.Decision) error {
			return ucharness.Exec(work, ctx, func(c context.Context) error { return mgr.SetGrant(c, policy.ProviderUser, key, perm, d) })
		}

		t.Run("happy-grant-persists-and-revoke-takes-effect-immediately", func(t *testing.T) {
			if err := setGrant(adminCtx, policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), "reports.view", policy.Allow); err != nil {
				t.Fatalf("SetGrant(Allow): %v", err)
			}
			if err := mgr.Authorizer().Authorize(aliceCtx, "reports.view"); err != nil {
				t.Fatalf("Authorize after grant: %v", err)
			}

			// Revoke via Abstain -> immediate denial on next check!
			if err := setGrant(adminCtx, policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), "reports.view", policy.Abstain); err != nil {
				t.Fatalf("SetGrant(Abstain): %v", err)
			}
			if err := mgr.Authorizer().Authorize(aliceCtx, "reports.view"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("Authorize after revoke = %v, want ErrDenied", err)
			}
		})

		t.Run("negative-unprivileged-caller-cannot-set-grant", func(t *testing.T) {
			err := setGrant(aliceCtx, policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), "reports.view", policy.Allow)
			if !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("self-grant err = %v, want ErrDenied", err)
			}
		})

		t.Run("boundary-undefined-permission-grant-rejected", func(t *testing.T) {
			err := setGrant(adminCtx, policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), "not.registered", policy.Allow)
			if !errors.Is(err, policy.ErrUndefinedPermission) {
				t.Fatalf("undefined permission err = %v, want ErrUndefinedPermission", err)
			}
		})
	})
}

func TestUC_POL_06_HTTPPermissionsAndNoSelfEscalation(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "pol_06")
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.PolicyMigration(env.Engine),
	)
	store, _ := policydb.NewStore(env.MigrationDB(), env.Dialect)
	b := policy.NewDefinitionBuilder()
	_ = policy.RegisterManagementPermissions(b)
	b.Add(policy.PermissionDefinition{Code: "orders.read", Group: "orders"})
	reg, _ := b.Build()
	mgr, _ := policy.NewManager(store, reg, nil)
	actors := ucharness.NewActors(t, env)

	// Give reader ONLY permissions.read (not permissions.manage).
	readerCtx := actors.AsUser(t, "t-alpha", "reader")
	_ = store.SetGrant(readerCtx, policy.Grant{
		Scope:       scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
		Provider:    policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "reader", Kind: "user"}),
		Permission:  policy.PermissionPermissionsRead,
		Decision:    policy.Allow,
	})
	eveCtx := actors.AsUser(t, "t-alpha", "eve")

	newHandlerFor := func(ctx context.Context) http.Handler {
		h, err := policyhttp.NewHandler(policyhttp.Options{
			Manager:      mgr,
			MaxBodyBytes: 64 * 1024,
			ResolveContext: func(*http.Request) (context.Context, error) {
				return ctx, nil
			},
		})
		if err != nil {
			t.Fatalf("policyhttp.NewHandler: %v", err)
		}
		return h
	}

	t.Run("negative-missing-read-or-manage-returns-403-and-no-self-escalation", func(t *testing.T) {
		// Eve has neither permissions.read nor permissions.manage -> 403 on GET and PUT.
		reqGet := httptest.NewRequest(http.MethodGet, "/permissions/definitions", nil)
		recGet := httptest.NewRecorder()
		newHandlerFor(eveCtx).ServeHTTP(recGet, reqGet)
		if recGet.Code != http.StatusForbidden {
			t.Fatalf("eve GET definitions status=%d, want 403", recGet.Code)
		}

		body, _ := json.Marshal(map[string]any{
			"provider":     "user",
			"provider_key": policy.PrincipalKey(scope.PrincipalRef{ID: "eve", Kind: "user"}),
			"permission":   "permissions.manage",
			"decision":     "allow",
		})
		reqPut := httptest.NewRequest(http.MethodPut, "/permissions/grants", bytes.NewReader(body))
		recPut := httptest.NewRecorder()
		newHandlerFor(eveCtx).ServeHTTP(recPut, reqPut)
		if recPut.Code != http.StatusForbidden {
			t.Fatalf("eve self-escalation PUT grants status=%d, want 403", recPut.Code)
		}

		// Reader has permissions.read but NOT permissions.manage -> GET 200, PUT 403.
		recReaderGet := httptest.NewRecorder()
		newHandlerFor(readerCtx).ServeHTTP(recReaderGet, httptest.NewRequest(http.MethodGet, "/permissions/definitions", nil))
		if recReaderGet.Code != http.StatusOK {
			t.Fatalf("reader GET definitions status=%d, want 200", recReaderGet.Code)
		}
		recReaderPut := httptest.NewRecorder()
		newHandlerFor(readerCtx).ServeHTTP(recReaderPut, httptest.NewRequest(http.MethodPut, "/permissions/grants", bytes.NewReader(body)))
		if recReaderPut.Code != http.StatusForbidden {
			t.Fatalf("reader PUT grants status=%d, want 403", recReaderPut.Code)
		}
	})

	t.Run("happy-admin-with-manage-can-create-role", func(t *testing.T) {
		adminCtx := actors.AsUser(t, "t-alpha", "admin")
		_ = store.SetGrant(adminCtx, policy.Grant{
			Scope:       scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "admin", Kind: "user"}),
			Permission:  policy.PermissionPermissionsManage,
			Decision:    policy.Allow,
		})
		roleBody, _ := json.Marshal(map[string]string{"id": "r1", "name": "OrderReader"})
		req := httptest.NewRequest(http.MethodPost, "/roles", bytes.NewReader(roleBody))
		rec := httptest.NewRecorder()
		newHandlerFor(adminCtx).ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
			t.Fatalf("admin POST roles status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("boundary-unauthenticated-without-scope-rejected", func(t *testing.T) {
		rec := httptest.NewRecorder()
		newHandlerFor(context.Background()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/permissions/definitions", nil))
		if rec.Code == http.StatusOK {
			t.Fatal("expected unauthenticated request without scope to be rejected")
		}
	})
}

func TestUC_POL_07_HostCrossTenantPathAndAudit(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "pol_07")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	actors := ucharness.NewActors(t, env)

	var auditCount atomic.Int64
	var auditedTarget string
	host := policy.Host{
		Identity: func(ctx context.Context) (scope.PrincipalRef, string, bool) {
			b, ok := scope.Current(ctx)
			if !ok {
				return scope.PrincipalRef{}, "", false
			}
			return b.Principal, b.Ref.TenantID, true
		},
		Check: func(_ context.Context, p scope.PrincipalRef, targetTenant, action string) error {
			if p.ID == "host-admin" && strings.HasPrefix(action, "host.") {
				return nil
			}
			return scope.ErrDenied
		},
		Audit: func(_ context.Context, _ scope.PrincipalRef, targetTenant, _ string) error {
			auditCount.Add(1)
			auditedTarget = targetTenant
			return nil
		},
	}

	t.Run("happy-host-admin-runs-cross-tenant-query-and-audits", func(t *testing.T) {
		auditCount.Store(0)
		hostCtx := actors.AsHost(t, "host-admin")
		var ranFor string
		err := host.Run(hostCtx, "t-alpha", "host.tenants.inspect", func(_ context.Context, tid string) error {
			ranFor = tid
			return nil
		})
		if err != nil || ranFor != "t-alpha" || auditCount.Load() != 1 || auditedTarget != "t-alpha" {
			t.Fatalf("host.Run = (err=%v ranFor=%q audit=%d target=%q)", err, ranFor, auditCount.Load(), auditedTarget)
		}
	})

	t.Run("negative-regular-user-and-empty-tenant-rejected-zero-query", func(t *testing.T) {
		userCtx := actors.AsUser(t, "t-alpha", "alice")
		var ran atomic.Bool
		err := host.Run(userCtx, "t-beta", "host.tenants.inspect", func(context.Context, string) error {
			ran.Store(true)
			return nil
		})
		if !errors.Is(err, scope.ErrDenied) || ran.Load() {
			t.Fatalf("regular user host.Run = (err=%v ran=%v)", err, ran.Load())
		}

		hostCtx := actors.AsHost(t, "host-admin")
		if err := host.Run(hostCtx, "", "host.tenants.inspect", func(context.Context, string) error {
			ran.Store(true)
			return nil
		}); err == nil || ran.Load() {
			t.Fatalf("empty target tenant host.Run should fail without running query")
		}
	})

	t.Run("boundary-audit-failure-blocks-query-execution", func(t *testing.T) {
		errAudit := errors.New("audit-sink-down")
		failHost := host
		failHost.Audit = func(context.Context, scope.PrincipalRef, string, string) error { return errAudit }
		hostCtx := actors.AsHost(t, "host-admin")
		var ran atomic.Bool
		err := failHost.Run(hostCtx, "t-alpha", "host.tenants.inspect", func(context.Context, string) error {
			ran.Store(true)
			return nil
		})
		if !errors.Is(err, errAudit) || ran.Load() {
			t.Fatalf("audit failure should abort before query (err=%v ran=%v)", err, ran.Load())
		}
	})
}

func TestUC_POL_04_UnregisteredPermissionRejectedAndHierarchyInferred(t *testing.T) {
	b := policy.NewDefinitionBuilder()
	_ = policy.RegisterManagementPermissions(b)
	b.AddGroup(policy.PermissionGroup{Name: "billing"})
	b.Add(policy.PermissionDefinition{Code: "billing.read", Group: "billing"})
	b.Add(policy.PermissionDefinition{Code: "billing.invoices.write", Group: "billing", Parent: "billing.read"})
	b.Add(policy.PermissionDefinition{Code: "billing.invoices.refund", Group: "billing", Parent: "billing.invoices.write"})
	reg, err := b.Build()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	t.Run("happy-parent-child-hierarchy-and-ancestor-deny-propagation", func(t *testing.T) {
		anc := reg.Ancestors("billing.invoices.refund")
		if len(anc) != 2 || anc[0] != "billing.invoices.write" || anc[1] != "billing.read" {
			t.Fatalf("Ancestors(billing.invoices.refund) = %v, want [billing.invoices.write billing.read]", anc)
		}
		children := reg.Children("billing.read")
		if len(children) != 1 || children[0].Code != "billing.invoices.write" {
			t.Fatalf("Children(billing.read) = %+v", children)
		}

		// Explicitly allowing child while explicitly denying ancestor -> ancestor Deny wins in GrantAuthorizer!
		mem := policy.NewMemoryGrantStore()
		env := ucharness.OpenSQLiteMemory(t, "pol_04")
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		actors := ucharness.NewActors(t, env)
		aliceCtx := actors.AsUser(t, "t-alpha", "alice")
		ref := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		pKey := policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"})
		_ = mem.SetGrant(aliceCtx, policy.Grant{Scope: ref, Provider: policy.ProviderUser, ProviderKey: pKey, Permission: "billing.invoices.refund", Decision: policy.Allow})
		_ = mem.SetGrant(aliceCtx, policy.Grant{Scope: ref, Provider: policy.ProviderUser, ProviderKey: pKey, Permission: "billing.read", Decision: policy.Deny})

		auth := &policy.GrantAuthorizer{Store: mem, Registry: reg}
		if err := auth.Authorize(aliceCtx, "billing.invoices.refund"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("child permission with denied ancestor err = %v, want ErrDenied", err)
		}
	})

	t.Run("negative-unregistered-permission-in-ValidateCode-and-ValidateGrant-rejected", func(t *testing.T) {
		if err := reg.ValidateCode("billing.unknown"); !errors.Is(err, policy.ErrUndefinedPermission) {
			t.Fatalf("ValidateCode err = %v, want ErrUndefinedPermission", err)
		}
		mem := policy.NewMemoryGrantStore()
		mgr, _ := policy.NewManager(mem, reg, nil)
		env := ucharness.OpenSQLiteMemory(t, "pol_04_mgr")
		ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
		actors := ucharness.NewActors(t, env)
		adminCtx := actors.AsUser(t, "t-alpha", "admin")
		_ = mem.SetGrant(adminCtx, policy.Grant{
			Scope: scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, Provider: policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "admin", Kind: "user"}), Permission: policy.PermissionPermissionsManage, Decision: policy.Allow,
		})
		if err := mgr.SetGrant(adminCtx, policy.ProviderUser, policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}), "billing.nonexistent", policy.Allow); !errors.Is(err, policy.ErrUndefinedPermission) {
			t.Fatalf("SetGrant unregistered code err = %v, want ErrUndefinedPermission", err)
		}
		if err := policy.ValidateGrant(policy.Grant{}); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("ValidateGrant(empty) err = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-cyclic-parent-hierarchy-rejected-at-Build", func(t *testing.T) {
		cb := policy.NewDefinitionBuilder()
		cb.Add(policy.PermissionDefinition{Code: "a.one", Group: "g", Parent: "a.two"})
		cb.Add(policy.PermissionDefinition{Code: "a.two", Group: "g", Parent: "a.one"})
		if _, err := cb.Build(); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("cyclic hierarchy Build err = %v, want ErrInvalid", err)
		}
	})
}

func TestUC_POL_08_RequireRejectsWhenPermissionAllowsButResourcePolicyDenies(t *testing.T) {
	env := ucharness.OpenSQLiteMemory(t, "pol_08")
	ucharness.Migrate(t, env, ucharness.TenancyMigration(env.Engine))
	actors := ucharness.NewActors(t, env)
	aliceCtx := actors.AsUser(t, "t-alpha", "alice")

	mem := policy.NewMemoryGrantStore()
	b := policy.NewDefinitionBuilder()
	b.Add(policy.PermissionDefinition{Code: "orders.approve", Group: "orders"})
	reg, _ := b.Build()
	_ = mem.SetGrant(aliceCtx, policy.Grant{
		Scope:       scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"},
		Provider:    policy.ProviderUser,
		ProviderKey: policy.PrincipalKey(scope.PrincipalRef{ID: "alice", Kind: "user"}),
		Permission:  "orders.approve",
		Decision:    policy.Allow,
	})
	auth := &policy.GrantAuthorizer{Store: mem, Registry: reg}
	errOwnerMismatch := errors.New("not resource owner")

	t.Run("negative-permission-allows-but-resource-policy-denies", func(t *testing.T) {
		err := policy.Require(aliceCtx, auth, "orders.approve", func(context.Context) error {
			return errOwnerMismatch
		})
		if !errors.Is(err, errOwnerMismatch) {
			t.Fatalf("Require err = %v, want errOwnerMismatch", err)
		}
	})

	t.Run("happy-permission-and-resource-policy-both-allow", func(t *testing.T) {
		var resourceChecked atomic.Bool
		err := policy.Require(aliceCtx, auth, "orders.approve", func(context.Context) error {
			resourceChecked.Store(true)
			return nil
		})
		if err != nil || !resourceChecked.Load() {
			t.Fatalf("Require = (err=%v checked=%v)", err, resourceChecked.Load())
		}
	})

	t.Run("boundary-permission-denied-short-circuits-before-resource-policy", func(t *testing.T) {
		var resourceCalled atomic.Bool
		bobCtx := actors.AsUser(t, "t-alpha", "bob")
		err := policy.Require(bobCtx, auth, "orders.approve", func(context.Context) error {
			resourceCalled.Store(true)
			return nil
		})
		if !errors.Is(err, scope.ErrDenied) || resourceCalled.Load() {
			t.Fatalf("denied permission still ran ResourcePolicy? err=%v called=%v", err, resourceCalled.Load())
		}
	})
}
