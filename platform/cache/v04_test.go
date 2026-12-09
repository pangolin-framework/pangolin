package cache

import (
	"context"
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestHostKeysAndDisjointness(t *testing.T) {
	m, err := NewMemory("app", "0.4.0", 16)
	if err != nil {
		t.Fatal(err)
	}
	hostRes := HostResource("editions", "plan", "pro")
	scopedRes := Resource{Module: "editions", Kind: "plan", ID: "pro"}

	// Host key works without scope binding.
	if err := m.Set(context.Background(), hostRes, []byte("host-val"), time.Minute); err != nil {
		t.Fatalf("host set failed: %v", err)
	}
	// Host + Private is strictly invalid.
	badHost := Resource{Module: "editions", Kind: "plan", ID: "pro", Host: true, Private: true}
	if _, err := Key(context.Background(), "app", "0.4.0", badHost); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for host+private, got %v", err)
	}

	// Scoped key cannot see host key even when TenantID == "host".
	tenantCtx := bound(t, "host", "tenant", "host", "u1", "1")
	if _, hit, err := m.Get(tenantCtx, scopedRes); err != nil || hit {
		t.Fatalf("scoped read leaked host value: hit=%v err=%v", hit, err)
	}
	// Host key is readable from any context.
	got, hit, err := m.Get(tenantCtx, hostRes)
	if err != nil || !hit || string(got) != "host-val" {
		t.Fatalf("expected host-val, got %q hit=%v err=%v", got, hit, err)
	}

	// Host invalidation via Apply.
	if err := m.Apply(context.Background(), Invalidation{
		Application: "app",
		Version:     "0.4.0",
		Resource:    hostRes,
	}); err != nil {
		t.Fatalf("host apply failed: %v", err)
	}
	if _, hit, _ := m.Get(context.Background(), hostRes); hit {
		t.Fatal("host key should be evicted after Apply")
	}
	// Host Apply with non-empty Scope must be denied.
	if err := m.Apply(context.Background(), Invalidation{
		Application: "app",
		Version:     "0.4.0",
		Scope:       scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"},
		Resource:    hostRes,
	}); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("expected scope.ErrDenied, got %v", err)
	}
}

func TestBatchGetManySetMany(t *testing.T) {
	now := time.Now()
	m, _ := NewMemoryWithClock("app", "0.4.0", 16, clock.Func(func() time.Time { return now }))
	ctx := bound(t, "t1", "tenant", "t1", "u1", "1")

	r1 := Resource{Module: "m", Kind: "k", ID: "1"}
	r2 := Resource{Module: "m", Kind: "k", ID: "2"}
	r3 := Resource{Module: "m", Kind: "k", ID: "3"}

	if err := m.SetMany(ctx, []Item{
		{Resource: r1, Value: []byte("v1")},
		{Resource: r2, Value: []byte("v2")},
	}, time.Minute); err != nil {
		t.Fatal(err)
	}

	got, err := m.GetMany(ctx, []Resource{r1, r2, r3})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || string(got[r1]) != "v1" || string(got[r2]) != "v2" {
		t.Fatalf("unexpected GetMany result: %+v", got)
	}

	// Expire and re-check.
	now = now.Add(2 * time.Minute)
	got, err = m.GetMany(ctx, []Resource{r1, r2})
	if err != nil || len(got) != 0 {
		t.Fatalf("expected empty map after expiry, got %+v err=%v", got, err)
	}

	// Partial invalid SetMany must not mutate anything.
	bad := Resource{Module: "", Kind: "k", ID: "bad"}
	if err := m.SetMany(ctx, []Item{
		{Resource: r1, Value: []byte("should-not-write")},
		{Resource: bad, Value: []byte("bad")},
	}, time.Minute); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
	if _, hit, _ := m.Get(ctx, r1); hit {
		t.Fatal("partial SetMany mutated cache")
	}
}

func TestTypedCache(t *testing.T) {
	type plan struct {
		Name  string `json:"name"`
		Quota int64  `json:"quota"`
	}
	mem, _ := NewMemory("app", "0.4.0", 16)
	tc, err := NewTyped[plan](mem)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewTyped[plan](nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil store, got %v", err)
	}

	ctx := bound(t, "t1", "tenant", "t1", "u1", "1")
	r1 := Resource{Module: "billing", Kind: "plan", ID: "p1"}
	r2 := Resource{Module: "billing", Kind: "plan", ID: "p2"}

	if err := tc.Set(ctx, r1, plan{Name: "Pro", Quota: 100}, time.Minute); err != nil {
		t.Fatal(err)
	}
	got, ok, err := tc.Get(ctx, r1)
	if err != nil || !ok || got.Name != "Pro" || got.Quota != 100 {
		t.Fatalf("unexpected typed get: %+v ok=%v err=%v", got, ok, err)
	}

	if err := tc.SetMany(ctx, map[Resource]plan{
		r1: {Name: "Pro2", Quota: 200},
		r2: {Name: "Ent", Quota: 1000},
	}, time.Minute); err != nil {
		t.Fatal(err)
	}
	many, err := tc.GetMany(ctx, []Resource{r1, r2})
	if err != nil || len(many) != 2 || many[r2].Quota != 1000 {
		t.Fatalf("unexpected typed GetMany: %+v err=%v", many, err)
	}

	// Stampede coalescing through Typed.Load.
	if err := tc.Delete(ctx, r1); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := tc.Load(ctx, r1, time.Minute, func(context.Context) (plan, error) {
				calls.Add(1)
				<-gate
				return plan{Name: "Loaded", Quota: 500}, nil
			})
			if err != nil || v.Name != "Loaded" {
				t.Errorf("typed load failed: %+v err=%v", v, err)
			}
		}()
	}
	for mem.Stats().Coalesced < 5 {
		runtime.Gosched()
	}
	close(gate)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("expected 1 coalesced load, got %d", calls.Load())
	}
}

func TestMemoryEphemeralContract(t *testing.T) {
	now := time.Now()
	store, err := NewMemoryEphemeral(4, WithEphemeralClock(clock.Func(func() time.Time { return now })))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// SetNX atomic create & duplicate rejection.
	ok, err := store.SetNX(ctx, "nonce:1", []byte("pending"), 10*time.Second)
	if err != nil || !ok {
		t.Fatalf("SetNX first failed: ok=%v err=%v", ok, err)
	}
	ok, err = store.SetNX(ctx, "nonce:1", []byte("dup"), 10*time.Second)
	if err != nil || ok {
		t.Fatalf("SetNX duplicate should fail: ok=%v err=%v", ok, err)
	}

	// CompareAndSwap transitions pending -> approved.
	swapped, err := store.CompareAndSwap(ctx, "nonce:1", []byte("wrong"), []byte("approved"), 10*time.Second)
	if err != nil || swapped {
		t.Fatalf("CAS wrong expected should return false: %v %v", swapped, err)
	}
	swapped, err = store.CompareAndSwap(ctx, "nonce:1", []byte("pending"), []byte("approved"), 10*time.Second)
	if err != nil || !swapped {
		t.Fatalf("CAS expected should succeed: %v %v", swapped, err)
	}

	// GetAndDelete consumes atomically once.
	val, found, err := store.GetAndDelete(ctx, "nonce:1")
	if err != nil || !found || string(val) != "approved" {
		t.Fatalf("GetAndDelete first: val=%q found=%v err=%v", val, found, err)
	}
	_, found, err = store.GetAndDelete(ctx, "nonce:1")
	if err != nil || found {
		t.Fatalf("GetAndDelete second should miss: found=%v err=%v", found, err)
	}

	// IncrementWindow keeps original TTL until window expires.
	c1, err := store.IncrementWindow(ctx, "win:1", 1, time.Minute)
	if err != nil || c1.Count != 1 || c1.RemainingTTL != time.Minute {
		t.Fatalf("IncrementWindow 1: %+v err=%v", c1, err)
	}
	now = now.Add(20 * time.Second)
	c2, err := store.IncrementWindow(ctx, "win:1", 2, time.Minute)
	if err != nil || c2.Count != 3 || c2.RemainingTTL != 40*time.Second {
		t.Fatalf("IncrementWindow 2: %+v err=%v", c2, err)
	}
	now = now.Add(41 * time.Second)
	c3, err := store.IncrementWindow(ctx, "win:1", 1, time.Minute)
	if err != nil || c3.Count != 1 || c3.RemainingTTL != time.Minute {
		t.Fatalf("IncrementWindow after expiry: %+v err=%v", c3, err)
	}

	// Concurrency test on GetAndDelete: exactly 1 winner.
	_, _ = store.SetNX(ctx, "challenge:race", []byte("secret"), time.Minute)
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, ok, err := store.GetAndDelete(ctx, "challenge:race"); err == nil && ok && string(v) == "secret" {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("expected exactly 1 GetAndDelete winner, got %d", winners.Load())
	}

	// Delete, expiry, eviction, and invalid-input edge cases.
	if _, err := NewMemoryEphemeral(0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for capacity 0, got %v", err)
	}
	if _, err := store.SetNX(nil, "k", nil, time.Second); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for nil ctx, got %v", err)
	}
	if _, _, err := store.Get(ctx, " bad "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad key, got %v", err)
	}
	if _, _, err := store.GetAndDelete(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty key, got %v", err)
	}
	if _, err := store.CompareAndSwap(ctx, "k", nil, nil, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for zero ttl, got %v", err)
	}
	if err := store.Delete(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for delete empty key, got %v", err)
	}
	if _, err := store.IncrementWindow(ctx, "k", 0, time.Second); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for zero delta, got %v", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.SetNX(cancelled, "c", []byte("1"), time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
	if _, _, err := store.Get(cancelled, "c"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
	if _, _, err := store.GetAndDelete(cancelled, "c"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
	if _, err := store.CompareAndSwap(cancelled, "c", nil, nil, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
	if err := store.Delete(cancelled, "c"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
	if _, err := store.IncrementWindow(cancelled, "c", 1, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}

	// Reading an integer counter via Get returns miss; incrementing a non-int key returns ErrInvalid.
	_, _ = store.SetNX(ctx, "strkey", []byte("abc"), time.Minute)
	if v, ok, err := store.Get(ctx, "strkey"); err != nil || !ok || string(v) != "abc" {
		t.Fatalf("Get strkey failed: %q %v %v", v, ok, err)
	}
	if _, err := store.IncrementWindow(ctx, "strkey", 1, time.Minute); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid incrementing non-int key, got %v", err)
	}
	if err := store.Delete(ctx, "strkey"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Get(ctx, "strkey"); ok {
		t.Fatal("deleted key still present")
	}

	// Capacity eviction removes earliest-expiring entry.
	for i := range 6 {
		_, _ = store.SetNX(ctx, "evict:"+string(rune('a'+i)), []byte("v"), time.Duration(i+1)*time.Second)
	}
	if _, ok, _ := store.Get(ctx, "evict:a"); ok {
		t.Fatal("earliest key should have been evicted")
	}
	// Expired Get and CAS clean up cleanly.
	now = now.Add(time.Hour)
	if _, ok, err := store.Get(ctx, "evict:f"); err != nil || ok {
		t.Fatalf("expected expired miss, got ok=%v err=%v", ok, err)
	}
	if ok, err := store.CompareAndSwap(ctx, "evict:e", []byte("v"), []byte("v2"), time.Second); err != nil || ok {
		t.Fatalf("expected expired CAS false, got ok=%v err=%v", ok, err)
	}

	// GetAndDelete on a live integer counter MUST NOT delete it!
	if c, err := store.IncrementWindow(ctx, "int-keep", 5, time.Minute); err != nil || c.Count != 5 {
		t.Fatalf("IncrementWindow int-keep: %+v %v", c, err)
	}
	if v, ok, err := store.GetAndDelete(ctx, "int-keep"); err != nil || ok || v != nil {
		t.Fatalf("GetAndDelete on int counter should miss without error: %q %v %v", v, ok, err)
	}
	if c, err := store.IncrementWindow(ctx, "int-keep", 2, time.Minute); err != nil || c.Count != 7 {
		t.Fatalf("int-keep was deleted by GetAndDelete! got %+v err=%v", c, err)
	}
	// Expired GetAndDelete still cleans up cleanly.
	now = now.Add(2 * time.Minute)
	if _, ok, err := store.GetAndDelete(ctx, "int-keep"); err != nil || ok {
		t.Fatalf("expected expired GetAndDelete miss, got ok=%v err=%v", ok, err)
	}

	// IncrementWindow guards against int64 overflow.
	if c, err := store.IncrementWindow(ctx, "int-ov", math.MaxInt64-1, time.Minute); err != nil || c.Count != math.MaxInt64-1 {
		t.Fatalf("IncrementWindow near max: %+v %v", c, err)
	}
	if _, err := store.IncrementWindow(ctx, "int-ov", 2, time.Minute); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on int64 overflow, got %v", err)
	}
	if c, err := store.IncrementWindow(ctx, "int-ov", 1, time.Minute); err != nil || c.Count != math.MaxInt64 {
		t.Fatalf("exact MaxInt64 increment failed: %+v %v", c, err)
	}
}

type failingCodec struct {
	marshalErr   error
	unmarshalErr error
}

func (f failingCodec) Marshal(string) ([]byte, error) {
	if f.marshalErr != nil {
		return nil, f.marshalErr
	}
	return []byte("raw"), nil
}
func (f failingCodec) Unmarshal([]byte) (string, error) {
	if f.unmarshalErr != nil {
		return "", f.unmarshalErr
	}
	return "ok", nil
}

func TestCacheBatchAndTypedEdgeCases(t *testing.T) {
	mem, _ := NewMemory("app", "0.4.0", 8)
	ctx := bound(t, "t1", "tenant", "t1", "u1", "1")
	r := Resource{Module: "m", Kind: "k", ID: "1"}

	// Empty batch calls succeed.
	if m, err := mem.GetMany(ctx, nil); err != nil || len(m) != 0 {
		t.Fatalf("empty GetMany failed: %v %v", m, err)
	}
	if err := mem.SetMany(ctx, nil, time.Minute); err != nil {
		t.Fatalf("empty SetMany failed: %v", err)
	}
	if _, err := mem.GetMany(nil, []Resource{r}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx GetMany: %v", err)
	}
	if err := mem.SetMany(nil, []Item{{Resource: r}}, time.Minute); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil ctx SetMany: %v", err)
	}
	if err := mem.SetMany(ctx, []Item{{Resource: r}}, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero ttl SetMany: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := mem.GetMany(cancelled, []Resource{r}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled GetMany: %v", err)
	}
	if err := mem.SetMany(cancelled, []Item{{Resource: r}}, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled SetMany: %v", err)
	}
	if _, err := mem.GetMany(ctx, []Resource{{Module: "", Kind: "k", ID: "1"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid key GetMany: %v", err)
	}

	// Typed codec error branches.
	boom := errors.New("boom")
	badMarshal, err := NewTyped[string](mem, failingCodec{marshalErr: boom})
	if err != nil {
		t.Fatal(err)
	}
	if err := badMarshal.Set(ctx, r, "x", time.Minute); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on marshal err, got %v", err)
	}
	if err := badMarshal.SetMany(ctx, map[Resource]string{r: "x"}, time.Minute); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on SetMany marshal err, got %v", err)
	}
	if _, err := badMarshal.Load(ctx, r, time.Minute, func(context.Context) (string, error) { return "x", nil }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on Load marshal err, got %v", err)
	}
	if _, err := badMarshal.Load(ctx, r, 0, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on invalid Load args, got %v", err)
	}
	if _, err := badMarshal.Load(ctx, r, time.Minute, func(context.Context) (string, error) { return "", boom }); !errors.Is(err, boom) {
		t.Fatalf("expected loader err, got %v", err)
	}

	_ = mem.Set(ctx, r, []byte("not-json"), time.Minute)
	badUnmarshal, _ := NewTyped[string](mem, failingCodec{unmarshalErr: boom})
	if _, _, err := badUnmarshal.Get(ctx, r); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on unmarshal err, got %v", err)
	}
	if _, err := badUnmarshal.GetMany(ctx, []Resource{r}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on GetMany unmarshal err, got %v", err)
	}
	if _, err := badUnmarshal.Load(ctx, r, time.Minute, func(context.Context) (string, error) { return "x", nil }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on Load unmarshal err, got %v", err)
	}
	if _, err := NewTyped[string](mem, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on nil codec, got %v", err)
	}
}
