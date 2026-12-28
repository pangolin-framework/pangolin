package uow_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/internal/savepoint"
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

func TestInWriteTransactionReadOnlyChildInsideRWRoot(t *testing.T) {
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
	reg, err := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(t.Context(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := kcache.NewMemory(32, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	key, _ := kcache.NewKey("test", "t1", "ryow", "1")
	verKey, _ := kcache.NewKey("test", "t1", "ryowver", "1")
	rollbackErr := errors.New("rollback root")

	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(rwCtx context.Context) error {
		return mgr.Within(rwCtx, uow.Options{Mode: uow.ReadOnly, Propagation: uow.Required, Transaction: uow.Transactional}, func(roChild context.Context) error {
			if !uow.InWriteTransaction(roChild) {
				t.Fatal("Required ReadOnly child inside ReadWrite root MUST report InWriteTransaction=true")
			}
			got, rerr := uow.CacheReadThrough(roChild, mem, key, time.Minute, func(context.Context) (string, error) {
				return "uncommitted", nil
			})
			if rerr != nil || got != "uncommitted" {
				t.Fatalf("CacheReadThrough in RO child: %q %v", got, rerr)
			}
			ent, serr := uow.CacheReadStamped(roChild, mem, verKey, func(v string) (kcache.Key, error) {
				return kcache.NewKey("test", "t1", "ryowdata", v)
			}, time.Minute, 10*time.Second, func(context.Context) (kcache.Entry[string], error) {
				return kcache.Entry[string]{Found: true, Value: "uncommitted-stamped"}, nil
			})
			if serr != nil || ent.Value != "uncommitted-stamped" {
				t.Fatalf("CacheReadStamped in RO child: %+v %v", ent, serr)
			}
			return rollbackErr
		})
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("expected rollbackErr, got %v", err)
	}
	if _, hit, _ := mem.Get(ctx, key); hit {
		t.Fatal("rollback poisoned CacheReadThrough key from Required ReadOnly child")
	}
	if _, hit, _ := mem.Get(ctx, verKey); hit {
		t.Fatal("rollback poisoned CacheReadStamped verKey from Required ReadOnly child")
	}
}

func TestCacheReadStampedSlowReaderBarrier(t *testing.T) {
	ctx := t.Context()
	mem, err := kcache.NewMemory(32, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	verKey, _ := kcache.NewKey("test", "t1", "entver", "1")
	dataKey := func(v string) (kcache.Key, error) {
		return kcache.NewKey("test", "t1", "entdata", v)
	}
	var dbState = "active"
	dbEntered := make(chan struct{})
	releaseReader := make(chan struct{})
	readerDone := make(chan error, 1)

	go func() {
		_, rerr := uow.CacheReadStamped(ctx, mem, verKey, dataKey, time.Minute, 10*time.Second, func(context.Context) (kcache.Entry[string], error) {
			snap := dbState
			close(dbEntered)
			<-releaseReader
			return kcache.Entry[string]{Found: true, Value: snap}, nil
		})
		readerDone <- rerr
	}()

	<-dbEntered
	// Writer commits revoked state and invalidates verKey while slow reader is paused.
	dbState = "revoked"
	if err := uow.CacheInvalidateAfterCommit(ctx, mem, verKey); err != nil {
		t.Fatal(err)
	}
	close(releaseReader)
	if err := <-readerDone; err != nil {
		t.Fatal(err)
	}

	// Next read MUST observe "revoked", NOT the slow reader's stale "active".
	ent, err := uow.CacheReadStamped(ctx, mem, verKey, dataKey, time.Minute, 10*time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: true, Value: dbState}, nil
	})
	if err != nil || !ent.Found || ent.Value != "revoked" {
		t.Fatalf("slow reader poisoned cache: got %+v err=%v", ent, err)
	}
	// Hit path returns cached stamped entry without calling loader.
	hitEnt, err := uow.CacheReadStamped(ctx, mem, verKey, dataKey, time.Minute, 10*time.Second, func(context.Context) (kcache.Entry[string], error) {
		t.Fatal("expected cache hit")
		return kcache.Entry[string]{}, nil
	})
	if err != nil || !hitEnt.Found || hitEnt.Value != "revoked" {
		t.Fatalf("expected hit revoked, got %+v err=%v", hitEnt, err)
	}
	// Negative entry, nil args, epoch error, read error, set error, and loader error.
	negVer, _ := kcache.NewKey("test", "t1", "negver", "1")
	negEnt, err := uow.CacheReadStamped(ctx, mem, negVer, dataKey, time.Minute, 10*time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: false}, nil
	})
	if err != nil || negEnt.Found {
		t.Fatalf("negative entry: %+v %v", negEnt, err)
	}
	if _, err := uow.CacheReadStamped[string](ctx, mem, verKey, nil, time.Minute, time.Second, nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatalf("nil args: %v", err)
	}
	badStore := failingCacheStore{err: errors.New("epoch down")}
	if fb, err := uow.CacheReadStamped(ctx, badStore, verKey, dataKey, time.Minute, time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: true, Value: "fallback"}, nil
	}); err != nil || fb.Value != "fallback" {
		t.Fatalf("epoch degrade: %+v %v", fb, err)
	}
	setErr := failingSetCache{inner: mem, setErr: errors.New("set down")}
	missVer, _ := kcache.NewKey("test", "t1", "seterrver", "1")
	if fb, err := uow.CacheReadStamped(ctx, setErr, missVer, dataKey, time.Minute, time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: true, Value: "set-fb"}, nil
	}); err != nil || fb.Value != "set-fb" {
		t.Fatalf("set err degrade: %+v %v", fb, err)
	}
	loadErr := errors.New("db down")
	if _, err := uow.CacheReadStamped(ctx, mem, missVer, dataKey, time.Minute, time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{}, loadErr
	}); !errors.Is(err, loadErr) {
		t.Fatalf("loader err: %v", err)
	}
	if _, err := uow.CacheReadStamped(ctx, mem, verKey, func(string) (kcache.Key, error) { return kcache.Key{}, kcache.ErrInvalid }, time.Minute, time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: true, Value: "bad-dk"}, nil
	}); err != nil {
		t.Fatalf("bad dataKey degrade: %v", err)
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

type spCacheResource struct {
	exec func(context.Context, string) error
}

func (r spCacheResource) Begin(ctx context.Context, _ uow.EffectiveOptions) (context.Context, uow.Transaction, error) {
	ctx = savepoint.With(ctx, savepoint.Control{
		Execute:   r.exec,
		Duplicate: func(error) bool { return false },
	})
	return ctx, cacheTestTx{}, nil
}

func TestCacheInvalidateAfterCommitNestedSavepoints(t *testing.T) {
	mgr, err := uow.NewManager(spCacheResource{
		exec: func(context.Context, string) error { return nil },
	}, uow.DefaultOptions{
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
	mem, err := kcache.NewMemory(32, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	key, err := kcache.NewKey("test", "t1", "sp", "1")
	if err != nil {
		t.Fatal(err)
	}
	prime := func() {
		if serr := mem.Set(ctx, key, []byte("warm"), time.Minute); serr != nil {
			t.Fatal(serr)
		}
	}

	// 1. Nested rollback + outer commit -> NO invalidation.
	prime()
	nestedAbort := errors.New("nested abort")
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(outer context.Context) error {
		nerr := mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested, Transaction: uow.Transactional}, func(inner context.Context) error {
			if ierr := uow.CacheInvalidateAfterCommit(inner, mem, key); ierr != nil {
				return ierr
			}
			return nestedAbort
		})
		if !errors.Is(nerr, uow.ErrNestedRolledBack) {
			t.Fatalf("expected ErrNestedRolledBack, got %v", nerr)
		}
		return nil
	}); err != nil {
		t.Fatalf("outer commit failed: %v", err)
	}
	if _, hit, err := mem.Get(ctx, key); err != nil || !hit {
		t.Fatalf("nested rollback + outer commit must NOT invalidate key: hit=%v err=%v", hit, err)
	}

	// 2. Nested release + outer rollback -> NO invalidation.
	prime()
	outerAbort := errors.New("outer abort")
	err = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(outer context.Context) error {
		if nerr := mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested, Transaction: uow.Transactional}, func(inner context.Context) error {
			return uow.CacheInvalidateAfterCommit(inner, mem, key)
		}); nerr != nil {
			return nerr
		}
		return outerAbort
	})
	if !errors.Is(err, outerAbort) {
		t.Fatalf("expected outerAbort, got %v", err)
	}
	if _, hit, err := mem.Get(ctx, key); err != nil || !hit {
		t.Fatalf("nested release + outer rollback must NOT invalidate key: hit=%v err=%v", hit, err)
	}

	// 3. Nested release + outer commit -> invalidates ONLY after outer commit.
	prime()
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(outer context.Context) error {
		if nerr := mgr.Within(outer, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested, Transaction: uow.Transactional}, func(inner context.Context) error {
			return uow.CacheInvalidateAfterCommit(inner, mem, key)
		}); nerr != nil {
			return nerr
		}
		if _, hit, gerr := mem.Get(ctx, key); gerr != nil || !hit {
			t.Fatalf("key must remain warm after nested release before outer commit: hit=%v err=%v", hit, gerr)
		}
		return nil
	}); err != nil {
		t.Fatalf("outer commit failed: %v", err)
	}
	if _, hit, err := mem.Get(ctx, key); err != nil || hit {
		t.Fatalf("nested release + outer commit MUST invalidate key after outer commit: hit=%v err=%v", hit, err)
	}

	// CacheReadStamped WithEpochTTL option validation and custom TTL.
	verKey, err := kcache.NewKey("test", "t1", "optver", "1")
	if err != nil {
		t.Fatal(err)
	}
	dkFn := func(v string) (kcache.Key, error) { return kcache.NewKey("test", "t1", "optdata", v) }
	if _, err := uow.CacheReadStamped(ctx, mem, verKey, dkFn, time.Minute, 5*time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: true, Value: "x"}, nil
	}, nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatalf("nil StampedOption expected ErrInvalid, got %v", err)
	}
	if _, err := uow.CacheReadStamped(ctx, mem, verKey, dkFn, time.Minute, 5*time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: true, Value: "x"}, nil
	}, uow.WithEpochTTL(0)); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatalf("zero WithEpochTTL expected ErrInvalid, got %v", err)
	}
	got, err := uow.CacheReadStamped(ctx, mem, verKey, dkFn, time.Minute, 5*time.Second, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: true, Value: "custom-epoch"}, nil
	}, uow.WithEpochTTL(10*time.Minute))
	if err != nil || !got.Found || got.Value != "custom-epoch" {
		t.Fatalf("custom WithEpochTTL read failed: %+v err=%v", got, err)
	}
}

type deleteUnavailable struct{ kcache.Store }

func (deleteUnavailable) DeleteMany(context.Context, ...kcache.Key) error {
	return errors.New("delete unavailable")
}

func TestAuthCacheGuardRotationAndBypass(t *testing.T) {
	ctx := t.Context()
	mem, err := kcache.NewMemory(32, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	key, err := kcache.NewKey("auth", "tenant", "epoch", "a")
	if err != nil {
		t.Fatal(err)
	}
	var guard uow.AuthCacheGuard
	if err := mem.Set(ctx, key, []byte("old"), time.Minute); err != nil {
		t.Fatal(err)
	}
	guard.Invalidate(ctx, deleteUnavailable{mem}, time.Minute, key)
	if raw, hit, err := mem.Get(ctx, key); err != nil || !hit || string(raw) == "old" || len(raw) == 0 || guard.Bypass() {
		t.Fatalf("epoch rotation: hit=%t err=%v bypass=%t", hit, err, guard.Bypass())
	}
	guard.Invalidate(ctx, mem, time.Minute, key)
	if _, hit, err := mem.Get(ctx, key); err != nil || hit || guard.Bypass() {
		t.Fatal("epoch deletion failed")
	}
	guard.Invalidate(ctx, failingCacheStore{errors.New("offline")}, time.Minute, key)
	if !guard.Bypass() {
		t.Fatal("reads should bypass failed cache")
	}
}
