package cache_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pcache "github.com/pangolin-framework/pangolin/platform/cache"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

type stubDistCache struct {
	*kcache.Memory
	backend string
}

func (s stubDistCache) Backend() string { return s.backend }

type captureSecretsCache struct {
	inner *kcache.Memory
	mu    sync.Mutex
	vals  [][]byte
}

func (c *captureSecretsCache) Backend() string { return "redis" }
func (c *captureSecretsCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	return c.inner.Get(ctx, k)
}
func (c *captureSecretsCache) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	c.mu.Lock()
	c.vals = append(c.vals, append([]byte(nil), v...))
	c.mu.Unlock()
	return c.inner.Set(ctx, k, v, ttl)
}
func (c *captureSecretsCache) Delete(ctx context.Context, k kcache.Key) error {
	return c.inner.Delete(ctx, k)
}
func (c *captureSecretsCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	return c.inner.DeleteMany(ctx, keys...)
}
func (c *captureSecretsCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	return c.inner.GetMany(ctx, keys)
}
func (c *captureSecretsCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	c.mu.Lock()
	for _, it := range items {
		c.vals = append(c.vals, append([]byte(nil), it.Value...))
	}
	c.mu.Unlock()
	return c.inner.SetMany(ctx, items, ttl)
}
func (c *captureSecretsCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return c.inner.Load(ctx, k, ttl, load)
}

type failingStore struct{ err error }

func (f failingStore) Backend() string { return "redis" }
func (f failingStore) Get(context.Context, kcache.Key) ([]byte, bool, error) {
	return nil, false, f.err
}
func (f failingStore) Set(context.Context, kcache.Key, []byte, time.Duration) error { return f.err }
func (f failingStore) Delete(context.Context, kcache.Key) error                     { return f.err }
func (f failingStore) DeleteMany(context.Context, ...kcache.Key) error              { return f.err }
func (f failingStore) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, f.err
}
func (f failingStore) SetMany(context.Context, []kcache.Item, time.Duration) error { return f.err }
func (f failingStore) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, f.err
}

type probeModule struct {
	gotStore kcache.Store
	gotOpts  kcache.Options
}

func (probeModule) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "cache-probe", Version: "0.1.0"}
}
func (p *probeModule) Configure(b module.RootBuilder) error {
	return nil
}

func (p *probeModule) Start(ctx context.Context, rt module.Runtime) error {
	st, err := di.ResolveCache(ctx, rt.Services())
	if err != nil {
		return err
	}
	opts, err := di.ResolveCacheOptions(ctx, rt.Services())
	if err != nil {
		return err
	}
	p.gotStore = st
	p.gotOpts = opts
	return nil
}

func TestUC_CACHE_01_HostDIAndRequireDistributedStartupGuard(t *testing.T) {
	baseDefaults := map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
	}

	t.Run("happy-host-injects-memory-singleton-and-options", func(t *testing.T) {
		clk := clock.NewSentinelFake()
		opts := kcache.DefaultOptions()
		opts.KeyPrefix = "ucapp"
		probe := &probeModule{}
		defs := map[string]string{
			"uow.default_timeout":        "5s",
			"uow.cleanup_timeout":        "2s",
			"uow.hook_timeout":           "1s",
			"uow.max_requires_new_depth": "4",
			"cache.default_ttl":          "45s",
		}
		h, err := runtime.New(runtime.Options{
			Clock:          clk,
			CacheOptions:   &opts,
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, []config.Source{{Name: "defaults", Values: defs}})
		if err != nil {
			t.Fatal(err)
		}
		if err := runtime.StartRoot(t.Context(), h, probe); err != nil {
			t.Fatalf("StartRoot: %v", err)
		}
		t.Cleanup(func() { _ = h.Stop(context.Background()) })
		if kcache.BackendOf(probe.gotStore) != "memory" {
			t.Fatalf("expected default memory backend, got %q", kcache.BackendOf(probe.gotStore))
		}
		if probe.gotOpts.KeyPrefix != "ucapp" || probe.gotOpts.DefaultTTL != 45*time.Second {
			t.Fatalf("unexpected injected options: %+v", probe.gotOpts)
		}
	})

	t.Run("negative-require-distributed-rejects-memory-and-nop", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			store kcache.Store
		}{
			{"memory", nil},
			{"nop", kcache.Nop()},
		} {
			opts := kcache.DefaultOptions()
			opts.RequireDistributed = true
			h, err := runtime.New(runtime.Options{
				Cache:          tc.store,
				CacheOptions:   &opts,
				DrainTimeout:   time.Second,
				CleanupTimeout: time.Second,
			}, []config.Source{{Name: "defaults", Values: baseDefaults}})
			if err != nil {
				t.Fatal(err)
			}
			if err := runtime.StartRoot(t.Context(), h, &probeModule{}); err == nil || !strings.Contains(err.Error(), "require_distributed") {
				t.Fatalf("%s: expected require_distributed rejection, got %v", tc.name, err)
			}
		}
	})

	t.Run("boundary-custom-distributed-backend-passes-startup-guard", func(t *testing.T) {
		clk := clock.NewSentinelFake()
		mem, err := kcache.NewMemory(16, clk)
		if err != nil {
			t.Fatal(err)
		}
		opts := kcache.DefaultOptions()
		opts.RequireDistributed = true
		h, err := runtime.New(runtime.Options{
			Clock:          clk,
			Cache:          stubDistCache{Memory: mem, backend: "redis"},
			CacheOptions:   &opts,
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, []config.Source{{Name: "defaults", Values: baseDefaults}})
		if err != nil {
			t.Fatal(err)
		}
		probe := &probeModule{}
		if err := runtime.StartRoot(t.Context(), h, probe); err != nil {
			t.Fatalf("expected distributed backend to pass guard, got %v", err)
		}
		t.Cleanup(func() { _ = h.Stop(context.Background()) })
		if kcache.BackendOf(probe.gotStore) != "redis" {
			t.Fatalf("expected redis backend, got %q", kcache.BackendOf(probe.gotStore))
		}
	})

	t.Run("boundary-options-normalize-disable-prefix-and-reject-negatives", func(t *testing.T) {
		partial := kcache.Options{DefaultTTL: 45 * time.Second, NegativeTTL: 10 * time.Second, MemoryCapacity: 500}
		norm, err := partial.Normalize()
		if err != nil {
			t.Fatalf("Normalize partial failed: %v", err)
		}
		if norm.KeyPrefix != "pg" || norm.MinEpochTTL != 5*time.Minute {
			t.Fatalf("expected default pg prefix and 5m min epoch TTL, got %+v", norm)
		}
		noPrefix := kcache.Options{DisableKeyPrefix: true}
		normEmpty, err := noPrefix.Normalize()
		if err != nil || normEmpty.KeyPrefix != "" || !normEmpty.DisableKeyPrefix {
			t.Fatalf("expected DisableKeyPrefix empty prefix preserved: %+v err=%v", normEmpty, err)
		}
		if _, err := (kcache.Options{DefaultTTL: -time.Second}).Normalize(); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("negative DefaultTTL expected ErrInvalid, got %v", err)
		}
		if _, err := (kcache.Options{DisableKeyPrefix: true, KeyPrefix: "app"}).Normalize(); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("conflicting DisableKeyPrefix+KeyPrefix expected ErrInvalid, got %v", err)
		}
	})
}

type ucTx struct{}

func (ucTx) Commit(context.Context) error   { return nil }
func (ucTx) Rollback(context.Context) error { return nil }

type ucRes struct{}

func (ucRes) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, ucTx{}, nil
}

func TestUC_CACHE_02_UOWRYOWChildReadOnlyBypassAndNoRollbackPoisoning(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	store, err := kcache.NewMemory(32, clk)
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := reg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(ucRes{}, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.ReadCommitted,
	})
	if err != nil {
		t.Fatal(err)
	}
	vk, err := kcache.NewKey("uc", "t1", "ver", "item1")
	if err != nil {
		t.Fatal(err)
	}
	dataKey := func(ver string) (kcache.Key, error) {
		return kcache.NewKey("uc", "t1", "item", "item1", ver)
	}

	t.Run("happy-readonly-root-reads-and-populates-stamped-cache", func(t *testing.T) {
		var loads atomic.Int32
		for range 2 {
			err := mgr.Within(bound, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(roCtx context.Context) error {
				if uow.InWriteTransaction(roCtx) {
					return errors.New("ReadOnly root reported InWriteTransaction=true")
				}
				e, rerr := uow.CacheReadStamped(roCtx, store, vk, dataKey, time.Minute, 5*time.Second, func(context.Context) (kcache.Entry[string], error) {
					loads.Add(1)
					return kcache.Entry[string]{Found: true, Value: "v1"}, nil
				})
				if rerr != nil || !e.Found || e.Value != "v1" {
					return errors.New("unexpected stamped entry")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		if loads.Load() != 1 {
			t.Fatalf("expected 1 DB load across 2 ReadOnly roots, got %d", loads.Load())
		}
	})

	t.Run("negative-rw-root-and-ro-child-bypass-cache", func(t *testing.T) {
		var loads atomic.Int32
		err := mgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(rwCtx context.Context) error {
			if !uow.InWriteTransaction(rwCtx) {
				return errors.New("ReadWrite root must report InWriteTransaction=true")
			}
			return mgr.Within(rwCtx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(childCtx context.Context) error {
				if !uow.InWriteTransaction(childCtx) {
					return errors.New("ReadOnly child inside ReadWrite root must report InWriteTransaction=true")
				}
				e, rerr := uow.CacheReadStamped(childCtx, store, vk, dataKey, time.Minute, 5*time.Second, func(context.Context) (kcache.Entry[string], error) {
					loads.Add(1)
					return kcache.Entry[string]{Found: true, Value: "live"}, nil
				})
				if rerr != nil || e.Value != "live" {
					return errors.New("expected live load inside RO child of RW root")
				}
				return nil
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		if loads.Load() != 1 {
			t.Fatalf("RO child inside RW root must bypass cache (loads=%d)", loads.Load())
		}
	})

	t.Run("boundary-rollback-skips-post-commit-invalidation", func(t *testing.T) {
		before, hit, err := store.Get(ctx, vk)
		if err != nil || !hit {
			t.Fatalf("expected existing epoch key before rollback test: hit=%v err=%v", hit, err)
		}
		rbErr := errors.New("forced rollback")
		err = mgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(rwCtx context.Context) error {
			if ierr := uow.CacheInvalidateAfterCommit(rwCtx, store, vk); ierr != nil {
				return ierr
			}
			return rbErr
		})
		if !errors.Is(err, rbErr) {
			t.Fatalf("expected forced rollback error, got %v", err)
		}
		after, hit, err := store.Get(ctx, vk)
		if err != nil || !hit || !bytes.Equal(before, after) {
			t.Fatalf("rollback must NOT execute post-commit invalidation: before=%q after=%q hit=%v err=%v", before, after, hit, err)
		}
	})

	t.Run("boundary-nested-savepoints-defer-invalidation-to-outer-commit", func(t *testing.T) {
		res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "uc-sp.db"), MaxOpen: 1})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cerr := res.Pool().Close(); cerr != nil {
				t.Errorf("sqlite close: %v", cerr)
			}
		})
		spMgr, err := uow.NewManager(res, uow.DefaultOptions{
			DefaultTimeout:      5 * time.Second,
			CleanupTimeout:      time.Second,
			HookTimeout:         time.Second,
			MaxRequiresNewDepth: 2,
			DefaultIsolation:    uow.Serializable,
		})
		if err != nil {
			t.Fatal(err)
		}
		spKey, err := kcache.NewKey("uc", "t1", "sp", "1")
		if err != nil {
			t.Fatal(err)
		}
		prime := func() {
			if serr := store.Set(ctx, spKey, []byte("warm"), time.Minute); serr != nil {
				t.Fatal(serr)
			}
		}
		// Ensure dialect is used cleanly (real SQLite savepoint executes via persistence/sqlite).
		if res.Dialect().Engine != database.EngineSQLite {
			t.Fatalf("expected sqlite engine, got %s", res.Dialect().Engine)
		}
		// 1. Nested rollback + outer commit -> NO invalidation.
		prime()
		nestedAbort := errors.New("nested abort")
		if err := spMgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(outer context.Context) error {
			nerr := spMgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested, Transaction: uow.Transactional}, func(inner context.Context) error {
				if ierr := uow.CacheInvalidateAfterCommit(inner, store, spKey); ierr != nil {
					return ierr
				}
				return nestedAbort
			})
			if !errors.Is(nerr, uow.ErrNestedRolledBack) {
				t.Fatalf("expected ErrNestedRolledBack, got %v", nerr)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, hit, err := store.Get(ctx, spKey); err != nil || !hit {
			t.Fatalf("nested rollback + outer commit must NOT invalidate: hit=%v err=%v", hit, err)
		}
		// 2. Nested release + outer rollback -> NO invalidation.
		prime()
		outerAbort := errors.New("outer abort")
		err = spMgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(outer context.Context) error {
			if nerr := spMgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested, Transaction: uow.Transactional}, func(inner context.Context) error {
				return uow.CacheInvalidateAfterCommit(inner, store, spKey)
			}); nerr != nil {
				return nerr
			}
			return outerAbort
		})
		if !errors.Is(err, outerAbort) {
			t.Fatalf("expected outerAbort, got %v", err)
		}
		if _, hit, err := store.Get(ctx, spKey); err != nil || !hit {
			t.Fatalf("nested release + outer rollback must NOT invalidate: hit=%v err=%v", hit, err)
		}
		// 3. Nested release + outer commit -> invalidates ONLY after outer commit.
		prime()
		if err := spMgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(outer context.Context) error {
			if nerr := spMgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested, Transaction: uow.Transactional}, func(inner context.Context) error {
				return uow.CacheInvalidateAfterCommit(inner, store, spKey)
			}); nerr != nil {
				return nerr
			}
			if _, hit, gerr := store.Get(ctx, spKey); gerr != nil || !hit {
				t.Fatalf("key must remain cached until outer commit: hit=%v err=%v", hit, gerr)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, hit, err := store.Get(ctx, spKey); err != nil || hit {
			t.Fatalf("nested release + outer commit must invalidate key: hit=%v err=%v", hit, err)
		}
	})
}

type ucBarrierAuth struct {
	entered chan struct{}
	release chan struct{}
	first   atomic.Bool
}

func (b *ucBarrierAuth) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	if b.first.CompareAndSwap(false, true) {
		close(b.entered)
		<-b.release
		return "stale", nil
	}
	return "fresh", nil
}

func TestUC_CACHE_03_ImmediateRevocationUnderConcurrentSlowReaderBarrier(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()
	store, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	ba := &ucBarrierAuth{entered: make(chan struct{}), release: make(chan struct{})}
	auth, err := tenancy.NewCachedAuthority(ba, store, tenancy.WithAuthorityClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	t.Run("happy-concurrent-slow-reader-never-poisons-revoked-epoch", func(t *testing.T) {
		errCh := make(chan error, 1)
		go func() {
			_, cerr := auth.Check(ctx, alice, "t1")
			errCh <- cerr
		}()
		<-ba.entered
		if err := tenancy.InvalidateTenantMembership(ctx, store, "t1", alice); err != nil {
			t.Fatal(err)
		}
		close(ba.release)
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
		rev, err := auth.Check(ctx, alice, "t1")
		if err != nil || rev != "fresh" {
			t.Fatalf("slow reader poisoned cache: rev=%q err=%v", rev, err)
		}
	})

	t.Run("negative-invalidated-membership-reloads-fresh-authority", func(t *testing.T) {
		var calls atomic.Int32
		dyn := &ucFuncAuth{fn: func() (string, error) {
			if calls.Add(1) == 1 {
				return "r1", nil
			}
			return "", scope.ErrDenied
		}}
		da, err := tenancy.NewCachedAuthority(dyn, store, tenancy.WithAuthorityClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := da.Check(ctx, alice, "t2"); err != nil {
			t.Fatal(err)
		}
		if err := tenancy.InvalidateTenantMembership(ctx, store, "t2", alice); err != nil {
			t.Fatal(err)
		}
		if _, err := da.Check(ctx, alice, "t2"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("expected immediate ErrDenied after invalidation, got %v", err)
		}
	})

	t.Run("boundary-singleflight-leader-cancel-does-not-poison-waiter", func(t *testing.T) {
		sfKey, err := kcache.NewKey("uc", "t1", "sf", "k")
		if err != nil {
			t.Fatal(err)
		}
		entered := make(chan struct{})
		release := make(chan struct{})
		leaderCtx, cancelLeader := context.WithCancel(ctx)
		leaderErr := make(chan error, 1)
		waiterRes := make(chan string, 1)
		waiterErr := make(chan error, 1)
		go func() {
			_, lerr := store.Load(leaderCtx, sfKey, time.Minute, func(context.Context) ([]byte, error) {
				close(entered)
				<-release
				return []byte("winner"), nil
			})
			leaderErr <- lerr
		}()
		<-entered
		beforeCoalesced := store.Stats().Coalesced
		go func() {
			val, werr := store.Load(ctx, sfKey, time.Minute, func(context.Context) ([]byte, error) {
				return []byte("should-not-run"), nil
			})
			waiterRes <- string(val)
			waiterErr <- werr
		}()
		// Wait until the waiter has joined the active singleflight before canceling the leader.
		for store.Stats().Coalesced <= beforeCoalesced {
			goruntime.Gosched()
		}
		cancelLeader()
		if err := <-leaderErr; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected leader context.Canceled, got %v", err)
		}
		close(release)
		if err := <-waiterErr; err != nil {
			t.Fatalf("waiter failed due to leader cancel: %v", err)
		}
		if got := <-waiterRes; got != "winner" {
			t.Fatalf("unexpected waiter result: %q", got)
		}
	})
}

type ucFuncAuth struct{ fn func() (string, error) }

func (f *ucFuncAuth) Check(context.Context, scope.PrincipalRef, string) (string, error) {
	return f.fn()
}

func TestUC_CACHE_04_NoSecretInExternalCacheAndNeverFailOpen(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewSentinelFake()

	t.Run("happy-keyring-stores-only-non-secret-epoch-stamps", func(t *testing.T) {
		rawMem, err := kcache.NewMemory(64, clk)
		if err != nil {
			t.Fatal(err)
		}
		capStore := &captureSecretsCache{inner: rawMem}
		ringStore, err := keyring.NewMemoryStore()
		if err != nil {
			t.Fatal(err)
		}
		kr, err := keyring.NewManager(ringStore, keyring.WithClock(clk), keyring.WithCache(capStore))
		if err != nil {
			t.Fatal(err)
		}
		active, err := kr.EnsureActive(ctx, keyring.PurposeJWTSigning, keyring.AlgEd25519)
		if err != nil {
			t.Fatal(err)
		}
		rawSecret := active.Material.Bytes()
		active.Material.Zero()
		if _, err := kr.Active(ctx, keyring.PurposeJWTSigning); err != nil {
			t.Fatal(err)
		}
		capStore.mu.Lock()
		defer capStore.mu.Unlock()
		for _, v := range capStore.vals {
			if len(rawSecret) > 0 && bytes.Contains(v, rawSecret) {
				t.Fatal("SECURITY VIOLATION: raw key material leaked to external cache")
			}
		}
	})

	t.Run("negative-cache-outage-falls-back-without-fail-open", func(t *testing.T) {
		deniedAuth := &ucFuncAuth{fn: func() (string, error) { return "", scope.ErrDenied }}
		auth, err := tenancy.NewCachedAuthority(deniedAuth, failingStore{err: errors.New("redis down")}, tenancy.WithAuthorityClock(clk))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := auth.Check(ctx, scope.PrincipalRef{Kind: "user", ID: "mallory"}, "t1"); !errors.Is(err, scope.ErrDenied) {
			t.Fatalf("cache outage must never fail open: got %v", err)
		}
	})

	t.Run("boundary-scoped-cache-hashes-authority-revision-and-invalidates-private-o1", func(t *testing.T) {
		rawMem, err := kcache.NewMemory(64, clk)
		if err != nil {
			t.Fatal(err)
		}
		scoped, err := pcache.NewScoped(rawMem, "uc-app", "1")
		if err != nil {
			t.Fatal(err)
		}
		longRev := strings.Repeat("hmac-rev-", 20)
		auth := &ucFuncAuth{fn: func() (string, error) { return longRev, nil }}
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
		}
		tr, err := tenancy.NewResolver(idFn, auth)
		if err != nil {
			t.Fatal(err)
		}
		tCtx, err := tr.Resolve(ctx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		reg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
			Authority:  auth,
			Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		bound, err := reg.Bind(tCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		if err != nil {
			t.Fatal(err)
		}
		res := pcache.Resource{Module: "docs", Kind: "item", ID: "42", Private: true}
		if err := scoped.Set(bound, res, []byte("secret-view"), time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := scoped.Delete(bound, res); err != nil {
			t.Fatal(err)
		}
		if _, hit, err := scoped.Get(bound, res); err != nil || hit {
			t.Fatalf("private resource Delete must invalidate O(1) via pver: hit=%v err=%v", hit, err)
		}
	})

	t.Run("boundary-scoped-zero-write-miss-dynamic-ttl-and-bounded-key", func(t *testing.T) {
		var sets atomic.Int32
		rawMem, err := kcache.NewMemory(64, clk)
		if err != nil {
			t.Fatal(err)
		}
		spy := &countingSetStore{Memory: rawMem, sets: &sets}
		scoped, err := pcache.NewScoped(spy, "uc-app", "1")
		if err != nil {
			t.Fatal(err)
		}
		hugeRev := strings.Repeat("r", 16<<10)
		auth := &ucFuncAuth{fn: func() (string, error) { return hugeRev, nil }}
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
		}
		tr, err := tenancy.NewResolver(idFn, auth)
		if err != nil {
			t.Fatal(err)
		}
		tCtx, err := tr.Resolve(ctx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		reg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
			Authority:  auth,
			Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		bound, err := reg.Bind(tCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		if err != nil {
			t.Fatal(err)
		}
		coldRes := pcache.Resource{Module: "docs", Kind: "item", ID: "cold", Private: true}
		if _, hit, err := scoped.Get(bound, coldRes); err != nil || hit {
			t.Fatalf("cold Get expected miss: hit=%v err=%v", hit, err)
		}
		if sets.Load() != 0 {
			t.Fatalf("cold Scoped Get miss must perform 0 writes, got %d", sets.Load())
		}
		if err := scoped.Set(bound, coldRes, []byte("long"), time.Hour); err != nil {
			t.Fatal(err)
		}
		clk.Advance(15 * time.Minute)
		if got, hit, err := scoped.Get(bound, coldRes); err != nil || !hit || string(got) != "long" {
			t.Fatalf("Scoped Set(1h) must survive 15m without pver expiry: hit=%v val=%q err=%v", hit, got, err)
		}
		if spy.setNXCalls.Load() == 0 {
			t.Fatal("expected countingSetStore to exercise and record SetNXStore path for LoadEpoch")
		}
		spy.mu.Lock()
		recorded := append([]string(nil), spy.seenKeys...)
		spy.mu.Unlock()
		if len(recorded) == 0 {
			t.Fatal("expected at least one recorded encoded key")
		}
		for _, ek := range recorded {
			if len(ek) >= 512 || strings.Contains(ek, hugeRev) {
				t.Fatalf("encoded key exceeded bound or leaked raw AuthorityRevision: len=%d", len(ek))
			}
		}
	})
}

type countingSetStore struct {
	*kcache.Memory
	sets       *atomic.Int32
	setNXCalls atomic.Int32
	mu         sync.Mutex
	seenKeys   []string
}

func (c *countingSetStore) recordKey(k kcache.Key) {
	if enc, err := kcache.Encode("pg", k); err == nil {
		c.mu.Lock()
		c.seenKeys = append(c.seenKeys, enc)
		c.mu.Unlock()
	}
}

func (c *countingSetStore) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	c.sets.Add(1)
	c.recordKey(k)
	return c.Memory.Set(ctx, k, v, ttl)
}
func (c *countingSetStore) SetNX(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) (bool, error) {
	c.sets.Add(1)
	c.setNXCalls.Add(1)
	c.recordKey(k)
	return c.Memory.SetNX(ctx, k, v, ttl)
}
func (c *countingSetStore) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	c.sets.Add(int32(len(items)))
	for _, it := range items {
		c.recordKey(it.Key)
	}
	return c.Memory.SetMany(ctx, items, ttl)
}
func (c *countingSetStore) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	c.sets.Add(1)
	c.recordKey(k)
	return c.Memory.Load(ctx, k, ttl, load)
}

func TestUC_CACHE_05_PerRequestMemoDeduplicationAndDetachImpersonationClear(t *testing.T) {
	ctx := t.Context()

	t.Run("happy-memo-deduplicates-within-single-request", func(t *testing.T) {
		var calls atomic.Int32
		auth, err := tenancy.NewCachedAuthority(&ucFuncAuth{fn: func() (string, error) {
			calls.Add(1)
			return "rev-1", nil
		}}, kcache.Nop())
		if err != nil {
			t.Fatal(err)
		}
		reqCtx := kcache.WithRequestMemo(ctx)
		for range 3 {
			if _, err := auth.Check(reqCtx, scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1"); err != nil {
				t.Fatal(err)
			}
		}
		if calls.Load() != 1 {
			t.Fatalf("expected 1 Check call inside request memo, got %d", calls.Load())
		}
	})

	t.Run("negative-detach-and-impersonation-clear-memo", func(t *testing.T) {
		mk, err := kcache.NewKey("uc", "t1", "memo", "probe")
		if err != nil {
			t.Fatal(err)
		}
		pipe, err := secid.NewPipeline(ucVerifier{})
		if err != nil {
			t.Fatal(err)
		}
		base, err := pipe.AuthenticateCredential(ctx, secid.Credential{Kind: secid.BearerKind, Value: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		reqCtx := kcache.WithRequestMemo(base)
		kcache.MemoSet(reqCtx, mk, "actor-val")
		if _, ok := kcache.MemoGet[string](uow.Detach(reqCtx), mk); ok {
			t.Fatal("uow.Detach must clear memo")
		}
		imp := &secid.Impersonator{
			Authorize: func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string) error { return nil },
			Audit:     func(context.Context, scope.PrincipalRef, scope.PrincipalRef, string, string) error { return nil },
		}
		impCtx, err := imp.Impersonate(reqCtx, secid.ImpersonationRequest{
			Target: scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "bob"},
			Tenant: "t1",
			Reason: "support",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := kcache.MemoGet[string](impCtx, mk); ok {
			t.Fatal("Impersonate must clear memo")
		}
	})

	t.Run("boundary-background-context-without-memo-never-caches", func(t *testing.T) {
		var calls atomic.Int32
		auth, err := tenancy.NewCachedAuthority(&ucFuncAuth{fn: func() (string, error) {
			calls.Add(1)
			return "rev-1", nil
		}}, kcache.Nop())
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := auth.Check(context.Background(), scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1"); err != nil {
				t.Fatal(err)
			}
		}
		if calls.Load() != 2 {
			t.Fatalf("context.Background without WithRequestMemo must never cache, got %d calls", calls.Load())
		}
	})

	t.Run("negative-readwrite-uow-admit-bypasses-warm-memo", func(t *testing.T) {
		var allowed atomic.Bool
		allowed.Store(true)
		dyn := &ucFuncAuth{fn: func() (string, error) {
			if allowed.Load() {
				return "rev-1", nil
			}
			return "", scope.ErrDenied
		}}
		cachedAuth, err := tenancy.NewCachedAuthority(dyn, kcache.Nop())
		if err != nil {
			t.Fatal(err)
		}
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
		}
		tr, err := tenancy.NewResolver(idFn, cachedAuth)
		if err != nil {
			t.Fatal(err)
		}
		reg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
			Authority:  cachedAuth,
			Permission: func(context.Context, scope.ScopeBinding, string) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		mgr, err := uow.NewManager(ucRes{}, uow.DefaultOptions{
			DefaultTimeout:      5 * time.Second,
			CleanupTimeout:      time.Second,
			HookTimeout:         time.Second,
			MaxRequiresNewDepth: 2,
			DefaultIsolation:    uow.ReadCommitted,
		})
		if err != nil {
			t.Fatal(err)
		}
		reqCtx := kcache.WithRequestMemo(ctx)
		tCtx, err := tr.Resolve(reqCtx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		bound, err := reg.Bind(tCtx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
		if err != nil {
			t.Fatal(err)
		}
		// Revoke live authority after request memo was warmed by Bind.
		allowed.Store(false)
		rwErr := mgr.Within(bound, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(context.Context) error {
			t.Fatal("ReadWrite UOW must NOT admit revoked authority via warm request memo")
			return nil
		})
		if !errors.Is(rwErr, scope.ErrDenied) {
			t.Fatalf("expected scope.ErrDenied on ReadWrite Admit after revocation despite warm memo, got %v", rwErr)
		}
	})
}

type ucVerifier struct{}

func (ucVerifier) Kind() string { return secid.BearerKind }
func (ucVerifier) Verify(context.Context, secid.Credential) (secid.Result, error) {
	return secid.Result{
		Status:    secid.StatusAuthenticated,
		Principal: scope.PrincipalRef{Kind: secid.PrincipalUser, ID: "admin"},
		Tenant:    "t1",
		Method:    secid.MethodJWT,
	}, nil
}
