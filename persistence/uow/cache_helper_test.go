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

	// Nil/nop/zero-TTL fast paths bypass cache cleanly.
	if v, err := uow.CacheReadThrough(ctx, nil, key, time.Minute, func(context.Context) (string, error) { return "nil", nil }); err != nil || v != "nil" {
		t.Fatalf("nil store: %q %v", v, err)
	}
	if v, err := uow.CacheReadThrough(ctx, kcache.Nop(), key, time.Minute, func(context.Context) (string, error) { return "nop", nil }); err != nil || v != "nop" {
		t.Fatalf("nop store: %q %v", v, err)
	}
	if v, err := uow.CacheReadThrough(ctx, mem, key, 0, func(context.Context) (string, error) { return "zero", nil }); err != nil || v != "zero" {
		t.Fatalf("zero ttl: %q %v", v, err)
	}
	if err := uow.CacheInvalidateAfterCommit(ctx, nil, key); err != nil {
		t.Fatal(err)
	}
	if err := uow.CacheInvalidateAfterCommit(ctx, kcache.Nop(), key); err != nil {
		t.Fatal(err)
	}
	if err := uow.CacheInvalidateAfterCommit(ctx, mem); err != nil {
		t.Fatal(err)
	}
	// Set error degrades gracefully while returning loaded value.
	setOnlyErr := failingSetCache{inner: mem, setErr: errors.New("write fail")}
	if v, err := uow.CacheReadThrough(ctx, setOnlyErr, key, time.Minute, func(context.Context) (string, error) { return "ok-write-fail", nil }); err != nil || v != "ok-write-fail" {
		t.Fatalf("set err degrade: %q %v", v, err)
	}
}

type failingSetCache struct {
	inner  *kcache.Memory
	setErr error
}

func (f failingSetCache) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	return f.inner.Get(ctx, k)
}
func (f failingSetCache) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return f.setErr
}
func (f failingSetCache) Delete(ctx context.Context, k kcache.Key) error {
	return f.inner.Delete(ctx, k)
}
func (f failingSetCache) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	return f.inner.DeleteMany(ctx, keys...)
}
func (f failingSetCache) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	return f.inner.GetMany(ctx, keys)
}
func (f failingSetCache) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	return f.inner.SetMany(ctx, items, ttl)
}
func (f failingSetCache) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	return f.inner.Load(ctx, k, ttl, load)
}

func TestManagedFIFONextAndRollbackStatusHelpers(t *testing.T) {
	if err := uow.RollbackStatus(context.Background()); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("RollbackStatus outside UOW: %v", err)
	}
	if err := uow.ForceRootRollback(context.Background(), nil); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("ForceRootRollback outside UOW: %v", err)
	}

	limitErr := errors.New("limit reached")
	q := uow.NewManagedFIFO[string](1, limitErr)
	mgr, err := uow.NewManager(cacheTestResource{}, uow.DefaultOptions{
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
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	ctx, _ := reg.Bind(t.Context(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	attached := q.Attach(ctx)
	// Outside UOW Next returns zero/false/nil safely.
	if _, ok, err := q.Next(attached); err != nil || ok {
		t.Fatalf("unscoped Next: ok=%v err=%v", ok, err)
	}
	// Inside ReadWrite UOW: Append, Next, empty Next closes queue, then ErrClosed.
	if err := mgr.Within(attached, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := uow.RollbackStatus(txCtx); err != nil {
			return err
		}
		if err := uow.CheckStatement(txCtx, "WITH cte AS (SELECT 1) SELECT * FROM cte"); err != nil {
			return err
		}
		if err := uow.CheckStatement(txCtx, "UPDATE t SET a = 1"); err != nil {
			return err
		}
		if err := uow.CheckStatement(txCtx, "INSERT INTO t VALUES (1)"); err != nil {
			return err
		}
		if err := uow.CheckStatement(txCtx, "DELETE FROM t WHERE id = 1"); err != nil {
			return err
		}
		if err := q.Append(txCtx, "hello"); err != nil {
			return err
		}
		if v, ok, err := q.Next(txCtx); err != nil || !ok || v != "hello" {
			t.Fatalf("Next item: %q %v %v", v, ok, err)
		}
		if _, ok, err := q.Next(txCtx); err != nil || ok {
			t.Fatalf("Next empty close: %v %v", ok, err)
		}
		if err := q.Append(txCtx, "after-close"); !errors.Is(err, uow.ErrClosed) {
			t.Fatalf("Append after close: %v", err)
		}
		if err := uow.ForceRootRollback(txCtx, errors.New("forced")); err != nil {
			return err
		}
		if err := uow.RollbackStatus(txCtx); !errors.Is(err, uow.ErrRollbackOnly) {
			t.Fatalf("expected ErrRollbackOnly after ForceRootRollback, got %v", err)
		}
		return nil
	}); !errors.Is(err, uow.ErrRollbackOnly) {
		t.Fatalf("expected ErrRollbackOnly from Within, got %v", err)
	}
	// Limit exceeded marks rollback.
	if err := mgr.Within(attached, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := q.Append(txCtx, "a"); err != nil {
			return err
		}
		if err := q.Append(txCtx, "b"); !errors.Is(err, limitErr) {
			t.Fatalf("expected limitErr, got %v", err)
		}
		return nil
	}); !errors.Is(err, uow.ErrRollbackOnly) && !errors.Is(err, limitErr) {
		t.Fatalf("expected rollback error from Within, got %v", err)
	}
}
