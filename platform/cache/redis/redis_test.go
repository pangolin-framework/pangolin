package redis

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	_ "time/tzdata"

	goredis "github.com/redis/go-redis/v9"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type stubProvider struct{}

func (stubProvider) Kinds() []string { return []string{"tenant"} }
func (stubProvider) Resolve(_ context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: p, AuthorityRevision: "1"}, nil
}
func (stubProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func boundScope(t *testing.T, tenant string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "u1"}, tenant, true
	}, stubProvider{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestConstructorsValidation(t *testing.T) {
	if _, err := NewCache(nil, "app", "0.4.0"); !errors.Is(err, cache.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
	if _, err := NewEphemeralStore(nil); !errors.Is(err, cache.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
	if _, err := NewLocker(nil); !errors.Is(err, lock.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
	if _, err := NewRateLimitStore(nil); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
	if _, err := NewLoginThrottleStore(nil); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
}

func liveRedisClient(t *testing.T) (goredis.UniversalClient, string) {
	t.Helper()
	addr := os.Getenv("PANGOLIN_REDIS_ADDR")
	if addr == "" {
		t.Skip("PANGOLIN_REDIS_ADDR not set; run against real Redis via deploy/compose/v04-infra.yaml")
	}
	cli := goredis.NewClient(&goredis.Options{Addr: addr})
	t.Cleanup(func() { _ = cli.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := cli.Ping(ctx).Err(); err != nil {
		t.Fatalf("redis ping %s failed: %v", addr, err)
	}
	prefix := "pgtest:" + time.Now().Format("150405.000000") + ":"
	return cli, prefix
}

func TestLiveRedisCacheEphemeralLockAndRateLimit(t *testing.T) {
	cli, prefix := liveRedisClient(t)
	ctx := context.Background()

	t.Run("cache-typed-batch-host-stampede", func(t *testing.T) {
		c, err := NewCache(cli, "app", "0.4.0", WithPrefix(prefix))
		if err != nil {
			t.Fatal(err)
		}
		tA := boundScope(t, "tenant-a")
		tB := boundScope(t, "tenant-b")
		r1 := cache.Resource{Module: "cat", Kind: "item", ID: "1"}
		r2 := cache.Resource{Module: "cat", Kind: "item", ID: "2"}
		hostR := cache.HostResource("editions", "plan", "pro")

		if err := c.Set(tA, r1, []byte("alpha"), 30*time.Second); err != nil {
			t.Fatal(err)
		}
		if _, hit, err := c.Get(tB, r1); err != nil || hit {
			t.Fatalf("tenant leak in redis cache: hit=%v err=%v", hit, err)
		}
		if got, hit, err := c.Get(tA, r1); err != nil || !hit || string(got) != "alpha" {
			t.Fatalf("redis get failed: %q hit=%v err=%v", got, hit, err)
		}

		// Host key + batch MGET/MSET.
		if err := c.SetMany(tA, []cache.Item{
			{Resource: r1, Value: []byte("a1")},
			{Resource: r2, Value: []byte("a2")},
			{Resource: hostR, Value: []byte("host-pro")},
		}, 30*time.Second); err != nil {
			t.Fatal(err)
		}
		many, err := c.GetMany(tA, []cache.Resource{r1, r2, hostR, {Module: "cat", Kind: "item", ID: "missing"}})
		if err != nil || len(many) != 3 || string(many[hostR]) != "host-pro" {
			t.Fatalf("unexpected redis GetMany: %+v err=%v", many, err)
		}

		// Typed wrapper + stampede coalescing.
		tc, err := cache.NewTyped[string](c)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Delete(tA, r1)
		var loads atomic.Int32
		gate := make(chan struct{})
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				v, err := tc.Load(tA, r1, 30*time.Second, func(context.Context) (string, error) {
					loads.Add(1)
					<-gate
					return "coalesced", nil
				})
				if err != nil || v != "coalesced" {
					t.Errorf("typed load failed: %q err=%v", v, err)
				}
			}()
		}
		//archguard:allow-test-wait reason=live Redis stampede coalescing concurrency window
		time.Sleep(25 * time.Millisecond)
		close(gate)
		wg.Wait()
		if loads.Load() != 1 {
			t.Fatalf("expected 1 coalesced load, got %d", loads.Load())
		}
	})

	t.Run("ephemeral-store-lua", func(t *testing.T) {
		es, err := NewEphemeralStore(cli, WithPrefix(prefix))
		if err != nil {
			t.Fatal(err)
		}
		ok, err := es.SetNX(ctx, "reg:1", []byte("pending"), 10*time.Second)
		if err != nil || !ok {
			t.Fatalf("SetNX 1: ok=%v err=%v", ok, err)
		}
		ok, err = es.SetNX(ctx, "reg:1", []byte("dup"), 10*time.Second)
		if err != nil || ok {
			t.Fatalf("SetNX dup should be false: ok=%v err=%v", ok, err)
		}
		swapped, err := es.CompareAndSwap(ctx, "reg:1", []byte("pending"), []byte("approved"), 10*time.Second)
		if err != nil || !swapped {
			t.Fatalf("CAS failed: swapped=%v err=%v", swapped, err)
		}
		val, found, err := es.GetAndDelete(ctx, "reg:1")
		if err != nil || !found || string(val) != "approved" {
			t.Fatalf("GetAndDelete 1: %q %v %v", val, found, err)
		}
		if _, found, err := es.GetAndDelete(ctx, "reg:1"); err != nil || found {
			t.Fatalf("GetAndDelete 2 should miss: %v %v", found, err)
		}
		c1, err := es.IncrementWindow(ctx, "cnt:1", 2, 10*time.Second)
		if err != nil || c1.Count != 2 || c1.RemainingTTL <= 0 {
			t.Fatalf("IncrementWindow 1: %+v err=%v", c1, err)
		}
		c2, err := es.IncrementWindow(ctx, "cnt:1", 3, 10*time.Second)
		if err != nil || c2.Count != 5 {
			t.Fatalf("IncrementWindow 2: %+v err=%v", c2, err)
		}
	})

	t.Run("distributed-lock-lua-fencing", func(t *testing.T) {
		locker, err := NewLocker(cli, WithPrefix(prefix))
		if err != nil {
			t.Fatal(err)
		}
		l1, err := locker.Acquire(ctx, "leader", 150*time.Millisecond)
		if err != nil || l1.FencingToken() != 1 {
			t.Fatalf("acquire 1: %v %v", l1, err)
		}
		if _, err := locker.Acquire(ctx, "leader", 150*time.Millisecond); !errors.Is(err, lock.ErrNotAcquired) {
			t.Fatalf("expected ErrNotAcquired, got %v", err)
		}
		if err := l1.Renew(ctx, 200*time.Millisecond); err != nil {
			t.Fatalf("renew failed: %v", err)
		}
		if err := l1.Release(ctx); err != nil {
			t.Fatalf("release failed: %v", err)
		}
		l2, err := locker.Acquire(ctx, "leader", 100*time.Millisecond)
		if err != nil || l2.FencingToken() != 2 {
			t.Fatalf("acquire 2 expected fence 2: %v %v", l2, err)
		}
		// Let l2 expire naturally -> l3 acquires with fence 3, l2 renew/release report ErrLeaseLost.
		//archguard:allow-test-wait reason=wait for live Redis server PEXPIRE TTL expiration
		time.Sleep(130 * time.Millisecond)
		l3, err := locker.Acquire(ctx, "leader", time.Second)
		if err != nil || l3.FencingToken() != 3 {
			t.Fatalf("acquire 3 expected fence 3: %v %v", l3, err)
		}
		if err := l2.Renew(ctx, time.Second); !errors.Is(err, lock.ErrLeaseLost) {
			t.Fatalf("expected ErrLeaseLost on expired renew, got %v", err)
		}
		if err := l2.Release(ctx); !errors.Is(err, lock.ErrLeaseLost) {
			t.Fatalf("expected ErrLeaseLost on expired release, got %v", err)
		}
		_ = l3.Release(ctx)
	})

	t.Run("ratelimit-4-algorithms-and-login-throttle-lua", func(t *testing.T) {
		rlStore, err := NewRateLimitStore(cli, WithPrefix(prefix))
		if err != nil {
			t.Fatal(err)
		}
		base := time.Now().UTC().Truncate(time.Minute)
		// Fixed Window
		for range 2 {
			d, err := rlStore.AllowFixedWindow(ctx, "fw", 2, 1, time.Minute, base)
			if err != nil || !d.Allowed {
				t.Fatalf("redis fw allow failed: %+v err=%v", d, err)
			}
		}
		if d, err := rlStore.AllowFixedWindow(ctx, "fw", 2, 1, time.Minute, base); err != nil || d.Allowed {
			t.Fatalf("redis fw deny expected: %+v err=%v", d, err)
		}
		// Sliding Window
		for range 2 {
			d, err := rlStore.AllowSlidingWindow(ctx, "sw", 2, 1, time.Minute, base)
			if err != nil || !d.Allowed {
				t.Fatalf("redis sw allow failed: %+v err=%v", d, err)
			}
		}
		if d, err := rlStore.AllowSlidingWindow(ctx, "sw", 2, 1, time.Minute, base.Add(15*time.Second)); err != nil || d.Allowed {
			t.Fatalf("redis sw deny expected: %+v err=%v", d, err)
		}
		// Token Bucket
		for range 2 {
			d, err := rlStore.AllowTokenBucket(ctx, "tb", 2, 2, 1, 2*time.Second, base)
			if err != nil || !d.Allowed {
				t.Fatalf("redis tb allow failed: %+v err=%v", d, err)
			}
		}
		if d, err := rlStore.AllowTokenBucket(ctx, "tb", 2, 2, 1, 2*time.Second, base); err != nil || d.Allowed {
			t.Fatalf("redis tb deny expected: %+v err=%v", d, err)
		}
		if d, err := rlStore.AllowTokenBucket(ctx, "tb", 2, 2, 1, 2*time.Second, base.Add(time.Second)); err != nil || !d.Allowed {
			t.Fatalf("redis tb refill expected allow: %+v err=%v", d, err)
		}
		// Calendar Window
		if d, err := rlStore.AllowCalendarWindow(ctx, "cal:2026-12-04", 1, 1, base.Add(time.Hour), base); err != nil || !d.Allowed {
			t.Fatalf("redis cal allow failed: %+v err=%v", d, err)
		}
		if d, err := rlStore.AllowCalendarWindow(ctx, "cal:2026-12-04", 1, 1, base.Add(time.Hour), base); err != nil || d.Allowed {
			t.Fatalf("redis cal deny expected: %+v err=%v", d, err)
		}

		// Login Throttler 3-dimensional Lua + familiar source exemption!
		ltStore, err := NewLoginThrottleStore(cli, WithPrefix(prefix))
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		pol := ratelimit.LoginThrottlePolicy{
			AccountSourceThreshold: 2,
			AccountSourceWindow:    15 * time.Minute,
			AccountSourceBaseDelay: 2 * time.Second,
			AccountSourceMaxDelay:  30 * time.Second,
			SourceThreshold:        5,
			SourceWindow:           15 * time.Minute,
			SourceBaseDelay:        5 * time.Second,
			SourceMaxDelay:         60 * time.Second,
			AccountThreshold:       2,
			AccountWindow:          30 * time.Minute,
			AccountBaseDelay:       10 * time.Second,
			AccountMaxDelay:        60 * time.Second,
			FamiliarTTL:            time.Hour,
		}
		lt, _ := ratelimit.NewLoginThrottler(ltStore, pol, ratelimit.WithLoginClock(clock.Func(func() time.Time { return now })))

		// Establish familiar source.
		if d, err := lt.Reserve(ctx, "t1", "alice", "10.1.1.1"); err != nil || !d.Allowed {
			t.Fatalf("redis login reserve 1: %+v err=%v", d, err)
		}
		if err := lt.RecordSuccess(ctx, "t1", "alice", "10.1.1.1"); err != nil {
			t.Fatal(err)
		}
		// Unfamiliar IPs trigger account-dimension lockout.
		_, _ = lt.Reserve(ctx, "t1", "alice", "198.51.100.1")
		_, _ = lt.Reserve(ctx, "t1", "alice", "198.51.100.2")
		dBot, err := lt.Reserve(ctx, "t1", "alice", "198.51.100.3")
		if err != nil || dBot.Allowed || dBot.Dimension != "account" {
			t.Fatalf("expected redis account throttle, got %+v err=%v", dBot, err)
		}
		// Familiar source is still exempt!
		dFam, err := lt.Reserve(ctx, "t1", "alice", "10.1.1.1")
		if err != nil || !dFam.Allowed || !dFam.FamiliarSource {
			t.Fatalf("expected redis familiar exemption, got %+v err=%v", dFam, err)
		}
	})

	t.Run("kernel-cache-batch-and-singleflight", func(t *testing.T) {
		kc, err := NewKernelCache(cli, WithPrefix(prefix+"kc:"))
		if err != nil {
			t.Fatal(err)
		}
		k1, _ := kcache.NewKey("ns", "tenant-a", "item", "1")
		k2, _ := kcache.NewKey("ns", "tenant-b", "item", "1")
		hk, _ := kcache.HostKey("ns", "global", "cfg")
		if err := kc.SetMany(ctx, []kcache.Item{{Key: k1, Value: []byte("a")}, {Key: hk, Value: []byte("g")}}, 30*time.Second); err != nil {
			t.Fatal(err)
		}
		if _, hit, err := kc.Get(ctx, k2); err != nil || hit {
			t.Fatalf("tenant leak in live redis KernelCache: hit=%v err=%v", hit, err)
		}
		got, err := kc.GetMany(ctx, []kcache.Key{k1, k2, hk})
		if err != nil || string(got[k1]) != "a" || string(got[hk]) != "g" {
			t.Fatalf("live redis KernelCache GetMany: %+v err=%v", got, err)
		}
		if err := kc.DeleteMany(ctx, k1, hk); err != nil {
			t.Fatal(err)
		}
		loaded, err := kc.Load(ctx, k1, 30*time.Second, func(context.Context) ([]byte, error) { return []byte("loaded"), nil })
		if err != nil || string(loaded) != "loaded" {
			t.Fatalf("live redis KernelCache Load: %q err=%v", loaded, err)
		}
	})
}
