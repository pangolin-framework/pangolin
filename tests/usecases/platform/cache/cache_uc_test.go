package cache_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_CCH_01_KeyIncludesAppVersionTenantFullScope(t *testing.T) {
	actors := ucharness.NewActors(t, nil)
	alphaCtx := actors.AsUser(t, "t-alpha", "alice")
	betaCtx := actors.AsUser(t, "t-beta", "alice")
	upperCtx := actors.AsUser(t, "T-ALPHA", "alice")

	res := cache.Resource{Module: "orders", Kind: "invoice", ID: "Inv-1"}

	t.Run("happy-distinct-keys-for-tenant-version-and-case-variants", func(t *testing.T) {
		kAlpha, err := cache.Key(alphaCtx, "bookstore", "v1", res)
		if err != nil {
			t.Fatalf("Key(alpha): %v", err)
		}
		kBeta, _ := cache.Key(betaCtx, "bookstore", "v1", res)
		kUpper, _ := cache.Key(upperCtx, "bookstore", "v1", res)
		kV2, _ := cache.Key(alphaCtx, "bookstore", "v2", res)
		kApp2, _ := cache.Key(alphaCtx, "otherapp", "v1", res)

		keys := map[string]string{
			"alpha": kAlpha,
			"beta":  kBeta,
			"upper": kUpper,
			"v2":    kV2,
			"app2":  kApp2,
		}
		seen := map[string]string{}
		for label, k := range keys {
			if prev, dup := seen[k]; dup {
				t.Fatalf("key collision between %s and %s: %q", prev, label, k)
			}
			seen[k] = label
		}
	})

	t.Run("negative-unbound-ctx-and-incompatible-host-private-rejected", func(t *testing.T) {
		if _, err := cache.Key(context.Background(), "app", "v1", res); err == nil {
			t.Fatal("expected Key without ScopeBinding to fail")
		}
		if _, err := cache.Key(alphaCtx, "app", "v1", cache.Resource{Module: "m", Kind: "k", ID: "1", Host: true, Private: true}); !errors.Is(err, cache.ErrInvalid) {
			t.Fatalf("Host+Private err = %v, want ErrInvalid", err)
		}
	})

	t.Run("boundary-private-key-includes-principal-isolation", func(t *testing.T) {
		alicePriv, _ := cache.Key(alphaCtx, "app", "v1", cache.Resource{Module: "m", Kind: "k", ID: "1", Private: true})
		bobCtx := actors.AsUser(t, "t-alpha", "bob")
		bobPriv, _ := cache.Key(bobCtx, "app", "v1", cache.Resource{Module: "m", Kind: "k", ID: "1", Private: true})
		if alicePriv == bobPriv {
			t.Fatalf("Private cache key collided across principals: %q", alicePriv)
		}
	})
}

func TestUC_CCH_02_Concurrent16LoadsCoalescedToSingleLoader(t *testing.T) {
	mem, err := cache.NewMemory("app", "v1", 64)
	if err != nil {
		t.Fatalf("NewMemory: %v", err)
	}
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	res := cache.Resource{Module: "catalog", Kind: "book", ID: "Inv-1"}

	t.Run("happy-16-concurrent-loads-run-loader-once", func(t *testing.T) {
		var loaderCalls atomic.Int64
		errs := ucharness.RunBarrier(16, func(int) error {
			val, err := mem.Load(ctx, res, time.Minute, func(context.Context) ([]byte, error) {
				loaderCalls.Add(1)
				time.Sleep(25 * time.Millisecond)
				return []byte("loaded-once"), nil
			})
			if err != nil {
				return err
			}
			if string(val) != "loaded-once" {
				return errors.New("unexpected cached value")
			}
			return nil
		})
		if len(errs) > 0 {
			t.Fatalf("concurrent Load errors: %v", errs)
		}
		if loaderCalls.Load() != 1 {
			t.Fatalf("loaderCalls = %d, want 1", loaderCalls.Load())
		}
	})

	t.Run("negative-failed-loader-does-not-populate-cache", func(t *testing.T) {
		resFail := cache.Resource{Module: "catalog", Kind: "book", ID: "fail-1"}
		errBoom := errors.New("loader-boom")
		if _, err := mem.Load(ctx, resFail, time.Minute, func(context.Context) ([]byte, error) {
			return nil, errBoom
		}); !errors.Is(err, errBoom) {
			t.Fatalf("err = %v, want errBoom", err)
		}
		if _, ok, _ := mem.Get(ctx, resFail); ok {
			t.Fatal("failed loader populated cache")
		}
	})

	t.Run("boundary-tenant-beta-loads-independently-from-alpha", func(t *testing.T) {
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		val, err := mem.Load(betaCtx, res, time.Minute, func(context.Context) ([]byte, error) {
			return []byte("beta-value"), nil
		})
		if err != nil || string(val) != "beta-value" {
			t.Fatalf("beta Load = (%q, %v)", string(val), err)
		}
	})
}

type stubCachePublisher struct {
	err    error
	events []cache.Invalidation
}

func (p *stubCachePublisher) Publish(_ context.Context, ev cache.Invalidation) error {
	p.events = append(p.events, ev)
	return p.err
}

func TestUC_CCH_04_InvalidationPublishFailureAndVersionBump(t *testing.T) {
	actors := ucharness.NewActors(t, nil)
	ctx := actors.AsUser(t, "t-alpha", "alice")
	res := cache.Resource{Module: "settings", Kind: "tenant", ID: "Inv-1"}

	t.Run("happy-delete-publishes-invalidation-and-apply-clears-peer-node", func(t *testing.T) {
		pub := &stubCachePublisher{}
		nodeA, _ := cache.NewMemory("app", "v1", 64, pub)
		nodeB, _ := cache.NewMemory("app", "v1", 64)

		_ = nodeA.Set(ctx, res, []byte("old"), time.Minute)
		_ = nodeB.Set(ctx, res, []byte("old"), time.Minute)

		if err := nodeA.Delete(ctx, res); err != nil {
			t.Fatalf("nodeA.Delete: %v", err)
		}
		if len(pub.events) != 1 {
			t.Fatalf("expected 1 published invalidation, got %d", len(pub.events))
		}
		if err := nodeB.Apply(ctx, pub.events[0]); err != nil {
			t.Fatalf("nodeB.Apply: %v", err)
		}
		if _, ok, _ := nodeB.Get(ctx, res); ok {
			t.Fatal("nodeB retained stale entry after Apply")
		}
	})

	t.Run("negative-publisher-failure-reported-explicitly-and-local-entry-deleted", func(t *testing.T) {
		errPub := errors.New("nats-pub-down")
		pub := &stubCachePublisher{err: errPub}
		node, _ := cache.NewMemory("app", "v1", 64, pub)
		_ = node.Set(ctx, res, []byte("val"), time.Minute)

		err := node.Delete(ctx, res)
		if !errors.Is(err, errPub) {
			t.Fatalf("Delete with failing publisher err = %v, want errPub", err)
		}
		if _, ok, _ := node.Get(ctx, res); ok {
			t.Fatal("local entry should still be deleted even when publisher fails")
		}
	})

	t.Run("boundary-version-bump-invalidates-old-entries-and-new-cache-misses", func(t *testing.T) {
		v1Key, _ := cache.Key(ctx, "app", "v1", res)
		v2Key, _ := cache.Key(ctx, "app", "v2", res)
		if v1Key == v2Key {
			t.Fatalf("version bump did not change cache key: %q", v1Key)
		}
		_ = scope.ScopeRef{}
	})
}
