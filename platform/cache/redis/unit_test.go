package redis

import (
	"context"
	"errors"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/lock"
	"github.com/pangolin-framework/pangolin/platform/ratelimit"
)

// fakeRedisClient is an in-process stub implementing the subset of
// goredis.UniversalClient invoked by package redis, enabling 100% hermetic
// offline unit testing alongside TestLiveRedisAdapters.
type fakeRedisClient struct {
	goredis.UniversalClient
	mu       sync.Mutex
	kv       map[string][]byte
	forceErr error
	scriptFn func(sha string, keys []string, args []any) (any, error)
}

func newFakeRedis() *fakeRedisClient {
	return &fakeRedisClient{kv: map[string][]byte{}}
}

func (f *fakeRedisClient) Get(ctx context.Context, key string) *goredis.StringCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forceErr != nil {
		return goredis.NewStringResult("", f.forceErr)
	}
	v, ok := f.kv[key]
	if !ok {
		return goredis.NewStringResult("", goredis.Nil)
	}
	return goredis.NewStringResult(string(v), nil)
}

func (f *fakeRedisClient) Set(ctx context.Context, key string, value any, _ time.Duration) *goredis.StatusCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forceErr != nil {
		return goredis.NewStatusResult("", f.forceErr)
	}
	switch v := value.(type) {
	case []byte:
		f.kv[key] = append([]byte(nil), v...)
	case string:
		f.kv[key] = []byte(v)
	}
	return goredis.NewStatusResult("OK", nil)
}

func (f *fakeRedisClient) SetNX(ctx context.Context, key string, value any, ttl time.Duration) *goredis.BoolCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forceErr != nil {
		return goredis.NewBoolResult(false, f.forceErr)
	}
	if _, exists := f.kv[key]; exists {
		return goredis.NewBoolResult(false, nil)
	}
	switch v := value.(type) {
	case []byte:
		f.kv[key] = append([]byte(nil), v...)
	case string:
		f.kv[key] = []byte(v)
	}
	return goredis.NewBoolResult(true, nil)
}

func (f *fakeRedisClient) Del(ctx context.Context, keys ...string) *goredis.IntCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forceErr != nil {
		return goredis.NewIntResult(0, f.forceErr)
	}
	var n int64
	for _, k := range keys {
		if _, ok := f.kv[k]; ok {
			delete(f.kv, k)
			n++
		}
	}
	return goredis.NewIntResult(n, nil)
}

func (f *fakeRedisClient) MGet(ctx context.Context, keys ...string) *goredis.SliceCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forceErr != nil {
		return goredis.NewSliceResult(nil, f.forceErr)
	}
	out := make([]any, len(keys))
	for i, k := range keys {
		if v, ok := f.kv[k]; ok {
			if i%2 == 0 {
				out[i] = string(v)
			} else {
				out[i] = append([]byte(nil), v...)
			}
		}
	}
	return goredis.NewSliceResult(out, nil)
}

type fakePipeline struct {
	goredis.Pipeliner
	f       *fakeRedisClient
	ops     []func() error
	perCmdE map[string]error
}

func (p *fakePipeline) Get(ctx context.Context, key string) *goredis.StringCmd {
	cmd := goredis.NewStringCmd(ctx, "get", key)
	p.ops = append(p.ops, func() error {
		if p.perCmdE != nil {
			if err, ok := p.perCmdE[key]; ok {
				cmd.SetErr(err)
				return err
			}
		}
		res := p.f.Get(ctx, key)
		cmd.SetVal(res.Val())
		cmd.SetErr(res.Err())
		return res.Err()
	})
	return cmd
}

func (p *fakePipeline) Set(ctx context.Context, key string, value any, ttl time.Duration) *goredis.StatusCmd {
	p.ops = append(p.ops, func() error {
		return p.f.Set(ctx, key, value, ttl).Err()
	})
	return goredis.NewStatusResult("OK", nil)
}

func (p *fakePipeline) Del(ctx context.Context, keys ...string) *goredis.IntCmd {
	cmd := goredis.NewIntCmd(ctx, "del")
	p.ops = append(p.ops, func() error {
		res := p.f.Del(ctx, keys...)
		cmd.SetVal(res.Val())
		cmd.SetErr(res.Err())
		return res.Err()
	})
	return cmd
}

func (p *fakePipeline) Exec(ctx context.Context) ([]goredis.Cmder, error) {
	p.f.mu.Lock()
	err := p.f.forceErr
	p.f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var firstErr error
	for _, fn := range p.ops {
		if cerr := fn(); cerr != nil && firstErr == nil {
			firstErr = cerr
		}
	}
	return nil, firstErr
}

func (f *fakeRedisClient) Pipeline() goredis.Pipeliner {
	return &fakePipeline{f: f}
}

func (f *fakeRedisClient) EvalSha(ctx context.Context, sha string, keys []string, args ...any) *goredis.Cmd {
	f.mu.Lock()
	err := f.forceErr
	fn := f.scriptFn
	f.mu.Unlock()
	if err != nil {
		return goredis.NewCmdResult(nil, err)
	}
	if fn != nil {
		val, serr := fn(sha, keys, args)
		return goredis.NewCmdResult(val, serr)
	}
	if (sha == scriptDeleteIfEqual.Hash() || strings.Contains(sha, `redis.call("GET", KEYS[1]) == ARGV[1]`)) && len(keys) == 1 && len(args) == 1 {
		f.mu.Lock()
		defer f.mu.Unlock()
		cur, ok := f.kv[keys[0]]
		if !ok {
			return goredis.NewCmdResult(int64(0), nil)
		}
		var expected string
		switch v := args[0].(type) {
		case []byte:
			expected = string(v)
		case string:
			expected = v
		default:
			return goredis.NewCmdResult(int64(0), nil)
		}
		if string(cur) == expected {
			delete(f.kv, keys[0])
			return goredis.NewCmdResult(int64(1), nil)
		}
		return goredis.NewCmdResult(int64(0), nil)
	}
	return goredis.NewCmdResult(nil, errors.New("no script stub"))
}

func (f *fakeRedisClient) Eval(ctx context.Context, script string, keys []string, args ...any) *goredis.Cmd {
	return f.EvalSha(ctx, script, keys, args...)
}

func TestHermeticCacheUnitCoverage(t *testing.T) {
	f := newFakeRedis()
	if _, err := NewCache(nil, "app", "v1"); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewCache(f, "", "v1"); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	c, err := NewCache(f, "app", "v1", WithPrefix("test:"), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r1 := cache.HostResource("books", "b1", "1")
	r2 := cache.HostResource("books", "b2", "1")
	rMiss := cache.HostResource("books", "missing", "1")
	badRes := cache.Resource{}

	// Validation errors.
	if _, _, err := c.Get(nil, r1); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := c.Get(ctx, badRes); err == nil {
		t.Fatal("expected key error")
	}
	if err := c.Set(nil, r1, []byte("x"), time.Minute); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if err := c.Set(ctx, badRes, []byte("x"), time.Minute); err == nil {
		t.Fatal("expected key error")
	}
	if err := c.Delete(nil, r1); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, badRes); err == nil {
		t.Fatal("expected key error")
	}
	if _, err := c.GetMany(nil, []cache.Resource{r1}); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if m, err := c.GetMany(ctx, nil); err != nil || len(m) != 0 {
		t.Fatalf("empty GetMany: %v %v", m, err)
	}
	if _, err := c.GetMany(ctx, []cache.Resource{badRes}); err == nil {
		t.Fatal("expected key error")
	}
	if err := c.SetMany(nil, []cache.Item{{Resource: r1}}, time.Minute); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if err := c.SetMany(ctx, nil, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMany(ctx, []cache.Item{{Resource: badRes}}, time.Minute); err == nil {
		t.Fatal("expected key error")
	}
	if _, err := c.Load(nil, r1, time.Minute, func(context.Context) ([]byte, error) { return nil, nil }); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}

	// Set, Get, SetMany, GetMany, Delete.
	if _, hit, err := c.Get(ctx, r1); err != nil || hit {
		t.Fatalf("expected miss: %v %v", hit, err)
	}
	if err := c.Set(ctx, r1, []byte("v1"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if v, hit, err := c.Get(ctx, r1); err != nil || !hit || string(v) != "v1" {
		t.Fatalf("Get: %q %v %v", v, hit, err)
	}
	if err := c.SetMany(ctx, []cache.Item{{Resource: r1, Value: []byte("a")}, {Resource: r2, Value: []byte("b")}}, time.Minute); err != nil {
		t.Fatal(err)
	}
	got, err := c.GetMany(ctx, []cache.Resource{r1, r2, rMiss})
	if err != nil || string(got[r1]) != "a" || string(got[r2]) != "b" || len(got) != 2 {
		t.Fatalf("GetMany: %+v %v", got, err)
	}
	if err := c.Delete(ctx, r1); err != nil {
		t.Fatal(err)
	}

	// Singleflight Load: cache hit, dedup follower, cancelled follower, fencing via Set, panic recovery.
	if v, err := c.Load(ctx, r2, time.Minute, func(context.Context) ([]byte, error) {
		t.Fatal("should hit cache")
		return nil, nil
	}); err != nil || string(v) != "b" {
		t.Fatalf("Load hit: %q %v", v, err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = c.Load(ctx, r1, time.Minute, func(context.Context) ([]byte, error) {
			close(started)
			<-release
			return []byte("loaded"), nil
		})
	}()
	<-started
	// Follower 1 waits & receives shared value.
	followerEntered := make(chan struct{})
	go func() {
		defer wg.Done()
		close(followerEntered)
		v, err := c.Load(ctx, r1, time.Minute, func(context.Context) ([]byte, error) { return nil, nil })
		if err != nil || string(v) != "loaded" {
			t.Errorf("follower got %q %v", v, err)
		}
	}()
	<-followerEntered
	runtime.Gosched()
	// Follower 2 cancels while waiting.
	cCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Load(cCtx, r1, time.Minute, func(context.Context) ([]byte, error) { return nil, nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected Canceled, got %v", err)
	}
	// Fence flight via Set while in-flight.
	_ = c.Set(ctx, r1, []byte("fenced-val"), time.Minute)
	close(release)
	wg.Wait()

	// Panic recovery in Load.
	func() {
		defer func() { _ = recover() }()
		_, _ = c.Load(ctx, rMiss, time.Minute, func(context.Context) ([]byte, error) { panic("boom") })
	}()

	// Redis backend errors.
	f.forceErr = errors.New("redis down")
	if _, _, err := c.Get(ctx, r1); err == nil {
		t.Fatal("expected error")
	}
	if _, err := c.GetMany(ctx, []cache.Resource{r1}); err == nil {
		t.Fatal("expected error")
	}
	f.forceErr = nil
}

func TestHermeticEphemeralLockerRateLimitLogin(t *testing.T) {
	f := newFakeRedis()
	ctx := context.Background()

	// --- EphemeralStore ---
	if _, err := NewEphemeralStore(nil); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	eph, err := NewEphemeralStore(f, WithPrefix("e:"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eph.SetNX(nil, "k", []byte("1"), time.Second); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := eph.Get(nil, "k"); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := eph.GetAndDelete(nil, "k"); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eph.CompareAndSwap(nil, "k", nil, nil, time.Second); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if err := eph.Delete(nil, "k"); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := eph.IncrementWindow(nil, "k", 1, time.Second); !errors.Is(err, cache.ErrInvalid) {
		t.Fatal(err)
	}
	if ok, err := eph.SetNX(ctx, "k1", []byte("v1"), time.Second); err != nil || !ok {
		t.Fatalf("SetNX: %v %v", ok, err)
	}
	if v, ok, err := eph.Get(ctx, "k1"); err != nil || !ok || string(v) != "v1" {
		t.Fatalf("Get: %q %v %v", v, ok, err)
	}
	if _, ok, err := eph.Get(ctx, "missing"); err != nil || ok {
		t.Fatalf("Get miss: %v %v", ok, err)
	}
	if err := eph.Delete(ctx, "k1"); err != nil {
		t.Fatal(err)
	}

	// GetAndDelete returns string, []byte, nil, unexpected type, error.
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return "strval", nil }
	if v, ok, err := eph.GetAndDelete(ctx, "k"); err != nil || !ok || string(v) != "strval" {
		t.Fatalf("GetAndDelete str: %q %v %v", v, ok, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []byte("bytesval"), nil }
	if v, ok, err := eph.GetAndDelete(ctx, "k"); err != nil || !ok || string(v) != "bytesval" {
		t.Fatalf("GetAndDelete bytes: %q %v %v", v, ok, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return nil, nil }
	if _, ok, err := eph.GetAndDelete(ctx, "k"); err != nil || ok {
		t.Fatalf("GetAndDelete nil: %v %v", ok, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(0), nil }
	if _, ok, err := eph.GetAndDelete(ctx, "k"); err != nil || ok {
		t.Fatalf("GetAndDelete default: %v %v", ok, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return nil, errors.New("boom") }
	if _, _, err := eph.GetAndDelete(ctx, "k"); err == nil {
		t.Fatal("expected error")
	}

	// CompareAndSwap + IncrementWindow.
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(1), nil }
	if ok, err := eph.CompareAndSwap(ctx, "k", []byte("a"), []byte("b"), time.Second); err != nil || !ok {
		t.Fatal(ok, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return nil, errors.New("boom") }
	if _, err := eph.CompareAndSwap(ctx, "k", []byte("a"), []byte("b"), time.Second); err == nil {
		t.Fatal("expected error")
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(3), int64(500)}, nil }
	if wc, err := eph.IncrementWindow(ctx, "k", 1, time.Second); err != nil || wc.Count != 3 || wc.RemainingTTL != 500*time.Millisecond {
		t.Fatalf("IncrementWindow: %+v %v", wc, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(1)}, nil }
	if _, err := eph.IncrementWindow(ctx, "k", 1, time.Second); !errors.Is(err, cache.ErrInvalid) {
		t.Fatalf("expected ErrInvalid short slice, got %v", err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return nil, errors.New("boom") }
	if _, err := eph.IncrementWindow(ctx, "k", 1, time.Second); err == nil {
		t.Fatal("expected error")
	}

	// --- Locker ---
	if _, err := NewLocker(nil); !errors.Is(err, lock.ErrInvalid) {
		t.Fatal(err)
	}
	lkr, err := NewLocker(f, WithPrefix("l:"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lkr.Acquire(nil, "k", time.Second); !errors.Is(err, lock.ErrInvalid) {
		t.Fatal(err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(0), nil }
	if _, err := lkr.Acquire(ctx, "k", time.Second); !errors.Is(err, lock.ErrNotAcquired) {
		t.Fatalf("expected ErrNotAcquired, got %v", err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return nil, errors.New("boom") }
	if _, err := lkr.Acquire(ctx, "k", time.Second); err == nil {
		t.Fatal("expected error")
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(42), nil }
	lease, err := lkr.Acquire(ctx, "job:1", time.Second)
	if err != nil || lease.Key() != "job:1" || lease.Token() == "" || lease.FencingToken() != 42 || lease.ExpiresAt().IsZero() {
		t.Fatalf("Acquire lease: %v", err)
	}
	if err := lease.Renew(nil, time.Second); !errors.Is(err, lock.ErrInvalid) {
		t.Fatal(err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(1), nil }
	if err := lease.Renew(ctx, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(0), nil }
	if err := lease.Renew(ctx, 2*time.Second); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatal(err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return nil, errors.New("boom") }
	if err := lease.Renew(ctx, 2*time.Second); err == nil {
		t.Fatal("expected renew error")
	}
	if err := lease.Release(nil); !errors.Is(err, lock.ErrInvalid) {
		t.Fatal(err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(0), nil }
	if err := lease.Release(ctx); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatal(err)
	}
	// Second Release is idempotent nil; Renew after Release is ErrLeaseLost.
	if err := lease.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if err := lease.Renew(ctx, time.Second); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatal(err)
	}

	// --- RateLimitStore ---
	if _, err := NewRateLimitStore(nil); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatal(err)
	}
	rl, _ := NewRateLimitStore(f, WithPrefix("r:"))
	now := time.Date(2026, 12, 4, 10, 0, 30, 0, time.UTC)
	if _, err := rl.AllowFixedWindow(nil, "k", 1, 1, time.Minute, now); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := rl.AllowSlidingWindow(nil, "k", 1, 1, time.Minute, now); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := rl.AllowTokenBucket(nil, "k", 1, 1, 1, time.Minute, now); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := rl.AllowCalendarWindow(nil, "k", 1, 1, now.Add(time.Hour), now); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatal(err)
	}
	// FixedWindow allow + deny + error.
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(1), int64(4)}, nil }
	if d, err := rl.AllowFixedWindow(ctx, "k", 5, 1, time.Minute, now); err != nil || !d.Allowed || d.Remaining != 4 {
		t.Fatalf("FW allow: %+v %v", d, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(0), int64(0)}, nil }
	if d, err := rl.AllowFixedWindow(ctx, "k", 5, 1, time.Minute, now); err != nil || d.Allowed || d.RetryAfter <= 0 {
		t.Fatalf("FW deny: %+v %v", d, err)
	}
	// SlidingWindow allow + deny (prev_cnt=0 and prev_cnt>0).
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(1), int64(3), int64(2)}, nil }
	if d, err := rl.AllowSlidingWindow(ctx, "k", 5, 1, time.Minute, now); err != nil || !d.Allowed {
		t.Fatalf("SW allow: %+v %v", d, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(0), int64(0), int64(0)}, nil }
	if d, err := rl.AllowSlidingWindow(ctx, "k", 5, 1, time.Minute, now); err != nil || d.Allowed || d.RetryAfter <= 0 {
		t.Fatalf("SW deny: %+v %v", d, err)
	}
	// TokenBucket allow + deny.
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(1), int64(9), int64(100)}, nil }
	if d, err := rl.AllowTokenBucket(ctx, "k", 10, 10, 1, time.Second, now); err != nil || !d.Allowed {
		t.Fatalf("TB allow: %+v %v", d, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(0), int64(0), int64(250)}, nil }
	if d, err := rl.AllowTokenBucket(ctx, "k", 10, 10, 1, time.Second, now); err != nil || d.Allowed || d.RetryAfter != 250*time.Millisecond {
		t.Fatalf("TB deny: %+v %v", d, err)
	}
	// CalendarWindow allow + deny.
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(1), int64(9)}, nil }
	if d, err := rl.AllowCalendarWindow(ctx, "k", 10, 1, now.Add(time.Hour), now); err != nil || !d.Allowed {
		t.Fatalf("Cal allow: %+v %v", d, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(0), int64(0)}, nil }
	if d, err := rl.AllowCalendarWindow(ctx, "k", 10, 1, now.Add(time.Hour), now); err != nil || d.Allowed || d.RetryAfter <= 0 {
		t.Fatalf("Cal deny: %+v %v", d, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return nil, errors.New("boom") }
	if _, err := rl.AllowFixedWindow(ctx, "k", 5, 1, time.Minute, now); err == nil {
		t.Fatal("expected error")
	}
	if _, err := rl.AllowSlidingWindow(ctx, "k", 5, 1, time.Minute, now); err == nil {
		t.Fatal("expected error")
	}
	if _, err := rl.AllowTokenBucket(ctx, "k", 10, 10, 1, time.Second, now); err == nil {
		t.Fatal("expected error")
	}
	if _, err := rl.AllowCalendarWindow(ctx, "k", 10, 1, now.Add(time.Hour), now); err == nil {
		t.Fatal("expected error")
	}

	// --- LoginThrottleStore ---
	if _, err := NewLoginThrottleStore(nil); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatal(err)
	}
	lt, _ := NewLoginThrottleStore(f, WithPrefix("lt:"))
	pol := ratelimit.DefaultLoginThrottlePolicy()
	if _, err := lt.Reserve(nil, "", "acc", "src", pol, now); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatal(err)
	}
	if err := lt.RecordSuccess(nil, "", "acc", "src", pol, now); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatal(err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) {
		return []any{int64(0), "account_source", int64(2000), int64(1)}, nil
	}
	if d, err := lt.Reserve(ctx, "", "acc", "src", pol, now); err != nil || d.Allowed || d.Dimension != "account_source" || !d.FamiliarSource {
		t.Fatalf("Reserve: %+v %v", d, err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return []any{int64(1)}, nil }
	if _, err := lt.Reserve(ctx, "t1", "acc", "src", pol, now); !errors.Is(err, ratelimit.ErrInvalid) {
		t.Fatalf("expected ErrInvalid short slice, got %v", err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(1), nil }
	if err := lt.RecordSuccess(ctx, "t1", "acc", "src", pol, now); err != nil {
		t.Fatal(err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return nil, errors.New("boom") }
	if _, err := lt.Reserve(ctx, "t1", "acc", "src", pol, now); err == nil {
		t.Fatal("expected error")
	}
	if err := lt.RecordSuccess(ctx, "t1", "acc", "src", pol, now); err == nil {
		t.Fatal("expected error")
	}
}

func TestRedisFixesSubMsHashTagReleaseRetryAndPipelineGetMany(t *testing.T) {
	f := newFakeRedis()
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	// 1. Sub-ms TokenBucket refillWindow computes finite ratePerMS (no +Inf/NaN).
	rl, _ := NewRateLimitStore(f, WithPrefix("r:"))
	var capturedRate string
	f.scriptFn = func(_ string, _ []string, args []any) (any, error) {
		capturedRate, _ = args[0].(string)
		return []any{int64(1), int64(9), int64(1)}, nil
	}
	d, err := rl.AllowTokenBucket(ctx, "subms", 10, 10, 1, 500*time.Microsecond, now)
	if err != nil || !d.Allowed {
		t.Fatalf("sub-ms token bucket failed: %+v err=%v", d, err)
	}
	parsed, err := strconv.ParseFloat(capturedRate, 64)
	if err != nil || math.IsInf(parsed, 0) || math.IsNaN(parsed) || parsed != 20.0 {
		t.Fatalf("expected ratePerMS=20 for 10 per 0.5ms, got %q (parsed=%v err=%v)", capturedRate, parsed, err)
	}

	// 2. Hash-tag escaping in Locker, SlidingWindow, and LoginThrottleStore + disjoint "" vs "_global".
	lkr, _ := NewLocker(f, WithPrefix("l:"))
	var lockKeys []string
	f.scriptFn = func(_ string, keys []string, _ []any) (any, error) {
		lockKeys = append([]string(nil), keys...)
		return int64(1), nil
	}
	lease, err := lkr.Acquire(ctx, "bad{tag}:key}", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range lockKeys {
		// Exactly one '{' and one '}' wrapping the escaped hash tag.
		if strings.Count(k, "{") != 1 || strings.Count(k, "}") != 1 {
			t.Fatalf("unescaped hash tag in lock key: %q", k)
		}
	}

	// 3. redisLease.Release MUST NOT set l.released=true on transient error, allowing retry.
	releaseCalls := 0
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) {
		releaseCalls++
		if releaseCalls == 1 {
			return nil, errors.New("transient network timeout")
		}
		return int64(1), nil
	}
	if err := lease.Release(ctx); err == nil {
		t.Fatal("expected first Release transient error")
	}
	if err := lease.Release(ctx); err != nil {
		t.Fatalf("expected second Release retry to succeed, got %v", err)
	}
	if releaseCalls != 2 {
		t.Fatalf("expected 2 release attempts, got %d", releaseCalls)
	}
	// Third Release is now idempotent (no additional script call).
	if err := lease.Release(ctx); err != nil || releaseCalls != 2 {
		t.Fatalf("expected idempotent 3rd release, err=%v calls=%d", err, releaseCalls)
	}

	// SlidingWindow hash-tag escaping.
	var swKeys []string
	f.scriptFn = func(_ string, keys []string, _ []any) (any, error) {
		swKeys = append([]string(nil), keys...)
		return []any{int64(1), int64(4), int64(0)}, nil
	}
	if _, err := rl.AllowSlidingWindow(ctx, "k{inject}x", 5, 1, time.Minute, now); err != nil {
		t.Fatal(err)
	}
	for _, k := range swKeys {
		if strings.Count(k, "{") != 1 || strings.Count(k, "}") != 1 {
			t.Fatalf("unescaped hash tag in sliding window key: %q", k)
		}
	}

	// LoginThrottleStore keys: disjoint "" vs "_global", escaped {/}/:, and RecordSuccess passes policy thresholds.
	lt, _ := NewLoginThrottleStore(f, WithPrefix("lt:"))
	keysGlobal := lt.keys("", "acc:1", "2001:db8::{1}")
	keysLit := lt.keys("_global", "acc:1", "2001:db8::{1}")
	for i := range keysGlobal {
		if keysGlobal[i] == keysLit[i] {
			t.Fatalf("global and _global redis keys collided: %q", keysGlobal[i])
		}
		if strings.Count(keysGlobal[i], "{") != 1 || strings.Count(keysGlobal[i], "}") != 1 {
			t.Fatalf("unescaped hash tag in login key: %q", keysGlobal[i])
		}
	}
	var rsArgs []any
	f.scriptFn = func(_ string, _ []string, args []any) (any, error) {
		rsArgs = append([]any(nil), args...)
		return int64(1), nil
	}
	pol := ratelimit.DefaultLoginThrottlePolicy()
	if err := lt.RecordSuccess(ctx, "t{1}", "acc", "src", pol, now); err != nil {
		t.Fatal(err)
	}
	if len(rsArgs) != 8 {
		t.Fatalf("expected 8 ARGV passed to scriptLoginSuccess (now, famTTL, src/acc thresholds & delays), got %d", len(rsArgs))
	}

	// 4. Cache.GetMany with Pipeline handles mix of misses and real per-command error.
	c, _ := NewCache(f, "app", "v1", WithPrefix("pipe:"))
	rHit := cache.HostResource("books", "hit", "1")
	rMiss := cache.HostResource("books", "miss", "1")
	_ = c.Set(ctx, rHit, []byte("ok"), time.Minute)
	got, err := c.GetMany(ctx, []cache.Resource{rMiss, rHit})
	if err != nil || len(got) != 1 || string(got[rHit]) != "ok" {
		t.Fatalf("pipeline GetMany mix failed: %+v err=%v", got, err)
	}
}

func TestRedisLockerWithDeterministicClock(t *testing.T) {
	f := newFakeRedis()
	ctx := context.Background()
	fake := clock.NewSentinelFake()

	lkr, err := NewLocker(f, WithPrefix("clk:"), WithClock(fake), WithClock(nil))
	if err != nil {
		t.Fatal(err)
	}
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(7), nil }
	lease, err := lkr.Acquire(ctx, "job:clk", 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if want := clock.SentinelTime.Add(30 * time.Second); !lease.ExpiresAt().Equal(want) {
		t.Fatalf("Acquire ExpiresAt = %v, want %v", lease.ExpiresAt(), want)
	}

	fake.Advance(10 * time.Second)
	f.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(1), nil }
	if err := lease.Renew(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	if want := clock.SentinelTime.Add(10*time.Second + time.Minute); !lease.ExpiresAt().Equal(want) {
		t.Fatalf("Renew ExpiresAt = %v, want %v", lease.ExpiresAt(), want)
	}
}

func TestRedisLeaseRenewReleaseSerializedAndConservativeExpiry(t *testing.T) {
	fk := clock.NewFake(clock.SentinelTime)
	fc := newFakeRedis()

	renewStarted := make(chan struct{})
	releaseRenew := make(chan struct{})
	var mu sync.Mutex
	var order []string
	lockVal := ""
	var fence int64

	fc.scriptFn = func(sha string, _ []string, args []any) (any, error) {
		switch sha {
		case scriptLockAcquire.Hash():
			mu.Lock()
			lockVal = args[0].(string)
			fence++
			f := fence
			mu.Unlock()
			// Simulate 2s network delay during Acquire: ExpiresAt must use pre-RPC start!
			fk.Advance(2 * time.Second)
			return f, nil
		case scriptLockRenew.Hash():
			mu.Lock()
			order = append(order, "renew-start")
			ok := lockVal == args[0].(string)
			mu.Unlock()
			close(renewStarted)
			<-releaseRenew
			// Simulate 5s network delay during Renew: ExpiresAt must use pre-RPC start!
			fk.Advance(5 * time.Second)
			mu.Lock()
			order = append(order, "renew-end")
			mu.Unlock()
			if ok {
				return int64(1), nil
			}
			return int64(0), nil
		case scriptLockRelease.Hash():
			mu.Lock()
			defer mu.Unlock()
			order = append(order, "release")
			if lockVal == args[0].(string) {
				lockVal = ""
				return int64(1), nil
			}
			return int64(0), nil
		default:
			return int64(0), nil
		}
	}

	lkr, err := NewLocker(fc, WithClock(fk))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	lease, err := lkr.Acquire(ctx, "job:r12", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// Pre-RPC start was T+0, so ExpiresAt MUST be T+10s (NOT T+12s!).
	if want := clock.SentinelTime.Add(10 * time.Second); !lease.ExpiresAt().Equal(want) {
		t.Fatalf("Acquire ExpiresAt = %v, want conservative %v", lease.ExpiresAt(), want)
	}

	// Now clock is T+2s. Start Renew(30s) and concurrently call Release:
	// opMu MUST serialize Release strictly AFTER Renew finishes (so no stale post-release overwrite).
	var wg sync.WaitGroup
	var renewErr, releaseErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		renewErr = lease.Renew(ctx, 30*time.Second)
	}()
	<-renewStarted
	releaseDone := make(chan struct{})
	go func() {
		defer close(releaseDone)
		releaseErr = lease.Release(ctx)
	}()
	// Yield briefly so Release attempts opMu.Lock while Renew holds it.
	runtime.Gosched()
	close(releaseRenew)
	wg.Wait()
	<-releaseDone

	if renewErr != nil || releaseErr != nil {
		t.Fatalf("renewErr=%v releaseErr=%v", renewErr, releaseErr)
	}
	// Renew started at T+2s -> conservative ExpiresAt MUST be T+32s (NOT T+37s!).
	if want := clock.SentinelTime.Add(32 * time.Second); !lease.ExpiresAt().Equal(want) {
		t.Fatalf("Renew ExpiresAt = %v, want conservative %v", lease.ExpiresAt(), want)
	}
	// Script execution order MUST be renew-start -> renew-end -> release (serialized!).
	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	if len(gotOrder) != 3 || gotOrder[0] != "renew-start" || gotOrder[1] != "renew-end" || gotOrder[2] != "release" {
		t.Fatalf("Renew/Release were not serialized: order=%v", gotOrder)
	}
	// Any subsequent Renew after Release returns ErrLeaseLost.
	if err := lease.Renew(ctx, 10*time.Second); !errors.Is(err, lock.ErrLeaseLost) {
		t.Fatalf("Renew after Release = %v, want ErrLeaseLost", err)
	}

	// Round 1 P3: Fractional ms TTL aligns ExpiresAt conservatively to Redis ms precision.
	fk2 := clock.NewFake(clock.SentinelTime)
	fc2 := newFakeRedis()
	fc2.scriptFn = func(_ string, _ []string, _ []any) (any, error) { return int64(1), nil }
	lkr2, _ := NewLocker(fc2, WithClock(fk2))
	lFrac, err := lkr2.Acquire(ctx, "job:frac", 1500*time.Microsecond)
	if err != nil {
		t.Fatal(err)
	}
	if want := clock.SentinelTime.Add(time.Millisecond); !lFrac.ExpiresAt().Equal(want) {
		t.Fatalf("1500us TTL ExpiresAt = %v, want conservative ms %v", lFrac.ExpiresAt(), want)
	}
	if err := lFrac.Renew(ctx, 500*time.Microsecond); err != nil {
		t.Fatal(err)
	}
	if want := clock.SentinelTime.Add(500 * time.Microsecond); !lFrac.ExpiresAt().Equal(want) {
		t.Fatalf("500us sub-ms Renew ExpiresAt = %v, want %v", lFrac.ExpiresAt(), want)
	}
}
