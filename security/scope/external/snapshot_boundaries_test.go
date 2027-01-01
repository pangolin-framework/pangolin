package external_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/scopecatalog"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
)

func TestForeignKindPreservesStaticPrecedence(t *testing.T) {
	ctx := context.Background()
	ref := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	pr := scope.PrincipalRef{Kind: "user", ID: "alice"}
	store := policy.NewMemoryGrantStore()
	for _, g := range []policy.Grant{
		{Provider: policy.ProviderSystem, ProviderKey: "system", Permission: "books.read", Decision: policy.Deny},
		{Scope: ref, Provider: policy.ProviderUser, ProviderKey: policy.PrincipalKey(pr), Permission: "books.read", Decision: policy.Allow},
	} {
		if err := store.SetGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	defs, err := policy.NewRegistry(policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
		b.Add(policy.PermissionDefinition{Code: "books.read", Group: "books"})
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	a := &policy.GrantAuthorizer{Store: store, Registry: defs}
	before := a.AuthorizePrincipal(ctx, ref, pr, "books.read")
	p, err := external.NewProvider(external.ProviderConfig{Kind: "git.repo", Permissions: a, FetchAuthority: func(context.Context, scope.PrincipalRef, scope.ScopeRef) (external.ExternalSnapshot, error) {
		t.Error("unrelated")
		return external.ExternalSnapshot{}, scope.ErrDenied
	}})
	if err != nil {
		t.Fatal(err)
	}
	a.RoleResolvers = []policy.RoleResolver{p}
	a.RuleEvaluators = []policy.RuleEvaluator{p}
	after := a.AuthorizePrincipal(ctx, ref, pr, "books.read")
	bound, err := scope.NewTenantResolver(idReader(pr, "t1")).Bind(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.EffectivePermissions(bound); err != nil || len(got) != 1 || got[0] != "books.read" {
		t.Fatalf("effective permissions: %v %v", got, err)
	}
	if before != nil || after != nil {
		t.Errorf("tenant static before=%v after adding git.repo=%v", before, after)
	}
}

func TestExpiredSnapshotInReadOnlyTransaction(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	var calls atomic.Int32
	p, err := external.NewProvider(external.ProviderConfig{Kind: repo.Kind, Clock: clk, SnapshotTTL: time.Second, FetchAuthority: func(ctx context.Context, _ scope.PrincipalRef, r scope.ScopeRef) (external.ExternalSnapshot, error) {
		if _, ok := uow.Current(ctx); ok {
			calls.Add(1)
		}
		return external.ExternalSnapshot{Ref: r, Roles: []string{"reader"}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := scope.NewRegistry(idReader(alice, "t1"), p)
	c, err := reg.Bind(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(nopResource{}, uow.DefaultOptions{DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second, MaxRequiresNewDepth: 2})
	if err != nil {
		t.Fatal(err)
	}
	err = mgr.Within(c, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(tx context.Context) error {
		clk.Advance(2 * time.Second)
		b, _ := scope.Current(tx)
		if _, err := p.Parents(tx, b); !errors.Is(err, scope.ErrAuthorityUnavailable) {
			t.Errorf("parents: %v", err)
		}
		if _, err := p.EvaluateBatch(tx, repo, alice, []string{"books.read"}); !errors.Is(err, scope.ErrAuthorityUnavailable) {
			t.Errorf("batch: %v", err)
		}
		_, e := p.ResolveRoles(tx, repo, alice)
		return e
	})
	if !errors.Is(err, scope.ErrAuthorityUnavailable) || calls.Load() != 0 {
		t.Errorf("ReadOnly transactional callback fetches=%d result=%v", calls.Load(), err)
	}
}

func TestSuspendedCatalogRejectsCachedSnapshot(t *testing.T) {
	clk := clock.NewSentinelFake()
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}
	repo := scope.ScopeRef{TenantID: "t1", Kind: "git.repo", ID: "r1"}
	l2, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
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
		CatalogPolicy: external.CatalogRequireActive, Cache: l2, CacheTTL: 10 * time.Second,
		CatalogDB: res.Pool(),
		Dialect:   res.Dialect(),
		Clock:     clk,
		FetchAuthority: func(_ context.Context, _ scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catProv.Resolve(context.Background(), alice, repo); err == nil {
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

	_, cached := catProv.Resolve(context.Background(), alice, repo)
	_, live := catProv.Resolve(scope.WithLiveAuthority(context.Background()), alice, repo)
	if !errors.Is(cached, scope.ErrDenied) || !errors.Is(live, scope.ErrDenied) {
		t.Errorf("suspended catalog new request cached=%v live=%v", cached, live)
	}
}
