package externalauthz_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/decisions"
	policybridge "github.com/pangolin-framework/pangolin/modules/decisions/policy"
	"github.com/pangolin-framework/pangolin/modules/externalcred"
	ecdb "github.com/pangolin-framework/pangolin/modules/externalcred/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func ciRegistry(t *testing.T) *policy.Registry {
	t.Helper()
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.Add(policy.PermissionDefinition{Code: "ci.repo.read", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
			b.Add(policy.PermissionDefinition{Code: "ci.build.trigger", Group: "ci", Parent: "ci.repo.read", AllowedScopeKinds: []string{"git.repo"}})
			b.Add(policy.PermissionDefinition{Code: "ci.deploy.prod", Group: "ci", Parent: "ci.build.trigger", AllowedScopeKinds: []string{"git.repo"}})
			return nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func fixedID(pr scope.PrincipalRef, tenant string) scope.IdentityReader {
	return func(context.Context) (scope.PrincipalRef, string, bool) {
		return pr, tenant, true
	}
}

func TestUC_EXT_01_DynamicRoleTemplateMappingAndEffectivePermissions(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "repo-1"}
	store := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	_, _ = store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "t1", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Writer"})
	_ = store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.repo.read", Decision: policy.Allow})
	_ = store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.build.trigger", Decision: policy.Allow})
	ga := &policy.GrantAuthorizer{Store: store, Registry: ciRegistry(t)}
	var fetches atomic.Int64
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind: "git.repo", Identity: fixedID(alice, "t1"), Permissions: ga, Clock: clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			fetches.Add(1)
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"git.writer"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ga.RoleResolvers = []policy.RoleResolver{prov}
	sreg, _ := scope.NewRegistry(fixedID(alice, "t1"), prov)
	bound, err := sreg.Bind(kcache.WithRequestMemo(ctx), repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("happy-single-fetch-effective-permissions", func(t *testing.T) {
		perms, err := ga.EffectivePermissions(bound)
		if err != nil || !slices.Equal(perms, []string{"ci.build.trigger", "ci.repo.read"}) || fetches.Load() != 1 {
			t.Fatalf("perms=%v err=%v fetches=%d", perms, err, fetches.Load())
		}
	})
	t.Run("negative-ungranted-permission-denied", func(t *testing.T) {
		if err := sreg.Authorize(bound, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("expected ErrDenied, got %v", err)
		}
	})
	t.Run("boundary-second-authorize-reuses-request-memo-without-refetch", func(t *testing.T) {
		if err := sreg.Authorize(bound, "ci.repo.read"); err != nil {
			t.Fatalf("expected ci.repo.read allowed, got %v", err)
		}
		if err := sreg.Authorize(bound, "ci.build.trigger"); err != nil {
			t.Fatalf("expected ci.build.trigger allowed, got %v", err)
		}
		if fetches.Load() != 1 {
			t.Fatalf("expected request memo reuse with 1 fetch, got %d", fetches.Load())
		}
	})
}

func TestUC_EXT_02_ExternalAllowCannotOverrideLocalDenies(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-deny"}
	store := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	ga := &policy.GrantAuthorizer{Store: store, Registry: ciRegistry(t)}
	prov, _ := external.NewProvider(external.ProviderConfig{
		Kind: "git.repo", Identity: fixedID(alice, "t1"), Permissions: ga, Clock: clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{
				Ref: ref, State: "active", Roles: []string{"git.admin"},
				Decisions: map[string]policy.Decision{"ci.repo.read": policy.Allow, "ci.build.trigger": policy.Allow, "ci.deploy.prod": policy.Allow},
			}, nil
		},
	})
	ga.RoleResolvers = []policy.RoleResolver{prov}
	ga.RuleEvaluators = []policy.RuleEvaluator{prov}
	sreg, _ := scope.NewRegistry(fixedID(alice, "t1"), prov)
	bound, _ := sreg.Bind(ctx, repo)

	t.Run("negative-user-deny", func(t *testing.T) {
		_ = store.SetGrant(ctx, policy.Grant{Scope: repo, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "ci.deploy.prod", Decision: policy.Deny})
		if err := sreg.Authorize(bound, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("user deny must beat external allow: %v", err)
		}
	})
	t.Run("negative-tenant-and-parent-deny", func(t *testing.T) {
		_ = store.SetGrant(ctx, policy.Grant{Scope: repo, Provider: policy.ProviderTenant, ProviderKey: "t1", Permission: "ci.build.trigger", Decision: policy.Deny})
		if err := sreg.Authorize(bound, "ci.build.trigger"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("tenant deny must beat external allow: %v", err)
		}
		if err := sreg.Authorize(bound, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("parent deny must block child: %v", err)
		}
	})
	t.Run("negative-system-deny", func(t *testing.T) {
		_ = store.SetGrant(ctx, policy.Grant{Scope: scope.ScopeRef{}, Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "ci.repo.read", Decision: policy.Deny})
		if err := sreg.Authorize(bound, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("system deny must beat external allow: %v", err)
		}
	})
}

type ucAPIKeyVerifier struct {
	principal scope.PrincipalRef
	tenant    string
	ref       scope.ScopeRef
	allowed   map[string]bool
	member    scope.MembershipChecker
}

func (v ucAPIKeyVerifier) Kind() string { return identity.APIKeyKind }
func (v ucAPIKeyVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status: identity.StatusAuthenticated, Principal: v.principal, Tenant: v.tenant, Method: identity.MethodAPIKey,
		Delegation: &identity.KeyDelegation{
			ID: "key-1", Scope: v.ref,
			Check: func(ctx context.Context, perm string) error {
				if !v.allowed[perm] {
					return scope.ErrDenied
				}
				if v.member != nil {
					if _, err := v.member.CheckMembership(ctx, v.principal, v.ref); err != nil {
						return err
					}
				}
				return nil
			},
		},
	}, nil
}

func TestUC_EXT_03_EscapeHatchRequiresReasonAndEnforcesGuardrails(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-esc"}
	t.Run("negative-missing-reason-rejected", func(t *testing.T) {
		if _, err := external.NewProvider(external.ProviderConfig{
			Kind: "git.repo",
			FetchAuthority: func(context.Context, scope.PrincipalRef, scope.ScopeRef) (external.ExternalSnapshot, error) {
				return external.ExternalSnapshot{}, nil
			},
			CustomAuthorizeEscapeHatch: func(context.Context, external.ExternalSnapshot, string) error { return nil },
		}); !errors.Is(err, scope.ErrInvalid) {
			t.Fatalf("expected ErrInvalid, got %v", err)
		}
	})
	t.Run("negative-delegation-and-restrictions-still-enforced", func(t *testing.T) {
		store := policy.NewMemoryGrantStore()
		_ = store.SetGrant(context.Background(), policy.Grant{Scope: repo, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "ci.repo.read", Decision: policy.Deny})
		prov, err := external.NewProvider(external.ProviderConfig{
			Kind: "git.repo", Identity: identity.Identity, Restrictions: &policy.GrantAuthorizer{Store: store, Registry: ciRegistry(t)}, Clock: clk,
			CustomAuthorizeReason:      "legacy test",
			CustomAuthorizeEscapeHatch: func(context.Context, external.ExternalSnapshot, string) error { return nil },
			FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
				return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		pipe, _ := identity.NewPipeline(ucAPIKeyVerifier{principal: alice, tenant: "t1", ref: repo, allowed: map[string]bool{"ci.repo.read": true}})
		ctx, err := pipe.AuthenticateCredential(context.Background(), identity.Credential{Kind: identity.APIKeyKind, Value: "k"})
		if err != nil {
			t.Fatal(err)
		}
		sreg, _ := scope.NewRegistry(identity.Identity, prov)
		bound, err := sreg.Bind(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		if err := sreg.Authorize(bound, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("delegation ceiling must deny: %v", err)
		}
		if err := sreg.Authorize(bound, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("local user deny must block escape hatch: %v", err)
		}
	})
	t.Run("happy-escape-hatch-with-reason-allows-permitted-action-when-unrestricted", func(t *testing.T) {
		prov, err := external.NewProvider(external.ProviderConfig{
			Kind: "git.repo", Identity: fixedID(alice, "t1"), Clock: clk,
			CustomAuthorizeReason: "legacy-acl-audit",
			Restrictions:          &policy.GrantAuthorizer{Store: policy.NewMemoryGrantStore(), Registry: ciRegistry(t)},
			CustomAuthorizeEscapeHatch: func(_ context.Context, _ external.ExternalSnapshot, perm string) error {
				if perm == "ci.repo.read" {
					return nil
				}
				return scope.ErrDenied
			},
			FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
				return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		sreg, _ := scope.NewRegistry(fixedID(alice, "t1"), prov)
		bound, err := sreg.Bind(context.Background(), repo)
		if err != nil {
			t.Fatal(err)
		}
		if err := sreg.Authorize(bound, "ci.repo.read"); err != nil {
			t.Fatalf("expected escape hatch to allow ci.repo.read, got %v", err)
		}
		if err := sreg.Authorize(bound, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("expected escape hatch to deny ci.deploy.prod, got %v", err)
		}
	})
}

func TestUC_EXT_04_UpstreamOutage503AndNoStaleL2Fallback(t *testing.T) {
	t.Run("negative-expired-l2-outage-503", func(t *testing.T) {
		clk := clock.NewSentinelFake()
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-outage"}
		l2, _ := kcache.NewMemory(64, clk)
		var down atomic.Bool
		prov, _ := external.NewProvider(external.ProviderConfig{
			Kind: "git.repo", Identity: fixedID(alice, "t1"), Cache: l2, CacheTTL: 5 * time.Second, Clock: clk,
			FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
				if down.Load() {
					return external.ExternalSnapshot{}, external.HTTPStatusError{StatusCode: http.StatusServiceUnavailable}
				}
				return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
			},
		})
		if _, err := prov.Resolve(context.Background(), alice, repo); err != nil {
			t.Fatal(err)
		}
		clk.Advance(6 * time.Second)
		down.Store(true)
		if _, err := prov.Resolve(context.Background(), alice, repo); !errors.Is(err, scope.ErrAuthorityUnavailable) {
			t.Fatalf("expired L2 + 503 must return ErrAuthorityUnavailable, got %v", err)
		}
	})
	t.Run("happy-fresh-l2-hit-serves-without-upstream-call", func(t *testing.T) {
		clk := clock.NewSentinelFake()
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-l2-hit"}
		l2, _ := kcache.NewMemory(64, clk)
		var down atomic.Bool
		var fetches atomic.Int64
		prov, _ := external.NewProvider(external.ProviderConfig{
			Kind: "git.repo", Identity: fixedID(alice, "t1"), Cache: l2, CacheTTL: 5 * time.Second, Clock: clk,
			FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
				fetches.Add(1)
				if down.Load() {
					return external.ExternalSnapshot{}, external.HTTPStatusError{StatusCode: http.StatusServiceUnavailable}
				}
				return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
			},
		})
		if _, err := prov.Resolve(context.Background(), alice, repo); err != nil {
			t.Fatal(err)
		}
		clk.Advance(2 * time.Second)
		down.Store(true)
		if _, err := prov.Resolve(context.Background(), alice, repo); err != nil {
			t.Fatalf("fresh L2 hit must serve without upstream call, got %v", err)
		}
		if fetches.Load() != 1 {
			t.Fatalf("expected 1 fetch on fresh L2 hit, got %d", fetches.Load())
		}
	})
	t.Run("boundary-429-and-network-error-classify-as-authority-unavailable", func(t *testing.T) {
		clk := clock.NewSentinelFake()
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-429"}
		for _, ferr := range []error{
			external.HTTPStatusError{StatusCode: http.StatusTooManyRequests},
			context.DeadlineExceeded,
		} {
			prov, _ := external.NewProvider(external.ProviderConfig{
				Kind: "git.repo", Identity: fixedID(alice, "t1"), Clock: clk,
				FetchAuthority: func(context.Context, scope.PrincipalRef, scope.ScopeRef) (external.ExternalSnapshot, error) {
					return external.ExternalSnapshot{}, ferr
				},
			})
			if _, err := prov.Resolve(context.Background(), alice, repo); !errors.Is(err, scope.ErrAuthorityUnavailable) {
				t.Fatalf("error %v must classify as ErrAuthorityUnavailable, got %v", ferr, err)
			}
		}
	})
}

func TestUC_EXT_05_Upstream401403404ConvergeToDenied(t *testing.T) {
	t.Run("negative-401-403-404-denied", func(t *testing.T) {
		clk := clock.NewSentinelFake()
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-priv"}
		for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
			prov, _ := external.NewProvider(external.ProviderConfig{
				Kind: "git.repo", Identity: fixedID(alice, "t1"), Clock: clk,
				FetchAuthority: func(context.Context, scope.PrincipalRef, scope.ScopeRef) (external.ExternalSnapshot, error) {
					return external.ExternalSnapshot{}, external.HTTPStatusError{StatusCode: code}
				},
			})
			if _, err := prov.Resolve(context.Background(), alice, repo); !errors.Is(err, scope.ErrDenied) {
				t.Fatalf("status %d must converge to ErrDenied, got %v", code, err)
			}
		}
	})
	t.Run("happy-200-active-snapshot-resolves-cleanly", func(t *testing.T) {
		clk := clock.NewSentinelFake()
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-ok"}
		prov, _ := external.NewProvider(external.ProviderConfig{
			Kind: "git.repo", Identity: fixedID(alice, "t1"), Clock: clk,
			FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
				return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
			},
		})
		binding, err := prov.Resolve(context.Background(), alice, repo)
		if err != nil || binding.AuthorityRevision == "" {
			t.Fatalf("expected valid binding with AuthorityRevision, got (%+v, %v)", binding, err)
		}
	})
	t.Run("boundary-401-403-404-errors-are-not-classified-as-unavailable", func(t *testing.T) {
		for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
			err := external.ClassifyUpstreamError(code, nil)
			if !errors.Is(err, scope.ErrDenied) || errors.Is(err, scope.ErrAuthorityUnavailable) {
				t.Fatalf("status %d classified as %v, want ErrDenied only", code, err)
			}
		}
	})
}

type ucNopRes struct{}
type ucNopTx struct{}

func (ucNopTx) Commit(context.Context) error   { return nil }
func (ucNopTx) Rollback(context.Context) error { return nil }
func (ucNopRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, ucNopTx{}, nil
}

func TestUC_EXT_06_FreshnessWindowAndForbidFetchInWriteTx(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-fw"}
	var calls atomic.Int64
	prov, _ := external.NewProvider(external.ProviderConfig{
		Kind: "git.repo", Identity: fixedID(alice, "t1"), Clock: clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			calls.Add(1)
			return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
		},
	})
	sreg, _ := scope.NewRegistry(fixedID(alice, "t1"), prov)
	bound, _ := sreg.Bind(kcache.WithRequestMemo(context.Background()), repo)
	t.Run("happy-freshness-window-single-fetch", func(t *testing.T) {
		if _, err := scope.Admit(scope.WithLiveAuthority(bound)); err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 1 {
			t.Fatalf("expected 1 call within freshness window, got %d", calls.Load())
		}
	})
	t.Run("negative-write-tx-forbids-sync-fetch", func(t *testing.T) {
		mgr, _ := uow.NewManager(ucNopRes{}, uow.DefaultOptions{
			DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2,
		})
		err := mgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
			_, rerr := prov.ResolveRoles(txCtx, scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "unfetched"}, alice)
			return rerr
		})
		if !errors.Is(err, scope.ErrAuthorityUnavailable) {
			t.Fatalf("expected ForbidFetchInWriteTx ErrAuthorityUnavailable, got %v", err)
		}
	})
	t.Run("boundary-expired-freshness-window-refetches-on-live-admit", func(t *testing.T) {
		clk.Advance(external.DefaultRequestFreshnessWindow + time.Second)
		if _, err := scope.Admit(scope.WithLiveAuthority(bound)); err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected refetch after freshness window expired, got %d", calls.Load())
		}
	})
}

func TestUC_EXT_07_SQLiteRoleTemplatePrecedenceAndTargetScopeValidation(t *testing.T) {
	t.Run("happy-three-layer-override-and-target-scope-validation", func(t *testing.T) {
		ctx := context.Background()
		clk := clock.NewSentinelFake()
		res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tpl.db"), MaxOpen: 1})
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
		store.Clock = clk
		cache, _ := kcache.NewMemory(256, clk)
		cached, _ := policy.NewCachedGrantStore(store, cache)
		reg := ciRegistry(t)
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
		repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
		for _, p := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage} {
			_ = cached.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: p, Decision: policy.Allow})
		}
		mgr, _ := policy.NewManager(cached, reg, nil)
		tctx, _ := scope.NewTenantResolver(fixedID(alice, "t1")).Bind(ctx, t1)
		if _, err := mgr.CreateRoleTemplate(tctx, "git.repo", "writer", "Writer", ""); err != nil {
			t.Fatal(err)
		}
		_, _ = store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "", TargetScopeKind: "git.repo", ID: "writer", Name: "Writer"})
		_ = store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "", TargetScopeKind: "git.repo", RoleID: "writer", Permission: "ci.deploy.prod", Decision: policy.Allow})
		if err := mgr.SetTemplateGrant(tctx, "git.repo", "writer", "ci.deploy.prod", policy.Deny); err != nil {
			t.Fatal(err)
		}
		ga := &policy.GrantAuthorizer{
			Store:    cached,
			Registry: reg,
			RoleResolvers: []policy.RoleResolver{policy.RoleResolverFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
				return []string{"writer"}, nil
			})},
		}
		if err := ga.AuthorizePrincipal(ctx, repo, alice, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("tenant template must override system default: %v", err)
		}
		_ = cached.SetGrant(ctx, policy.Grant{Scope: repo, Provider: policy.ProviderRole, ProviderKey: "writer", Permission: "ci.deploy.prod", Decision: policy.Allow})
		if err := ga.AuthorizePrincipal(ctx, repo, alice, "ci.deploy.prod"); err != nil {
			t.Fatalf("instance grant must override tenant template: %v", err)
		}
	})
	t.Run("negative-invalid-target-scope-kind-rejected", func(t *testing.T) {
		ctx := context.Background()
		clk := clock.NewSentinelFake()
		res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tpl-neg.db"), MaxOpen: 1})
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
		store.Clock = clk
		reg := ciRegistry(t)
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
		for _, p := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage} {
			_ = store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: p, Decision: policy.Allow})
		}
		mgr, _ := policy.NewManager(store, reg, nil)
		tctx, _ := scope.NewTenantResolver(fixedID(alice, "t1")).Bind(ctx, t1)
		if _, err := mgr.CreateRoleTemplate(tctx, "*", "bad", "Bad", ""); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("wildcard target_scope_kind must fail ErrInvalid, got %v", err)
		}
		if _, err := mgr.CreateRoleTemplate(tctx, "", "bad", "Bad", ""); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("empty target_scope_kind must fail ErrInvalid, got %v", err)
		}
		if _, err := mgr.CreateRoleTemplate(tctx, "org.organization", "other", "Other", ""); err != nil {
			t.Fatal(err)
		}
		if err := mgr.SetTemplateGrant(tctx, "org.organization", "other", "ci.deploy.prod", policy.Allow); !errors.Is(err, policy.ErrInvalid) {
			t.Fatalf("mismatched permission target_scope_kind must fail ErrInvalid, got %v", err)
		}
	})
	t.Run("boundary-static-system-template-protected-from-delete", func(t *testing.T) {
		ctx := context.Background()
		clk := clock.NewSentinelFake()
		res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "tpl-bnd.db"), MaxOpen: 1})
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
		store.Clock = clk
		reg := ciRegistry(t)
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		t1 := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
		repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
		for _, p := range []string{policy.PermissionPermissionsRead, policy.PermissionPermissionsManage} {
			_ = store.SetGrant(ctx, policy.Grant{Scope: t1, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: p, Decision: policy.Allow})
		}
		if _, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "", TargetScopeKind: "git.repo", ID: "static-ro", Name: "Static RO", IsStatic: true}); err != nil {
			t.Fatal(err)
		}
		if err := store.DeleteRoleTemplate(ctx, "", "git.repo", "static-ro"); !errors.Is(err, policy.ErrStaticRole) {
			t.Fatalf("expected ErrStaticRole deleting static template, got %v", err)
		}
		mgr, _ := policy.NewManager(store, reg, nil)
		tctx, _ := scope.NewTenantResolver(fixedID(alice, "t1")).Bind(ctx, t1)
		if _, err := store.CreateRoleTemplate(ctx, policy.RoleTemplate{TenantID: "", TargetScopeKind: "git.repo", ID: "tpl-fb", Name: "Fallback"}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetTemplateGrant(ctx, policy.RoleTemplateGrant{TenantID: "", TargetScopeKind: "git.repo", RoleID: "tpl-fb", Permission: "ci.repo.read", Decision: policy.Allow}); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.CreateRoleTemplate(tctx, "git.repo", "tpl-fb", "Tenant Fallback", ""); err != nil {
			t.Fatal(err)
		}
		if err := mgr.SetTemplateGrant(tctx, "git.repo", "tpl-fb", "ci.repo.read", policy.Deny); err != nil {
			t.Fatal(err)
		}
		ga := &policy.GrantAuthorizer{
			Store:    store,
			Registry: reg,
			RoleResolvers: []policy.RoleResolver{policy.RoleResolverFunc(func(context.Context, scope.ScopeRef, scope.PrincipalRef) ([]string, error) {
				return []string{"tpl-fb"}, nil
			})},
		}
		if err := ga.AuthorizePrincipal(ctx, repo, alice, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("tenant override must deny before delete, got %v", err)
		}
		if err := mgr.DeleteRoleTemplate(tctx, "git.repo", "tpl-fb"); err != nil {
			t.Fatal(err)
		}
		if err := ga.AuthorizePrincipal(ctx, repo, alice, "ci.repo.read"); err != nil {
			t.Fatalf("expected fallback to system template grant after deleting tenant override, got %v", err)
		}
	})
}

func TestUC_EXT_08_CreatorBoundAPIKeyRevokedWithExternalAuthority(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-ak"}
	var hasAccess atomic.Bool
	hasAccess.Store(true)
	prov, _ := external.NewProvider(external.ProviderConfig{
		Kind: "git.repo", Identity: identity.Identity, Clock: clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			if !hasAccess.Load() {
				return external.ExternalSnapshot{}, external.HTTPStatusError{StatusCode: http.StatusForbidden}
			}
			return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
		},
	})
	pipe, _ := identity.NewPipeline(ucAPIKeyVerifier{
		principal: alice, tenant: "t1", ref: repo, allowed: map[string]bool{"ci.build.trigger": true}, member: prov,
	})
	ctx, err := pipe.AuthenticateCredential(context.Background(), identity.Credential{Kind: identity.APIKeyKind, Value: "ak"})
	if err != nil {
		t.Fatal(err)
	}
	sreg, _ := scope.NewRegistry(identity.Identity, prov)
	bound, err := sreg.Bind(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("happy-active-delegation", func(t *testing.T) {
		if err := identity.CheckDelegation(bound, "ci.build.trigger"); err != nil {
			t.Fatalf("expected active delegation allowed: %v", err)
		}
	})
	t.Run("negative-revoked-external-membership", func(t *testing.T) {
		hasAccess.Store(false)
		if err := identity.CheckDelegation(bound, "ci.build.trigger"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("revoked external membership must break delegation immediately: %v", err)
		}
	})
	t.Run("boundary-unpermitted-action-denied-even-while-active", func(t *testing.T) {
		hasAccess.Store(true)
		if err := identity.CheckDelegation(bound, "ci.build.trigger"); err != nil {
			t.Fatalf("expected active allowed permission to pass, got %v", err)
		}
		if err := identity.CheckDelegation(bound, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("expected unpermitted action denied even while active, got %v", err)
		}
	})
}

func TestUC_EXT_09_ExternalCredEncryptionRedactionAndDeletionHook(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ec.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	mrun, _ := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{"externalcred": ecdb.MigrationsFor(d.Engine)}), 4980002, 5000000)
	if err := mrun.Apply(ctx, []migration.ModuleMigrations{{Module: "externalcred", Directory: "externalcred"}}); err != nil {
		t.Fatal(err)
	}
	store, _ := ecdb.NewStore(res.Pool(), d)
	store.Clock = clk
	memRing, _ := keyring.NewMemoryStore()
	ring, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	enc, _ := keyring.NewAESGCMEncryptor(ring, true)
	svc, _ := externalcred.NewService(externalcred.Config{Store: store, Encryptor: enc, Clock: clk})
	_, _ = svc.CreateConnection(ctx, externalcred.ConnectionInput{
		TenantID: "t1", ConnectionID: "git", Name: "Git", AuthType: externalcred.AuthTypeOAuth2PKCE,
		AuthorizeURL: "https://git.example.com/a", TokenURL: "https://git.example.com/t", APIBaseURL: "https://git.example.com/api",
		ClientID: "cid", Enabled: true,
	})
	var tok externalcred.PrincipalToken
	t.Run("happy-sqlite-encrypted-bind", func(t *testing.T) {
		var berr error
		tok, berr = svc.BindToken(ctx, externalcred.BindTokenInput{
			TenantID: "t1", ConnectionID: "git", Principal: alice, AccessToken: keyring.NewSecretBytes([]byte("super-secret")),
		})
		if berr != nil {
			t.Fatal(berr)
		}
	})
	t.Run("negative-cross-tenant-aad-and-json-redaction", func(t *testing.T) {
		raw, _ := json.Marshal(tok)
		if strings.Contains(string(raw), "super-secret") || strings.Contains(string(raw), tok.AccessTokenEnc) {
			t.Fatalf("leaked secret in JSON: %s", raw)
		}
		if _, err := enc.Decrypt(ctx, keyring.PurposeExternalCred, []byte(tok.AccessTokenEnc), externalcred.TokenAAD("t2", "git", alice)); err == nil {
			t.Fatal("cross-tenant AAD decryption must fail")
		}
	})
	t.Run("happy-account-deleted-hook-revokes", func(t *testing.T) {
		if err := svc.RevokeAccountTokensHook()(ctx, "t1", "alice"); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.AcquireAccessToken(ctx, "t1", "git", alice); !errors.Is(err, externalcred.ErrTokenRevoked) {
			t.Fatalf("deleted account token must be revoked, got %v", err)
		}
	})
}

func TestUC_EXT_10_Concurrent16AccessTokenRefreshSerialized(t *testing.T) {
	t.Run("happy-16-goroutines-single-refresh", func(t *testing.T) {
		ctx := context.Background()
		clk := clock.NewSentinelFake()
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		var refreshes atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := refreshes.Add(1)
			if n > 1 {
				http.Error(w, "replay", http.StatusConflict)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"tok-new","refresh_token":"ref-new","token_type":"Bearer","expires_in":3600}`))
		}))
		defer srv.Close()
		memRing, _ := keyring.NewMemoryStore()
		ring, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
		enc, _ := keyring.NewAESGCMEncryptor(ring, true)
		svc, _ := externalcred.NewService(externalcred.Config{
			Store: externalcred.NewMemoryStore(clk), Encryptor: enc, Locker: lock.NewMemory(lock.WithClock(clk)), Clock: clk,
			HTTPClientFactory: func(bool, string) (*http.Client, error) { return srv.Client(), nil },
		})
		_, _ = svc.CreateConnection(ctx, externalcred.ConnectionInput{
			TenantID: "t1", ConnectionID: "git", Name: "Git", AuthType: externalcred.AuthTypeOAuth2PKCE,
			AuthorizeURL: srv.URL + "/a", TokenURL: srv.URL + "/t", APIBaseURL: srv.URL + "/api",
			ClientID: "cid", AllowPrivateNet: true, Enabled: true,
		})
		exp := clk.Now().UTC().Add(10 * time.Second)
		_, _ = svc.BindToken(ctx, externalcred.BindTokenInput{
			TenantID: "t1", ConnectionID: "git", Principal: alice,
			AccessToken: keyring.NewSecretBytes([]byte("tok-old")), RefreshToken: keyring.NewSecretBytes([]byte("ref-old")),
			ExpiresAt: &exp,
		})
		const workers = 16
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, workers)
		vals := make([]string, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				at, e := svc.AcquireAccessToken(ctx, "t1", "git", alice)
				errs[idx] = e
				if e == nil {
					vals[idx] = string(at.Token.Bytes())
				}
			}(i)
		}
		close(start)
		wg.Wait()
		if refreshes.Load() != 1 {
			t.Fatalf("expected 1 refresh, got %d", refreshes.Load())
		}
		for i := range workers {
			if errs[i] != nil || vals[i] != "tok-new" {
				t.Fatalf("worker %d = (%q, %v)", i, vals[i], errs[i])
			}
		}
	})
	t.Run("negative-upstream-refresh-failure-propagates-error", func(t *testing.T) {
		ctx := context.Background()
		clk := clock.NewSentinelFake()
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "upstream down", http.StatusInternalServerError)
		}))
		defer srv.Close()
		memRing, _ := keyring.NewMemoryStore()
		ring, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
		enc, _ := keyring.NewAESGCMEncryptor(ring, true)
		svc, _ := externalcred.NewService(externalcred.Config{
			Store: externalcred.NewMemoryStore(clk), Encryptor: enc, Locker: lock.NewMemory(lock.WithClock(clk)), Clock: clk,
			HTTPClientFactory: func(bool, string) (*http.Client, error) { return srv.Client(), nil },
		})
		_, _ = svc.CreateConnection(ctx, externalcred.ConnectionInput{
			TenantID: "t1", ConnectionID: "git", Name: "Git", AuthType: externalcred.AuthTypeOAuth2PKCE,
			AuthorizeURL: srv.URL + "/a", TokenURL: srv.URL + "/t", APIBaseURL: srv.URL + "/api",
			ClientID: "cid", AllowPrivateNet: true, Enabled: true,
		})
		exp := clk.Now().UTC().Add(10 * time.Second)
		_, _ = svc.BindToken(ctx, externalcred.BindTokenInput{
			TenantID: "t1", ConnectionID: "git", Principal: alice,
			AccessToken: keyring.NewSecretBytes([]byte("tok-old")), RefreshToken: keyring.NewSecretBytes([]byte("ref-old")),
			ExpiresAt: &exp,
		})
		if _, err := svc.AcquireAccessToken(ctx, "t1", "git", alice); err == nil {
			t.Fatal("expected upstream 500 refresh failure to propagate error")
		}
	})
	t.Run("boundary-fresh-unexpired-token-avoids-refresh-call", func(t *testing.T) {
		ctx := context.Background()
		clk := clock.NewSentinelFake()
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
		var refreshes atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			refreshes.Add(1)
			http.Error(w, "unexpected refresh", http.StatusInternalServerError)
		}))
		defer srv.Close()
		memRing, _ := keyring.NewMemoryStore()
		ring, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
		enc, _ := keyring.NewAESGCMEncryptor(ring, true)
		svc, _ := externalcred.NewService(externalcred.Config{
			Store: externalcred.NewMemoryStore(clk), Encryptor: enc, Locker: lock.NewMemory(lock.WithClock(clk)), Clock: clk,
			HTTPClientFactory: func(bool, string) (*http.Client, error) { return srv.Client(), nil },
		})
		_, _ = svc.CreateConnection(ctx, externalcred.ConnectionInput{
			TenantID: "t1", ConnectionID: "git", Name: "Git", AuthType: externalcred.AuthTypeOAuth2PKCE,
			AuthorizeURL: srv.URL + "/a", TokenURL: srv.URL + "/t", APIBaseURL: srv.URL + "/api",
			ClientID: "cid", AllowPrivateNet: true, Enabled: true,
		})
		exp := clk.Now().UTC().Add(time.Hour)
		_, _ = svc.BindToken(ctx, externalcred.BindTokenInput{
			TenantID: "t1", ConnectionID: "git", Principal: alice,
			AccessToken: keyring.NewSecretBytes([]byte("tok-fresh")), RefreshToken: keyring.NewSecretBytes([]byte("ref-fresh")),
			ExpiresAt: &exp,
		})
		at, err := svc.AcquireAccessToken(ctx, "t1", "git", alice)
		if err != nil {
			t.Fatalf("AcquireAccessToken fresh token: %v", err)
		}
		if got := string(at.Token.Bytes()); got != "tok-fresh" || refreshes.Load() != 0 {
			t.Fatalf("token=%q refreshes=%d, want (tok-fresh, 0)", got, refreshes.Load())
		}
	})
}

type ucDecStub struct {
	undetermined bool
	effect       string
}

func (p ucDecStub) Name() string { return "stub" }
func (p ucDecStub) Capabilities() decisions.ProviderCapabilities {
	return decisions.ProviderCapabilities{SupportsBatch: true}
}
func (p ucDecStub) ValidateDeclaration(decisions.Declaration) error { return nil }
func (p ucDecStub) Evaluate(_ context.Context, req decisions.EvalRequest) decisions.EvalResponse {
	if p.undetermined {
		return decisions.EvalResponse{Undetermined: &decisions.UndeterminedReason{Code: decisions.CodeTimeout, Message: "timeout"}}
	}
	eff := p.effect
	if eff == "" {
		eff = "allow"
	}
	raw, _ := json.Marshal(policybridge.OutputDecision{Effect: eff})
	return decisions.EvalResponse{ValueJSON: raw}
}

func TestUC_EXT_11_DecisionsBridgeRestrictOnlyAndUndeterminedFailClosed(t *testing.T) {
	ctx := context.Background()
	spec, _ := policybridge.DefineSpec("authz.uc.guard", decisions.WithProvider("stub"))
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	t.Run("happy-restrict-only-suppresses-allow", func(t *testing.T) {
		svc, _ := decisions.NewService(decisions.Config{})
		_ = svc.RegisterProvider(ucDecStub{})
		_ = decisions.RegisterSpec(svc, spec)
		eval, _ := policybridge.NewEvaluator(policybridge.Config{Service: svc, Spec: spec, RestrictOnly: true})
		if d, err := eval.Evaluate(ctx, repo, alice, "ci.read"); err != nil || d != policy.Abstain {
			t.Fatalf("RestrictOnly must suppress allow -> Abstain, got (%v, %v)", d, err)
		}
	})
	t.Run("negative-undetermined-fail-closed", func(t *testing.T) {
		svc2, _ := decisions.NewService(decisions.Config{})
		_ = svc2.RegisterProvider(ucDecStub{undetermined: true})
		_ = decisions.RegisterSpec(svc2, spec)
		eval2, _ := policybridge.NewEvaluator(policybridge.Config{Service: svc2, Spec: spec})
		if _, err := eval2.Evaluate(ctx, repo, alice, "ci.read"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
			t.Fatalf("Undetermined must fail closed with ErrAuthorityUnavailable, got %v", err)
		}
	})
	t.Run("boundary-restrict-only-preserves-explicit-deny-and-batch-eval", func(t *testing.T) {
		svc3, _ := decisions.NewService(decisions.Config{})
		_ = svc3.RegisterProvider(ucDecStub{effect: "deny"})
		_ = decisions.RegisterSpec(svc3, spec)
		eval3, _ := policybridge.NewEvaluator(policybridge.Config{Service: svc3, Spec: spec, RestrictOnly: true})
		if d, err := eval3.Evaluate(ctx, repo, alice, "ci.repo.read"); err != nil || d != policy.Deny {
			t.Fatalf("RestrictOnly must preserve Deny, got (%v, %v)", d, err)
		}
		batch, err := eval3.EvaluateBatch(ctx, repo, alice, []string{"ci.repo.read", "ci.deploy.prod"})
		if err != nil || batch["ci.repo.read"] != policy.Deny || batch["ci.deploy.prod"] != policy.Deny {
			t.Fatalf("EvaluateBatch = (%v, %v), want Deny for both", batch, err)
		}
	})
}

func TestUC_EXT_12_ArchguardAuthzDesignAdvisoryNonBlocking(t *testing.T) {
	t.Run("happy-advisory-emitted-and-non-blocking", func(t *testing.T) {
		dir := t.TempDir()
		mod := filepath.Join(dir, "modules", "bad")
		if err := os.MkdirAll(mod, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/uc\n\ngo 1.24\n"), 0o644)
		_ = os.WriteFile(filepath.Join(mod, "p.go"), []byte("package bad\nimport (\n\"context\"\n\"github.com/pangolin-framework/pangolin/security/scope\"\n)\ntype P struct{}\nfunc (P) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }\n"), 0o644)
		rep, err := archguard.CheckAuthzDesign(archguard.AuthzDesignConfig{RootDir: dir})
		if err != nil || len(rep.Warnings) != 1 || rep.Warnings[0].Rule != archguard.RuleAuthzCustomScopeAuthorizeAdvisory {
			t.Fatalf("CheckAuthzDesign = (%+v, %v)", rep, err)
		}
		vs, err := archguard.Check(archguard.Config{RootDir: dir, ModulePath: "example.com/uc", EnforceAppArchitecture: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vs {
			if v.Rule == archguard.RuleAuthzCustomScopeAuthorizeAdvisory {
				t.Fatalf("advisory leaked into blocking violations: %+v", v)
			}
		}
	})
	t.Run("negative-empty-rootdir-rejected", func(t *testing.T) {
		if _, err := archguard.CheckAuthzDesign(archguard.AuthzDesignConfig{RootDir: "   "}); err == nil {
			t.Fatal("expected empty RootDir to return an error")
		}
	})
	t.Run("boundary-clean-module-emits-zero-advisories", func(t *testing.T) {
		dir := t.TempDir()
		mod := filepath.Join(dir, "modules", "clean")
		if err := os.MkdirAll(mod, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/clean\n\ngo 1.24\n"), 0o644)
		_ = os.WriteFile(filepath.Join(mod, "svc.go"), []byte("package clean\ntype Service struct{}\nfunc (Service) Ping() string { return \"ok\" }\n"), 0o644)
		rep, err := archguard.CheckAuthzDesign(archguard.AuthzDesignConfig{RootDir: dir})
		if err != nil || len(rep.Warnings) != 0 {
			t.Fatalf("expected zero advisories on clean module, got (%+v, %v)", rep, err)
		}
	})
}
