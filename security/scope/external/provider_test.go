package external_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
)

func idReader(pr scope.PrincipalRef, tenant string) scope.IdentityReader {
	return func(context.Context) (scope.PrincipalRef, string, bool) {
		return pr, tenant, true
	}
}

func TestExternalProviderHappyPathAndFreshnessWindow(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}

	var fetchCount atomic.Int64
	store := policy.NewMemoryGrantStore(policy.WithGrantStoreClock(clk))
	_, _ = store.CreateRoleTemplate(context.Background(), policy.RoleTemplate{
		TenantID: "t1", TargetScopeKind: "git.repo", ID: "git.writer", Name: "Writer",
	})
	_ = store.SetTemplateGrant(context.Background(), policy.RoleTemplateGrant{
		TenantID: "t1", TargetScopeKind: "git.repo", RoleID: "git.writer", Permission: "ci.build.trigger", Decision: policy.Allow,
	})
	polReg, _ := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.Add(policy.PermissionDefinition{Code: "ci.build.trigger", Group: "ci", AllowedScopeKinds: []string{"git.repo"}})
		return nil
	}))
	ga := &policy.GrantAuthorizer{Store: store, Registry: polReg}

	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:        "git.repo",
		Identity:    idReader(alice, "t1"),
		Permissions: ga,
		Clock:       clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			fetchCount.Add(1)
			return external.ExternalSnapshot{
				Ref:             ref,
				State:           "active",
				Visibility:      "private",
				Roles:           []string{"git.writer"},
				Decisions:       map[string]policy.Decision{"ci.build.trigger": policy.Allow},
				ExternalVersion: "etag-1",
				Parents:         []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ga.RoleResolvers = []policy.RoleResolver{prov}
	ga.RuleEvaluators = []policy.RuleEvaluator{prov}

	rb, _ := scope.NewRegistryBuilder(idReader(alice, "t1"))
	_ = rb.RegisterKind(scope.KindRegistration{Kind: "tenant", Provider: scope.TenantScopeProvider{Identity: idReader(alice, "t1")}})
	if err := prov.RegisterWithBuilder(rb); err != nil {
		t.Fatal(err)
	}
	sreg, err := rb.Build()
	if err != nil {
		t.Fatal(err)
	}
	prov.SetRegistry(sreg)

	// Within the same request memo, Resolve + ReadWrite Admit (WithLiveAuthority) fetches ONCE.
	reqCtx := kcache.WithRequestMemo(context.Background())
	boundCtx, err := sreg.Bind(reqCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scope.Admit(scope.WithLiveAuthority(boundCtx)); err != nil {
		t.Fatal(err)
	}
	if fetchCount.Load() != 1 {
		t.Fatalf("expected 1 fetch within FreshnessWithinWindow, got %d", fetchCount.Load())
	}

	// Inside boundCtx, Authorize + ResolveRoles + EvaluateBatch use verified snapshot (still 1 fetch).
	if err := sreg.Authorize(boundCtx, "ci.build.trigger"); err != nil {
		t.Fatalf("Authorize failed: %v", err)
	}
	if roles, err := prov.ResolveRoles(boundCtx, repo, alice); err != nil || !slices.Equal(roles, []string{"git.writer"}) {
		t.Fatalf("ResolveRoles = (%v, %v)", roles, err)
	}
	if dec, err := prov.Evaluate(boundCtx, repo, alice, "ci.build.trigger"); err != nil || dec != policy.Allow {
		t.Fatalf("Evaluate = (%v, %v)", dec, err)
	}
	if batch, err := prov.EvaluateBatch(boundCtx, repo, alice, []string{"ci.build.trigger", "missing"}); err != nil || batch["ci.build.trigger"] != policy.Allow {
		t.Fatalf("EvaluateBatch = (%v, %v)", batch, err)
	}
	if parents, err := prov.Parents(boundCtx, func() scope.ScopeBinding { b, _ := scope.Current(boundCtx); return b }()); err != nil || len(parents) != 1 {
		t.Fatalf("Parents = (%v, %v)", parents, err)
	}
	if fetchCount.Load() != 1 {
		t.Fatalf("in-binding evals must perform 0 remote calls, got total=%d", fetchCount.Load())
	}

	// Advancing past RequestFreshnessWindow forces re-fetch on WithLiveAuthority Admit.
	clk.Advance(3 * time.Second)
	if _, err := scope.Admit(scope.WithLiveAuthority(boundCtx)); err != nil {
		t.Fatal(err)
	}
	if fetchCount.Load() != 2 {
		t.Fatalf("expected 2 fetches after window expiry, got %d", fetchCount.Load())
	}
}

func TestExternalProviderAlwaysLiveOnWriteAndErrorMapping(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}

	var fetchCount atomic.Int64
	var retErr error
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:            "git.repo",
		Identity:        idReader(alice, "t1"),
		FreshnessPolicy: external.FreshnessAlwaysLiveOnWrite,
		Clock:           clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			fetchCount.Add(1)
			if retErr != nil {
				return external.ExternalSnapshot{}, retErr
			}
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"reader"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sreg, _ := scope.NewRegistry(idReader(alice, "t1"), prov)
	reqCtx := kcache.WithRequestMemo(context.Background())
	boundCtx, err := sreg.Bind(reqCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scope.Admit(scope.WithLiveAuthority(boundCtx)); err != nil {
		t.Fatal(err)
	}
	if fetchCount.Load() != 2 {
		t.Fatalf("AlwaysLiveOnWrite must re-fetch, got %d", fetchCount.Load())
	}

	for _, tc := range []struct {
		name string
		in   error
		want error
	}{
		{"401", external.HTTPStatusError{StatusCode: http.StatusUnauthorized}, scope.ErrDenied},
		{"403", external.HTTPStatusError{StatusCode: http.StatusForbidden}, scope.ErrDenied},
		{"404", external.HTTPStatusError{StatusCode: http.StatusNotFound}, scope.ErrDenied},
		{"429", external.HTTPStatusError{StatusCode: http.StatusTooManyRequests}, scope.ErrAuthorityUnavailable},
		{"503", external.HTTPStatusError{StatusCode: http.StatusServiceUnavailable}, scope.ErrAuthorityUnavailable},
		{"timeout", context.DeadlineExceeded, scope.ErrAuthorityUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retErr = tc.in
			if _, err := prov.CheckMembership(context.Background(), alice, repo); !errors.Is(err, tc.want) {
				t.Fatalf("CheckMembership(%s) = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
}

func TestExternalProviderNoStaleL2AndForbidFetchInWriteTx(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	l2, _ := kcache.NewMemory(128, clk)

	var failUpstream atomic.Bool
	var calls atomic.Int64
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:     "git.repo",
		Identity: idReader(alice, "t1"),
		Cache:    l2,
		CacheTTL: 10 * time.Second,
		Clock:    clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			calls.Add(1)
			if failUpstream.Load() {
				return external.ExternalSnapshot{}, external.HTTPStatusError{StatusCode: http.StatusBadGateway}
			}
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"reader"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prov.Resolve(context.Background(), alice, repo); err != nil {
		t.Fatal(err)
	}
	// Warm L2 hit.
	if _, err := prov.Resolve(context.Background(), alice, repo); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected warm L2 hit (1 call), got %d", calls.Load())
	}
	// After TTL expires, upstream failure MUST NOT fall back to stale cache.
	clk.Advance(11 * time.Second)
	failUpstream.Store(true)
	if _, err := prov.Resolve(context.Background(), alice, repo); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("expected 503 ErrAuthorityUnavailable on expired L2 + outage, got %v", err)
	}

	// ForbidFetchInWriteTx blocks synchronous remote fetch inside active writable UOW.
	failUpstream.Store(false)
	sreg, _ := scope.NewRegistry(idReader(alice, "t1"), prov)
	boundCtx, err := sreg.Bind(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(nopResource{}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherRepo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r-unfetched"}
	err = mgr.Within(boundCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		_, rerr := prov.ResolveRoles(txCtx, otherRepo, alice)
		return rerr
	})
	if !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("expected ForbidFetchInWriteTx ErrAuthorityUnavailable, got %v", err)
	}
}

type nopResource struct{}
type nopTx struct{}

func (nopTx) Commit(context.Context) error   { return nil }
func (nopTx) Rollback(context.Context) error { return nil }
func (nopResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, nopTx{}, nil
}

func TestExternalProviderEscapeHatchGuardrailsAnonymousAndCatalog(t *testing.T) {
	// Missing reason rejected at construction.
	if _, err := external.NewProvider(external.ProviderConfig{
		Kind: "git.repo",
		FetchAuthority: func(context.Context, scope.PrincipalRef, scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{}, nil
		},
		CustomAuthorizeEscapeHatch: func(context.Context, external.ExternalSnapshot, string) error { return nil },
	}); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("missing reason error = %v, want ErrInvalid", err)
	}

	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	store := policy.NewMemoryGrantStore()
	_ = store.SetGrant(context.Background(), policy.Grant{
		Scope: repo, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(alice), Permission: "ci.deploy.prod", Decision: policy.Deny,
	})
	restr := &policy.GrantAuthorizer{Store: store}

	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:                  "git.repo",
		Identity:              idReader(alice, "t1"),
		Restrictions:          restr,
		Clock:                 clk,
		CustomAuthorizeReason: "legacy protocol test",
		CustomAuthorizeEscapeHatch: func(context.Context, external.ExternalSnapshot, string) error {
			return nil // always allow unless blocked by guardrail!
		},
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Visibility: "public"}, nil
		},
		FetchAnonymous: func(_ context.Context, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Visibility: "public"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sreg, _ := scope.NewRegistry(idReader(alice, "t1"), prov)
	boundCtx, err := sreg.Bind(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	// Local User Deny still blocks escape hatch!
	if err := sreg.Authorize(boundCtx, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("escape hatch must obey Restrictions: %v", err)
	}
	// Allowed permission passes.
	if err := sreg.Authorize(boundCtx, "ci.repo.read"); err != nil {
		t.Fatalf("expected allow for ci.repo.read, got %v", err)
	}

	// A checker that does not support anonymous principals must fail closed.
	anonReg, _ := scope.NewRegistry(identity.Identity, prov)
	anonCtx, err := identity.WithAnonymous(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	anonBound, err := anonReg.Bind(anonCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := anonReg.Authorize(anonBound, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("anonymous read bypassed the restriction checker: %v", err)
	}
	if err := anonReg.Authorize(anonBound, "ci.build.trigger"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("anonymous trigger must be denied: %v", err)
	}

	// CatalogRequireActive check with real SQLite resource_scopes.
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "cat.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	mrun, err := migration.New(res.Pool(), res.Dialect(), migration.ScopeMigrationsFor(res.Dialect().Engine), 3100001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := mrun.Apply(context.Background(), []migration.ModuleMigrations{{Module: "scope", Directory: "."}}); err != nil {
		t.Fatal(err)
	}
	catProv, err := external.NewProvider(external.ProviderConfig{
		Kind:          "git.repo",
		Identity:      idReader(alice, "t1"),
		CatalogPolicy: external.CatalogRequireActive,
		CatalogDB:     res.Pool(),
		Dialect:       res.Dialect(),
		Clock:         clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catProv.Resolve(context.Background(), alice, repo); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("missing catalog row must fail closed with ErrDenied, got %v", err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable})
	tctx, _ := scope.NewTenantResolver(idReader(alice, "t1")).Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err := mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(c context.Context) error {
		return scopecatalog.Register(c, res.Dialect(), repo)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := catProv.Resolve(context.Background(), alice, repo); err != nil {
		t.Fatalf("active catalog row should allow resolve, got %v", err)
	}
	// Suspended catalog row fails closed with ErrDenied.
	if err := mgr.Within(tctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(c context.Context) error {
		_, serr := scopecatalog.SetState(c, res.Dialect(), repo, scopecatalog.StateSuspended)
		return serr
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := catProv.Resolve(context.Background(), alice, repo); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("suspended catalog row must fail closed with ErrDenied, got %v", err)
	}
	// Closed DB causes ErrAuthorityUnavailable.
	_ = res.Pool().Close()
	if _, err := catProv.Resolve(context.Background(), alice, repo); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("closed catalog DB must fail closed with ErrAuthorityUnavailable, got %v", err)
	}
}

func TestExternalProviderValidationSnapshotAndErrorEdgeCases(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	bob := scope.PrincipalRef{Kind: "user", ID: "bob"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	noopFetch := func(context.Context, scope.PrincipalRef, scope.ScopeRef) (external.ExternalSnapshot, error) {
		return external.ExternalSnapshot{Ref: repo, State: "active"}, nil
	}

	// NewProvider config validation errors.
	for _, tc := range []struct {
		name string
		cfg  external.ProviderConfig
	}{
		{"empty kind", external.ProviderConfig{FetchAuthority: noopFetch}},
		{"wildcard kind", external.ProviderConfig{Kind: "*", FetchAuthority: noopFetch}},
		{"tenant kind", external.ProviderConfig{Kind: "tenant", FetchAuthority: noopFetch}},
		{"nil fetch", external.ProviderConfig{Kind: "git.repo"}},
		{"catalog missing db", external.ProviderConfig{Kind: "git.repo", FetchAuthority: noopFetch, CatalogPolicy: external.CatalogRequireActive}},
		{"reason without escape hatch", external.ProviderConfig{Kind: "git.repo", FetchAuthority: noopFetch, CustomAuthorizeReason: "unused"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := external.NewProvider(tc.cfg); !errors.Is(err, scope.ErrInvalid) {
				t.Fatalf("NewProvider(%s) = %v, want ErrInvalid", tc.name, err)
			}
		})
	}

	// RegisterWithBuilder nil checks.
	var nilProv *external.Provider
	if err := nilProv.RegisterWithBuilder(nil); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("nil RegisterWithBuilder = %v", err)
	}

	// HTTPStatusError and ClassifyUpstreamError edge branches.
	innerErr := errors.New("boom")
	he := external.HTTPStatusError{StatusCode: http.StatusBadGateway, Cause: innerErr}
	if he.Error() != http.StatusText(http.StatusBadGateway) || !errors.Is(he, innerErr) {
		t.Fatalf("HTTPStatusError = (%q, %v)", he.Error(), he.Unwrap())
	}
	if !errors.Is(external.ClassifyUpstreamError(0, scope.ErrDenied), scope.ErrDenied) {
		t.Fatal("expected ErrDenied passthrough")
	}
	if !errors.Is(external.ClassifyUpstreamError(0, scope.ErrAuthorityUnavailable), scope.ErrAuthorityUnavailable) {
		t.Fatal("expected ErrAuthorityUnavailable passthrough")
	}
	if !errors.Is(external.ClassifyUpstreamError(http.StatusNotFound, nil), scope.ErrDenied) {
		t.Fatal("expected ErrDenied for 404 nil err")
	}
	if !errors.Is(external.ClassifyUpstreamError(http.StatusServiceUnavailable, nil), scope.ErrAuthorityUnavailable) {
		t.Fatal("expected ErrAuthorityUnavailable for 503 nil err")
	}

	// Custom signing key + ForbidFetchInWriteTx=false + snapshot normalization failures.
	var customKey [32]byte
	customKey[0] = 42
	forbid := false
	var snap external.ExternalSnapshot
	var fetchErr error
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:                 "git.repo",
		Identity:             idReader(alice, "t1"),
		SigningKey:           customKey,
		ForbidFetchInWriteTx: &forbid,
		Clock:                clk,
		FetchAuthority: func(context.Context, scope.PrincipalRef, scope.ScopeRef) (external.ExternalSnapshot, error) {
			if fetchErr != nil {
				return external.ExternalSnapshot{}, fetchErr
			}
			return snap, nil
		},
		FetchAnonymous: func(context.Context, scope.ScopeRef) (external.ExternalSnapshot, error) {
			return snap, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := prov.RegisterWithBuilder(nil); !errors.Is(err, scope.ErrInvalid) {
		t.Fatalf("RegisterWithBuilder(nil) = %v", err)
	}
	if got := prov.Kinds(); len(got) != 1 || got[0] != "git.repo" {
		t.Fatalf("Kinds() = %v", got)
	}

	// Wrong ref, non-active state, cross-tenant parent, self parent.
	for _, tc := range []struct {
		name string
		s    external.ExternalSnapshot
		want error
	}{
		{"wrong ref", external.ExternalSnapshot{Ref: scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "other"}, State: "active"}, scope.ErrDenied},
		{"suspended", external.ExternalSnapshot{Ref: repo, State: "suspended"}, scope.ErrDenied},
		{"invalid parent", external.ExternalSnapshot{Ref: repo, State: "active", Parents: []scope.ParentLink{{Ref: scope.ScopeRef{}}}}, scope.ErrInvalid},
		{"cross-tenant parent", external.ExternalSnapshot{Ref: repo, State: "active", Parents: []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t2", Kind: "tenant", ID: "t2"}}}}, scope.ErrDenied},
		{"self parent", external.ExternalSnapshot{Ref: repo, State: "active", Parents: []scope.ParentLink{{Ref: repo}}}, scope.ErrDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap = tc.s
			if _, err := prov.Resolve(context.Background(), alice, repo); !errors.Is(err, tc.want) {
				t.Fatalf("Resolve(%s) = %v, want %v", tc.name, err, tc.want)
			}
		})
	}

	// Oversize metadata payload (> 32768 bytes) fails signSnapshot with ErrAuthorityUnavailable.
	big := make([]byte, 34000)
	for i := range big {
		big[i] = 'a'
	}
	snap = external.ExternalSnapshot{Ref: repo, State: "active", Metadata: map[string]string{"huge": string(big)}}
	if _, err := prov.Resolve(context.Background(), alice, repo); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("oversize snapshot = %v, want ErrAuthorityUnavailable", err)
	}

	// Anonymous rejects private visibility and missing FetchAnonymous.
	snap = external.ExternalSnapshot{Ref: repo, State: "active", Visibility: "private"}
	if _, err := prov.ResolveAnonymous(context.Background(), repo); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("private ResolveAnonymous = %v, want ErrDenied", err)
	}
	noAnonProv, _ := external.NewProvider(external.ProviderConfig{Kind: "git.repo", FetchAuthority: noopFetch, Clock: clk})
	if _, err := noAnonProv.ResolveAnonymous(context.Background(), repo); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("nil FetchAnonymous = %v, want ErrDenied", err)
	}

	// Invalid principal & caller tenant mismatch in Resolve/CheckMembership.
	if _, err := prov.Resolve(context.Background(), scope.PrincipalRef{Kind: "unknown", ID: "x"}, repo); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("invalid principal Resolve = %v", err)
	}
	if _, err := prov.Resolve(context.Background(), bob, repo); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("mismatched identity Resolve = %v", err)
	}
	if _, err := prov.CheckMembership(context.Background(), scope.PrincipalRef{Kind: "unknown", ID: "x"}, repo); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("invalid principal CheckMembership = %v", err)
	}
	crossRepo := scope.ScopeRef{TenantID: "t2", Kind: "git.repo", ID: "r1"}
	if _, err := prov.CheckMembership(context.Background(), alice, crossRepo); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("cross-tenant CheckMembership = %v", err)
	}

	// Valid snapshot with roles + parents + decisions, then test Parents fallback, Authorize failure modes, Evaluate error.
	snap = external.ExternalSnapshot{
		Ref:        repo,
		State:      "active",
		Visibility: "public",
		Roles:      []string{" writer ", "", "writer", "reader"},
		Decisions:  map[string]policy.Decision{"ci.repo.read": policy.Deny},
		Parents:    []scope.ParentLink{{Ref: scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}}},
	}
	sreg, _ := scope.NewRegistry(idReader(alice, "t1"), prov)
	boundCtx, err := sreg.Bind(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	// Parents fallback when AuthorityRevision is invalid/tampered.
	if parents, err := prov.Parents(context.Background(), scope.ScopeBinding{Ref: repo, Principal: alice, AuthorityRevision: "bad.sig"}); err != nil || len(parents) != 1 {
		t.Fatalf("Parents fallback = (%v, %v)", parents, err)
	}
	// Authorize fails closed when Permissions == nil and no escape hatch.
	if err := sreg.Authorize(boundCtx, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Authorize without Permissions = %v, want ErrDenied", err)
	}
	// Authorize rejects invalid/mismatched/expired/tampered bindings directly.
	validBinding, _ := scope.Current(boundCtx)
	if err := prov.Authorize(context.Background(), validBinding, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("Authorize without current binding must deny")
	}
	if err := prov.Authorize(boundCtx, scope.ScopeBinding{Ref: repo, Principal: alice, AuthorityRevision: "not-two-parts"}, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("Authorize wrong binding must deny")
	}
	// Tampered/expired signature.
	clk.Advance(60 * time.Second)
	if err := prov.Authorize(boundCtx, validBinding, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal("Authorize expired binding must deny")
	}
	// Evaluate / EvaluateBatch / ResolveRoles propagate fetch error cleanly.
	fetchErr = external.HTTPStatusError{StatusCode: http.StatusBadGateway}
	if _, err := prov.Evaluate(context.Background(), repo, alice, "ci.repo.read"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("Evaluate fetchErr = %v", err)
	}
	if _, err := prov.EvaluateBatch(context.Background(), repo, alice, []string{"ci.repo.read"}); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("EvaluateBatch fetchErr = %v", err)
	}
	if _, err := prov.ResolveRoles(context.Background(), repo, alice); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("ResolveRoles fetchErr = %v", err)
	}
	fetchErr = nil

	// Anonymous Decisions Deny and CustomAuthorizeEscapeHatch on anonymous.
	anonProv, err := external.NewProvider(external.ProviderConfig{
		Kind:                  "git.repo",
		Identity:              identity.Identity,
		Clock:                 clk,
		CustomAuthorizeReason: "anon test",
		Restrictions:          testRestrictions(func(context.Context, scope.ScopeRef, scope.PrincipalRef, string) error { return nil }),
		CustomAuthorizeEscapeHatch: func(context.Context, external.ExternalSnapshot, string) error {
			return nil
		},
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Visibility: "public"}, nil
		},
		FetchAnonymous: func(_ context.Context, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Visibility: "public", Decisions: map[string]policy.Decision{"ci.repo.read": policy.Deny}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	anonReg, _ := scope.NewRegistry(identity.Identity, anonProv)
	anonCtx, _ := identity.WithAnonymous(context.Background(), "t1")
	anonBound, err := anonReg.Bind(anonCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := anonReg.Authorize(anonBound, "ci.repo.read"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("anonymous explicit decision deny = %v, want ErrDenied", err)
	}
	if err := anonReg.Authorize(anonBound, "ci.repo.view"); err != nil {
		t.Fatalf("anonymous escape hatch view = %v, want nil", err)
	}
	// Delegated API key restriction blocks CustomAuthorizeEscapeHatch.
	pipe, err := identity.NewPipeline(delegatedTestVerifier{
		principal: alice,
		tenant:    "t1",
		scopeRef:  repo,
		allowed:   "ci.repo.read",
	})
	if err != nil {
		t.Fatal(err)
	}
	aliceCtx, err := pipe.AuthenticateCredential(context.Background(), identity.Credential{Kind: identity.APIKeyKind, Value: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	aliceReg, _ := scope.NewRegistry(identity.Identity, anonProv)
	aliceBound, err := aliceReg.Bind(aliceCtx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := aliceReg.Authorize(aliceBound, "ci.deploy.prod"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("delegation ceiling must block escape hatch: %v", err)
	}
}

type delegatedTestVerifier struct {
	principal scope.PrincipalRef
	tenant    string
	scopeRef  scope.ScopeRef
	allowed   string
}

func (v delegatedTestVerifier) Kind() string { return identity.APIKeyKind }
func (v delegatedTestVerifier) Verify(context.Context, identity.Credential) (identity.Result, error) {
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: v.principal,
		Tenant:    v.tenant,
		Method:    identity.MethodAPIKey,
		Delegation: &identity.KeyDelegation{
			ID:    "k1",
			Scope: v.scopeRef,
			Check: func(_ context.Context, perm string) error {
				if perm == v.allowed {
					return nil
				}
				return scope.ErrDenied
			},
		},
	}, nil
}

type testRestrictions func(context.Context, scope.ScopeRef, scope.PrincipalRef, string) error

func (f testRestrictions) CheckRestrictions(c context.Context, r scope.ScopeRef, p scope.PrincipalRef, s string) error {
	return f(c, r, p, s)
}

func TestEscapeHatchRequiresRestrictions(t *testing.T) {
	cfg := external.ProviderConfig{Kind: "git.repo", CustomAuthorizeReason: "legacy", CustomAuthorizeEscapeHatch: func(context.Context, external.ExternalSnapshot, string) error { return nil }, FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, r scope.ScopeRef) (external.ExternalSnapshot, error) {
		return external.ExternalSnapshot{Ref: r, Decisions: map[string]policy.Decision{"repo.read": policy.Deny}}, nil
	}}
	for _, checker := range []policy.RestrictionChecker{nil, (*policy.GrantAuthorizer)(nil)} {
		cfg.Restrictions = checker
		if _, err := external.NewProvider(cfg); !errors.Is(err, scope.ErrInvalid) {
			t.Errorf("missing restriction checker: %v", err)
		}
	}
	cfg.Restrictions = testRestrictions(func(context.Context, scope.ScopeRef, scope.PrincipalRef, string) error { return nil })
	prov, err := external.NewProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := scope.NewRegistry(idReader(scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1"), prov)
	if err != nil {
		t.Fatal(err)
	}
	c, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: cfg.Kind, ID: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Authorize(c, "repo.read"); !errors.Is(err, scope.ErrDenied) {
		t.Errorf("snapshot deny ignored: %v", err)
	}
}

func TestExternalL2CannotRefreshAdmission(t *testing.T) {
	for _, live := range []bool{false, true} {
		clk := clock.NewSentinelFake()
		l2, err := kcache.NewMemory(128, clk)
		if err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		p, err := external.NewProvider(external.ProviderConfig{Kind: "git.repo", Clock: clk, Cache: l2, CacheTTL: 10 * time.Second, FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, r scope.ScopeRef) (external.ExternalSnapshot, error) {
			if calls.Add(1) > 1 {
				return external.ExternalSnapshot{}, scope.ErrDenied
			}
			return external.ExternalSnapshot{Ref: r, Roles: []string{"reader"}}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		reg, err := scope.NewRegistry(idReader(scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1"), p)
		if err != nil {
			t.Fatal(err)
		}
		var c context.Context
		for range 2 {
			c, err = reg.Bind(kcache.WithRequestMemo(context.Background()), scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "1"})
			if err != nil {
				t.Fatal(err)
			}
		}
		if calls.Load() != 1 {
			t.Fatal("L2 not exercised")
		}
		if live {
			c = scope.WithLiveAuthority(c)
		}
		if _, err := scope.Admit(c); !errors.Is(err, scope.ErrDenied) || calls.Load() != 2 {
			t.Errorf("live=%v calls=%d err=%v", live, calls.Load(), err)
		}
	}
}

func TestForeignKindAbstainsInSharedAuthorizer(t *testing.T) {
	ctx := context.Background()
	pr := scope.PrincipalRef{Kind: "user", ID: "alice"}
	ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	store := policy.NewMemoryGrantStore()
	if err := store.SetGrant(ctx, policy.Grant{Scope: ref, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(pr), Permission: "manage", Decision: policy.Allow}); err != nil {
		t.Fatal(err)
	}
	a := &policy.GrantAuthorizer{Store: store}
	p, err := external.NewProvider(external.ProviderConfig{Kind: "git.repo", Permissions: a, FetchAuthority: func(context.Context, scope.PrincipalRef, scope.ScopeRef) (external.ExternalSnapshot, error) {
		t.Error("foreign fetch")
		return external.ExternalSnapshot{}, scope.ErrDenied
	}})
	if err != nil {
		t.Fatal(err)
	}
	a.RoleResolvers = []policy.RoleResolver{p}
	a.RuleEvaluators = []policy.RuleEvaluator{p}
	if err := a.AuthorizePrincipal(ctx, ref, pr, "manage"); err != nil {
		t.Errorf("tenant grant: %v", err)
	}
	if got, err := p.EvaluateBatch(ctx, ref, pr, []string{"manage"}); err != nil || len(got) != 0 {
		t.Errorf("batch=%v err=%v", got, err)
	}
	if _, err := p.Resolve(ctx, pr, ref); !errors.Is(err, scope.ErrDenied) {
		t.Errorf("foreign resolve: %v", err)
	}
}
