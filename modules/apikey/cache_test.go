package apikey_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyKeyRepo struct {
	apikey.Store
	hashReads atomic.Int32
	idReads   atomic.Int32
	touches   atomic.Int32
	shareRead atomic.Int32
}

func (s *spyKeyRepo) FindBySecretHash(ctx context.Context, h string) (apikey.APIKey, error) {
	s.hashReads.Add(1)
	return s.Store.FindBySecretHash(ctx, h)
}
func (s *spyKeyRepo) Get(ctx context.Context, target scope.ScopeRef, id string) (apikey.APIKey, error) {
	s.idReads.Add(1)
	return s.Store.Get(ctx, target, id)
}
func (s *spyKeyRepo) GetForShare(ctx context.Context, target scope.ScopeRef, id string) (apikey.APIKey, error) {
	s.shareRead.Add(1)
	return s.Store.GetForShare(ctx, target, id)
}
func (s *spyKeyRepo) TouchLastUsed(ctx context.Context, target scope.ScopeRef, id string, at time.Time) error {
	s.touches.Add(1)
	return s.Store.TouchLastUsed(ctx, target, id, at)
}

func TestAPIKeyCacheTouchThrottleAndRevoke(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey-cache.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Pool().Close() }()
	dialect := res.Dialect()
	runner, err := migration.New(res.Pool(), dialect, migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(dialect.Engine),
	}), 4500001, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "apikey", Directory: "apikey"}}); err != nil {
		t.Fatal(err)
	}
	mem, err := apikeydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyKeyRepo{Store: mem}
	cacheStore, _ := kcache.NewMemory(64, clk)

	svc, err := apikey.NewService(apikey.Config{
		Store:       spy,
		Clock:       clk,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Cache:       cacheStore,
		CacheTTL:    time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	admCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})

	issued, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{
		Name:        "svc-a",
		Permissions: []string{"orders.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cred := secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}

	// First Verify hits DB and touches LastUsedAt immediately.
	if _, err := svc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if spy.touches.Load() != 1 {
		t.Fatalf("first Verify must touch LastUsedAt immediately, got %d", spy.touches.Load())
	}
	// Second Verify populates cache after touch invalidation; third hits cache with 0 DB reads & 0 touches.
	if _, err := svc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	hBefore := spy.hashReads.Load()
	if _, err := svc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if spy.touches.Load() != 1 || spy.hashReads.Load() != hBefore {
		t.Fatalf("expected throttled cache hit: touches=%d hashReads=%d->%d", spy.touches.Load(), hBefore, spy.hashReads.Load())
	}

	// Advance clock by 30s -> TouchLastUsed fires again!
	clk.Advance(30 * time.Second)
	if _, err := svc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if spy.touches.Load() != 2 {
		t.Fatalf("expected touch after 30s window, got %d", spy.touches.Load())
	}

	// Revoke immediately blocks subsequent Verify.
	if err := svc.Revoke(admCtx, allowAuthz{}, issued.Key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, cred); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("revoked key must fail Verify immediately: %v", err)
	}

	// Negative throttle disables throttling.
	svcNoThrottle, err := apikey.NewService(apikey.Config{
		Store:                 spy,
		Clock:                 clk,
		DefaultMode:           apikey.AuthorityModeIndependentService,
		LastUsedTouchInterval: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	issued2, err := svcNoThrottle.Create(admCtx, allowAuthz{}, apikey.CreateRequest{
		Name:        "svc-b",
		Permissions: []string{"orders.read"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tBefore := spy.touches.Load()
	_, _ = svcNoThrottle.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issued2.Secret})
	_, _ = svcNoThrottle.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issued2.Secret})
	if spy.touches.Load() != tBefore+2 {
		t.Fatalf("expected unthrottled touches=+2, got +%d", spy.touches.Load()-tBefore)
	}
}

type allowAuthz struct{}

func (allowAuthz) Authorize(context.Context, string) error { return nil }
