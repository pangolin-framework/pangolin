package keyring_test

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

type spyKeyStore struct {
	inner       keyring.Store
	activeReads atomic.Int32
	getReads    atomic.Int32
}

func (s *spyKeyStore) Active(ctx context.Context, purpose string) (keyring.Key, error) {
	s.activeReads.Add(1)
	return s.inner.Active(ctx, purpose)
}
func (s *spyKeyStore) Get(ctx context.Context, purpose, keyID string) (keyring.Key, error) {
	s.getReads.Add(1)
	return s.inner.Get(ctx, purpose, keyID)
}
func (s *spyKeyStore) List(ctx context.Context, purpose string) ([]keyring.KeyMetadata, error) {
	return s.inner.List(ctx, purpose)
}
func (s *spyKeyStore) PutIfNoActive(ctx context.Context, k keyring.Key) (keyring.Key, bool, error) {
	return s.inner.PutIfNoActive(ctx, k)
}
func (s *spyKeyStore) Rotate(ctx context.Context, next keyring.Key) error {
	return s.inner.Rotate(ctx, next)
}
func (s *spyKeyStore) Revoke(ctx context.Context, purpose, keyID string) error {
	return s.inner.Revoke(ctx, purpose, keyID)
}

type inspectCache struct {
	inner  *kcache.Memory
	values [][]byte
}

func (c *inspectCache) Backend() string { return "redis" }
func (c *inspectCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	return c.inner.Get(ctx, k)
}
func (c *inspectCache) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	c.values = append(c.values, append([]byte(nil), v...))
	return c.inner.Set(ctx, k, v, ttl)
}
func (c *inspectCache) Delete(ctx context.Context, k kcache.Key) error {
	return c.inner.Delete(ctx, k)
}
func (c *inspectCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	return c.inner.DeleteMany(ctx, keys...)
}
func (c *inspectCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	return c.inner.GetMany(ctx, keys)
}
func (c *inspectCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	for _, it := range items {
		c.values = append(c.values, append([]byte(nil), it.Value...))
	}
	return c.inner.SetMany(ctx, items, ttl)
}
func (c *inspectCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return c.inner.Load(ctx, k, ttl, func(lctx context.Context) ([]byte, error) {
		v, err := load(lctx)
		if err == nil {
			c.values = append(c.values, append([]byte(nil), v...))
		}
		return v, err
	})
}

func TestKeyRingCacheNoSecretInExternalStoreAndClusterInvalidation(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	memStore, _ := keyring.NewMemoryStore()
	spy := &spyKeyStore{inner: memStore}
	rawCache, _ := kcache.NewMemory(64, clk)
	inspector := &inspectCache{inner: rawCache}

	m1, err := keyring.NewManager(spy, keyring.WithClock(clk), keyring.WithCache(inspector, keyring.WithCacheTTL(time.Minute), keyring.WithCacheCapacity(4)))
	if err != nil {
		t.Fatal(err)
	}
	m2, err := keyring.NewManager(spy, keyring.WithClock(clk), keyring.WithCache(inspector))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.NewManager(spy, keyring.WithCache(nil)); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatal("nil cache must fail")
	}

	k1, err := m1.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgAES256GCM)
	if err != nil {
		t.Fatal(err)
	}
	secret := k1.Material.Bytes()
	// Warm m1 and verify repeated Active/Get hit local cache (0 extra store reads).
	got1, err := m1.Active(ctx, keyring.PurposeJWTSigning)
	if err != nil || got1.ID != k1.ID {
		t.Fatal(err)
	}
	// Mutating/Zeroing caller copy must not corrupt cached key.
	got1.Material.Zero()
	readsBefore := spy.activeReads.Load()
	got2, err := m1.Active(ctx, keyring.PurposeJWTSigning)
	if err != nil || !bytes.Equal(got2.Material.Bytes(), secret) || spy.activeReads.Load() != readsBefore {
		t.Fatalf("expected cache hit with intact secret: readsBefore=%d after=%d err=%v", readsBefore, spy.activeReads.Load(), err)
	}
	_, _ = m1.Get(ctx, keyring.PurposeJWTSigning, k1.ID)
	gBefore := spy.getReads.Load()
	if _, err := m1.Get(ctx, keyring.PurposeJWTSigning, k1.ID); err != nil || spy.getReads.Load() != gBefore {
		t.Fatalf("expected Get cache hit: before=%d after=%d err=%v", gBefore, spy.getReads.Load(), err)
	}

	// SECURITY: Verify NO secret material was EVER written to external cache.
	for _, v := range inspector.values {
		if bytes.Contains(v, secret) {
			t.Fatal("SECURITY VIOLATION: raw keyring secret written to external cache store!")
		}
	}

	// Warm m2 then rotate via m1; m2 must immediately see new key.
	if _, err := m2.Active(ctx, keyring.PurposeJWTSigning); err != nil {
		t.Fatal(err)
	}
	k2, err := m1.Rotate(ctx, keyring.PurposeJWTSigning, keyring.AlgAES256GCM)
	if err != nil {
		t.Fatal(err)
	}
	afterRot, err := m2.Active(ctx, keyring.PurposeJWTSigning)
	if err != nil || afterRot.ID != k2.ID {
		t.Fatalf("m2 did not invalidate on Rotate: got=%s want=%s err=%v", afterRot.ID, k2.ID, err)
	}
	// Revoke k1 via m1; m2 must immediately reject it.
	if err := m1.Revoke(ctx, keyring.PurposeJWTSigning, k1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Get(ctx, keyring.PurposeJWTSigning, k1.ID); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("m2 allowed revoked key: %v", err)
	}
	// Verify no rotated secret leaked either.
	for _, v := range inspector.values {
		if bytes.Contains(v, k2.Material.Bytes()) {
			t.Fatal("SECURITY VIOLATION: rotated keyring secret written to external cache store!")
		}
	}
}

type barrierKeyStore struct {
	keyring.Store
	entered chan struct{}
	release chan struct{}
	pause   atomic.Bool
}

func (b *barrierKeyStore) Get(ctx context.Context, purpose, keyID string) (keyring.Key, error) {
	k, err := b.Store.Get(ctx, purpose, keyID)
	if b.pause.CompareAndSwap(true, false) {
		close(b.entered)
		<-b.release
	}
	return k, err
}

type failDeleteKeyCache struct {
	inner      *kcache.Memory
	failDelete atomic.Bool
}

func (c *failDeleteKeyCache) Backend() string { return "redis" }
func (c *failDeleteKeyCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	return c.inner.Get(ctx, k)
}
func (c *failDeleteKeyCache) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	return c.inner.Set(ctx, k, v, ttl)
}
func (c *failDeleteKeyCache) Delete(ctx context.Context, k kcache.Key) error {
	if c.failDelete.Load() {
		return errors.New("redis delete transient error")
	}
	return c.inner.Delete(ctx, k)
}
func (c *failDeleteKeyCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	if c.failDelete.Load() {
		return errors.New("redis delete transient error")
	}
	return c.inner.DeleteMany(ctx, keys...)
}
func (c *failDeleteKeyCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	return c.inner.GetMany(ctx, keys)
}
func (c *failDeleteKeyCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	return c.inner.SetMany(ctx, items, ttl)
}
func (c *failDeleteKeyCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return c.inner.Load(ctx, k, ttl, load)
}

func TestKeyRingCacheSlowReaderBarrierWithDeleteFailure(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	memStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	bs := &barrierKeyStore{
		Store:   memStore,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	rawCache, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	fdc := &failDeleteKeyCache{inner: rawCache}
	mgr, err := keyring.NewManager(bs, keyring.WithClock(clk), keyring.WithCache(fdc, keyring.WithCacheTTL(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	k1, err := mgr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgAES256GCM)
	if err != nil {
		t.Fatal(err)
	}
	// Pause slow reader inside store.Get while Revoke commits AND external Delete fails
	// (leaving the stale ver stamp in external cache). Local gen fence MUST still block resurrection!
	bs.pause.Store(true)
	errCh := make(chan error, 1)
	go func() {
		_, gerr := mgr.Get(ctx, keyring.PurposeJWTSigning, k1.ID)
		errCh <- gerr
	}()
	<-bs.entered
	fdc.failDelete.Store(true)
	// Revoke logs failing cache.Delete while DB revoke & clearPurposeLocal (gen++) already ran.
	if err := mgr.Revoke(ctx, keyring.PurposeJWTSigning, k1.ID); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	close(bs.release)
	if err := <-errCh; err != nil {
		t.Fatalf("in-flight Get before Revoke returned unexpected error: %v", err)
	}
	if _, err := mgr.Get(ctx, keyring.PurposeJWTSigning, k1.ID); !errors.Is(err, keyring.ErrKeyRevoked) {
		t.Fatalf("slow reader resurrected revoked key into local cache: got %v", err)
	}
	if _, err := keyring.NewManager(memStore, keyring.WithCache(rawCache, keyring.WithCacheEpochTTL(0))); !errors.Is(err, keyring.ErrInvalid) {
		t.Fatalf("zero WithCacheEpochTTL expected ErrInvalid, got %v", err)
	}
	if _, err := keyring.NewManager(memStore, keyring.WithCache(rawCache, keyring.WithCacheEpochTTL(10*time.Minute))); err != nil {
		t.Fatalf("positive WithCacheEpochTTL failed: %v", err)
	}
}
