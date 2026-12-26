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

	// Fault propagation.
	fake.forceErr = errors.New("boom")
	if _, _, err := kc.Get(ctx, k1); err == nil {
		t.Fatal("expected redis error")
	}
	if _, err := kc.GetMany(ctx, []kcache.Key{k1}); err == nil {
		t.Fatal("expected redis GetMany error")
	}
	fake.forceErr = nil

	// redis.Module replaces built-in cache and satisfies cache.require_distributed=true.
	opts := kcache.DefaultOptions()
	opts.RequireDistributed = true
	rm := &Module{
		Client:       fake,
		Options:      []Option{WithPrefix("mod:")},
		CacheOptions: &opts,
		AppName:      "demo",
		AppVersion:   "v1",
	}
	defaults := []kconfig.Source{{Name: "defaults", Values: map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
		"cache.require_distributed":  "true",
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
	ps, err := module.Resolve[cache.Store](ctx, rt.Services())
	if err != nil || ps == nil {
		return errors.New("expected exported platform/cache.Store")
	}
	return nil
}

var _ goredis.UniversalClient = (*fakeRedisClient)(nil)
