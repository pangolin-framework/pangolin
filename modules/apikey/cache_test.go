package apikey_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyKeyRepo struct {
	apikey.Store
	hashReads atomic.Int32
	idReads   atomic.Int32
	touches   atomic.Int32
	shareRead atomic.Int32
	failGet   atomic.Bool
}

func (s *spyKeyRepo) KeySnapshotCurrent(ctx context.Context, target scope.ScopeRef, id, hash string) (bool, error) {
	return s.Store.(apikey.KeySnapshotValidator).KeySnapshotCurrent(ctx, target, id, hash)
}
func (s *spyKeyRepo) FindBySecretHash(ctx context.Context, h string) (apikey.APIKey, error) {
	s.hashReads.Add(1)
	return s.Store.FindBySecretHash(ctx, h)
}
func (s *spyKeyRepo) Get(ctx context.Context, target scope.ScopeRef, id string) (apikey.APIKey, error) {
	if s.failGet.Load() {
		return apikey.APIKey{}, errors.New("temporary read failure")
	}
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

type failKeyDelete struct {
	*kcache.Memory
	fail bool
}

func (m *failKeyDelete) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	if m.fail {
		return errors.New("injected epoch deletion failure")
	}
	return m.Memory.DeleteMany(ctx, keys...)
}

func (m *failKeyDelete) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	if m.fail {
		return errors.New("injected cache write failure")
	}
	return m.Memory.Set(ctx, k, v, ttl)
}

func TestAPIKeyCacheTouchThrottleAndRevoke(t *testing.T) {
	t.Run("healthy", func(t *testing.T) { testCacheRevoke(t, false) })
	t.Run("write_outage", func(t *testing.T) { testCacheRevoke(t, true) })
}
func testCacheRevoke(t *testing.T, failWrites bool) {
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
	memCache, _ := kcache.NewMemory(64, clk)
	cacheStore := &failKeyDelete{Memory: memCache}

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

	// Revoke immediately blocks subsequent Verify, even if pre-revoke Get fails transiently.
	if _, err := svc.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	plain, err := apikey.NewService(apikey.Config{Store: struct{ apikey.Store }{mem}, Clock: clk, DefaultMode: apikey.AuthorityModeIndependentService, Cache: cacheStore, CacheTTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.Verify(ctx, cred); err != nil {
		t.Fatal(err)
	}
	cacheStore.fail = failWrites
	spy.failGet.Store(true)
	if err := svc.Revoke(admCtx, allowAuthz{}, issued.Key.ID); err != nil {
		t.Fatal(err)
	}
	spy.failGet.Store(false)
	cacheStore.fail = false
	dbKey, err := mem.Get(admCtx, issued.Key.Scope, issued.Key.ID)
	if err != nil || dbKey.RevokedAt == nil {
		t.Fatalf("expected revoked in DB: key=%+v err=%v", dbKey, err)
	}
	if _, err := svc.Verify(ctx, cred); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("revoked key must fail Verify immediately: %v", err)
	}

	// A second instance has no access to the writer's local bypass flag.
	peer, err := apikey.NewService(apikey.Config{Store: mem, Clock: clk, DefaultMode: apikey.AuthorityModeIndependentService, Cache: cacheStore, CacheTTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Verify(ctx, cred); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Errorf("second service accepted revoked key: %v", err)
	}

	var readers sync.WaitGroup
	for _, reader := range []*apikey.Service{peer, plain} {
		for range 4 {
			readers.Go(func() {
				if _, err := reader.Verify(ctx, cred); !errors.Is(err, secid.ErrUnauthenticated) {
					t.Errorf("stale API key: %v", err)
				}
			})
		}
	}
	readers.Wait()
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

type failingAPIKeyCache struct{ err error }

func (f failingAPIKeyCache) Backend() string { return "redis" }
func (f failingAPIKeyCache) Get(context.Context, kcache.Key) ([]byte, bool, error) {
	return nil, false, f.err
}
func (f failingAPIKeyCache) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return f.err
}
func (f failingAPIKeyCache) Delete(context.Context, kcache.Key) error        { return f.err }
func (f failingAPIKeyCache) DeleteMany(context.Context, ...kcache.Key) error { return f.err }
func (f failingAPIKeyCache) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, f.err
}
func (f failingAPIKeyCache) SetMany(context.Context, []kcache.Item, time.Duration) error {
	return f.err
}
func (f failingAPIKeyCache) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, f.err
}

func TestAPIKeyCacheRotateAuthorizerRevalidateAndNegative(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey-cache2.db"), MaxOpen: 2})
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
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 1,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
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

	target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	admCtx, _ := sReg.Bind(ctx, target)
	issued, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{Name: "rot", Permissions: []string{"doc.read"}})
	if err != nil {
		t.Fatal(err)
	}

	// Negative ErrNotFound caching uses short negCacheTTL (5s).
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "pgk_missing_0000000000000000"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("expected unauthenticated for missing key, got %v", err)
	}
	h0 := spy.hashReads.Load()
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "pgk_missing_0000000000000000"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatal("expected cached negative miss")
	}
	if spy.hashReads.Load() != h0 {
		t.Fatalf("expected negative cache hit, reads %d->%d", h0, spy.hashReads.Load())
	}
	clk.Advance(6 * time.Second)
	_, _ = svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "pgk_missing_0000000000000000"})
	if spy.hashReads.Load() != h0+1 {
		t.Fatalf("expected reload after negCacheTTL expiry, reads %d->%d", h0, spy.hashReads.Load())
	}

	// NewAuthorizer + CurrentKey hit getCached with 0 extra DB Get calls on second call.
	authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	keyPrincipal := scope.PrincipalRef{Kind: secid.PrincipalService, ID: "apikey:" + issued.Key.ID}
	keyIDFn := func(context.Context) (scope.PrincipalRef, string, bool) { return keyPrincipal, "t1", true }
	keyReg, _ := scope.NewRegistry(keyIDFn, scope.TenantScopeProvider{Identity: keyIDFn})
	keyCtx, _ := keyReg.Bind(ctx, target)
	if _, err := svc.CurrentKey(keyCtx); err != nil {
		t.Fatal(err)
	}
	g0 := spy.idReads.Load()
	if err := authz.Authorize(keyCtx, "doc.read"); err != nil {
		t.Fatal(err)
	}
	if spy.idReads.Load() != g0 {
		t.Fatalf("expected Authorizer getCached hit: %d->%d", g0, spy.idReads.Load())
	}

	// Revalidate LockRow=false uses cache; LockRow=true inside ReadWrite UOW calls GetForShare.
	workerFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalService, ID: "worker-1"}, "t1", true
	}
	wReg, _ := scope.NewRegistry(workerFn, scope.TenantScopeProvider{Identity: workerFn})
	wCtx, _ := wReg.Bind(ctx, target)
	if _, err := svc.Revalidate(wCtx, apikey.RevalidateRequest{Target: target, KeyID: issued.Key.ID, Permission: "doc.read", LockRow: false}); err != nil {
		t.Fatal(err)
	}
	if spy.idReads.Load() != g0 || spy.shareRead.Load() != 0 {
		t.Fatalf("expected LockRow=false cache hit: idReads=%d->%d share=%d", g0, spy.idReads.Load(), spy.shareRead.Load())
	}
	if err := mgr.Within(wCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		req, err := apikey.NewWorkerRevalidateRequest(target, issued.Key.ID, "doc.read", nil, nil)
		if err != nil {
			return err
		}
		_, err = svc.Revalidate(txCtx, req)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if spy.shareRead.Load() != 1 {
		t.Fatalf("expected LockRow=true to call GetForShare, got %d", spy.shareRead.Load())
	}

	// Rotate evicts old and new hashes cleanly; both work during grace period.
	rotated, err := svc.Rotate(admCtx, allowAuthz{}, issued.Key.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}); err != nil {
		t.Fatalf("old secret should work during grace period: %v", err)
	}
	if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: rotated.Secret}); err != nil {
		t.Fatalf("new secret must verify: %v", err)
	}

	// Cache outage degrades gracefully to authoritative store.
	badSvc, err := apikey.NewService(apikey.Config{
		Store:       spy,
		Clock:       clk,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Cache:       failingAPIKeyCache{err: errors.New("redis down")},
		CacheTTL:    time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badSvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: rotated.Secret}); err != nil {
		t.Fatalf("expected Verify fallback on cache outage: %v", err)
	}
	if _, err := badSvc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: "pgk_missing_0000000000000000"}); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatal("expected unauthenticated fallback on negative cache outage")
	}
}

type barrierAPIKeyRepo struct {
	*spyKeyRepo
	entered chan struct{}
	release chan struct{}
	pause   atomic.Bool
}

func (b *barrierAPIKeyRepo) FindBySecretHash(ctx context.Context, h string) (apikey.APIKey, error) {
	k, err := b.spyKeyRepo.FindBySecretHash(ctx, h)
	if b.pause.CompareAndSwap(true, false) {
		close(b.entered)
		<-b.release
	}
	return k, err
}

func TestAPIKeySlowReaderBarrierAndConcurrentRotateRevoke(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey-barrier.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := res.Pool().Close(); cerr != nil {
			t.Errorf("close sqlite: %v", cerr)
		}
	}()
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
	dbStore, err := apikeydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyKeyRepo{Store: dbStore}
	repo := &barrierAPIKeyRepo{
		spyKeyRepo: spy,
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	cacheStore, err := kcache.NewMemory(128, clk)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:       repo,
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
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	admCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	issued, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{Name: "bar", Permissions: []string{"doc.read"}})
	if err != nil {
		t.Fatal(err)
	}
	cred := secid.Credential{Kind: secid.APIKeyKind, Value: issued.Secret}

	// Slow-reader barrier: reader loads valid key, pauses while Revoke commits, and must NOT poison hash cache.
	repo.pause.Store(true)
	errCh := make(chan error, 1)
	go func() {
		_, verr := svc.Verify(ctx, cred)
		errCh <- verr
	}()
	<-repo.entered
	if err := svc.Revoke(admCtx, allowAuthz{}, issued.Key.ID); err != nil {
		t.Fatal(err)
	}
	close(repo.release)
	if err := <-errCh; err != nil {
		t.Fatalf("in-flight Verify before revoke commit failed unexpectedly: %v", err)
	}
	if _, err := svc.Verify(ctx, cred); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("slow reader poisoned hash cache after Revoke: got %v", err)
	}

	// Barrier-synchronized concurrent Rotate + Revoke + Verify: after all finish, key must fail Verify.
	issued2, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{Name: "conc", Permissions: []string{"doc.read"}})
	if err != nil {
		t.Fatal(err)
	}
	cred2 := secid.Credential{Kind: secid.APIKeyKind, Value: issued2.Secret}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var rotatedSecret atomic.Value
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		rot, rerr := svc.Rotate(admCtx, allowAuthz{}, issued2.Key.ID, time.Minute)
		if rerr == nil {
			rotatedSecret.Store(rot.Secret)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		if rerr := svc.Revoke(admCtx, allowAuthz{}, issued2.Key.ID); rerr != nil {
			t.Errorf("concurrent Revoke: %v", rerr)
		}
	}()
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 10 {
				_, verr := svc.Verify(ctx, cred2)
				if verr != nil && !errors.Is(verr, secid.ErrUnauthenticated) {
					t.Errorf("unexpected Verify error: %v", verr)
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	if _, err := svc.Verify(ctx, cred2); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("revoked original secret must fail Verify after concurrent Rotate+Revoke: %v", err)
	}
	if s, ok := rotatedSecret.Load().(string); ok && s != "" {
		if _, err := svc.Verify(ctx, secid.Credential{Kind: secid.APIKeyKind, Value: s}); !errors.Is(err, secid.ErrUnauthenticated) {
			t.Fatalf("revoked rotated secret must fail Verify after concurrent Rotate+Revoke: %v", err)
		}
	}
}

type claimReleaseAPIKeyRepo struct {
	*apikeydb.Store
	released atomic.Int32
}

func (r *claimReleaseAPIKeyRepo) ReleaseExpiryNotificationClaim(ctx context.Context, target scope.ScopeRef, keyID string, claimedAt time.Time) error {
	r.released.Add(1)
	return r.Store.ReleaseExpiryNotificationClaim(ctx, target, keyID, claimedAt)
}

func TestAPIKeyNotifyExpiringAndReleaseInvalidation(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey-notify.db"), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := res.Pool().Close(); cerr != nil {
			t.Errorf("close sqlite: %v", cerr)
		}
	}()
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
	dbStore, err := apikeydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	repo := &claimReleaseAPIKeyRepo{Store: dbStore}
	cacheStore, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	var hookErr error
	svc, err := apikey.NewService(apikey.Config{
		Store:       repo,
		Clock:       clk,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Cache:       cacheStore,
		CacheTTL:    time.Minute,
		OnExpiring: func(context.Context, apikey.APIKey) error {
			return hookErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	target := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	admCtx, err := sReg.Bind(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	keyCtxFor := func(k apikey.APIKey) context.Context {
		kIDFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return k.PrincipalRef(), "t1", true
		}
		kReg, kerr := scope.NewRegistry(kIDFn, scope.TenantScopeProvider{Identity: kIDFn})
		if kerr != nil {
			t.Fatal(kerr)
		}
		kc, kerr := kReg.Bind(ctx, target)
		if kerr != nil {
			t.Fatal(kerr)
		}
		return kc
	}

	// 1. MarkExpiryNotified invalidates cache so CurrentKey sees ExpiryNotifiedAt immediately.
	exp1 := clk.Now().Add(30 * time.Minute)
	issued1, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{
		Name:        "notify-ok",
		Permissions: []string{"doc.read"},
		ExpiresAt:   &exp1,
	})
	if err != nil {
		t.Fatal(err)
	}
	kCtx1 := keyCtxFor(issued1.Key)
	if got, err := svc.CurrentKey(kCtx1); err != nil || got.ExpiryNotifiedAt != nil {
		t.Fatalf("warm CurrentKey before notify: %+v err=%v", got, err)
	}
	notified, err := svc.NotifyExpiring(ctx, target, time.Hour)
	if err != nil || len(notified) != 1 {
		t.Fatalf("NotifyExpiring ok: len=%d err=%v", len(notified), err)
	}
	if got, err := svc.CurrentKey(kCtx1); err != nil || got.ExpiryNotifiedAt == nil {
		t.Fatalf("expected CurrentKey to observe ExpiryNotifiedAt immediately after NotifyExpiring: %+v err=%v", got, err)
	}

	// 2. Hook failure releases expiry claim and invalidates cache so CurrentKey sees ExpiryNotifiedAt == nil.
	exp2 := clk.Now().Add(30 * time.Minute)
	issued2, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{
		Name:        "notify-fail",
		Permissions: []string{"doc.read"},
		ExpiresAt:   &exp2,
	})
	if err != nil {
		t.Fatal(err)
	}
	kCtx2 := keyCtxFor(issued2.Key)
	if got, err := svc.CurrentKey(kCtx2); err != nil || got.ExpiryNotifiedAt != nil {
		t.Fatalf("warm CurrentKey before failing notify: %+v err=%v", got, err)
	}
	wantHookErr := errors.New("webhook unavailable")
	hookErr = wantHookErr
	if _, err := svc.NotifyExpiring(ctx, target, time.Hour); !errors.Is(err, wantHookErr) {
		t.Fatalf("expected hookErr, got %v", err)
	}
	if repo.released.Load() != 1 {
		t.Fatalf("expected ReleaseExpiryNotificationClaim called once, got %d", repo.released.Load())
	}
	if got, err := svc.CurrentKey(kCtx2); err != nil || got.ExpiryNotifiedAt != nil {
		t.Fatalf("expected ExpiryNotifiedAt cleared in cache after ReleaseExpiryNotificationClaim: %+v err=%v", got, err)
	}
}

func TestAPIKeyCacheSelfHealingAndDeferredRevokeHook(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC))
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apikey-heal.db"), MaxOpen: 2})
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
	dbStore, err := apikeydb.NewStore(res.Pool(), dialect)
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyKeyRepo{Store: dbStore}
	memCache, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	cacheStore := &failKeyDelete{Memory: memCache}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 1,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}

	var hookCalls int
	svc, err := apikey.NewService(apikey.Config{
		Store:       spy,
		Clock:       clk,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Cache:       cacheStore,
		CacheTTL:    time.Minute,
		OnRevoked:   func(context.Context, scope.ScopeRef, string) { hookCalls++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"}, "t1", true
	}
	sReg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	admCtx, err := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	k1, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{Name: "k1", Permissions: []string{"doc.read"}})
	if err != nil {
		t.Fatal(err)
	}
	k2, err := svc.Create(admCtx, allowAuthz{}, apikey.CreateRequest{Name: "k2", Permissions: []string{"doc.read"}})
	if err != nil {
		t.Fatal(err)
	}
	cred1 := secid.Credential{Kind: secid.APIKeyKind, Value: k1.Secret}
	cred2 := secid.Credential{Kind: secid.APIKeyKind, Value: k2.Secret}

	// Warm k2 cache (two verifies: first touches LastUsedAt, second populates cache).
	if _, err := svc.Verify(ctx, cred2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, cred2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, cred1); err != nil {
		t.Fatal(err)
	}

	// 1. Rolled-back Revoke inside UOW must NOT fire OnRevoked.
	rbErr := errors.New("abort revoke")
	err = mgr.Within(admCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		if rerr := svc.RevokeWithReason(tx, allowAuthz{}, k1.Key.ID, "rollback"); rerr != nil {
			return rerr
		}
		if hookCalls != 0 {
			t.Errorf("OnRevoked fired before commit: %d", hookCalls)
		}
		return rbErr
	})
	if !errors.Is(err, rbErr) || hookCalls != 0 {
		t.Fatalf("rolled-back Revoke err=%v hookCalls=%d", err, hookCalls)
	}

	// 2. Outage during committed Revoke fires hook once and puts guard in bypass;
	// after cache recovers, Verify on active k2 self-heals and resumes cached hits.
	cacheStore.fail = true
	if err := mgr.Within(admCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(tx context.Context) error {
		return svc.Revoke(tx, allowAuthz{}, k1.Key.ID)
	}); err != nil {
		t.Fatal(err)
	}
	if hookCalls != 1 {
		t.Fatalf("committed Revoke hookCalls=%d, want 1", hookCalls)
	}
	cacheStore.fail = false
	if _, err := svc.Verify(ctx, cred2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Verify(ctx, cred1); !errors.Is(err, secid.ErrUnauthenticated) {
		t.Fatalf("revoked k1 accepted after recovery: %v", err)
	}
	hBefore := spy.hashReads.Load()
	if _, err := svc.Verify(ctx, cred2); err != nil {
		t.Fatal(err)
	}
	if spy.hashReads.Load() != hBefore {
		t.Fatalf("expected Verify cache hits to resume after recovery: hashReads %d->%d", hBefore, spy.hashReads.Load())
	}
}
