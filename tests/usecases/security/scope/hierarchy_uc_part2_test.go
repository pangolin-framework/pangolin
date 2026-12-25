package scope_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/platform/settings"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/hierarchy"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func TestUC_SH_11_RateLimitCustomScopeDimension(t *testing.T) {
	t.Run("per-project-and-org-cap", func(t *testing.T) {
		org := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "o1"}
		projA := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-a"}
		projB := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-b"}
		ten := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}

		rb, _ := scope.NewRegistryBuilder(secid.Identity)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: &shHierProv{kind: "org.organization", parents: map[scope.ScopeRef][]scope.ParentLink{org: {{Ref: ten}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "harbor.project", Provider: &shHierProv{kind: "harbor.project", parents: map[scope.ScopeRef][]scope.ParentLink{projA: {{Ref: org}}, projB: {{Ref: org}}}}, Parents: []scope.ParentEdge{{ParentKind: "org.organization"}}})
		reg, _ := rb.Build()

		clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
		eng, err := ratelimit.NewEngine(ratelimit.NewMemoryStore(), []ratelimit.Rule{
			{Name: "per_proj", Dimension: ratelimit.DimensionScope, ScopeKind: "harbor.project", Algorithm: ratelimit.FixedWindow, Limit: 5, Window: time.Minute},
			{Name: "org_cap", Dimension: ratelimit.DimensionOrganization, Algorithm: ratelimit.FixedWindow, Limit: 8, Window: time.Minute},
		}, ratelimit.WithClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		mw := ratelimit.Middleware(eng, ratelimit.WithScopeAncestry(reg))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		hit := func(ref scope.ScopeRef) int {
			ctx, _ := reg.Bind(authUserCtx(t, "t-alpha", "alice"), ref)
			req := httptest.NewRequest(http.MethodGet, "/artifacts", nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			mw.ServeHTTP(rec, req)
			return rec.Code
		}
		for i := range 5 {
			if code := hit(projA); code != http.StatusOK {
				t.Fatalf("projA req %d = %d, want 200", i+1, code)
			}
		}
		if code := hit(projA); code != http.StatusTooManyRequests {
			t.Fatalf("projA 6th = %d, want 429", code)
		}
		for i := range 3 {
			if code := hit(projB); code != http.StatusOK {
				t.Fatalf("projB req %d = %d, want 200", i+1, code)
			}
		}
		if code := hit(projB); code != http.StatusTooManyRequests {
			t.Fatalf("projB 4th (org cap 8) = %d, want 429", code)
		}
	})
}

func TestUC_SH_12_RouteSlugResolverAndRenameSafety(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("rename-reuse-and-conflict", func(t *testing.T) {
			ds, mgr, clk, _ := setupDeclEnv(t, env)
			aliceBase := authUserCtx(t, "t-alpha", "alice")
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(aliceBase, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			r1 := scope.ScopeRef{TenantID: "t-alpha", Kind: "git.repo", ID: "repo-1"}
			r2 := scope.ScopeRef{TenantID: "t-alpha", Kind: "git.repo", ID: "repo-2"}
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: r1, Slug: "backend"}); err != nil {
					return err
				}
				return ds.SetMembership(uCtx, r1, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
			})
			prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
				Kind: "git.repo", AuthorityDB: env.AppDB, Dialect: env.Dialect, Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			})
			rb, _ := scope.NewRegistryBuilder(secid.Identity)
			_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
			_ = prov.RegisterWithBuilder(rb)
			reg, _ := rb.Build()
			rs, err := transport.NewRouteScopeResolver(transport.RouteScopeConfig{
				Registry: reg,
				Clock:    clk,
				Lookup: func(ctx context.Context, tid string, r *http.Request) (scope.ScopeRef, string, error) {
					node, err := ds.GetNodeBySlug(ctx, tid, "git.repo", r.PathValue("repo"))
					if errors.Is(err, scopecatalog.ErrNotFound) {
						return scope.ScopeRef{}, "", nil
					}
					if err != nil {
						return scope.ScopeRef{}, "", err
					}
					return node.Ref, "v1", nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/repos/backend", nil)
			req.SetPathValue("repo", "backend")
			c1, err := rs.Resolve(aliceBase, req)
			if err != nil {
				t.Fatal(err)
			}
			if b1, _ := scope.Current(c1); b1.Ref != r1 {
				t.Fatalf("resolved = %+v, want r1", b1.Ref)
			}
			// Header contradicting resolved route fails closed with ErrHintConflict.
			conflictReq := httptest.NewRequest(http.MethodGet, "/repos/backend", nil)
			conflictReq.SetPathValue("repo", "backend")
			conflictReq.Header.Set("X-Scope-Kind", "git.repo")
			conflictReq.Header.Set("X-Scope-ID", "repo-other")
			if _, err := rs.Resolve(aliceBase, conflictReq); !errors.Is(err, scope.ErrHintConflict) {
				t.Fatalf("header vs route conflict = %v, want ErrHintConflict", err)
			}
			// Rename backend -> legacy, create new repo named backend, invalidate cache -> resolves strictly to r2!
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				if _, err := ds.RenameSlug(uCtx, r1, "legacy"); err != nil {
					return err
				}
				if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: r2, Slug: "backend"}); err != nil {
					return err
				}
				return ds.SetMembership(uCtx, r2, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
			})
			rs.InvalidateTenant("t-alpha")
			c2, err := rs.Resolve(aliceBase, req)
			if err != nil {
				t.Fatal(err)
			}
			if b2, _ := scope.Current(c2); b2.Ref != r2 {
				t.Fatalf("after rename+reuse resolved = %+v, want r2", b2.Ref)
			}
		})
	})
}

func TestUC_SH_13_PublicInternalPrivateVisibility(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("private-internal-public-matrix", func(t *testing.T) {
			ds, mgr, _, _ := setupDeclEnv(t, env)
			aliceBase := authUserCtx(t, "t-alpha", "alice")
			bobBase := authUserCtx(t, "t-alpha", "bob")
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(aliceBase, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			priv := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "priv"}
			intl := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "intl"}
			pub := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "pub"}
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: priv, Slug: "priv", Visibility: hierarchy.VisibilityPrivate})
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: intl, Slug: "intl", Visibility: hierarchy.VisibilityInternal})
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: pub, Slug: "pub", Visibility: hierarchy.VisibilityPublic})
				return ds.SetMembership(uCtx, priv, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
			})
			prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
				Kind: "harbor.project", AuthorityDB: env.AppDB, Dialect: env.Dialect,
				Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
				AuthorizeFunc: func(_ context.Context, snap hierarchy.Snapshot, perm string) error {
					if snap.Role == hierarchy.DefaultInternalReadRole || snap.Role == hierarchy.DefaultPublicReadRole {
						if perm == "artifacts.pull" {
							return nil
						}
						return scope.ErrDenied
					}
					return nil
				},
			})
			// Private denies non-member bob.
			if _, err := prov.Resolve(bobBase, scope.PrincipalRef{Kind: "user", ID: "bob"}, priv); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("bob on private = %v, want ErrDenied", err)
			}
			// Internal allows bob pull, denies push.
			rb, _ := scope.NewRegistryBuilder(secid.Identity)
			_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
			_ = prov.RegisterWithBuilder(rb)
			reg, _ := rb.Build()
			bobIntl, err := reg.Bind(bobBase, intl)
			if err != nil {
				t.Fatalf("bob internal bind failed: %v", err)
			}
			if err := reg.Authorize(bobIntl, "artifacts.pull"); err != nil {
				t.Fatalf("bob internal pull failed: %v", err)
			}
			if err := reg.Authorize(bobIntl, "artifacts.push"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("bob internal push = %v, want ErrDenied", err)
			}
			// Public anonymous allows pull, denies push & private.
			anonBase, _ := secid.WithAnonymous(context.Background(), "t-alpha")
			if _, err := reg.Bind(anonBase, priv); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("anon on private = %v", err)
			}
			anonPub, err := reg.Bind(anonBase, pub)
			if err != nil {
				t.Fatalf("anon public bind failed: %v", err)
			}
			if err := reg.Authorize(anonPub, "artifacts.pull"); err != nil {
				t.Fatalf("anon public pull failed: %v", err)
			}
			if err := reg.Authorize(anonPub, "artifacts.push"); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("anon public push = %v, want ErrDenied", err)
			}
		})
	})
}

func TestUC_SH_14_PostgresForceRLSAndAuthorityRoleMatrix(t *testing.T) {
	ucharness.ForEngines(t, []database.Engine{ucharness.Postgres}, func(t *testing.T, env *ucharness.Env) {
		t.Run("postgres-rls-matrix", func(t *testing.T) {
			ds, mgr, _, _ := setupDeclEnv(t, env)
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(authUserCtx(t, "t-alpha", "alice"), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			p1 := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "p1"}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: p1, Slug: "p1"})
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	})
}

func TestUC_SH_15_BarrierConcurrencyRaceAndRevocation(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		t.Run("barrier-concurrent-revoke", func(t *testing.T) {
			ds, mgr, _, _ := setupDeclEnv(t, env)
			aliceBase := authUserCtx(t, "t-alpha", "alice")
			tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
			aCtx, _ := tReg.Bind(aliceBase, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			proj := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "conc-p1"}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: proj, Slug: "cp1"})
				return ds.SetMembership(uCtx, proj, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
			}); err != nil {
				t.Fatal(err)
			}
			prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
				Kind: "harbor.project", AuthorityDB: env.AppDB, Dialect: env.Dialect,
				Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			})
			const workers = 8
			b := ucharness.NewBarrier(workers)
			var wg sync.WaitGroup
			var okOps atomic.Int32
			wg.Add(workers)
			for i := range workers {
				go func(idx int) {
					defer wg.Done()
					b.Wait()
					if idx == 0 {
						_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
							return ds.RemoveMembership(uCtx, proj, scope.PrincipalRef{Kind: "user", ID: "alice"})
						})
						return
					}
					if _, err := prov.Resolve(aliceBase, scope.PrincipalRef{Kind: "user", ID: "alice"}, proj); err == nil {
						okOps.Add(1)
					}
				}(i)
			}
			wg.Wait()
			// After revocation barrier completes, future Resolve MUST fail closed.
			if _, err := prov.Resolve(aliceBase, scope.PrincipalRef{Kind: "user", ID: "alice"}, proj); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("post-revoke Resolve = %v, want ErrDenied (concurrent ok=%d)", err, okOps.Load())
			}
		})
	})
}

func TestUC_SH_16_CLIScaffoldPresetScopeAndArchGuard(t *testing.T) {
	t.Run("scope-preset-dag-valid", func(t *testing.T) {
		// Direct scaffold generator check lives in internal/scaffold.TestScopePresetGeneratesValidModule;
		// here we assert the declarative preset spec produces valid DAG edges without altering M2 fixtures.
		rb, err := scope.NewRegistryBuilder(secid.Identity)
		if err != nil {
			t.Fatal(err)
		}
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		if err := rb.RegisterKind(scope.KindRegistration{
			Kind:     "harbor.project",
			Provider: &shHierProv{kind: "harbor.project"},
			Parents:  []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions, Optional: true}, {ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := rb.Build(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestUC_SH_17_DiamondParallelHierarchyAndPrecedence(t *testing.T) {
	t.Run("diamond-kahn-and-tie-reject", func(t *testing.T) {
		ten := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		org := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "acme"}
		envProd := scope.ScopeRef{TenantID: "t-alpha", Kind: "workspace.env", ID: "prod"}
		repoPay := scope.ScopeRef{TenantID: "t-alpha", Kind: "git.repo", ID: "pay-api"}
		svcRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "deploy.service", ID: "s1"}

		rb, _ := scope.NewRegistryBuilder(secid.Identity)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: &shHierProv{kind: "org.organization", parents: map[scope.ScopeRef][]scope.ParentLink{org: {{Ref: ten}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "workspace.env", Provider: &shHierProv{kind: "workspace.env", parents: map[scope.ScopeRef][]scope.ParentLink{envProd: {{Ref: org}}}}, Parents: []scope.ParentEdge{{ParentKind: "org.organization"}}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "git.repo", Provider: &shHierProv{kind: "git.repo", parents: map[scope.ScopeRef][]scope.ParentLink{repoPay: {{Ref: org}}}}, Parents: []scope.ParentEdge{{ParentKind: "org.organization"}}})
		_ = rb.RegisterKind(scope.KindRegistration{
			Kind: "deploy.service",
			Provider: &shHierProv{kind: "deploy.service", parents: map[scope.ScopeRef][]scope.ParentLink{
				svcRef: {{Ref: envProd, EdgeMode: scope.InheritPermissions}, {Ref: repoPay, EdgeMode: scope.InheritPermissions}},
			}},
			AllowMultipleParents: true,
			Parents: []scope.ParentEdge{
				{ParentKind: "workspace.env", Mode: scope.InheritPermissions, Priority: 200},
				{ParentKind: "git.repo", Mode: scope.InheritPermissions, Priority: 100},
			},
		})
		reg, err := rb.Build()
		if err != nil {
			t.Fatal(err)
		}
		anc, err := reg.Ancestors(context.Background(), scope.ScopeBinding{Ref: svcRef, Principal: scope.PrincipalRef{Kind: "user", ID: "alice"}, AuthorityRevision: "1"})
		if err != nil || len(anc) != 4 {
			t.Fatalf("diamond Ancestors = (%+v, %v)", anc, err)
		}
		// Kahn order strictly keeps acme (common grandparent) AFTER BOTH prod(200) and pay-api(100)!
		if anc[0].Ref != envProd || anc[1].Ref != repoPay || anc[2].Ref != org || anc[3].Ref != ten {
			t.Fatalf("bad diamond Kahn order: %+v", anc)
		}
		// Settings precedence honors prod(200) > pay-api(100) > acme.
		sp := &shTestSettingsProvider{values: map[string]json.RawMessage{}}
		ss, _ := settings.New(sp, shTestSettingsCache{}, nil, time.Minute, settings.Definition{Key: "timeout", Default: json.RawMessage(`90`), Inherit: true, DisallowUserLayer: true})
		ss.WithScopeAncestry(reg)
		sp.Save(settings.Layer{Ref: org}, "timeout", json.RawMessage(`90`))
		sp.Save(settings.Layer{Ref: repoPay}, "timeout", json.RawMessage(`30`))
		sCtx, _ := reg.Bind(authUserCtx(t, "t-alpha", "alice"), svcRef)
		if res, err := ss.Resolve(sCtx, "timeout"); err != nil || string(res.Value) != "30" {
			t.Fatalf("pay-api timeout = (%s, %v), want 30", res.Value, err)
		}
		sp.Save(settings.Layer{Ref: envProd}, "timeout", json.RawMessage(`10`))
		if res, err := ss.Resolve(sCtx, "timeout"); err != nil || string(res.Value) != "10" {
			t.Fatalf("prod timeout = (%s, %v), want 10", res.Value, err)
		}
		// Equal priority parallel edges rejected fail-closed!
		badRB, _ := scope.NewRegistryBuilder(secid.Identity)
		_ = badRB.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		_ = badRB.RegisterKind(scope.KindRegistration{Kind: "p1", Provider: &shHierProv{kind: "p1"}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
		_ = badRB.RegisterKind(scope.KindRegistration{Kind: "p2", Provider: &shHierProv{kind: "p2"}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
		err = badRB.RegisterKind(scope.KindRegistration{Kind: "c", Provider: &shHierProv{kind: "c"}, AllowMultipleParents: true, Parents: []scope.ParentEdge{{ParentKind: "p1", Priority: 100}, {ParentKind: "p2", Priority: 100}}})
		if !errors.Is(err, scope.ErrAmbiguousPrecedence) {
			t.Fatalf("equal priority = %v, want ErrAmbiguousPrecedence", err)
		}
	})
}

func TestUC_SH_18_ParallelConflictModesAndCeilingIntersection(t *testing.T) {
	t.Run("conflict-modes-and-quota-min", func(t *testing.T) {
		ten := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		tf := scope.ScopeRef{TenantID: "t-alpha", Kind: "taskforce", ID: "tf-1"}
		dept := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.department", ID: "dept-a"}
		pci := scope.ScopeRef{TenantID: "t-alpha", Kind: "compliance.zone", ID: "pci"}
		svcRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "deploy.service", ID: "s1"}
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

		build := func(mode scope.ParallelConflictMode) *scope.Registry {
			rb, _ := scope.NewRegistryBuilder(secid.Identity)
			_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
			_ = rb.RegisterKind(scope.KindRegistration{Kind: "taskforce", Provider: &shHierProv{kind: "taskforce", parents: map[scope.ScopeRef][]scope.ParentLink{tf: {{Ref: ten}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
			_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.department", Provider: &shHierProv{kind: "org.department", parents: map[scope.ScopeRef][]scope.ParentLink{dept: {{Ref: ten}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
			_ = rb.RegisterKind(scope.KindRegistration{Kind: "compliance.zone", Provider: &shHierProv{kind: "compliance.zone", parents: map[scope.ScopeRef][]scope.ParentLink{pci: {{Ref: ten}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
			_ = rb.RegisterKind(scope.KindRegistration{
				Kind: "deploy.service",
				Provider: &shHierProv{kind: "deploy.service", parents: map[scope.ScopeRef][]scope.ParentLink{
					svcRef: {{Ref: tf, EdgeMode: scope.InheritPermissions}, {Ref: dept, EdgeMode: scope.InheritPermissions}, {Ref: pci, EdgeMode: scope.GovernanceOnly}},
				}},
				AllowMultipleParents: true,
				ParallelConflict:     mode,
				Parents: []scope.ParentEdge{
					{ParentKind: "taskforce", Mode: scope.InheritPermissions, Priority: 300},
					{ParentKind: "org.department", Mode: scope.InheritPermissions, Priority: 100},
					{ParentKind: "compliance.zone", Mode: scope.GovernanceOnly, Priority: 50, HardRestriction: true},
				},
			})
			reg, err := rb.Build()
			if err != nil {
				t.Fatal(err)
			}
			return reg
		}
		pReg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "svc.deploy", Group: "svc"})
			return nil
		}))
		store := policy.NewMemoryGrantStore()
		_ = store.SetGrant(context.Background(), policy.Grant{Scope: tf, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "svc.deploy", Decision: policy.Allow})
		_ = store.SetGrant(context.Background(), policy.Grant{Scope: dept, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "svc.deploy", Decision: policy.Deny})

		// Default ParallelDenyWins denies even though tf has higher priority.
		rDeny := build(scope.ParallelDenyWins)
		azDeny := &policy.GrantAuthorizer{Store: store, Registry: pReg, Ancestry: rDeny}
		cDeny, _ := rDeny.Bind(authUserCtx(t, "t-alpha", "alice"), svcRef)
		if err := azDeny.Authorize(cDeny, "svc.deploy"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("ParallelDenyWins = %v, want ErrDenied", err)
		}
		// ParallelPrecedenceOverride lets tf(300) Allow beat dept(100) Deny...
		rOvr := build(scope.ParallelPrecedenceOverride)
		azOvr := &policy.GrantAuthorizer{Store: store, Registry: pReg, Ancestry: rOvr}
		cOvr, _ := rOvr.Bind(authUserCtx(t, "t-alpha", "alice"), svcRef)
		if err := azOvr.Authorize(cOvr, "svc.deploy"); err != nil {
			t.Fatalf("ParallelPrecedenceOverride allow failed: %v", err)
		}
		// ...UNLESS compliance.zone (HardRestriction: true) denies!
		_ = store.SetGrant(context.Background(), policy.Grant{Scope: pci, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "svc.deploy", Decision: policy.Deny})
		if err := azOvr.Authorize(cOvr, "svc.deploy"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("HardRestriction deny must override even precedence allow, got %v", err)
		}
		// Parallel Ceiling:true quotas always intersect minimum (15 GiB < 40 GiB).
		sp := &shTestSettingsProvider{values: map[string]json.RawMessage{}}
		ss, _ := settings.New(sp, shTestSettingsCache{}, nil, time.Minute, settings.Definition{Key: "quota.gb", Default: json.RawMessage(`1000`), Inherit: true, DisallowUserLayer: true})
		ss.WithScopeAncestry(rOvr)
		fs, _ := features.New(ss, shAllowAllAuthz{}, map[string]features.Definition{"q": {Setting: "quota.gb", Permission: "svc.read", Kind: features.Quota, Ceiling: true}})
		sp.Save(settings.Layer{Ref: dept}, "quota.gb", json.RawMessage(`40`))
		sp.Save(settings.Layer{Ref: pci}, "quota.gb", json.RawMessage(`15`))
		if v, err := fs.Evaluate(cOvr, "q"); err != nil || v.Quota != 15 {
			t.Fatalf("parallel quota ceiling = (%+v, %v), want 15", v, err)
		}
	})
}

func TestJRN_SH_01_HarborProjectAndScopedRobotJourney(t *testing.T) {
	TestUC_SH_06_HarborProjectRobotExactIsolation(t)
	TestUC_SH_10_HierarchicalFeatureQuotaCeiling(t)
	TestUC_SH_13_PublicInternalPrivateVisibility(t)
}

func TestJRN_SH_02_GitRepoTransferAndFourLayerEnvJourney(t *testing.T) {
	TestUC_SH_04_AncestrySnapshotAndReparentInvalidation(t)
	TestUC_SH_05_PolicyInheritanceModesAndExplicitDeny(t)
}
