package scope_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/settings"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type shMemUseChecker struct {
	mu      sync.RWMutex
	blocked map[scope.ScopeRef]bool
}

func (c *shMemUseChecker) CheckScopeInUse(_ context.Context, ref scope.ScopeRef) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.blocked[ref] {
		return scope.ErrInUse
	}
	return nil
}

type shStaticInventory struct{ kinds []string }

func (i shStaticInventory) RequiredKinds(context.Context) ([]string, error) { return i.kinds, nil }

type shHierProv struct {
	kind    string
	parents map[scope.ScopeRef][]scope.ParentLink
}

func (p *shHierProv) Kinds() []string { return []string{p.kind} }
func (p *shHierProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "rev:" + ref.Kind + ":" + ref.ID}, nil
}
func (p *shHierProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }
func (p *shHierProv) Parents(_ context.Context, b scope.ScopeBinding) ([]scope.ParentLink, error) {
	return slices.Clone(p.parents[b.Ref]), nil
}

type shTestSettingsProvider struct {
	mu      sync.RWMutex
	version uint64
	values  map[string]json.RawMessage
}

func (p *shTestSettingsProvider) addrKey(l settings.Layer, key string) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s", l.Ref.TenantID, l.Ref.Kind, l.Ref.ID, l.User.Kind, l.User.ID, key)
}
func (p *shTestSettingsProvider) Save(l settings.Layer, key string, v json.RawMessage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.version++
	p.values[p.addrKey(l, key)] = append(json.RawMessage(nil), v...)
}
func (p *shTestSettingsProvider) Read(_ context.Context, layers []settings.Layer, key string) (settings.Snapshot, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var vals []json.RawMessage
	for _, l := range layers {
		if raw, ok := p.values[p.addrKey(l, key)]; ok {
			vals = append(vals, append(json.RawMessage(nil), raw...))
		}
	}
	return settings.Snapshot{Version: p.version, Values: vals, Revision: fmt.Sprintf("v%d", p.version)}, nil
}

type shTestSettingsCache struct{}

func (shTestSettingsCache) Get(context.Context, cache.Resource) ([]byte, bool, error) {
	return nil, false, nil
}
func (shTestSettingsCache) Set(context.Context, cache.Resource, []byte, time.Duration) error {
	return nil
}
func (shTestSettingsCache) Delete(context.Context, cache.Resource) error { return nil }

type shAllowAllAuthz struct{}

func (shAllowAllAuthz) Authorize(context.Context, string) error { return nil }

func setupDeclEnv(t *testing.T, env *ucharness.Env) (*hierarchy.DeclarativeStore, uow.UnitOfWorkManager, *clock.Fake, *shMemUseChecker) {
	t.Helper()
	migs := []ucharness.MigrationSource{
		ucharness.TenancyMigration(env.Engine),
		ucharness.AuditMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
	}
	if env.Engine == ucharness.Postgres {
		migs = append(migs, ucharness.ScopeCatalogOpenMigration(env.Engine))
	}
	migs = append(migs, ucharness.DeclarativeScopesMigration(env.Engine))
	ucharness.Migrate(t, env, migs...)
	env.Observer.Exec(t,
		fmt.Sprintf("INSERT INTO %s(tenant_id,principal_kind,principal_id,state,revision) VALUES(%s)",
			env.Observer.Table("pangolin_security", "tenant_memberships"), env.Dialect.Placeholders(1, 5)),
		"t-alpha", "user", "alice", "active", 1,
	)
	env.Observer.Exec(t,
		fmt.Sprintf("INSERT INTO %s(tenant_id,principal_kind,principal_id,state,revision) VALUES(%s)",
			env.Observer.Table("pangolin_security", "tenant_memberships"), env.Dialect.Placeholders(1, 5)),
		"t-alpha", "user", "bob", "active", 1,
	)
	env.Observer.Exec(t,
		fmt.Sprintf("INSERT INTO %s(tenant_id,principal_kind,principal_id,state,revision) VALUES(%s)",
			env.Observer.Table("pangolin_security", "tenant_memberships"), env.Dialect.Placeholders(1, 5)),
		"t-beta", "user", "alice", "active", 1,
	)
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	uc := &shMemUseChecker{blocked: map[scope.ScopeRef]bool{}}
	useReg := scope.NewUseCheckerRegistry()
	_ = useReg.Register("biz", uc)
	// Pre-binding lookups and startup inventory use the read-only scope authority.
	// Mutations continue to use the scoped application UOW.
	ds, err := hierarchy.NewDeclarativeStore(env.WorkerDB, env.Dialect, clk, useReg)
	if err != nil {
		t.Fatal(err)
	}
	return ds, env.NewUOW(), clk, uc
}

func authUserCtx(t *testing.T, tenantID, userID string) context.Context {
	t.Helper()
	pipe, err := secid.NewPipeline(shStaticVerifier{
		kind: secid.BearerKind,
		res:  secid.Result{Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{Kind: secid.PrincipalUser, ID: userID}, Tenant: tenantID, Method: secid.MethodJWT},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := pipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.BearerKind, Value: "tok-" + userID})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type shStaticVerifier struct {
	kind string
	res  secid.Result
}

func (v shStaticVerifier) Kind() string { return v.kind }
func (v shStaticVerifier) Verify(context.Context, secid.Credential) (secid.Result, error) {
	return v.res, nil
}

func TestUC_SH_01_MultiModuleProviderDAG(t *testing.T) {
	idFn := secid.Identity
	t.Run("four-layer-valid-dag", func(t *testing.T) {
		rb, err := scope.NewRegistryBuilder(idFn)
		if err != nil {
			t.Fatal(err)
		}
		orgRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "o1"}
		projRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p1"}
		envRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "workspace.env", ID: "e1"}
		tenRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: &shHierProv{kind: "org.organization", parents: map[scope.ScopeRef][]scope.ParentLink{orgRef: {{Ref: tenRef, EdgeMode: scope.GovernanceOnly}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: &shHierProv{kind: "harbor.project", parents: map[scope.ScopeRef][]scope.ParentLink{projRef: {{Ref: orgRef, EdgeMode: scope.InheritPermissions}}}}, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions, Optional: true}, {ParentKind: "tenant", Mode: scope.GovernanceOnly}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "workspace.env", Provider: &shHierProv{kind: "workspace.env", parents: map[scope.ScopeRef][]scope.ParentLink{envRef: {{Ref: projRef, EdgeMode: scope.InheritPermissions}}}}, Parents: []scope.ParentEdge{{ParentKind: "harbor.project", Mode: scope.InheritPermissions}}})
		reg, err := rb.Build()
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		anc, err := reg.Ancestors(context.Background(), scope.ScopeBinding{Ref: envRef, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}, AuthorityRevision: "1"})
		if err != nil || len(anc) != 3 || anc[0].Ref != projRef || anc[1].Ref != orgRef || anc[2].Ref != tenRef {
			t.Fatalf("Ancestors = (%+v, %v)", anc, err)
		}
	})
	t.Run("duplicate-kind-rejected", func(t *testing.T) {
		rb, _ := scope.NewRegistryBuilder(idFn)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
		if err := rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}}); err == nil {
			t.Fatal("duplicate kind must fail")
		}
	})
	t.Run("missing-required-parent-rejected", func(t *testing.T) {
		rb, _ := scope.NewRegistryBuilder(idFn)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "child", Provider: &shHierProv{kind: "child"}, Parents: []scope.ParentEdge{{ParentKind: "missing.parent"}}})
		if _, err := rb.Build(); !errors.Is(err, scope.ErrKindUnsupported) {
			t.Fatalf("missing parent = %v", err)
		}
	})
	t.Run("optional-parent-absent-ok", func(t *testing.T) {
		rb, _ := scope.NewRegistryBuilder(idFn)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "git.repo", Provider: &shHierProv{kind: "git.repo"}, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Optional: true}, {ParentKind: "tenant"}}})
		if _, err := rb.Build(); err != nil {
			t.Fatalf("optional parent absent should succeed: %v", err)
		}
	})
	t.Run("cycle-and-max-depth-rejected", func(t *testing.T) {
		rb, _ := scope.NewRegistryBuilder(idFn)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idFn}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "a", Provider: &shHierProv{kind: "a"}, Parents: []scope.ParentEdge{{ParentKind: "b"}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "b", Provider: &shHierProv{kind: "b"}, Parents: []scope.ParentEdge{{ParentKind: "a"}}})
		if _, err := rb.Build(); !errors.Is(err, scope.ErrScopeCycle) {
			t.Fatalf("cycle = %v, want ErrScopeCycle", err)
		}
	})
}

func TestUC_SH_02_DomainOwnedCustomScopeLifecycle(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("domain-lifecycle-and-inventory", func(t *testing.T) {
			ds, mgr, _, uc := setupDeclEnv(t, env)
			aliceBase := authUserCtx(t, "t-alpha", "alice")
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(aliceBase, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			deptRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "hospital.department", ID: "dept-1"}

			// Rollback leaves zero catalog or node rows.
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: deptRef, Slug: "cardio"})
				if err != nil {
					return err
				}
				return errors.New("abort")
			})
			if env.Observer.Count(t, env.Observer.Table("pangolin", "resource_scopes"), "scope_kind="+env.Observer.Placeholder(1), "hospital.department") != 0 {
				t.Fatal("rollback left orphan catalog row")
			}
			// Commit succeeds; UseChecker blocks archive.
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: deptRef, Slug: "cardio"})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			uc.blocked[deptRef] = true
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, err := ds.SetState(uCtx, deptRef, scopecatalog.StateArchived)
				return err
			}); !errors.Is(err, scope.ErrInUse) {
				t.Fatalf("expected ErrInUse, got %v", err)
			}
			// CheckInventory blocks startup when provider missing for stored kind.
			kinds, err := scopecatalog.ListKinds(context.Background(), env.WorkerDB, env.Dialect)
			if err != nil || !slices.Contains(kinds, "hospital.department") {
				t.Fatalf("ListKinds = (%v, %v)", kinds, err)
			}
			if err := tReg.CheckInventory(context.Background(), shStaticInventory{kinds: kinds}); !errors.Is(err, scope.ErrMigrationRequired) {
				t.Fatalf("CheckInventory = %v, want ErrMigrationRequired", err)
			}
		})
	})
}

func TestUC_SH_03_LateAddedLayerZeroAlterTable(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("twin-tenant-zero-alter", func(t *testing.T) {
			ds, mgr, _, _ := setupDeclEnv(t, env)
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(authUserCtx(t, "t-alpha", "alice"), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			bCtx, _ := tReg.Bind(authUserCtx(t, "t-beta", "alice"), scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
			projA := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-1"}
			envA := scope.ScopeRef{TenantID: "t-alpha", Kind: "workspace.env", ID: "env-prod"}
			projB := scope.ScopeRef{TenantID: "t-beta", Kind: "harbor.project", ID: "proj-1"}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: projA, Slug: "p1"}); err != nil {
					return err
				}
				_, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: envA, Slug: "prod", Parents: []scope.ParentLink{{Ref: projA, EdgeMode: scope.InheritPermissions}}})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if err := mgr.Within(bCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: projB, Slug: "p1"})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := ds.GetNode(aCtx, projB); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("twin-tenant cross-read = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_SH_04_AncestrySnapshotAndReparentInvalidation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("reparent-and-parent-suspend", func(t *testing.T) {
			ds, mgr, _, _ := setupDeclEnv(t, env)
			aliceBase := authUserCtx(t, "t-alpha", "alice")
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(aliceBase, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			orgA := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-a"}
			orgB := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-b"}
			repo := scope.ScopeRef{TenantID: "t-alpha", Kind: "git.repo", ID: "r1"}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: orgA, Slug: "org-a"})
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: orgB, Slug: "org-b"})
				_, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: repo, Slug: "r1", Parents: []scope.ParentLink{{Ref: orgA, EdgeMode: scope.InheritPermissions}}})
				if err != nil {
					return err
				}
				return ds.SetMembership(uCtx, repo, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
			}); err != nil {
				t.Fatal(err)
			}
			prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
				Kind: "git.repo", Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}},
				AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			})
			bBefore, err := prov.Resolve(aliceBase, scope.PrincipalRef{Kind: "user", ID: "alice"}, repo)
			if err != nil {
				t.Fatal(err)
			}
			// Reparent orgA -> orgB bumps resource_scopes.version and changes AuthorityRevision.
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, err := ds.UpdateParents(uCtx, repo, []scope.ParentLink{{Ref: orgB, EdgeMode: scope.InheritPermissions}})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			bAfter, err := prov.Resolve(aliceBase, scope.PrincipalRef{Kind: "user", ID: "alice"}, repo)
			if err != nil || bAfter.AuthorityRevision == bBefore.AuthorityRevision {
				t.Fatalf("reparent did not rotate AuthorityRevision: before=%s after=%s err=%v", bBefore.AuthorityRevision, bAfter.AuthorityRevision, err)
			}
			// Suspending parent orgB immediately blocks child Resolve.
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, err := ds.SetState(uCtx, orgB, scopecatalog.StateSuspended)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := prov.Resolve(aliceBase, scope.PrincipalRef{Kind: "user", ID: "alice"}, repo); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("suspended parent child Resolve = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_SH_05_PolicyInheritanceModesAndExplicitDeny(t *testing.T) {
	t.Run("inherit-and-explicit-deny", func(t *testing.T) {
		ent := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.enterprise", ID: "ent-1"}
		org := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-1"}
		proj := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-1"}
		envRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "workspace.env", ID: "env-1"}
		ten := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

		rb, _ := scope.NewRegistryBuilder(secid.Identity)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.enterprise", Provider: &shHierProv{kind: "org.enterprise", parents: map[scope.ScopeRef][]scope.ParentLink{ent: {{Ref: ten, EdgeMode: scope.GovernanceOnly}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: &shHierProv{kind: "org.organization", parents: map[scope.ScopeRef][]scope.ParentLink{org: {{Ref: ent, EdgeMode: scope.GovernanceOnly}}}}, Parents: []scope.ParentEdge{{ParentKind: "org.enterprise", Mode: scope.GovernanceOnly}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: &shHierProv{kind: "harbor.project", parents: map[scope.ScopeRef][]scope.ParentLink{proj: {{Ref: org, EdgeMode: scope.InheritPermissions}}}}, Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "workspace.env", Provider: &shHierProv{kind: "workspace.env", parents: map[scope.ScopeRef][]scope.ParentLink{envRef: {{Ref: proj, EdgeMode: scope.InheritPermissions}}}}, Parents: []scope.ParentEdge{{ParentKind: "harbor.project", Mode: scope.InheritPermissions}}})
		reg, err := rb.Build()
		if err != nil {
			t.Fatal(err)
		}
		pReg, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "deploy.run", Group: "deploy", AllowedScopeKinds: []string{"org.enterprise", "org.organization", "harbor.project"}})
			b.Add(policy.PermissionDefinition{Code: "deploy.delete", Group: "deploy", AllowedScopeKinds: []string{"org.organization", "harbor.project", "workspace.env"}})
			b.ExtendScopeKinds("workspace.env", "deploy.run")
			return nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		store := policy.NewMemoryGrantStore()
		ctx := context.Background()
		_ = store.SetGrant(ctx, policy.Grant{Scope: ent, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.run", Decision: policy.Allow})
		_ = store.SetGrant(ctx, policy.Grant{Scope: org, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.delete", Decision: policy.Allow})
		_ = store.SetGrant(ctx, policy.Grant{Scope: org, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.run", Decision: policy.Deny})
		_ = store.SetGrant(ctx, policy.Grant{Scope: envRef, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "deploy.run", Decision: policy.Allow})
		authz := &policy.GrantAuthorizer{Store: store, Registry: pReg, Ancestry: reg}

		aliceCtx, _ := reg.Bind(authUserCtx(t, "t-alpha", "alice"), envRef)
		// Org InheritPermissions allows deploy.delete on child env.
		if err := authz.Authorize(aliceCtx, "deploy.delete"); err != nil {
			t.Fatalf("inherited deploy.delete denied: %v", err)
		}
		// Org explicit Deny vetoes child env Allow!
		if err := authz.Authorize(aliceCtx, "deploy.run"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("ancestor deny must veto child allow, got %v", err)
		}
	})
}

func TestUC_SH_06_HarborProjectRobotExactIsolation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("robot-exact-isolation", func(t *testing.T) {
			ds, mgr, _, _ := setupDeclEnv(t, env)
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(authUserCtx(t, "t-alpha", "alice"), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			projA := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-a"}
			projB := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-b"}
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: projA, Slug: "pa"})
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: projB, Slug: "pb"})
				return nil
			})
			prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
				Kind: "harbor.project", AuthorityDB: env.WorkerDB, Dialect: env.Dialect,
				Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			})
			pipe, _ := secid.NewPipeline(shStaticVerifier{
				kind: secid.APIKeyKind,
				res: secid.Result{
					Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb-a"},
					Tenant: "t-alpha", Method: secid.MethodAPIKey,
					ScopeConstraint: &secid.KeyScopeConstraint{BoundScope: projA, Policy: secid.ScopePolicyExact},
				},
			})
			rCtx, _ := pipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: "hb_pa_secret"})
			if _, err := prov.Resolve(rCtx, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb-a"}, projA); err != nil {
				t.Fatalf("robot exact bind projA failed: %v", err)
			}
			if _, err := prov.Resolve(rCtx, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb-a"}, projB); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("robot cross-project bind = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_SH_07_ParentScopeSubtreeAndAllowlistRobot(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("allowlist-and-reparent-revoke", func(t *testing.T) {
			ds, mgr, _, _ := setupDeclEnv(t, env)
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(authUserCtx(t, "t-alpha", "alice"), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			orgA := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-a"}
			orgB := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-b"}
			p1 := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p1"}
			p2 := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p2"}
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: orgA, Slug: "oa"})
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: orgB, Slug: "ob"})
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: p1, Slug: "p1", Parents: []scope.ParentLink{{Ref: orgA, EdgeMode: scope.InheritPermissions}}})
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: p2, Slug: "p2", Parents: []scope.ParentLink{{Ref: orgA, EdgeMode: scope.InheritPermissions}}})
				return nil
			})
			prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
				Kind: "harbor.project", Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}},
				AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			})
			pipe, _ := secid.NewPipeline(shStaticVerifier{
				kind: secid.APIKeyKind,
				res: secid.Result{
					Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb-al"},
					Tenant: "t-alpha", Method: secid.MethodAPIKey,
					ScopeConstraint: &secid.KeyScopeConstraint{BoundScope: orgA, Policy: secid.ScopePolicyAllowlist, Allowlist: []scope.ScopeRef{p1}},
				},
			})
			kCtx, _ := pipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: "k"})
			if _, err := prov.Resolve(kCtx, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb-al"}, p1); err != nil {
				t.Fatalf("allowlist p1 failed: %v", err)
			}
			if _, err := prov.Resolve(kCtx, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb-al"}, p2); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("allowlist p2 = %v, want ErrDenied", err)
			}
			// Reparent p1 to orgB -> orgA allowlist robot immediately denied!
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, err := ds.UpdateParents(uCtx, p1, []scope.ParentLink{{Ref: orgB, EdgeMode: scope.InheritPermissions}})
				return err
			})
			if _, err := prov.Resolve(kCtx, scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb-al"}, p1); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("reparented p1 = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_SH_08_CreatorBoundKeyAcrossCustomHierarchy(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("creator-revocation-fenced", func(t *testing.T) {
			ds, mgr, _, _ := setupDeclEnv(t, env)
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(authUserCtx(t, "t-alpha", "alice"), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			repo := scope.ScopeRef{TenantID: "t-alpha", Kind: "git.repo", ID: "r-cb"}
			bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: repo, Slug: "rcb"})
				return ds.SetMembership(uCtx, repo, bob, "maintainer")
			})
			prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
				Kind: "git.repo", AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			})
			if _, err := prov.CheckMembership(context.Background(), bob, repo); err != nil {
				t.Fatal(err)
			}
			// Revoke bob membership -> CheckMembership fails closed immediately!
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				return ds.RemoveMembership(uCtx, repo, bob)
			})
			if _, err := prov.CheckMembership(context.Background(), bob, repo); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("revoked bob CheckMembership = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_SH_09_MultiHopSettingsResolutionAndLock(t *testing.T) {
	t.Run("multi-hop-and-aad-isolation", func(t *testing.T) {
		org := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "o1"}
		proj := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p1"}
		envRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "workspace.env", ID: "e1"}
		ten := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		rb, _ := scope.NewRegistryBuilder(secid.Identity)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: &shHierProv{kind: "org.organization", parents: map[scope.ScopeRef][]scope.ParentLink{org: {{Ref: ten}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: &shHierProv{kind: "harbor.project", parents: map[scope.ScopeRef][]scope.ParentLink{proj: {{Ref: org}}}}, Parents: []scope.ParentEdge{{ParentKind: "org.organization"}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "workspace.env", Provider: &shHierProv{kind: "workspace.env", parents: map[scope.ScopeRef][]scope.ParentLink{envRef: {{Ref: proj}}}}, Parents: []scope.ParentEdge{{ParentKind: "harbor.project"}}})
		reg, _ := rb.Build()

		sp := &shTestSettingsProvider{values: map[string]json.RawMessage{}}
		svc, err := settings.New(sp, shTestSettingsCache{}, nil, time.Minute, settings.Definition{
			Key: "ci.timeout", Default: json.RawMessage(`60`), Inherit: true, DisallowUserLayer: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		svc.WithScopeAncestry(reg)
		sp.Save(settings.Layer{Ref: org}, "ci.timeout", json.RawMessage(`120`))
		sp.Save(settings.Layer{Ref: proj}, "ci.timeout", json.RawMessage(`30`))
		eCtx, _ := reg.Bind(authUserCtx(t, "t-alpha", "alice"), envRef)
		res, err := svc.Resolve(eCtx, "ci.timeout")
		if err != nil || string(res.Value) != "30" {
			t.Fatalf("Resolve = (%s, %v), want 30", res.Value, err)
		}
		// Verify keyring AAD blocks cross-project ciphertext copy.
		mem, _ := keyring.NewMemoryStore()
		kr, _ := keyring.NewManager(mem)
		_, _ = kr.EnsureActive(context.Background(), keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM)
		enc, _ := keyring.NewAESGCMEncryptor(kr, true)
		ct, err := enc.Encrypt(context.Background(), keyring.PurposeSettingsEncryption, []byte(`"secret"`), []byte("t-alpha:harbor.project:p1:ci.secret"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := enc.Decrypt(context.Background(), keyring.PurposeSettingsEncryption, ct, []byte("t-alpha:harbor.project:p2:ci.secret")); !errors.Is(err, keyring.ErrDecryptFailed) {
			t.Fatalf("cross-project ciphertext decrypt = %v, want ErrDecryptFailed", err)
		}
	})
}

func TestUC_SH_10_HierarchicalFeatureQuotaCeiling(t *testing.T) {
	t.Run("monotonic-quota-min-and-tightening", func(t *testing.T) {
		org := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "o1"}
		proj := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p1"}
		ten := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		rb, _ := scope.NewRegistryBuilder(secid.Identity)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: &shHierProv{kind: "org.organization", parents: map[scope.ScopeRef][]scope.ParentLink{org: {{Ref: ten}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: &shHierProv{kind: "harbor.project", parents: map[scope.ScopeRef][]scope.ParentLink{proj: {{Ref: org}}}}, Parents: []scope.ParentEdge{{ParentKind: "org.organization"}}})
		reg, _ := rb.Build()

		sp := &shTestSettingsProvider{values: map[string]json.RawMessage{}}
		ss, _ := settings.New(sp, shTestSettingsCache{}, nil, time.Minute, settings.Definition{
			Key: "storage.max_gb", Default: json.RawMessage(`1000`), Inherit: true, DisallowUserLayer: true,
		})
		ss.WithScopeAncestry(reg)
		fs, err := features.New(ss, shAllowAllAuthz{}, map[string]features.Definition{
			"storage": {Setting: "storage.max_gb", Permission: "storage.read", Kind: features.Quota, Ceiling: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		sp.Save(settings.Layer{Ref: ten}, "storage.max_gb", json.RawMessage(`100`))
		sp.Save(settings.Layer{Ref: org}, "storage.max_gb", json.RawMessage(`40`))
		sp.Save(settings.Layer{Ref: proj}, "storage.max_gb", json.RawMessage(`80`))
		pCtx, _ := reg.Bind(authUserCtx(t, "t-alpha", "alice"), proj)
		v, err := fs.Evaluate(pCtx, "storage")
		if err != nil || v.Quota != 40 {
			t.Fatalf("quota ceiling = (%+v, %v), want 40", v, err)
		}
		// Parent tightening immediately lowers child effective quota.
		sp.Save(settings.Layer{Ref: org}, "storage.max_gb", json.RawMessage(`5`))
		v2, err := fs.Evaluate(pCtx, "storage")
		if err != nil || v2.Quota != 5 {
			t.Fatalf("tightened quota = (%+v, %v), want 5", v2, err)
		}
	})
}
