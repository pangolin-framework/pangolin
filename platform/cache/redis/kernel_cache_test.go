package redis

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	kconfig "github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/platform/cache"
)

func (p *fakePipeline) GetDel(context.Context, string) *goredis.StringCmd { return nil }

func TestKernelCacheUnitAndModuleReplacement(t *testing.T) {
	if _, err := NewKernelCache(nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nil client")
	}
	if _, err := NewKernelCache(newFakeRedis(), WithPrefix("bad*")); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("bad prefix")
	}
	fake := newFakeRedis()
	kc, err := NewKernelCache(fake, WithPrefix("app:"))
	if err != nil {
		t.Fatal(err)
	}
	if kcache.BackendOf(kc) != "redis" {
		t.Fatalf("backend=%q", kcache.BackendOf(kc))
	}
	ctx := t.Context()
	k1, _ := kcache.NewKey("ns", "t1", "k", "1")
	k2, _ := kcache.NewKey("ns", "t1", "k", "2")
	hk, _ := kcache.HostKey("ns", "k", "1")

	if err := kc.Set(ctx, k1, []byte("a"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := kc.Set(ctx, hk, []byte("h"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if v, hit, err := kc.Get(ctx, k1); err != nil || !hit || string(v) != "a" {
		t.Fatalf("Get k1: %q %v %v", v, hit, err)
	}
	if v, hit, err := kc.Get(ctx, hk); err != nil || !hit || string(v) != "h" {
		t.Fatalf("Get hk: %q %v %v", v, hit, err)
	}
	if _, hit, err := kc.Get(ctx, k2); err != nil || hit {
		t.Fatalf("Get missing k2: %v %v", hit, err)
	}
	if err := kc.SetMany(ctx, []kcache.Item{{Key: k1, Value: []byte("a1")}, {Key: k2, Value: []byte("a2")}}, time.Minute); err != nil {
		t.Fatal(err)
	}
	many, err := kc.GetMany(ctx, []kcache.Key{k1, k2, hk})
	if err != nil || len(many) != 3 || string(many[k2]) != "a2" {
		t.Fatalf("GetMany: %+v %v", many, err)
	}
	if err := kc.DeleteMany(ctx, k1, k2); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := kc.Get(ctx, k1); hit {
		t.Fatal("k1 should be deleted")
	}

	// Singleflight + delete fence.
	ksf, _ := kcache.NewKey("ns", "t1", "sf", "1")
	var loads atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = kc.Load(ctx, ksf, time.Minute, func(context.Context) ([]byte, error) {
			loads.Add(1)
			close(entered)
			<-release
			return []byte("stale"), nil
		})
	}()
	<-entered
	go func() {
		defer wg.Done()
		_ = kc.Delete(ctx, ksf)
		close(release)
	}()
	wg.Wait()
	if loads.Load() != 1 {
		t.Fatalf("expected 1 load, got %d", loads.Load())
	}

	// SetNX creates once, rejects duplicate.
	knx, _ := kcache.NewKey("ns", "t1", "nx", "1")
	if ok, err := kc.SetNX(ctx, knx, []byte("first"), time.Minute); err != nil || !ok {
		t.Fatalf("first SetNX: ok=%v err=%v", ok, err)
	}
	if ok, err := kc.SetNX(ctx, knx, []byte("second"), time.Minute); err != nil || ok {
		t.Fatalf("second SetNX must return false: ok=%v err=%v", ok, err)
	}

	// Leader cancellation must NOT poison live waiters in KernelCache.Load.
	klc, _ := kcache.NewKey("ns", "t1", "sf", "leadercancel")
	lcEntered := make(chan struct{})
	lcRelease := make(chan struct{})
	leaderCtx, leaderCancel := context.WithCancel(ctx)
	leaderErr := make(chan error, 1)
	go func() {
		_, err := kc.Load(leaderCtx, klc, time.Minute, func(lctx context.Context) ([]byte, error) {
			close(lcEntered)
			<-lcRelease
			if lctx.Err() != nil {
				return nil, lctx.Err()
			}
			return []byte("redis-survived"), nil
		})
		leaderErr <- err
	}()
	<-lcEntered
	waitVal := make(chan string, 1)
	waitErr := make(chan error, 1)
	go func() {
		v, err := kc.Load(ctx, klc, time.Minute, func(context.Context) ([]byte, error) {
			t.Error("waiter must coalesce")
			return nil, nil
		})
		waitErr <- err
		waitVal <- string(v)
	}()
	// Wait until waiter joins flight map.
	eklc, _ := kcache.Encode("app", klc)
	for {
		kc.mu.Lock()
		f := kc.flights[eklc]
		waiting := f != nil && f.waiters >= 2
		kc.mu.Unlock()
		if waiting {
			break
		}
		select {
		case err := <-waitErr:
			t.Fatalf("waiter exited early: %v", err)
		default:
		}
	}
	leaderCancel()
	if err := <-leaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled leader expected context.Canceled, got %v", err)
	}
	close(lcRelease)
	if err := <-waitErr; err != nil {
		t.Fatalf("live waiter poisoned by leader cancel: %v", err)
	}
	if got := <-waitVal; got != "redis-survived" {
		t.Fatalf("waiter value=%q, want redis-survived", got)
	}

	// Fault propagation.
	fake.forceErr = errors.New("boom")
	if _, _, err := kc.Get(ctx, k1); err == nil {
		t.Fatal("expected redis error")
	}
	if _, err := kc.GetMany(ctx, []kcache.Key{k1}); err == nil {
		t.Fatal("expected redis GetMany error")
	}
	fake.forceErr = nil

	// redis.Module preserves config-bound CacheOptions (KeyPrefix & RequireDistributed) when CacheOptions is nil.
	rm := &Module{
		Client:     fake,
		AppName:    "demo",
		AppVersion: "v1",
	}
	defaults := []kconfig.Source{{Name: "defaults", Values: map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
		"cache.require_distributed":  "true",
		"cache.key_prefix":           "cfgpfx",
	}}}
	h, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          clock.NewSentinelFake(),
	}, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.StartRoot(ctx, h, rm, &redisConsumerMod{}); err != nil {
		t.Fatalf("StartRoot with redis.Module: %v", err)
	}
	_ = h.Stop(ctx)

	// Nil Client fails closed.
	var badMod Module
	if err := badMod.Configure(nil); err == nil || !strings.Contains(err.Error(), "nil Client") {
		t.Fatalf("expected nil Client error, got %v", err)
	}

	// #4: redis.Module distinguishes explicit WithPrefix("") from omitted WithPrefix,
	// and forwards ScopedOptions to platform/cache.NewScoped.
	rmEmpty := &Module{
		Client:        fake,
		Options:       []Option{WithPrefix("")},
		AppName:       "demo",
		AppVersion:    "v1",
		ScopedOptions: []cache.ScopedOption{cache.WithMinPrivateVersionTTL(5 * time.Minute)},
	}
	hEmpty, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          clock.NewSentinelFake(),
	}, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.StartRoot(ctx, hEmpty, rmEmpty, &emptyPrefixConsumerMod{}); err != nil {
		t.Fatalf("StartRoot with explicit empty prefix: %v", err)
	}
	if err := hEmpty.Stop(ctx); err != nil {
		t.Fatalf("hEmpty.Stop: %v", err)
	}

	// #8.1: KernelCache.runFlight uses SetNX (never overwrites concurrent Set).
	fake2 := newFakeRedis()
	kc2, err := NewKernelCache(fake2, WithPrefix("sf2:"))
	if err != nil {
		t.Fatal(err)
	}
	knw, err := kcache.NewKey("ns", "t1", "sf", "no-overwrite")
	if err != nil {
		t.Fatal(err)
	}
	nwEntered := make(chan struct{})
	nwRelease := make(chan struct{})
	loadDone := make(chan error, 1)
	go func() {
		_, lerr := kc2.Load(ctx, knw, time.Minute, func(context.Context) ([]byte, error) {
			close(nwEntered)
			<-nwRelease
			return []byte("stale-from-load"), nil
		})
		loadDone <- lerr
	}()
	<-nwEntered
	if err := kc2.Set(ctx, knw, []byte("fresh-from-set"), time.Minute); err != nil {
		t.Fatal(err)
	}
	close(nwRelease)
	if err := <-loadDone; err != nil {
		t.Fatal(err)
	}
	if got, hit, err := kc2.Get(ctx, knw); err != nil || !hit || string(got) != "fresh-from-set" {
		t.Fatalf("slow Load overwrote concurrent Set: hit=%v val=%q err=%v", hit, got, err)
	}

	// #8.1b: Delete racing after SetNX succeeds triggers cleanup Del via f.deleted fence.
	hookFake := &setNXHookRedisClient{fakeRedisClient: newFakeRedis()}
	kc3, err := NewKernelCache(hookFake, WithPrefix("sf3:"))
	if err != nil {
		t.Fatal(err)
	}
	kdel, err := kcache.NewKey("ns", "t1", "sf", "delete-after-setnx")
	if err != nil {
		t.Fatal(err)
	}
	hookFake.onSetNX = func(key string) {
		if err := kc3.Delete(ctx, kdel); err != nil {
			t.Errorf("concurrent Delete failed: %v", err)
		}
	}
	if _, err := kc3.Load(ctx, kdel, time.Minute, func(context.Context) ([]byte, error) {
		return []byte("raced-val"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := kc3.Get(ctx, kdel); err != nil || hit {
		t.Fatalf("Delete racing after SetNX must clean up key: hit=%v err=%v", hit, err)
	}

	// Delete followed by Set("new") after SetNX must preserve "new" via conditional Lua delete.
	hookLater := &setNXHookRedisClient{fakeRedisClient: newFakeRedis()}
	kcLater, err := NewKernelCache(hookLater)
	if err != nil {
		t.Fatal(err)
	}
	kLater, err := kcache.NewKey("app", "tenant", "data", "x")
	if err != nil {
		t.Fatal(err)
	}
	hookLater.onSetNX = func(_ string) {
		if err := kcLater.Delete(ctx, kLater); err != nil {
			t.Errorf("concurrent Delete failed: %v", err)
		}
		if err := kcLater.Set(ctx, kLater, []byte("new"), time.Minute); err != nil {
			t.Errorf("concurrent Set failed: %v", err)
		}
	}
	if _, err := kcLater.Load(ctx, kLater, time.Minute, func(context.Context) ([]byte, error) {
		return []byte("old"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if val, hit, err := kcLater.Get(ctx, kLater); err != nil || !hit || string(val) != "new" {
		t.Fatalf("after Delete then Set hit=%v val=%q err=%v", hit, val, err)
	}

	// Cross-slot DeleteMany pipelines single-key DEL commands for Redis Cluster safety.
	trackFake := &delTrackingRedisClient{fakeRedisClient: newFakeRedis()}
	kcCluster, err := NewKernelCache(trackFake, WithPrefix("pg"))
	if err != nil {
		t.Fatal(err)
	}
	ck1, err := kcache.HostKey("tenantmgmt", "idver", "t-1")
	if err != nil {
		t.Fatal(err)
	}
	ck2, err := kcache.HostKey("tenantmgmt", "namever", "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := kcCluster.SetMany(ctx, []kcache.Item{{Key: ck1, Value: []byte("v1")}, {Key: ck2, Value: []byte("v2")}}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := kcCluster.DeleteMany(ctx, ck1, ck2); err != nil {
		t.Fatal(err)
	}
	if trackFake.maxDelArgs != 1 || trackFake.delCalls != 2 {
		t.Fatalf("expected 2 single-key DEL calls in pipeline, got delCalls=%d maxDelArgs=%d", trackFake.delCalls, trackFake.maxDelArgs)
	}
	if _, hit, err := kcCluster.Get(ctx, ck1); err != nil || hit {
		t.Fatalf("ck1 should be deleted: hit=%v err=%v", hit, err)
	}
	if _, hit, err := kcCluster.Get(ctx, ck2); err != nil || hit {
		t.Fatalf("ck2 should be deleted: hit=%v err=%v", hit, err)
	}

	// Same-value Delete followed by Set("new") after SetNX must preserve "new" via write-generation fence.
	hookSame := &setNXHookRedisClient{fakeRedisClient: newFakeRedis()}
	kcSame, err := NewKernelCache(hookSame)
	if err != nil {
		t.Fatal(err)
	}
	kSame, err := kcache.NewKey("app", "tenant", "data", "same")
	if err != nil {
		t.Fatal(err)
	}
	hookSame.onSetNX = func(_ string) {
		if err := kcSame.Delete(ctx, kSame); err != nil {
			t.Errorf("concurrent Delete failed: %v", err)
		}
		if err := kcSame.Set(ctx, kSame, []byte("new"), time.Minute); err != nil {
			t.Errorf("concurrent Set failed: %v", err)
		}
	}
	if _, err := kcSame.Load(ctx, kSame, time.Minute, func(context.Context) ([]byte, error) {
		return []byte("new"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if val, hit, err := kcSame.Get(ctx, kSame); err != nil || !hit || string(val) != "new" {
		t.Fatalf("after Delete then same-value Set hit=%v val=%q err=%v", hit, val, err)
	}

	// If Set fails after Delete, deleteGen still exceeds writeGen and stale value is cleaned up.
	hookFailSet := &setNXHookRedisClient{fakeRedisClient: newFakeRedis()}
	kcFailSet, err := NewKernelCache(hookFailSet)
	if err != nil {
		t.Fatal(err)
	}
	kFailSet, err := kcache.NewKey("app", "tenant", "data", "failset")
	if err != nil {
		t.Fatal(err)
	}
	hookFailSet.onSetNX = func(_ string) {
		if err := kcFailSet.Delete(ctx, kFailSet); err != nil {
			t.Errorf("concurrent Delete failed: %v", err)
		}
		hookFailSet.forceErr = errors.New("set failed")
		if err := kcFailSet.Set(ctx, kFailSet, []byte("new"), time.Minute); err == nil {
			t.Errorf("expected Set error")
		}
		hookFailSet.forceErr = nil
	}
	if _, err := kcFailSet.Load(ctx, kFailSet, time.Minute, func(context.Context) ([]byte, error) {
		return []byte("new"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := kcFailSet.Get(ctx, kFailSet); err != nil || hit {
		t.Fatalf("failed Set after Delete must still clean up stale value: hit=%v err=%v", hit, err)
	}

	// Cross-instance same-value Set after Delete must survive cleanup Lua script.
	sharedFake := &setNXHookRedisClient{fakeRedisClient: newFakeRedis()}
	kcA, err := NewKernelCache(sharedFake)
	if err != nil {
		t.Fatal(err)
	}
	kcB, err := NewKernelCache(sharedFake)
	if err != nil {
		t.Fatal(err)
	}
	kCross, err := kcache.NewKey("app", "tenant", "data", "cross")
	if err != nil {
		t.Fatal(err)
	}
	sharedFake.onSetNX = func(_ string) {
		if err := kcA.Delete(ctx, kCross); err != nil {
			t.Errorf("kcA Delete failed: %v", err)
		}
		if err := kcB.Set(ctx, kCross, []byte("new"), time.Minute); err != nil {
			t.Errorf("kcB Set failed: %v", err)
		}
	}
	if _, err := kcA.Load(ctx, kCross, time.Minute, func(context.Context) ([]byte, error) {
		return []byte("new"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if val, hit, err := kcA.Get(ctx, kCross); err != nil || !hit || string(val) != "new" {
		t.Fatalf("cross-instance same-value Set lost: hit=%v val=%q err=%v", hit, val, err)
	}

	// Same-value Set arriving AFTER unlock and immediately BEFORE EvalSha must survive.
	hookBefore := &beforeEvalShaRedisClient{setNXHookRedisClient: &setNXHookRedisClient{fakeRedisClient: newFakeRedis()}}
	kcBefore, err := NewKernelCache(hookBefore)
	if err != nil {
		t.Fatal(err)
	}
	kBefore, err := kcache.NewKey("app", "tenant", "data", "beforelua")
	if err != nil {
		t.Fatal(err)
	}
	hookBefore.onSetNX = func(_ string) {
		if err := kcBefore.Delete(ctx, kBefore); err != nil {
			t.Errorf("concurrent Delete failed: %v", err)
		}
	}
	hookBefore.before = func() {
		if err := kcBefore.Set(ctx, kBefore, []byte("new"), time.Minute); err != nil {
			t.Errorf("before-Lua Set failed: %v", err)
		}
	}
	if _, err := kcBefore.Load(ctx, kBefore, time.Minute, func(context.Context) ([]byte, error) {
		return []byte("new"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if val, hit, err := kcBefore.Get(ctx, kBefore); err != nil || !hit || string(val) != "new" {
		t.Fatalf("before-Lua same-value Set lost: hit=%v val=%q err=%v", hit, val, err)
	}

	// Raw legacy un-enveloped bytes and payloads beginning with envelope magic round-trip cleanly.
	rawFake := newFakeRedis()
	kcEnv, err := NewKernelCache(rawFake, WithPrefix(""))
	if err != nil {
		t.Fatal(err)
	}
	kLegacy, err := kcache.NewKey("app", "tenant", "data", "legacy")
	if err != nil {
		t.Fatal(err)
	}
	ekLegacy, err := kcEnv.fullKey(kLegacy)
	if err != nil {
		t.Fatal(err)
	}
	rawFake.kv[ekLegacy] = []byte("plain-legacy")
	if val, hit, err := kcEnv.Get(ctx, kLegacy); err != nil || !hit || string(val) != "plain-legacy" {
		t.Fatalf("legacy raw Get = (%q, %v, %v)", val, hit, err)
	}
	magicPayload := append(append([]byte(nil), kernelEnvelopeMagic...), make([]byte, kernelEnvelopeTokenLen)...)
	magicPayload = append(magicPayload, []byte("payload")...)
	if err := kcEnv.Set(ctx, kLegacy, magicPayload, time.Minute); err != nil {
		t.Fatal(err)
	}
	if val, hit, err := kcEnv.Get(ctx, kLegacy); err != nil || !hit || string(val) != string(magicPayload) {
		t.Fatalf("magic-prefixed payload round-trip mismatch: hit=%v len=%d err=%v", hit, len(val), err)
	}

	// Fenced-and-replaced flight + concurrent Delete + canceled waiter:
	// flight 1's delayed SetNX must still run compensating scriptDeleteIfEqual
	// with a non-canceled context even after flight 2 replaced c.flights[ek],
	// leaving Redis and tracking maps empty.
	var evalCalls atomic.Int32
	var evalCtxErr atomic.Bool
	hookRepl := &evalCountingRedisClient{
		setNXHookRedisClient: &setNXHookRedisClient{fakeRedisClient: newFakeRedis()},
		onEval: func(ectx context.Context) {
			evalCalls.Add(1)
			if ectx.Err() != nil {
				evalCtxErr.Store(true)
			}
		},
	}
	kcRepl, err := NewKernelCache(hookRepl, WithPrefix("repl"))
	if err != nil {
		t.Fatal(err)
	}
	kRepl, err := kcache.NewKey("app", "tenant", "data", "replaced")
	if err != nil {
		t.Fatal(err)
	}
	ekRepl, err := kcRepl.fullKey(kRepl)
	if err != nil {
		t.Fatal(err)
	}
	f1Ctx, f1Cancel := context.WithCancel(ctx)
	f1Entered := make(chan struct{})
	f1SetNXStarted := make(chan struct{})
	f1AllowEval := make(chan struct{})
	f2Done := make(chan error, 1)
	f1Done := make(chan error, 1)
	hookRepl.onSetNX = func(_ string) {
		close(f1SetNXStarted)
		<-f1AllowEval
	}
	go func() {
		_, lerr := kcRepl.Load(f1Ctx, kRepl, time.Minute, func(context.Context) ([]byte, error) {
			close(f1Entered)
			return []byte("f1-stale"), nil
		})
		f1Done <- lerr
	}()
	<-f1Entered
	<-f1SetNXStarted
	// Fence flight 1 via Delete, then spawn flight 2 replacing c.flights[ekRepl].
	if err := kcRepl.Delete(ctx, kRepl); err != nil {
		t.Fatal(err)
	}
	f2Started := make(chan struct{})
	f2Release := make(chan struct{})
	go func() {
		_, lerr := kcRepl.Load(ctx, kRepl, time.Minute, func(context.Context) ([]byte, error) {
			close(f2Started)
			<-f2Release
			return nil, errors.New("f2-abort")
		})
		f2Done <- lerr
	}()
	<-f2Started
	// Cancel flight 1's waiter so loadCtx is canceled before compensating scriptDeleteIfEqual runs.
	f1Cancel()
	if err := <-f1Done; !errors.Is(err, context.Canceled) {
		t.Fatalf("f1 Load returned %v, want context.Canceled", err)
	}
	close(f1AllowEval)
	// Wait until f1's background goroutine finishes and decrements active count to f2 only (1).
	for {
		kcRepl.mu.Lock()
		n := kcRepl.active[ekRepl]
		kcRepl.mu.Unlock()
		if n == 1 {
			break
		}
	}
	close(f2Release)
	if err := <-f2Done; err == nil {
		t.Fatal("expected f2 abort error")
	}
	if _, hit, err := kcRepl.Get(ctx, kRepl); err != nil || hit {
		t.Fatalf("f1 stale SetNX survived after flight replacement + Delete: hit=%v err=%v", hit, err)
	}
	kcRepl.mu.Lock()
	leftActive := kcRepl.active[ekRepl]
	leftDel := len(kcRepl.deleteGen)
	leftWrt := len(kcRepl.writeGen)
	kcRepl.mu.Unlock()
	if leftActive != 0 || leftDel != 0 || leftWrt != 0 {
		t.Fatalf("tracking maps leaked: active=%d deleteGen=%d writeGen=%d", leftActive, leftDel, leftWrt)
	}
	if evalCalls.Load() != 1 || evalCtxErr.Load() {
		t.Fatalf("expected 1 compensating EvalSha with live ctx, got calls=%d ctxCanceled=%v", evalCalls.Load(), evalCtxErr.Load())
	}
}

type evalCountingRedisClient struct {
	*setNXHookRedisClient
	onEval func(context.Context)
}

func (c *evalCountingRedisClient) EvalSha(ctx context.Context, sha string, keys []string, args ...any) *goredis.Cmd {
	if c.onEval != nil {
		c.onEval(ctx)
	}
	return c.fakeRedisClient.EvalSha(ctx, sha, keys, args...)
}

type beforeEvalShaRedisClient struct {
	*setNXHookRedisClient
	before func()
}

func (c *beforeEvalShaRedisClient) EvalSha(ctx context.Context, sha string, keys []string, args ...any) *goredis.Cmd {
	if c.before != nil {
		fn := c.before
		c.before = nil
		fn()
	}
	return c.fakeRedisClient.EvalSha(ctx, sha, keys, args...)
}

type delTrackingRedisClient struct {
	*fakeRedisClient
	delCalls   int
	maxDelArgs int
}

func (d *delTrackingRedisClient) Del(ctx context.Context, keys ...string) *goredis.IntCmd {
	d.delCalls++
	if len(keys) > d.maxDelArgs {
		d.maxDelArgs = len(keys)
	}
	return d.fakeRedisClient.Del(ctx, keys...)
}

func (d *delTrackingRedisClient) Pipeline() goredis.Pipeliner {
	return &delTrackingPipeline{fakePipeline: &fakePipeline{f: d.fakeRedisClient}, parent: d}
}

type delTrackingPipeline struct {
	*fakePipeline
	parent *delTrackingRedisClient
}

func (p *delTrackingPipeline) Del(ctx context.Context, keys ...string) *goredis.IntCmd {
	cmd := goredis.NewIntCmd(ctx, "del")
	p.ops = append(p.ops, func() error {
		res := p.parent.Del(ctx, keys...)
		cmd.SetVal(res.Val())
		cmd.SetErr(res.Err())
		return res.Err()
	})
	return cmd
}

type setNXHookRedisClient struct {
	*fakeRedisClient
	onSetNX func(key string)
}

func (s *setNXHookRedisClient) SetNX(ctx context.Context, key string, value any, ttl time.Duration) *goredis.BoolCmd {
	cmd := s.fakeRedisClient.SetNX(ctx, key, value, ttl)
	if ok, err := cmd.Result(); err == nil && ok && s.onSetNX != nil {
		fn := s.onSetNX
		s.onSetNX = nil
		fn(key)
	}
	return cmd
}

type emptyPrefixConsumerMod struct{}

func (*emptyPrefixConsumerMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "empty-prefix-consumer", Version: "0.1.0"}
}
func (*emptyPrefixConsumerMod) DependsOn() []module.Ref { return []module.Ref{module.Of[Module]()} }
func (*emptyPrefixConsumerMod) Start(ctx context.Context, rt module.Runtime) error {
	ks, err := di.ResolveCache(ctx, rt.Services())
	if err != nil {
		return err
	}
	kc, ok := ks.(*KernelCache)
	if !ok || kc.prefix != "" {
		return errors.New("explicit WithPrefix(\"\") must override host key_prefix")
	}
	return nil
}

type redisConsumerMod struct{}

func (*redisConsumerMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "consumer", Version: "0.1.0"}
}
func (*redisConsumerMod) DependsOn() []module.Ref { return []module.Ref{module.Of[Module]()} }
func (*redisConsumerMod) Start(ctx context.Context, rt module.Runtime) error {
	ks, err := di.ResolveCache(ctx, rt.Services())
	if err != nil || kcache.BackendOf(ks) != "redis" {
		return errors.New("expected redis kernel/cache.Store")
	}
	opts, err := di.ResolveCacheOptions(ctx, rt.Services())
	if err != nil || !opts.RequireDistributed || opts.KeyPrefix != "cfgpfx" {
		return errors.New("expected config-bound CacheOptions preserved")
	}
	kc, ok := ks.(*KernelCache)
	if !ok || kc.prefix != "cfgpfx" {
		return errors.New("expected KernelCache to inherit config key_prefix")
	}
	ps, err := module.Resolve[cache.Store](ctx, rt.Services())
	if err != nil || ps == nil {
		return errors.New("expected exported platform/cache.Store")
	}
	return nil
}

var _ goredis.UniversalClient = (*fakeRedisClient)(nil)
