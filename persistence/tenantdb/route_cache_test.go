package tenantdb_test

import (
	"bytes"
	"context"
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
	decrypts atomic.Int32
}

func (e *spyEncryptor) Encrypt(ctx context.Context, purpose string, plaintext, aad []byte) ([]byte, error) {
	return e.inner.Encrypt(ctx, purpose, plaintext, aad)
}
func (e *spyEncryptor) Decrypt(ctx context.Context, purpose string, ciphertext, aad []byte) ([]byte, error) {
	e.decrypts.Add(1)
	return e.inner.Decrypt(ctx, purpose, ciphertext, aad)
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
	kr, _ := keyring.NewManager(memRing, keyring.WithClock(clk))
	_, _ = kr.EnsureActive(ctx, tenantdb.PurposeDSNEncryption, keyring.AlgAES256GCM)
	baseEnc, _ := keyring.NewAESGCMEncryptor(kr, false)
	enc := &spyEncryptor{inner: baseEnc}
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
	rawRC, _ := kcache.NewMemory(32, clk)
	capRC := &captureRouteCache{inner: rawRC}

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
	reads0, dec0 := store.reads.Load(), enc.decrypts.Load()
	r2, err := router.Resolve(dedCtx)
	if err != nil {
		t.Fatal(err)
	}
	r2.(interface{ Release() }).Release()
	if store.reads.Load() != reads0 || enc.decrypts.Load() != dec0 {
		t.Fatalf("expected 0 DB reads & 0 decrypts on warm pool: reads %d->%d dec %d->%d", reads0, store.reads.Load(), dec0, enc.decrypts.Load())
	}

	// SECURITY: Plaintext DSN must NEVER appear in RouteCache values.
	for _, raw := range capRC.values {
		if bytes.Contains(raw, []byte(plainDSN)) || bytes.Contains(raw, []byte("supersecret")) {
			t.Fatal("SECURITY VIOLATION: plaintext DSN leaked into RouteCache!")
		}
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
