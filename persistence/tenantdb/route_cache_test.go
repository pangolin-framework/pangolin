package tenantdb_test

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyRouteStore struct {
	recs  map[string]tenantdb.Record
	reads atomic.Int32
}

func (s *spyRouteStore) Upsert(_ context.Context, r tenantdb.Record) error {
	s.recs[r.TenantID] = r
	return nil
}
func (s *spyRouteStore) Get(_ context.Context, tid string) (tenantdb.Record, bool, error) {
	s.reads.Add(1)
	r, ok := s.recs[tid]
	return r, ok, nil
}
func (s *spyRouteStore) Delete(_ context.Context, tid string) error {
	delete(s.recs, tid)
	return nil
}
func (s *spyRouteStore) List(context.Context) ([]tenantdb.Record, error) { return nil, nil }

type spyEncryptor struct {
	inner    keyring.EnvelopeEncryptor
	ring     keyring.KeyRing
	decrypts atomic.Int32
}

func (e *spyEncryptor) KeyRing() keyring.KeyRing { return e.ring }
func (e *spyEncryptor) Encrypt(ctx context.Context, purpose string, plaintext, aad []byte) ([]byte, error) {
	return e.inner.Encrypt(ctx, purpose, plaintext, aad)
}
func (e *spyEncryptor) Decrypt(ctx context.Context, purpose string, ciphertext, aad []byte) ([]byte, error) {
	e.decrypts.Add(1)
	return e.inner.Decrypt(ctx, purpose, ciphertext, aad)
}

type spyKeyRingStore struct {
	inner keyring.Store
	gets  atomic.Int32
}

func (s *spyKeyRingStore) Active(ctx context.Context, purpose string) (keyring.Key, error) {
	return s.inner.Active(ctx, purpose)
}
func (s *spyKeyRingStore) Get(ctx context.Context, purpose, keyID string) (keyring.Key, error) {
	s.gets.Add(1)
	return s.inner.Get(ctx, purpose, keyID)
}
func (s *spyKeyRingStore) List(ctx context.Context, purpose string) ([]keyring.KeyMetadata, error) {
	return s.inner.List(ctx, purpose)
}
func (s *spyKeyRingStore) PutIfNoActive(ctx context.Context, k keyring.Key) (keyring.Key, bool, error) {
	return s.inner.PutIfNoActive(ctx, k)
}
func (s *spyKeyRingStore) Rotate(ctx context.Context, next keyring.Key) error {
	return s.inner.Rotate(ctx, next)
}
func (s *spyKeyRingStore) Revoke(ctx context.Context, purpose, keyID string) error {
	return s.inner.Revoke(ctx, purpose, keyID)
}

type captureRouteCache struct {
	inner  *kcache.Memory
	values [][]byte
}

func (c *captureRouteCache) Backend() string { return "redis" }
func (c *captureRouteCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	return c.inner.Get(ctx, k)
}
func (c *captureRouteCache) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	c.values = append(c.values, append([]byte(nil), v...))
	return c.inner.Set(ctx, k, v, ttl)
}
func (c *captureRouteCache) Delete(ctx context.Context, k kcache.Key) error {
	return c.inner.Delete(ctx, k)
}
func (c *captureRouteCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	return c.inner.DeleteMany(ctx, keys...)
}
func (c *captureRouteCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	return c.inner.GetMany(ctx, keys)
}
func (c *captureRouteCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	return c.inner.SetMany(ctx, items, ttl)
}
func (c *captureRouteCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return c.inner.Load(ctx, k, ttl, load)
}

type dummyDBRes struct{ key string }

func (dummyDBRes) Capabilities() dbport.Capabilities { return dbport.Capabilities{} }
func (d dummyDBRes) DatabaseKey() string             { return d.key }
func (d dummyDBRes) RequiresTransaction() bool       { return false }
func (d dummyDBRes) Dialect() dbport.Dialect         { return dbport.SQLiteDialect }
func (d dummyDBRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, nil, nil
}

func tenantCtxForRoute(t *testing.T, tid string) context.Context {
	t.Helper()
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tid, true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	ctx, err := reg.Bind(t.Context(), scope.ScopeRef{TenantID: tid, Kind: "tenant", ID: tid})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestTenantDBRouteCacheNegativeNoPlaintextAndSkipDecrypt(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	memRing, _ := keyring.NewMemoryStore()
	spyRing := &spyKeyRingStore{inner: memRing}
	rawRC, _ := kcache.NewMemory(32, clk)
	capRC := &captureRouteCache{inner: rawRC}
	kr, _ := keyring.NewManager(spyRing, keyring.WithClock(clk), keyring.WithCache(capRC))
	activeKey, _ := kr.EnsureActive(ctx, tenantdb.PurposeDSNEncryption, keyring.AlgAES256GCM)
	baseEnc, _ := keyring.NewAESGCMEncryptor(kr, false)
	enc := &spyEncryptor{inner: baseEnc, ring: kr}
	store := &spyRouteStore{recs: map[string]tenantdb.Record{}}
	poolCache, _ := tenantdb.NewPoolCache(tenantdb.CacheConfig{
		MaxPools: 8,
		IdleTTL:  time.Minute,
		Clock:    clk,
		Opener: func(_ context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
			return dummyDBRes{key: dsn}, func() error { return nil }, nil
		},
	})
	defer func() { _ = poolCache.Close() }()

	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource:  dummyDBRes{key: "shared"},
		Store:            store,
		Encryptor:        enc,
		Cache:            poolCache,
		Clock:            clk,
		RouteCache:       capRC,
		RouteCacheTTL:    time.Minute,
		RouteNegativeTTL: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Shared-DB tenant negatively cached -> 0 extra DB reads.
	sharedCtx := tenantCtxForRoute(t, "shared-t")
	if _, err := router.Resolve(sharedCtx); err != nil {
		t.Fatal(err)
	}
	if _, err := router.Resolve(sharedCtx); err != nil {
		t.Fatal(err)
	}
	if store.reads.Load() != 1 {
		t.Fatalf("expected negative cache hit (1 read), got %d", store.reads.Load())
	}

	// Dedicated tenant: warm pool skips BOTH DB read AND Decrypt/KeyRing!
	const plainDSN = "postgres://admin:supersecret@db.internal/ded"
	if _, err := router.SetTenantDatabase(ctx, "ded-t", dbport.EnginePostgres, plainDSN, tenantdb.StateActive); err != nil {
		t.Fatal(err)
	}
	dedCtx := tenantCtxForRoute(t, "ded-t")
	r1, err := router.Resolve(dedCtx)
	if err != nil {
		t.Fatal(err)
	}
	r1.(interface{ Release() }).Release()
	reads0, dec0, kr0 := store.reads.Load(), enc.decrypts.Load(), spyRing.gets.Load()
	r2, err := router.Resolve(dedCtx)
	if err != nil {
		t.Fatal(err)
	}
	r2.(interface{ Release() }).Release()
	if store.reads.Load() != reads0 || enc.decrypts.Load() != dec0 || spyRing.gets.Load() != kr0 {
		t.Fatalf("expected 0 DB reads, 0 decrypts, and 0 keyring DB reads on warm pool: reads %d->%d dec %d->%d kr %d->%d", reads0, store.reads.Load(), dec0, enc.decrypts.Load(), kr0, spyRing.gets.Load())
	}

	// SECURITY: Plaintext DSN must NEVER appear in RouteCache values.
	for _, raw := range capRC.values {
		if bytes.Contains(raw, []byte(plainDSN)) || bytes.Contains(raw, []byte("supersecret")) {
			t.Fatal("SECURITY VIOLATION: plaintext DSN leaked into RouteCache!")
		}
	}

	// Revoking PurposeDSNEncryption key immediately fails closed even with warm PoolCache + KeyRing cache.
	if err := kr.Revoke(ctx, tenantdb.PurposeDSNEncryption, activeKey.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := router.Resolve(dedCtx); err == nil {
		t.Fatal("warm PoolCache Resolve must fail closed immediately after PurposeDSNEncryption key revoke")
	}
	if _, err := kr.EnsureActive(ctx, tenantdb.PurposeDSNEncryption, keyring.AlgAES256GCM); err != nil {
		t.Fatal(err)
	}
	if _, err := router.SetTenantDatabase(ctx, "ded-t", dbport.EnginePostgres, plainDSN, tenantdb.StateActive); err != nil {
		t.Fatal(err)
	}

	// RemoveTenantDatabase invalidates RouteCache and PoolCache.
	if err := router.RemoveTenantDatabase(ctx, "ded-t"); err != nil {
		t.Fatal(err)
	}
	resAfter, err := router.Resolve(dedCtx)
	if err != nil {
		t.Fatal(err)
	}
	if resAfter.(interface{ DatabaseKey() string }).DatabaseKey() != "shared" {
		t.Fatal("expected fallback to shared DB after RemoveTenantDatabase")
	}
}

type barrierRouteStore struct {
	*spyRouteStore
	entered chan struct{}
	release chan struct{}
	pause   atomic.Bool
}

func (b *barrierRouteStore) Get(ctx context.Context, tid string) (tenantdb.Record, bool, error) {
	rec, ok, err := b.spyRouteStore.Get(ctx, tid)
	if b.pause.CompareAndSwap(true, false) {
		close(b.entered)
		<-b.release
	}
	return rec, ok, err
}

func TestTenantDBRouteCacheSlowReaderBarrierAndRevokedKeyWarmPool(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	memRing, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	kr, err := keyring.NewManager(memRing, keyring.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	activeKey, err := kr.EnsureActive(ctx, tenantdb.PurposeDSNEncryption, keyring.AlgAES256GCM)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(kr, false)
	if err != nil {
		t.Fatal(err)
	}
	baseStore := &spyRouteStore{recs: map[string]tenantdb.Record{}}
	store := &barrierRouteStore{
		spyRouteStore: baseStore,
		entered:       make(chan struct{}),
		release:       make(chan struct{}),
	}
	poolCache, err := tenantdb.NewPoolCache(tenantdb.CacheConfig{
		MaxPools: 8,
		IdleTTL:  time.Minute,
		Clock:    clk,
		Opener: func(_ context.Context, _ dbport.Engine, dsn string) (dbport.Resource, func() error, error) {
			return dummyDBRes{key: dsn}, func() error { return nil }, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := poolCache.Close(); cerr != nil {
			t.Errorf("poolCache.Close: %v", cerr)
		}
	}()
	rc, err := kcache.NewMemory(32, clk)
	if err != nil {
		t.Fatal(err)
	}
	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource:  dummyDBRes{key: "shared"},
		Store:            store,
		Encryptor:        enc,
		Cache:            poolCache,
		Clock:            clk,
		RouteCache:       rc,
		RouteCacheTTL:    time.Minute,
		RouteNegativeTTL: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := router.SetTenantDatabase(ctx, "t-rev", dbport.EnginePostgres, "postgres://u:p@db/t1", tenantdb.StateActive); err != nil {
		t.Fatal(err)
	}
	tCtx := tenantCtxForRoute(t, "t-rev")
	// Warm both RouteCache and PoolCache.
	r1, err := router.Resolve(tCtx)
	if err != nil {
		t.Fatal(err)
	}
	r1.(interface{ Release() }).Release()

	// Revoke PurposeDSNEncryption key -> warm PoolCache hit MUST fail closed immediately!
	if err := kr.Revoke(ctx, tenantdb.PurposeDSNEncryption, activeKey.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := router.Resolve(tCtx); err == nil {
		t.Fatal("warm PoolCache Resolve must fail closed immediately after PurposeDSNEncryption key revoke")
	}

	// Slow-reader barrier: reader loads active record, pauses while RemoveTenantDatabase commits,
	// and must NOT poison RouteCache with the deleted route.
	if _, err := kr.EnsureActive(ctx, tenantdb.PurposeDSNEncryption, keyring.AlgAES256GCM); err != nil {
		t.Fatal(err)
	}
	if _, err := router.SetTenantDatabase(ctx, "t-bar", dbport.EnginePostgres, "postgres://u:p@db/bar", tenantdb.StateActive); err != nil {
		t.Fatal(err)
	}
	barCtx := tenantCtxForRoute(t, "t-bar")
	store.pause.Store(true)
	errCh := make(chan error, 1)
	go func() {
		r, rerr := router.Resolve(barCtx)
		if rerr == nil {
			r.(interface{ Release() }).Release()
		}
		errCh <- rerr
	}()
	<-store.entered
	if err := router.RemoveTenantDatabase(ctx, "t-bar"); err != nil {
		t.Fatal(err)
	}
	close(store.release)
	if err := <-errCh; err != nil {
		t.Fatalf("slow reader returned error: %v", err)
	}
	after, err := router.Resolve(barCtx)
	if err != nil {
		t.Fatalf("Resolve after remove failed: %v", err)
	}
	if got := after.(interface{ DatabaseKey() string }).DatabaseKey(); got != "shared" {
		t.Fatalf("slow reader poisoned RouteCache: got %q, want shared", got)
	}
	if _, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: dummyDBRes{key: "shared"},
		Store:           store,
		Encryptor:       enc,
		Cache:           poolCache,
		RouteEpochTTL:   -time.Second,
	}); !errors.Is(err, tenantdb.ErrInvalid) {
		t.Fatalf("negative RouteEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: dummyDBRes{key: "shared"},
		Store:           store,
		Encryptor:       enc,
		Cache:           poolCache,
		RouteEpochTTL:   10 * time.Minute,
	}); err != nil {
		t.Fatalf("positive RouteEpochTTL failed: %v", err)
	}
}
