package cache_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
)

type mapReader map[string]string

func (m mapReader) Lookup(k string) (string, bool) {
	v, ok := m[k]
	return v, ok
}

type typedNilStore struct{}

func (*typedNilStore) Get(context.Context, kcache.Key) ([]byte, bool, error) { return nil, false, nil }
func (*typedNilStore) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return nil
}
func (*typedNilStore) Delete(context.Context, kcache.Key) error        { return nil }
func (*typedNilStore) DeleteMany(context.Context, ...kcache.Key) error { return nil }
func (*typedNilStore) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, nil
}
func (*typedNilStore) SetMany(context.Context, []kcache.Item, time.Duration) error { return nil }
func (*typedNilStore) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, nil
}

type errStore struct{ err error }

func (e errStore) Get(context.Context, kcache.Key) ([]byte, bool, error) { return nil, false, e.err }
func (e errStore) Set(context.Context, kcache.Key, []byte, time.Duration) error {
	return e.err
}
func (e errStore) Delete(context.Context, kcache.Key) error        { return e.err }
func (e errStore) DeleteMany(context.Context, ...kcache.Key) error { return e.err }
func (e errStore) GetMany(context.Context, []kcache.Key) (map[kcache.Key][]byte, error) {
	return nil, e.err
}
func (e errStore) SetMany(context.Context, []kcache.Item, time.Duration) error { return e.err }
func (e errStore) Load(context.Context, kcache.Key, time.Duration, func(context.Context) ([]byte, error)) ([]byte, error) {
	return nil, e.err
}

func TestKeyValidationAndCollisionFreedom(t *testing.T) {
	// Tenant partition "host" (tenancy.DefaultHostTenantID) is valid and stays
	// completely disjoint from HostKey in struct equality, encoding, Memory, and Memo.
	tkHost, err := kcache.NewKey("ns", "host", "k", "id")
	if err != nil {
		t.Fatalf("NewKey with partition=host failed: %v", err)
	}
	hkSame, err := kcache.HostKey("ns", "k", "id")
	if err != nil {
		t.Fatalf("HostKey failed: %v", err)
	}
	if tkHost == hkSame {
		t.Fatalf("tenant key with partition=host must not equal HostKey: %+v", tkHost)
	}
	if encT, err := kcache.Encode("pg", tkHost); err != nil || encT != "pg:ns:t:host:k:id" {
		t.Fatalf("Encode(tkHost) = (%q, %v), want pg:ns:t:host:k:id", encT, err)
	}
	if encH, err := kcache.Encode("pg", hkSame); err != nil || encH != "pg:ns:h:k:id" {
		t.Fatalf("Encode(hkSame) = (%q, %v), want pg:ns:h:k:id", encH, err)
	}
	// Direct struct literal cannot forge a host-global key.
	litHost := kcache.Key{Namespace: "ns", Partition: "host", Kind: "k", ID: "id"}
	if encLit, err := kcache.Encode("pg", litHost); err != nil || encLit != "pg:ns:t:host:k:id" {
		t.Fatalf("struct literal with Partition=host must encode as tenant key, got (%q, %v)", encLit, err)
	}
	hostMem, err := kcache.NewMemory(8, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	hostCtx := kcache.WithRequestMemo(t.Context())
	if err := hostMem.Set(hostCtx, tkHost, []byte("tenant-host"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := hostMem.Set(hostCtx, hkSame, []byte("global-host"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, hit, err := hostMem.Get(hostCtx, tkHost); err != nil || !hit || string(got) != "tenant-host" {
		t.Fatalf("Memory.Get(tkHost) = (%q, %v, %v)", got, hit, err)
	}
	if got, hit, err := hostMem.Get(hostCtx, hkSame); err != nil || !hit || string(got) != "global-host" {
		t.Fatalf("Memory.Get(hkSame) = (%q, %v, %v)", got, hit, err)
	}
	if many, err := hostMem.GetMany(hostCtx, []kcache.Key{tkHost, hkSame}); err != nil || string(many[tkHost]) != "tenant-host" || string(many[hkSame]) != "global-host" {
		t.Fatalf("Memory.GetMany(tkHost, hkSame) = (%+v, %v)", many, err)
	}
	if err := hostMem.Delete(hostCtx, tkHost); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := hostMem.Get(hostCtx, tkHost); err != nil || hit {
		t.Fatalf("tkHost should be deleted: hit=%v err=%v", hit, err)
	}
	if got, hit, err := hostMem.Get(hostCtx, hkSame); err != nil || !hit || string(got) != "global-host" {
		t.Fatalf("deleting tkHost must not affect hkSame: (%q, %v, %v)", got, hit, err)
	}
	kcache.MemoSet(hostCtx, tkHost, "memo-tenant")
	kcache.MemoSet(hostCtx, hkSame, "memo-global")
	if v, ok := kcache.MemoGet[string](hostCtx, tkHost); !ok || v != "memo-tenant" {
		t.Fatalf("MemoGet(tkHost) = (%q, %v)", v, ok)
	}
	if v, ok := kcache.MemoGet[string](hostCtx, hkSame); !ok || v != "memo-global" {
		t.Fatalf("MemoGet(hkSame) = (%q, %v)", v, ok)
	}
	kcache.MemoDelete(hostCtx, tkHost)
	if _, ok := kcache.MemoGet[string](hostCtx, tkHost); ok {
		t.Fatal("tkHost memo entry should be deleted")
	}
	if v, ok := kcache.MemoGet[string](hostCtx, hkSame); !ok || v != "memo-global" {
		t.Fatalf("deleting tkHost memo must not affect hkSame memo: (%q, %v)", v, ok)
	}
	// Wildcard, control char, whitespace, empty rejected.
	for _, bad := range []string{"", " a", "a ", "a*b", "a\x00b", "a\nb", "a\x7fb"} {
		if _, err := kcache.NewKey(bad, "t1", "k", "id"); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("ns=%q should fail, got %v", bad, err)
		}
		if _, err := kcache.NewKey("ns", bad, "k", "id"); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("partition=%q should fail, got %v", bad, err)
		}
		if _, err := kcache.NewKey("ns", "t1", bad, "id"); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("kind=%q should fail, got %v", bad, err)
		}
		if _, err := kcache.NewKey("ns", "t1", "k", bad); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("part=%q should fail, got %v", bad, err)
		}
	}
	if _, err := kcache.NewKey("ns", "t1", "k"); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("expected ErrInvalid for missing parts")
	}

	// HostKey vs tenant NewKey never collide even with colons/slashes/percent.
	hk, err := kcache.HostKey("ns", "kind", "a:b", "c/d")
	if err != nil {
		t.Fatal(err)
	}
	tk1, err := kcache.NewKey("ns", "t1", "kind", "a:b", "c/d")
	if err != nil {
		t.Fatal(err)
	}
	tk2, err := kcache.NewKey("ns", "t1", "kind", "a:b/c", "d")
	if err != nil {
		t.Fatal(err)
	}
	tk3, err := kcache.NewKey("ns", "t1:kind", "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	tk4, err := kcache.NewKey("ns", "t1", "kind:a", "b")
	if err != nil {
		t.Fatal(err)
	}
	enc := map[string]bool{}
	for _, k := range []kcache.Key{hk, tk1, tk2, tk3, tk4} {
		s, err := kcache.Encode("pg", k)
		if err != nil {
			t.Fatalf("Encode(%+v): %v", k, err)
		}
		if enc[s] {
			t.Fatalf("collision on encoded key %q", s)
		}
		enc[s] = true
		if strings.ContainsRune(s, '*') {
			t.Fatalf("encoded key contains wildcard: %q", s)
		}
	}
	if s, err := kcache.Encode("", hk); err != nil || !strings.HasPrefix(s, "ns:h:kind:") {
		t.Fatalf("unexpected host encode: %q %v", s, err)
	}
	if _, err := kcache.Encode("bad*", hk); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("expected invalid prefix error")
	}
	if _, err := kcache.Encode("pg", kcache.Key{}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("expected invalid zero key error")
	}
}

func TestMemoryStoreTTLBoundsCopyBatchAndSingleflight(t *testing.T) {
	fakeClk := clock.NewSentinelFake()
	if _, err := kcache.NewMemory(0, fakeClk); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("expected ErrInvalid for capacity=0")
	}
	mem, err := kcache.NewMemory(2, fakeClk)
	if err != nil {
		t.Fatal(err)
	}
	mem.SetClock(fakeClk)
	if kcache.BackendOf(mem) != "memory" {
		t.Fatalf("backend=%q", kcache.BackendOf(mem))
	}
	var nilMem *kcache.Memory
	nilMem.SetClock(fakeClk)
	var typed *typedNilStore
	if !kcache.IsNilStore(typed) || kcache.BackendOf(kcache.Effective(typed)) != "nop" {
		t.Fatal("typed-nil store must normalize to nop")
	}
	if kcache.BackendOf(errStore{}) != "custom" {
		t.Fatalf("expected custom backend, got %q", kcache.BackendOf(errStore{}))
	}

	ctx := t.Context()
	k1, _ := kcache.NewKey("ns", "t1", "k", "1")
	k2, _ := kcache.NewKey("ns", "t1", "k", "2")
	k3, _ := kcache.NewKey("ns", "t1", "k", "3")

	// Defensive copy on Set/Get.
	buf := []byte("hello")
	if err := mem.Set(ctx, k1, buf, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	buf[0] = 'X'
	got, hit, err := mem.Get(ctx, k1)
	if err != nil || !hit || string(got) != "hello" {
		t.Fatalf("Get k1: %q %v %v", got, hit, err)
	}
	got[0] = 'Y'
	got2, _, _ := mem.Get(ctx, k1)
	if string(got2) != "hello" {
		t.Fatalf("mutated caller slice leaked into cache: %q", got2)
	}

	// Earliest-expiry eviction when capacity=2 is exceeded.
	if err := mem.Set(ctx, k2, []byte("two"), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := mem.Set(ctx, k3, []byte("three"), 20*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := mem.Get(ctx, k2); hit {
		t.Fatal("expected earliest-expiring k2 to be evicted")
	}
	// Advance clock past k1 expiry.
	fakeClk.Advance(11 * time.Second)
	if _, hit, _ := mem.Get(ctx, k1); hit {
		t.Fatal("expected k1 expired")
	}
	if v, hit, _ := mem.Get(ctx, k3); !hit || string(v) != "three" {
		t.Fatalf("expected k3 still valid: %q %v", v, hit)
	}

	// Batch GetMany / SetMany / DeleteMany.
	if err := mem.SetMany(ctx, []kcache.Item{{Key: k1, Value: []byte("a")}, {Key: k2, Value: []byte("b")}}, time.Minute); err != nil {
		t.Fatal(err)
	}
	many, err := mem.GetMany(ctx, []kcache.Key{k1, k2, k3})
	if err != nil || string(many[k1]) != "a" || string(many[k2]) != "b" {
		t.Fatalf("GetMany unexpected: %+v %v", many, err)
	}
	if err := mem.DeleteMany(ctx, k1, k2); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := mem.Get(ctx, k1); hit {
		t.Fatal("k1 should be deleted")
	}
	if err := mem.DeleteMany(ctx); err != nil {
		t.Fatal(err)
	}
	if empty, err := mem.GetMany(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty GetMany failed: %+v %v", empty, err)
	}
	if err := mem.SetMany(ctx, nil, time.Second); err != nil {
		t.Fatal(err)
	}
	if st := mem.Stats(); st.Evictions == 0 || st.Hits == 0 || st.Misses == 0 || st.Invalidations == 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	// Validation errors.
	if _, _, err := mem.Get(nil, k1); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nil ctx Get")
	}
	if err := mem.Set(ctx, k1, []byte("x"), 0); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("zero ttl Set")
	}
	if err := mem.Delete(nil, k1); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nil ctx Delete")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := mem.Get(canceled, k1); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled Get")
	}
	if err := mem.Set(canceled, k1, []byte("x"), time.Second); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled Set")
	}
	if _, err := mem.GetMany(canceled, []kcache.Key{k1}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled GetMany")
	}
	if err := mem.SetMany(canceled, []kcache.Item{{Key: k1}}, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled SetMany")
	}
	if err := mem.DeleteMany(canceled, k1); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled DeleteMany")
	}
	if _, err := mem.Load(canceled, k1, time.Second, func(context.Context) ([]byte, error) { return nil, nil }); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled Load")
	}
}

func TestSingleflightBarrierCancelFenceAndPanic(t *testing.T) {
	mem, _ := kcache.NewMemory(16, clock.NewSentinelFake())
	ctx := t.Context()
	k, _ := kcache.NewKey("ns", "t1", "sf", "1")

	// 1. 64-goroutine barrier singleflight coalesces to 1 load.
	var loads atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	vals := make(chan string, 64)
	barrier := make(chan struct{})
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			v, err := mem.Load(ctx, k, time.Minute, func(context.Context) ([]byte, error) {
				loads.Add(1)
				startOnce.Do(func() { close(started) })
				<-release
				return []byte("value-1"), nil
			})
			errs <- err
			vals <- string(v)
		}()
	}
	close(barrier)
	<-started
	close(release)
	wg.Wait()
	close(errs)
	close(vals)
	if loads.Load() != 1 {
		t.Fatalf("expected 1 singleflight load, got %d", loads.Load())
	}
	for err := range errs {
		if err != nil {
			t.Fatalf("unexpected waiter err: %v", err)
		}
	}
	for v := range vals {
		if v != "value-1" {
			t.Fatalf("unexpected waiter value: %q", v)
		}
	}

	// 2. Delete fences in-flight loader so stale value does NOT populate cache.
	kf, _ := kcache.NewKey("ns", "t1", "sf", "fence")
	loadEntered := make(chan struct{})
	loadProceed := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = mem.Load(ctx, kf, time.Minute, func(context.Context) ([]byte, error) {
			close(loadEntered)
			<-loadProceed
			return []byte("stale"), nil
		})
	}()
	<-loadEntered
	if err := mem.Delete(ctx, kf); err != nil {
		t.Fatal(err)
	}
	close(loadProceed)
	<-done
	if _, hit, _ := mem.Get(ctx, kf); hit {
		t.Fatal("fenced in-flight load must not populate cache")
	}

	// 2b. Set also fences in-flight loader.
	ksfSet, _ := kcache.NewKey("ns", "t1", "sf", "setfence")
	sfEntered := make(chan struct{})
	sfRelease := make(chan struct{})
	sfDone := make(chan struct{})
	go func() {
		defer close(sfDone)
		_, _ = mem.Load(ctx, ksfSet, time.Minute, func(context.Context) ([]byte, error) {
			close(sfEntered)
			<-sfRelease
			return []byte("stale-load"), nil
		})
	}()
	<-sfEntered
	if err := mem.Set(ctx, ksfSet, []byte("fresh-set"), time.Minute); err != nil {
		t.Fatal(err)
	}
	close(sfRelease)
	<-sfDone
	if got, hit, err := mem.Get(ctx, ksfSet); err != nil || !hit || string(got) != "fresh-set" {
		t.Fatalf("Set fence broken: %q hit=%v err=%v", got, hit, err)
	}

	// 3. Real mid-flight waiter cancellation (waiter joins flight before canceling).
	kw, _ := kcache.NewKey("ns", "t1", "sf", "waiter")
	wEntered := make(chan struct{})
	wRelease := make(chan struct{})
	leaderDone := make(chan []byte, 1)
	leaderErr := make(chan error, 1)
	go func() {
		v, err := mem.Load(ctx, kw, time.Minute, func(context.Context) ([]byte, error) {
			close(wEntered)
			<-wRelease
			return []byte("ok"), nil
		})
		leaderErr <- err
		leaderDone <- v
	}()
	<-wEntered
	waitCtx, waitCancel := context.WithCancel(ctx)
	waitErr := make(chan error, 1)
	go func() {
		_, err := mem.Load(waitCtx, kw, time.Minute, func(context.Context) ([]byte, error) {
			t.Error("waiter must coalesce onto active flight")
			return nil, nil
		})
		waitErr <- err
	}()
	for mem.Stats().Coalesced == 0 {
		// Spin-yield until waiter has joined the flight under mutex.
		select {
		case <-waitErr:
			t.Fatal("waiter returned before coalescing")
		default:
		}
	}
	waitCancel()
	if err := <-waitErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected waiter context.Canceled, got %v", err)
	}
	close(wRelease)
	if err := <-leaderErr; err != nil {
		t.Fatalf("leader should still succeed: %v", err)
	}
	if got := string(<-leaderDone); got != "ok" {
		t.Fatalf("leader value: %q", got)
	}

	// 3b. Leader cancellation MUST NOT poison live waiters.
	kl, _ := kcache.NewKey("ns", "t1", "sf", "leadercancel")
	lcEntered := make(chan struct{})
	lcRelease := make(chan struct{})
	lcLeaderCtx, lcLeaderCancel := context.WithCancel(ctx)
	lcLeaderErr := make(chan error, 1)
	baseCoalesced := mem.Stats().Coalesced
	go func() {
		_, err := mem.Load(lcLeaderCtx, kl, time.Minute, func(lctx context.Context) ([]byte, error) {
			close(lcEntered)
			<-lcRelease
			if lctx.Err() != nil {
				return nil, lctx.Err()
			}
			return []byte("survived"), nil
		})
		lcLeaderErr <- err
	}()
	<-lcEntered
	lcWaitVal := make(chan string, 1)
	lcWaitErr := make(chan error, 1)
	go func() {
		v, err := mem.Load(ctx, kl, time.Minute, func(context.Context) ([]byte, error) {
			t.Error("waiter should have coalesced")
			return nil, nil
		})
		lcWaitErr <- err
		lcWaitVal <- string(v)
	}()
	for mem.Stats().Coalesced == baseCoalesced {
		select {
		case err := <-lcWaitErr:
			t.Fatalf("waiter exited early: %v", err)
		default:
		}
	}
	lcLeaderCancel()
	if err := <-lcLeaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled leader expected context.Canceled, got %v", err)
	}
	close(lcRelease)
	if err := <-lcWaitErr; err != nil {
		t.Fatalf("live waiter must NOT be poisoned by leader cancel: %v", err)
	}
	if got := <-lcWaitVal; got != "survived" {
		t.Fatalf("live waiter value=%q, want survived", got)
	}

	// 3c. When ALL callers cancel, underlying loader context IS canceled.
	ka, _ := kcache.NewKey("ns", "t1", "sf", "allcancel")
	allEntered := make(chan struct{})
	loaderCanceled := make(chan struct{})
	allCtx, allCancel := context.WithCancel(ctx)
	allDone := make(chan error, 1)
	go func() {
		_, err := mem.Load(allCtx, ka, time.Minute, func(lctx context.Context) ([]byte, error) {
			close(allEntered)
			<-lctx.Done()
			close(loaderCanceled)
			return nil, lctx.Err()
		})
		allDone <- err
	}()
	<-allEntered
	allCancel()
	<-loaderCanceled
	if err := <-allDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 4. Panic wakes live waiters with ErrInvalid and re-panics on leader.
	kp, _ := kcache.NewKey("ns", "t1", "sf", "panic")
	pEntered := make(chan struct{})
	pRelease := make(chan struct{})
	pLeaderDone := make(chan any, 1)
	basePanicCoalesced := mem.Stats().Coalesced
	go func() {
		defer func() {
			pLeaderDone <- recover()
		}()
		_, _ = mem.Load(ctx, kp, time.Minute, func(context.Context) ([]byte, error) {
			close(pEntered)
			<-pRelease
			panic("boom")
		})
	}()
	<-pEntered
	pWaitErr := make(chan error, 1)
	go func() {
		_, err := mem.Load(ctx, kp, time.Minute, func(context.Context) ([]byte, error) {
			t.Error("waiter must coalesce")
			return nil, nil
		})
		pWaitErr <- err
	}()
	for mem.Stats().Coalesced == basePanicCoalesced {
		select {
		case err := <-pWaitErr:
			t.Fatalf("waiter exited early: %v", err)
		default:
		}
	}
	close(pRelease)
	if r := <-pLeaderDone; r == nil {
		t.Fatal("expected panic to be rethrown on leader")
	}
	if err := <-pWaitErr; !errors.Is(err, kcache.ErrInvalid) {
		t.Fatalf("waiter expected ErrInvalid on leader panic, got %v", err)
	}
	if _, hit, _ := mem.Get(ctx, kp); hit {
		t.Fatal("panicked load must not populate cache")
	}
}

func TestSetNXLoadEpochKeyPrefixAndHeapEviction(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	opts := kcache.DefaultOptions()
	opts.KeyPrefix = "svc1"
	opts.MemoryCapacity = 3
	mem, err := kcache.NewMemoryWithOptions(opts, clk)
	if err != nil {
		t.Fatal(err)
	}
	k1, _ := kcache.NewKey("ns", "t1", "e", "1")
	k2, _ := kcache.NewKey("ns", "t1", "e", "2")
	k3, _ := kcache.NewKey("ns", "t1", "e", "3")
	k4, _ := kcache.NewKey("ns", "t1", "e", "4")

	// SetNX creates once, rejects second, and succeeds after expiry.
	ok, err := mem.SetNX(ctx, k1, []byte("v1"), 10*time.Second)
	if err != nil || !ok {
		t.Fatalf("first SetNX: ok=%v err=%v", ok, err)
	}
	ok, err = mem.SetNX(ctx, k1, []byte("v2"), 10*time.Second)
	if err != nil || ok {
		t.Fatalf("second SetNX must return false: ok=%v err=%v", ok, err)
	}
	// LoadEpoch converges on existing SetNX winner.
	ep1, err := kcache.LoadEpoch(ctx, mem, k1, time.Minute)
	if err != nil || ep1 != "v1" {
		t.Fatalf("LoadEpoch existing=%q err=%v", ep1, err)
	}
	ep2, err := kcache.LoadEpoch(ctx, mem, k2, 30*time.Second)
	if err != nil || ep2 == "" {
		t.Fatalf("LoadEpoch cold=%q err=%v", ep2, err)
	}
	ep2Again, err := kcache.LoadEpoch(ctx, mem, k2, 30*time.Second)
	if err != nil || ep2Again != ep2 {
		t.Fatalf("LoadEpoch repeat=%q want %q err=%v", ep2Again, ep2, err)
	}
	// Update existing entry extends expiry and heap order; k1 (10s) evicted before k2 (30s) and k3 (60s).
	if err := mem.Set(ctx, k3, []byte("v3"), 60*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := mem.Set(ctx, k4, []byte("v4"), 60*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := mem.Get(ctx, k1); hit {
		t.Fatal("earliest-expiring k1 should have been evicted")
	}
	if _, hit, _ := mem.Get(ctx, k3); !hit {
		t.Fatal("longer-TTL k3 must survive eviction")
	}
	// Expired root is reclaimed without incrementing eviction count.
	clk.Advance(35 * time.Second)
	evBefore := mem.Stats().Evictions
	k5, _ := kcache.NewKey("ns", "t1", "e", "5")
	if err := mem.Set(ctx, k5, []byte("v5"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if mem.Stats().Evictions != evBefore {
		t.Fatalf("expired entry should be reclaimed without eviction count bump: %d->%d", evBefore, mem.Stats().Evictions)
	}
	// SetKeyPrefix validation.
	if err := mem.SetKeyPrefix("bad*"); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad prefix, got %v", err)
	}
	if err := mem.SetKeyPrefix("svc2"); err != nil {
		t.Fatal(err)
	}
	if _, err := kcache.LoadEpoch(ctx, nil, k1, time.Minute); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nil store LoadEpoch")
	}
}

func TestTypedNopOptionsAndMemo(t *testing.T) {
	ctx := t.Context()
	k, _ := kcache.NewKey("ns", "t1", "typed", "1")
	mem, _ := kcache.NewMemory(8, clock.NewSentinelFake())
	typed, err := kcache.NewTyped[kcache.Entry[string]](mem)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kcache.NewTyped[string](nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nil store NewTyped")
	}
	if _, err := kcache.NewTyped[string](mem, nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nil codec NewTyped")
	}
	v, err := typed.Load(ctx, k, time.Minute, func(context.Context) (kcache.Entry[string], error) {
		return kcache.Entry[string]{Found: true, Value: "abc"}, nil
	})
	if err != nil || !v.Found || v.Value != "abc" {
		t.Fatalf("typed.Load: %+v %v", v, err)
	}
	got, hit, err := typed.Get(ctx, k)
	if err != nil || !hit || got.Value != "abc" {
		t.Fatalf("typed.Get: %+v %v %v", got, hit, err)
	}
	if err := typed.SetMany(ctx, map[kcache.Key]kcache.Entry[string]{k: {Found: false}}, time.Minute); err != nil {
		t.Fatal(err)
	}
	gm, err := typed.GetMany(ctx, []kcache.Key{k})
	if err != nil || gm[k].Found {
		t.Fatalf("typed.GetMany: %+v %v", gm, err)
	}
	if err := typed.Delete(ctx, k); err != nil {
		t.Fatal(err)
	}
	if err := typed.DeleteMany(ctx, k); err != nil {
		t.Fatal(err)
	}

	// Nop store always misses and executes Load directly.
	nop := kcache.Nop()
	if kcache.BackendOf(nop) != "nop" {
		t.Fatal("nop backend")
	}
	if _, hit, err := nop.Get(ctx, k); err != nil || hit {
		t.Fatal("nop Get")
	}
	if err := nop.Set(ctx, k, []byte("x"), time.Second); err != nil {
		t.Fatal("nop Set")
	}
	if err := nop.Delete(ctx, k); err != nil {
		t.Fatal("nop Delete")
	}
	if err := nop.DeleteMany(ctx, k); err != nil {
		t.Fatal("nop DeleteMany")
	}
	if m, err := nop.GetMany(ctx, []kcache.Key{k}); err != nil || len(m) != 0 {
		t.Fatal("nop GetMany")
	}
	if err := nop.SetMany(ctx, []kcache.Item{{Key: k, Value: []byte("x")}}, time.Second); err != nil {
		t.Fatal("nop SetMany")
	}
	lv, err := nop.Load(ctx, k, time.Second, func(context.Context) ([]byte, error) { return []byte("live"), nil })
	if err != nil || string(lv) != "live" {
		t.Fatalf("nop Load: %q %v", lv, err)
	}

	// Options and BindOptions.
	opts := kcache.DefaultOptions()
	opts.NamespaceTTLs = map[string]time.Duration{"identity": 45 * time.Second}
	cloned := opts.Clone()
	cloned.NamespaceTTLs["identity"] = 99 * time.Second
	if opts.TTLFor("identity", 10*time.Second) != 45*time.Second {
		t.Fatal("Clone did not isolate NamespaceTTLs")
	}
	if opts.TTLFor("other", 12*time.Second) != 12*time.Second || opts.TTLFor("other", 0) != 30*time.Second {
		t.Fatal("TTLFor fallback wrong")
	}

	// #5: Direct Key struct with unescaped ':' in ID must be rejected by Encode.
	if _, err := kcache.Encode("pg", kcache.Key{Namespace: "ns", Partition: "t1", Kind: "k", ID: "x:y"}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatalf("Encode must reject unescaped ':' in ID, got %v", err)
	}
	// #8.3: Calling WithRequestMemo on a ctx with an active memo reuses it; ClearRequestMemo resets it.
	mk, err := kcache.NewKey("ns", "t1", "memo", "reuse")
	if err != nil {
		t.Fatal(err)
	}
	mCtx1 := kcache.WithRequestMemo(ctx)
	kcache.MemoSet(mCtx1, mk, "kept")
	mCtx2 := kcache.WithRequestMemo(mCtx1)
	if v, ok := kcache.MemoGet[string](mCtx2, mk); !ok || v != "kept" {
		t.Fatalf("WithRequestMemo must reuse active memo: ok=%v val=%q", ok, v)
	}
	mCleared := kcache.ClearRequestMemo(mCtx2)
	if _, ok := kcache.MemoGet[string](mCleared, mk); ok {
		t.Fatal("ClearRequestMemo must drop active memo")
	}
	mFresh := kcache.WithRequestMemo(mCleared)
	if _, ok := kcache.MemoGet[string](mFresh, mk); ok {
		t.Fatal("WithRequestMemo after ClearRequestMemo must start fresh")
	}
	var r config.Reader = mapReader{
		"cache.key_prefix":          "app",
		"cache.default_ttl":         "1m",
		"cache.negative_ttl":        "3s",
		"cache.min_epoch_ttl":       "10m",
		"cache.memory_capacity":     "512",
		"cache.require_distributed": "true",
	}
	if err := kcache.BindOptions(r, &opts); err != nil {
		t.Fatalf("BindOptions: %v", err)
	}
	if opts.KeyPrefix != "app" || opts.DisableKeyPrefix || opts.DefaultTTL != time.Minute || opts.NegativeTTL != 3*time.Second || opts.MinEpochTTL != 10*time.Minute || opts.MemoryCapacity != 512 || !opts.RequireDistributed {
		t.Fatalf("BindOptions values wrong: %+v", opts)
	}
	// Explicit empty cache.key_prefix sets DisableKeyPrefix=true.
	emptyOpts := kcache.DefaultOptions()
	if err := kcache.BindOptions(mapReader{"cache.key_prefix": ""}, &emptyOpts); err != nil {
		t.Fatalf("BindOptions empty key_prefix: %v", err)
	}
	if emptyOpts.KeyPrefix != "" || !emptyOpts.DisableKeyPrefix {
		t.Fatalf("expected empty KeyPrefix with DisableKeyPrefix=true, got %+v", emptyOpts)
	}
	// EffectiveEpochTTL helper: explicit, 4x, 5m floor, zero/negative posTTL, and overflow safety.
	if got := kcache.EffectiveEpochTTL(time.Minute, 2*time.Minute); got != 2*time.Minute {
		t.Fatalf("explicit epoch TTL=%v, want 2m", got)
	}
	if got := kcache.EffectiveEpochTTL(2*time.Minute, 0); got != 8*time.Minute {
		t.Fatalf("4x epoch TTL=%v, want 8m", got)
	}
	if got := kcache.EffectiveEpochTTL(10*time.Second, 0); got != 5*time.Minute {
		t.Fatalf("floor epoch TTL=%v, want 5m", got)
	}
	if got := kcache.EffectiveEpochTTL(0, 0); got != 5*time.Minute {
		t.Fatalf("zero posTTL epoch TTL=%v, want 5m", got)
	}
	if got := kcache.EffectiveEpochTTL(time.Duration(1<<62), 0); got != time.Duration(1<<63-1) {
		t.Fatalf("overflow-safe epoch TTL=%v", got)
	}
	// (Options).EffectiveEpochTTL honors custom MinEpochTTL; explicit still takes precedence.
	if got := opts.EffectiveEpochTTL(10*time.Second, 0); got != 10*time.Minute {
		t.Fatalf("opts.EffectiveEpochTTL floor=%v, want 10m", got)
	}
	if got := opts.EffectiveEpochTTL(10*time.Second, 2*time.Minute); got != 2*time.Minute {
		t.Fatalf("opts.EffectiveEpochTTL explicit=%v, want 2m", got)
	}
	if got := opts.EffectiveEpochTTL(3*time.Minute, 0); got != 12*time.Minute {
		t.Fatalf("opts.EffectiveEpochTTL 4x=%v, want 12m", got)
	}
	if got := (kcache.Options{}).EffectiveEpochTTL(10*time.Second, 0); got != 5*time.Minute {
		t.Fatalf("zero Options.EffectiveEpochTTL=%v, want 5m", got)
	}
	if got := (kcache.Options{MinEpochTTL: -time.Second}).EffectiveEpochTTL(10*time.Second, 0); got != 5*time.Minute {
		t.Fatalf("negative MinEpochTTL fallback=%v, want 5m", got)
	}
	// Normalize rejects negative fields and conflicting prefix flags, fills zero defaults.
	for _, bad := range []kcache.Options{
		{DisableKeyPrefix: true, KeyPrefix: "pg"},
		{DefaultTTL: -time.Second},
		{NegativeTTL: -time.Second},
		{MinEpochTTL: -time.Second},
		{MemoryCapacity: -1},
	} {
		if _, err := bad.Normalize(); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("Normalize(%+v) expected ErrInvalid, got %v", bad, err)
		}
		if err := bad.Validate(); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("Validate(%+v) expected ErrInvalid, got %v", bad, err)
		}
	}
	for _, bad := range []mapReader{
		{"cache.default_ttl": "-1s"},
		{"cache.negative_ttl": "bad"},
		{"cache.min_epoch_ttl": "0s"},
		{"cache.memory_capacity": "0"},
		{"cache.require_distributed": "nope"},
	} {
		o := kcache.DefaultOptions()
		if err := kcache.BindOptions(bad, &o); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("expected invalid for %+v, got %v", bad, err)
		}
	}
	if err := kcache.BindOptions(nil, nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nil options BindOptions")
	}

	// Per-request memoization.
	kcache.MemoSet(ctx, k, "should-ignore")
	if _, ok := kcache.MemoGet[string](ctx, k); ok {
		t.Fatal("memo must be no-op without WithRequestMemo")
	}
	mCtx := kcache.WithRequestMemo(ctx)
	kcache.MemoSet(mCtx, k, "memo-val")
	if mv, ok := kcache.MemoGet[string](mCtx, k); !ok || mv != "memo-val" {
		t.Fatalf("MemoGet: %q %v", mv, ok)
	}
	if _, ok := kcache.MemoGet[int](mCtx, k); ok {
		t.Fatal("mismatched type MemoGet must return false")
	}
	kcache.MemoDelete(mCtx, k)
	if _, ok := kcache.MemoGet[string](mCtx, k); ok {
		t.Fatal("MemoDelete failed")
	}
	kcache.MemoSet(mCtx, k, "again")
	cleared := kcache.ClearRequestMemo(mCtx)
	if _, ok := kcache.MemoGet[string](cleared, k); ok {
		t.Fatal("ClearRequestMemo failed")
	}
	if mv, ok := kcache.MemoGet[string](mCtx, k); !ok || mv != "again" {
		t.Fatal("ClearRequestMemo mutated parent ctx")
	}
	if kcache.MemoSlot() == nil {
		t.Fatal("MemoSlot nil")
	}
	if kcache.ClearRequestMemo(nil) != nil {
		t.Fatal("ClearRequestMemo(nil)")
	}
	// Error propagation from errStore.
	ts, _ := kcache.NewTyped[string](errStore{err: errors.New("redis down")})
	if _, _, err := ts.Get(ctx, k); err == nil {
		t.Fatal("expected err")
	}
	if _, err := ts.GetMany(ctx, []kcache.Key{k}); err == nil {
		t.Fatal("expected err")
	}
	if _, err := ts.Load(ctx, k, time.Second, func(context.Context) (string, error) { return "x", nil }); err == nil {
		t.Fatal("expected err")
	}

	// Additional branch coverage for Nop, Encode, Options, and Memory error paths.
	if err := kcache.DefaultOptions().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, badOpts := range []kcache.Options{
		{KeyPrefix: "bad*", DefaultTTL: time.Second, NegativeTTL: time.Second, MemoryCapacity: 1},
		{DefaultTTL: 0, NegativeTTL: time.Second, MemoryCapacity: 1},
		{DefaultTTL: time.Second, NegativeTTL: 0, MemoryCapacity: 1},
		{DefaultTTL: time.Second, NegativeTTL: time.Second, MemoryCapacity: 0},
		{DefaultTTL: time.Second, NegativeTTL: time.Second, MemoryCapacity: 1, NamespaceTTLs: map[string]time.Duration{"bad*": time.Second}},
		{DefaultTTL: time.Second, NegativeTTL: time.Second, MemoryCapacity: 1, NamespaceTTLs: map[string]time.Duration{"ns": 0}},
	} {
		if err := badOpts.Validate(); !errors.Is(err, kcache.ErrInvalid) {
			t.Fatalf("expected invalid opts for %+v, got %v", badOpts, err)
		}
	}
	if _, err := kcache.Encode("pg", kcache.Key{Namespace: "ns", Partition: "p", Kind: "k", ID: "bad*"}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("bad id Encode")
	}
	if _, err := kcache.Encode("pg", kcache.Key{Namespace: "bad*", Partition: "p", Kind: "k", ID: "1"}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("bad ns Encode")
	}
	if _, err := kcache.Encode("pg", kcache.Key{Namespace: "ns", Partition: "bad*", Kind: "k", ID: "1"}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("bad partition Encode")
	}
	if _, err := kcache.Encode("pg", kcache.Key{Namespace: "ns", Partition: "p", Kind: "bad*", ID: "1"}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("bad kind Encode")
	}
	// Nop invalid inputs.
	badK := kcache.Key{}
	if _, _, err := nop.Get(nil, k); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop Get nil ctx")
	}
	if _, _, err := nop.Get(ctx, badK); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop Get bad key")
	}
	if err := nop.Set(ctx, k, nil, 0); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop Set zero ttl")
	}
	if err := nop.Set(ctx, badK, nil, time.Second); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop Set bad key")
	}
	if err := nop.Delete(nil, k); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop Delete nil ctx")
	}
	if err := nop.Delete(ctx, badK); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop Delete bad key")
	}
	if err := nop.DeleteMany(nil, k); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop DeleteMany nil ctx")
	}
	if err := nop.DeleteMany(ctx, badK); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop DeleteMany bad key")
	}
	if _, err := nop.GetMany(nil, []kcache.Key{k}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop GetMany nil ctx")
	}
	if _, err := nop.GetMany(ctx, []kcache.Key{badK}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop GetMany bad key")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := nop.GetMany(canceled, []kcache.Key{k}); !errors.Is(err, context.Canceled) {
		t.Fatal("nop GetMany canceled")
	}
	if err := nop.SetMany(ctx, nil, 0); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop SetMany zero ttl")
	}
	if err := nop.SetMany(ctx, []kcache.Item{{Key: badK}}, time.Second); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop SetMany bad key")
	}
	if _, err := nop.Load(ctx, k, 0, nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop Load invalid")
	}
	if _, err := nop.Load(ctx, badK, time.Second, func(context.Context) ([]byte, error) { return nil, nil }); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("nop Load bad key")
	}
	if _, err := nop.Load(canceled, k, time.Second, func(context.Context) ([]byte, error) { return nil, nil }); !errors.Is(err, context.Canceled) {
		t.Fatal("nop Load canceled")
	}
	// Memory invalid key/load/memo nil paths.
	if _, _, err := mem.Get(ctx, badK); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("mem Get bad key")
	}
	if err := mem.Set(ctx, badK, nil, time.Second); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("mem Set bad key")
	}
	if err := mem.DeleteMany(ctx, badK); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("mem DeleteMany bad key")
	}
	if _, err := mem.GetMany(ctx, []kcache.Key{badK}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("mem GetMany bad key")
	}
	if err := mem.SetMany(ctx, []kcache.Item{{Key: badK}}, time.Second); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("mem SetMany bad key")
	}
	if _, err := mem.Load(ctx, badK, time.Second, func(context.Context) ([]byte, error) { return nil, nil }); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("mem Load bad key")
	}
	if _, err := mem.Load(ctx, k, time.Second, func(context.Context) ([]byte, error) { return nil, errors.New("load fail") }); err == nil {
		t.Fatal("mem Load error")
	}
	if _, err := typed.Load(ctx, k, 0, nil); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("typed Load invalid")
	}
	if err := mem.Set(ctx, k, []byte("{bad"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := typed.Get(ctx, k); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("typed Get bad json")
	}
	if _, err := typed.GetMany(ctx, []kcache.Key{k}); !errors.Is(err, kcache.ErrInvalid) {
		t.Fatal("typed GetMany bad json")
	}
	if m2 := kcache.WithRequestMemo(nil); m2 == nil {
		t.Fatal("WithRequestMemo(nil)")
	}
	kcache.MemoDelete(ctx, k)
	if !kcache.IsNilStore(nil) || kcache.BackendOf(nil) != "nop" {
		t.Fatal("nil store helpers")
	}
}

func FuzzKeyEncodeAndMemoryStore(f *testing.F) {
	f.Add("pg", "identity", "tenant-1", "acc", "user/1:2", "val")
	f.Add("", "scope", "tenant:a/b", "ver", "org%2F1", "")
	f.Add("pg", "platform_cache", "host", "m", "k/1", "v")
	f.Fuzz(func(t *testing.T, prefix, ns, partition, kind, id, payload string) {
		k, err := kcache.NewKey(ns, partition, kind, id)
		if err != nil {
			// Invalid inputs must fail closed with ErrInvalid.
			if !errors.Is(err, kcache.ErrInvalid) {
				t.Fatalf("unexpected error type: %v", err)
			}
			return
		}
		enc, err := kcache.Encode(prefix, k)
		if err != nil {
			if !errors.Is(err, kcache.ErrInvalid) {
				t.Fatalf("unexpected encode error: %v", err)
			}
			return
		}
		if strings.ContainsRune(enc, '*') {
			t.Fatalf("wildcard leaked into encoded key: %q", enc)
		}
		hk, herr := kcache.HostKey(ns, kind, id)
		if herr == nil {
			henc, eerr := kcache.Encode(prefix, hk)
			if eerr == nil && henc == enc {
				t.Fatalf("tenant key %q collided with host key %q", enc, henc)
			}
		}
		mem, _ := kcache.NewMemory(8, clock.NewSentinelFake())
		ctx := context.Background()
		if err := mem.Set(ctx, k, []byte(payload), time.Minute); err != nil {
			t.Fatalf("Set failed: %v", err)
		}
		got, hit, err := mem.Get(ctx, k)
		if err != nil || !hit || !bytes.Equal(got, []byte(payload)) {
			t.Fatalf("round-trip mismatch: hit=%v err=%v", hit, err)
		}
		if err := mem.Delete(ctx, k); err != nil {
			t.Fatalf("Delete failed: %v", err)
		}
		if _, hit, _ := mem.Get(ctx, k); hit {
			t.Fatalf("key remained after Delete")
		}
	})
}

func BenchmarkKeyEncodeAndMemoryStore(b *testing.B) {
	ctx := context.Background()
	mem, err := kcache.NewMemory(256, clock.NewSentinelFake())
	if err != nil {
		b.Fatal(err)
	}
	k, err := kcache.NewKey("identity", "tenant-1", "acc", "user-42")
	if err != nil {
		b.Fatal(err)
	}
	payload := []byte(`{"id":"user-42","state":"active"}`)
	if err := mem.Set(ctx, k, payload, time.Minute); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		if _, err := kcache.Encode("pg", k); err != nil {
			b.Fatal(err)
		}
		if _, hit, err := mem.Get(ctx, k); err != nil || !hit {
			b.Fatalf("hit=%v err=%v", hit, err)
		}
	}
}

func BenchmarkMemoryStoreAtCapacity(b *testing.B) {
	ctx := context.Background()
	const capN = 10000
	mem, err := kcache.NewMemory(capN, clock.NewSentinelFake())
	if err != nil {
		b.Fatal(err)
	}
	payload := []byte("value")
	for i := range capN {
		k, _ := kcache.NewKey("bench", "t1", "item", string(rune('a'+(i%26)))+string(rune('0'+(i%10)))+string(rune('A'+((i/260)%26)))+"-"+itoaSmall(i))
		if err := mem.Set(ctx, k, payload, time.Duration(i+1)*time.Second); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := range b.N {
		k, _ := kcache.NewKey("bench", "t1", "new", itoaSmall(capN+i))
		if err := mem.Set(ctx, k, payload, time.Hour); err != nil {
			b.Fatal(err)
		}
	}
}

func itoaSmall(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
