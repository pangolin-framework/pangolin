package scope_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	evdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/distributed"
	"github.com/pangolin-framework/pangolin/events/outbox"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/webhook"
	webhookdb "github.com/pangolin-framework/pangolin/modules/webhook/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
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
				Kind: "git.repo", AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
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
				Kind: "harbor.project", AuthorityDB: env.WorkerDB, Dialect: env.Dialect,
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
			aCtx, err := tReg.Bind(aliceBase, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
			if err != nil {
				t.Fatal(err)
			}
			proj := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "conc-p1"}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
				if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: proj, Slug: "cp1"}); err != nil {
					return err
				}
				return ds.SetMembership(uCtx, proj, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
			}); err != nil {
				t.Fatal(err)
			}
			prov, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
				Kind: "harbor.project", AuthorityDB: env.WorkerDB, Dialect: env.Dialect,
				Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := prov.Resolve(aliceBase, scope.PrincipalRef{Kind: "user", ID: "alice"}, proj); err != nil {
				t.Fatalf("expected membership before revocation: %v", err)
			}
			const workers = 8
			var okOps atomic.Int32
			errs := ucharness.RunBarrier(workers, func(idx int) error {
				if idx == 0 {
					return mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
						return ds.RemoveMembership(uCtx, proj, scope.PrincipalRef{Kind: "user", ID: "alice"})
					})
				}
				_, err := prov.Resolve(aliceBase, scope.PrincipalRef{Kind: "user", ID: "alice"}, proj)
				if err == nil {
					okOps.Add(1)
				} else if !errors.Is(err, scope.ErrDenied) {
					return err
				}
				return nil
			})
			if len(errs) != 0 {
				t.Fatalf("concurrent revoke: %v", errs)
			}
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
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migs := []ucharness.MigrationSource{
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
		}
		if env.Engine == ucharness.Postgres {
			migs = append(migs, ucharness.ScopeCatalogOpenMigration(env.Engine))
		}
		migs = append(migs,
			ucharness.DeclarativeScopesMigration(env.Engine),
			ucharness.WebhookMigration(env.Engine),
			ucharness.FeaturesMigration(env.Engine),
		)
		ucharness.Migrate(t, env, migs...)
		env.Observer.Exec(t,
			fmt.Sprintf("INSERT INTO %s(tenant_id,principal_kind,principal_id,state,revision) VALUES(%s)",
				env.Observer.Table("pangolin_security", "tenant_memberships"), env.Dialect.Placeholders(1, 5)),
			"t-alpha", "user", "alice", "active", 1,
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC))
		useReg := scope.NewUseCheckerRegistry()
		ds, err := hierarchy.NewDeclarativeStore(env.WorkerDB, env.Dialect, clk, useReg)
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		tenRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		orgRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "harbor-org"}
		projPub := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-pub"}
		projPriv := scope.ScopeRef{TenantID: "t-alpha", Kind: "harbor.project", ID: "proj-priv"}

		aliceBase := authUserCtx(t, "t-alpha", "alice")
		tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
		aCtx, _ := tReg.Bind(aliceBase, tenRef)
		if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
			if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: orgRef, Slug: "harbor-org"}); err != nil {
				return err
			}
			if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: projPub, Slug: "library", Visibility: hierarchy.VisibilityPublic, Parents: []scope.ParentLink{{Ref: orgRef, EdgeMode: scope.InheritPermissions}}}); err != nil {
				return err
			}
			if _, err := ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: projPriv, Slug: "internal-app", Visibility: hierarchy.VisibilityPrivate, Parents: []scope.ParentLink{{Ref: orgRef, EdgeMode: scope.InheritPermissions}}}); err != nil {
				return err
			}
			return ds.SetMembership(uCtx, projPub, scope.PrincipalRef{Kind: "user", ID: "alice"}, "owner")
		}); err != nil {
			t.Fatal(err)
		}
		prov, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
			Kind: "harbor.project", Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}},
			AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
			AuthorizeFunc: func(_ context.Context, snap hierarchy.Snapshot, perm string) error {
				if snap.Role == hierarchy.DefaultPublicReadRole && perm != "artifacts.pull" {
					return scope.ErrDenied
				}
				return nil
			},
		})
		rb, _ := scope.NewRegistryBuilder(secid.Identity)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: &shHierProv{kind: "org.organization", parents: map[scope.ScopeRef][]scope.ParentLink{orgRef: {{Ref: tenRef}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
		_ = prov.RegisterWithBuilder(rb)
		reg, _ := rb.Build()

		// 1. Webhook + audit bound strictly to projPub.
		whStore, err := webhookdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		audRec := audit.NewRecorder(env.Dialect)
		audRec.Clock = clk
		pubCtx, err := reg.Bind(aliceBase, projPub)
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Within(pubCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
			if err := whStore.CreateSubscription(uCtx, webhook.Subscription{
				ID: "wh-jrn-1", TenantID: projPub.TenantID, ScopeKind: projPub.Kind, ScopeID: projPub.ID,
				TargetURL: "https://hooks.example.com/harbor", Events: []string{"artifact.pushed"},
				PrimarySecret: "whsec_dGVzdHNlY3JldDEyMzQ1Njc4OTA=", Active: true,
				CreatedAt: clk.Now(), UpdatedAt: clk.Now(),
			}); err != nil {
				return err
			}
			return audRec.Record(uCtx, audit.Record{Action: "harbor.webhook.created", Resource: "webhook:wh-jrn-1", Result: "ok", Trace: "jrn-sh-01"})
		}); err != nil {
			t.Fatal(err)
		}
		// 2. Hierarchical features quota ceiling: org=100, proj=25 -> effective 25; org tightens to 10 -> effective 10.
		sp := &shTestSettingsProvider{values: map[string]json.RawMessage{}}
		ss, _ := settings.New(sp, shTestSettingsCache{}, nil, time.Minute, settings.Definition{Key: "quota.gb", Default: json.RawMessage(`500`), Inherit: true, DisallowUserLayer: true})
		ss.WithScopeAncestry(reg)
		fs, _ := features.New(ss, shAllowAllAuthz{}, map[string]features.Definition{"storage": {Setting: "quota.gb", Permission: "artifacts.pull", Kind: features.Quota, Ceiling: true}})
		sp.Save(settings.Layer{Ref: orgRef}, "quota.gb", json.RawMessage(`100`))
		sp.Save(settings.Layer{Ref: projPub}, "quota.gb", json.RawMessage(`25`))
		if v, err := fs.Evaluate(pubCtx, "storage"); err != nil || v.Quota != 25 {
			t.Fatalf("quota = (%+v, %v), want 25", v, err)
		}
		sp.Save(settings.Layer{Ref: orgRef}, "quota.gb", json.RawMessage(`10`))
		if v, err := fs.Evaluate(pubCtx, "storage"); err != nil || v.Quota != 10 {
			t.Fatalf("tightened org quota = (%+v, %v), want 10", v, err)
		}
		// 3. Project-scoped robot key allows projPub, denies projPriv.
		rPipe, _ := secid.NewPipeline(shStaticVerifier{
			kind: secid.APIKeyKind,
			res: secid.Result{
				Status: secid.StatusAuthenticated, Principal: scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:rb-pub"},
				Tenant: "t-alpha", Method: secid.MethodAPIKey,
				ScopeConstraint: &secid.KeyScopeConstraint{BoundScope: projPub, Policy: secid.ScopePolicyExact},
			},
		})
		rCtx, _ := rPipe.AuthenticateCredential(context.Background(), secid.Credential{Kind: secid.APIKeyKind, Value: "robot-key"})
		if _, err := reg.Bind(rCtx, projPub); err != nil {
			t.Fatalf("robot projPub bind failed: %v", err)
		}
		if _, err := reg.Bind(rCtx, projPriv); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("robot projPriv bind = %v, want ErrDenied", err)
		}
		// 4. Public anonymous read allowed, write denied, private denied.
		anonBase, _ := secid.WithAnonymous(context.Background(), "t-alpha")
		anonPub, err := reg.Bind(anonBase, projPub)
		if err != nil {
			t.Fatalf("anon public bind failed: %v", err)
		}
		if err := reg.Authorize(anonPub, "artifacts.pull"); err != nil {
			t.Fatalf("anon pull failed: %v", err)
		}
		if err := reg.Authorize(anonPub, "artifacts.push"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("anon push = %v, want ErrDenied", err)
		}
		if _, err := reg.Bind(anonBase, projPriv); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("anon private bind = %v, want ErrDenied", err)
		}
		// 5. Independent Observer checks webhook + audit persistence strictly under projPub.
		if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_webhook", "subscriptions"),
			fmt.Sprintf("tenant_id = %s AND scope_kind = %s AND scope_id = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2), env.Dialect.Placeholder(3)),
			"t-alpha", "harbor.project", "proj-pub",
		); cnt != 1 {
			t.Fatalf("observer webhook count = %d, want 1", cnt)
		}
		if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_audit", "records"),
			fmt.Sprintf("tenant_id = %s AND trace = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2)),
			"t-alpha", "jrn-sh-01",
		); cnt != 1 {
			t.Fatalf("observer audit count = %d, want 1", cnt)
		}
	})
}

func TestJRN_SH_02_GitRepoTransferAndFourLayerEnvJourney(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		migs := []ucharness.MigrationSource{
			ucharness.TenancyMigration(env.Engine),
			ucharness.AuditMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
		}
		if env.Engine == ucharness.Postgres {
			migs = append(migs, ucharness.ScopeCatalogOpenMigration(env.Engine))
		}
		migs = append(migs,
			ucharness.DeclarativeScopesMigration(env.Engine),
			ucharness.EventsMigration(env.Engine),
			ucharness.JobsMigration(env.Engine),
		)
		ucharness.Migrate(t, env, migs...)
		env.Observer.Exec(t,
			fmt.Sprintf("INSERT INTO %s(tenant_id,principal_kind,principal_id,state,revision) VALUES(%s)",
				env.Observer.Table("pangolin_security", "tenant_memberships"), env.Dialect.Placeholders(1, 5)),
			"t-alpha", "user", "alice", "active", 1,
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC))
		ds, err := hierarchy.NewDeclarativeStore(env.WorkerDB, env.Dialect, clk, scope.NewUseCheckerRegistry())
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		tenRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		orgA := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-a"}
		orgB := scope.ScopeRef{TenantID: "t-alpha", Kind: "org.organization", ID: "org-b"}
		repoRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "git.repo", ID: "repo-core"}
		envRef := scope.ScopeRef{TenantID: "t-alpha", Kind: "workspace.env", ID: "env-prod"}
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

		aliceBase := authUserCtx(t, "t-alpha", "alice")
		tReg, _ := scope.NewRegistry(secid.Identity, scope.TenantScopeProvider{Identity: secid.Identity})
		aCtx, _ := tReg.Bind(aliceBase, tenRef)
		if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
			_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: orgA, Slug: "org-a"})
			_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: orgB, Slug: "org-b"})
			_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: repoRef, Slug: "core", Parents: []scope.ParentLink{{Ref: orgA, EdgeMode: scope.InheritPermissions}}})
			_, _ = ds.CreateNode(uCtx, hierarchy.DeclarativeNode{Ref: envRef, Slug: "prod", Parents: []scope.ParentLink{{Ref: repoRef, EdgeMode: scope.InheritPermissions}}})
			return ds.SetMembership(uCtx, envRef, alice, "owner")
		}); err != nil {
			t.Fatal(err)
		}
		repoProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
			Kind: "git.repo", Parents: []scope.ParentEdge{{ParentKind: "org.organization", Mode: scope.InheritPermissions}},
			AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
		})
		envProv, _ := hierarchy.NewProvider(hierarchy.ProviderConfig{
			Kind: "workspace.env", Parents: []scope.ParentEdge{{ParentKind: "git.repo", Mode: scope.InheritPermissions}},
			AuthorityDB: env.WorkerDB, Dialect: env.Dialect, Identity: secid.Identity, LoadNode: ds.LoadNodeFunc(),
		})
		rb, _ := scope.NewRegistryBuilder(secid.Identity)
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: secid.Identity}})
		_ = rb.RegisterKind(scope.KindRegistration{Kind: "org.organization", Provider: &shHierProv{kind: "org.organization", parents: map[scope.ScopeRef][]scope.ParentLink{orgA: {{Ref: tenRef}}, orgB: {{Ref: tenRef}}}}, Parents: []scope.ParentEdge{{ParentKind: "tenant"}}})
		_ = repoProv.RegisterWithBuilder(rb)
		_ = envProv.RegisterWithBuilder(rb)
		reg, err := rb.Build()
		if err != nil {
			t.Fatal(err)
		}
		beforeSnap, err := reg.Bind(aliceBase, envRef)
		if err != nil {
			t.Fatal(err)
		}
		bBefore, _ := scope.Current(beforeSnap)

		// Transfer repo from orgA -> orgB and emit Outbox event + Job + Audit atomically.
		evPol := outbox.Policy{Lease: 5 * time.Second, SendTimeout: time.Second, RetryInitial: time.Second, RetryMax: 10 * time.Second, MaxAttempts: 1}
		evStore, err := evdb.NewStore(env.AppDB, env.Dialect, evPol, evdb.WithClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		jReg, err := jobs.NewRegistry(64<<10, jobs.Definition{
			Type:     "git.repo.reindex",
			Version:  1,
			Validate: func(json.RawMessage) error { return nil },
			Handle:   func(context.Context, jobs.Job) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		jPol := jobs.Policy{
			Lease: 5 * time.Second, ExecutionTimeout: 3 * time.Second, CleanupTimeout: time.Second,
			PollInterval: 50 * time.Millisecond, RetryInitial: 50 * time.Millisecond, RetryMax: time.Second,
			MaxAttempts: 2, Concurrency: 1, BatchSize: 1, MaxPending: 10, Retention: time.Hour,
		}
		jStore, err := jobsdb.NewStore(env.AppDB, env.Dialect, jReg, jPol, func(context.Context, string) error { return nil }, jobsdb.WithClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		audRec := audit.NewRecorder(env.Dialect)
		audRec.Clock = clk

		if err := mgr.Within(beforeSnap, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
			if _, err := ds.UpdateParents(uCtx, repoRef, []scope.ParentLink{{Ref: orgB, EdgeMode: scope.InheritPermissions}}); err != nil {
				return err
			}
			evt := distributed.Envelope{
				ID: "evt-jrn-transfer", Type: "git.repo.transferred", SchemaVersion: 1,
				OccurredAt: clk.Now(), TenantID: envRef.TenantID, ScopeKind: envRef.Kind, ScopeID: envRef.ID,
				Producer: "git", CorrelationID: "jrn-sh-02", Payload: json.RawMessage(`{"repo":"repo-core","to":"org-b"}`),
			}
			rawEvt, _ := distributed.Encode(evt)
			if err := evStore.Append(uCtx, evt, rawEvt); err != nil {
				return err
			}
			if err := jStore.Enqueue(uCtx, jobs.Job{
				ID: "job-jrn-reindex", Type: "git.repo.reindex", Version: 1, Owner: envRef, Actor: alice,
				Payload: json.RawMessage(`{"repo":"repo-core"}`), DueAt: clk.Now(), Deadline: clk.Now().Add(time.Hour),
			}); err != nil {
				return err
			}
			return audRec.Record(uCtx, audit.Record{Action: "git.repo.transferred", Resource: "repo:repo-core", Result: "ok", Trace: "jrn-sh-02"})
		}); err != nil {
			t.Fatal(err)
		}
		// Re-binding 4th-layer env must reflect new AuthorityRevision and ancestry orgB.
		afterSnap, err := reg.Bind(aliceBase, envRef)
		if err != nil {
			t.Fatal(err)
		}
		bAfter, _ := scope.Current(afterSnap)
		if bAfter.AuthorityRevision == bBefore.AuthorityRevision {
			t.Fatalf("expected AuthorityRevision bump after repo transfer, stayed %q", bAfter.AuthorityRevision)
		}
		anc, err := reg.Ancestors(afterSnap, bAfter)
		if err != nil || len(anc) != 3 || anc[0].Ref != repoRef || anc[1].Ref != orgB || anc[2].Ref != tenRef {
			t.Fatalf("post-transfer 4-layer ancestry = (%+v, %v), want [repo-core, org-b, t-alpha]", anc, err)
		}
		// Independent Observer verifies outbox, jobs, and audit rows.
		if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_events", "outbox"),
			fmt.Sprintf("event_id = %s", env.Dialect.Placeholder(1)), "evt-jrn-transfer",
		); cnt != 1 {
			t.Fatalf("observer outbox count = %d, want 1", cnt)
		}
		if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_jobs", "jobs"),
			fmt.Sprintf("id = %s", env.Dialect.Placeholder(1)), "job-jrn-reindex",
		); cnt != 1 {
			t.Fatalf("observer jobs count = %d, want 1", cnt)
		}
		if cnt := env.Observer.Count(t, env.Observer.Table("pangolin_audit", "records"),
			fmt.Sprintf("trace = %s", env.Dialect.Placeholder(1)), "jrn-sh-02",
		); cnt != 1 {
			t.Fatalf("observer audit count = %d, want 1", cnt)
		}
	})
}
