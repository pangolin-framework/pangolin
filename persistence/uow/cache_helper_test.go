package uow_test

import (
	"context"
	"errors"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type failingCacheStore struct {
	err error
}

func (f failingCacheStore) Get(context.Context, kcache.Key) ([]byte, bool, error) {
	return nil, false, f.err
}
func (f failingCacheStore) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return f.err
}
func (f failingCacheStore) Delete(context.Context, kcache.Key) error        { return f.err }
func (f failingCacheStore) DeleteMany(context.Context, ...kcache.Key) error { return f.err }
func (f failingCacheStore) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, f.err
}
func (f failingCacheStore) SetMany(context.Context, []kcache.Item, time.Duration) error {
	return f.err
}
func (f failingCacheStore) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, f.err
}

type cacheTestTx struct{}

func (cacheTestTx) Commit(context.Context) error   { return nil }
func (cacheTestTx) Rollback(context.Context) error { return nil }

type cacheTestResource struct{}

func (cacheTestResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	return ctx, cacheTestTx{}, nil
}

func TestUOWCacheHelpersAfterCommitAndDetachMemo(t *testing.T) {
	res := cacheTestResource{}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.ReadCommitted,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: identity.PrincipalUser, ID: "u1"}, "t1", true
	}
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(t.Context(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	mem, _ := kcache.NewMemory(32, clock.NewSentinelFake())
	key, _ := kcache.NewKey("test", "t1", "item", "1")

	// Read-through outside UOW populates cache.
	loads := 0
	val, err := uow.CacheReadThrough(ctx, mem, key, time.Minute, func(context.Context) (string, error) {
		loads++
		return "v1", nil
	})
	if err != nil || val != "v1" || loads != 1 {
		t.Fatalf("first load: %q %v loads=%d", val, err, loads)
	}
	val, err = uow.CacheReadThrough(ctx, mem, key, time.Minute, func(context.Context) (string, error) {
		loads++
		return "v2", nil
	})
	if err != nil || val != "v1" || loads != 1 {
		t.Fatalf("cached hit: %q %v loads=%d", val, err, loads)
	}

	// ReadWrite UOW bypasses cache read/write and defers invalidation until commit.
	rollbackErr := errors.New("abort")
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if !uow.InWriteTransaction(txCtx) {
			t.Fatal("expected InWriteTransaction=true")
		}
		got, lerr := uow.CacheReadThrough(txCtx, mem, key, time.Minute, func(context.Context) (string, error) {
			loads++
			return "tx-uncommitted", nil
		})
		if lerr != nil || got != "tx-uncommitted" {
			t.Fatalf("ReadWrite bypass failed: %q %v", got, lerr)
		}
		if err := uow.CacheInvalidateAfterCommit(txCtx, mem, key); err != nil {
			t.Fatal(err)
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("unexpected err: %v", err)
	}
	// Rollback must NOT have evicted cached v1 or stored tx-uncommitted.
	if raw, hit, _ := mem.Get(ctx, key); !hit || string(raw) != `"v1"` {
		t.Fatalf("rollback poisoned cache: %q %v", raw, hit)
	}

	// Commit MUST evict key.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return uow.CacheInvalidateAfterCommit(txCtx, mem, key)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := mem.Get(ctx, key); hit {
		t.Fatal("commit should have evicted cache key")
	}

	// ReadOnly UOW is NOT InWriteTransaction.
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadOnly, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if uow.InWriteTransaction(txCtx) {
			t.Fatal("ReadOnly UOW must report InWriteTransaction=false")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Outside UOW AfterCommit executes immediately; invalid args rejected.
	if err := uow.AfterCommit(nil, func(context.Context) error { return nil }); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatal("nil ctx AfterCommit")
	}
	if err := uow.AfterCommit(ctx, nil); !errors.Is(err, uow.ErrOptionsInvalid) {
		t.Fatal("nil fn AfterCommit")
	}
	called := false
	if err := uow.AfterCommit(ctx, func(context.Context) error { called = true; return nil }); err != nil || !called {
		t.Fatalf("immediate AfterCommit failed: called=%v err=%v", called, err)
	}

	// Cache errors degrade gracefully to loader; loader error is not cached.
	bad := failingCacheStore{err: errors.New("redis down")}
	got, err := uow.CacheReadThrough(ctx, bad, key, time.Minute, func(context.Context) (string, error) {
		return "fallback", nil
	})
	if err != nil || got != "fallback" {
		t.Fatalf("degrade failed: %q %v", got, err)
	}
	if err := uow.CacheInvalidateAfterCommit(ctx, bad, key); err == nil {
		t.Fatal("expected invalidation error surfaced outside UOW")
	}
	if _, err := uow.CacheReadThrough[string](ctx, mem, key, time.Minute, nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nil loader")
	}
	loadBoom := errors.New("db fail")
	if _, err := uow.CacheReadThrough(ctx, mem, key, time.Minute, func(context.Context) (string, error) { return "", loadBoom }); !errors.Is(err, loadBoom) {
		t.Fatal("loader err lost")
	}
	if _, hit, _ := mem.Get(ctx, key); hit {
		t.Fatal("failed load must not be cached")
	}
	if uow.InWriteTransaction(context.Background()) {
		t.Fatal("background ctx cannot be write tx")
	}

	// Detach clears per-request memo.
	memoCtx := kcache.WithRequestMemo(ctx)
	kcache.MemoSet(memoCtx, key, "secret-memo")
	detached := uow.Detach(memoCtx)
	if _, ok := kcache.MemoGet[string](detached, key); ok {
		t.Fatal("uow.Detach must clear request memo")
	}
}
