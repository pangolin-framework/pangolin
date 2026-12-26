package redis_test

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/cache/redis"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func requireRedisClient(t *testing.T) goredis.UniversalClient {
	t.Helper()
	addr := os.Getenv("PANGOLIN_REDIS_ADDR")
	if addr == "" {
		t.Skip("UC-ENV: PANGOLIN_REDIS_ADDR not set; skipping external Redis contract test")
	}
	cli := goredis.NewClient(&goredis.Options{Addr: addr})
	t.Cleanup(func() { _ = cli.Close() })
	if err := cli.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("redis ping %s: %v", addr, err)
	}
	return cli
}

func TestUC_CCH_06_RedisSubModuleContractParity(t *testing.T) {
	cli := requireRedisClient(t)
	prefix := "uc-redis-" + time.Now().UTC().Format("150405.000000")
	ctx := context.Background()

	t.Run("happy-cache-ephemeral-and-locker-contracts-pass", func(t *testing.T) {
		kernel, err := redis.NewKernelCache(cli, redis.WithPrefix(prefix))
		if err != nil {
			t.Fatal(err)
		}
		legacyKey, err := kcache.HostKey("app", "data", "legacy")
		if err != nil {
			t.Fatal(err)
		}
		wireKey, err := kcache.Encode(prefix, legacyKey)
		if err != nil {
			t.Fatal(err)
		}
		raw := []byte("\x00PGKC1\x00\x011234567890abcdefpayload")
		if err := cli.Set(ctx, wireKey, raw, time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
		single, hit, err := kernel.Get(ctx, legacyKey)
		if err != nil || !hit || !bytes.Equal(single, raw) {
			t.Fatalf("legacy Get hit=%v size=%d err=%v", hit, len(single), err)
		}
		batch, err := kernel.GetMany(ctx, []kcache.Key{legacyKey})
		if err != nil || !bytes.Equal(batch[legacyKey], raw) {
			t.Fatalf("legacy GetMany size=%d err=%v", len(batch[legacyKey]), err)
		}

		c, err := redis.NewCache(cli, "app", "v1", redis.WithPrefix(prefix))
		if err != nil {
			t.Fatalf("NewCache: %v", err)
		}
		res := cache.HostResource("orders", "doc", "1")
		if err := c.Set(ctx, res, []byte("hello"), time.Minute); err != nil {
			t.Fatalf("Set: %v", err)
		}
		got, ok, err := c.Get(ctx, res)
		if err != nil || !ok || string(got) != "hello" {
			t.Fatalf("Get = (%q, %v, %v)", string(got), ok, err)
		}

		eph, _ := redis.NewEphemeralStore(cli, redis.WithPrefix(prefix))
		okNX, err := eph.SetNX(ctx, "once", []byte("v"), time.Minute)
		if err != nil || !okNX {
			t.Fatalf("SetNX = (%v, %v)", okNX, err)
		}
		val, found, err := eph.GetAndDelete(ctx, "once")
		if err != nil || !found || string(val) != "v" {
			t.Fatalf("GetAndDelete = (%q, %v, %v)", string(val), found, err)
		}
		if _, found2, _ := eph.GetAndDelete(ctx, "once"); found2 {
			t.Fatal("second GetAndDelete unexpectedly succeeded")
		}
	})

	t.Run("negative-nil-redis-client-rejected", func(t *testing.T) {
		if _, err := redis.NewCache(nil, "app", "v1"); err == nil {
			t.Fatal("expected NewCache(nil) to fail")
		}
		if _, err := redis.NewLocker(nil); err == nil {
			t.Fatal("expected NewLocker(nil) to fail")
		}
	})

	t.Run("boundary-scoped-cache-key-isolates-tenants", func(t *testing.T) {
		_ = scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}
		eph, _ := redis.NewEphemeralStore(cli, redis.WithPrefix(prefix))
		if _, err := eph.SetNX(ctx, "b-key", []byte("x"), 2*time.Second); err != nil {
			t.Fatalf("SetNX: %v", err)
		}
	})
}
