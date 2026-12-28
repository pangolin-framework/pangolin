package cache_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	pcache "github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func scopedCtxFor(t *testing.T, tenant, user, rev string) context.Context {
	t.Helper()
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: user}, tenant, true
	}, stubProvider{rev: rev})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(t.Context(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

type stubProvider struct{ rev string }

func (stubProvider) Kinds() []string { return []string{"tenant"} }
func (p stubProvider) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: p.rev}, nil
}
func (stubProvider) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

func TestScopedAdapterIsolationBatchAndHostKeys(t *testing.T) {
	mem, err := kcache.NewMemory(32, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pcache.NewScoped(nil, "app", "v1"); !errors.Is(err, pcache.ErrInvalid) {
		t.Fatal("nil backend")
	}
	if _, err := pcache.NewScoped(mem, "", "v1"); !errors.Is(err, pcache.ErrInvalid) {
		t.Fatal("empty app")
	}
	sc, err := pcache.NewScoped(mem, "app", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if sc.Backend() != "memory" {
		t.Fatalf("backend=%q", sc.Backend())
	}

	ctxA := scopedCtxFor(t, "tenant-a", "alice", "r1")
	ctxA2 := scopedCtxFor(t, "tenant-a", "alice", "r2")
	ctxB := scopedCtxFor(t, "tenant-b", "alice", "r1")
	rPub := pcache.Resource{Module: "cat", Kind: "item", ID: "1"}
	rPriv := pcache.Resource{Module: "cat", Kind: "item", ID: "1", Private: true}
	rHost := pcache.HostResource("editions", "plan", "pro")

	if err := sc.Set(ctxA, rPub, []byte("a-pub"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := sc.Get(ctxB, rPub); err != nil || hit {
		t.Fatalf("tenant leak: hit=%v err=%v", hit, err)
	}
	if got, hit, err := sc.Get(ctxA, rPub); err != nil || !hit || string(got) != "a-pub" {
		t.Fatalf("Get pub: %q %v %v", got, hit, err)
	}
	if err := sc.Set(ctxA, rPriv, []byte("a-r1"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := sc.Get(ctxA2, rPriv); hit {
		t.Fatal("private key leaked across authority revision")
	}
	if err := sc.Set(ctxA, rHost, []byte("pro"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, hit, err := sc.Get(ctxB, rHost); err != nil || !hit || string(got) != "pro" {
		t.Fatalf("host key not shared: %q %v %v", got, hit, err)
	}
	if err := sc.SetMany(ctxA, []pcache.Item{{Resource: rPub, Value: []byte("m1")}, {Resource: rHost, Value: []byte("m2")}}, time.Minute); err != nil {
		t.Fatal(err)
	}
	many, err := sc.GetMany(ctxA, []pcache.Resource{rPub, rHost, {Module: "cat", Kind: "item", ID: "missing"}})
	if err != nil || len(many) != 2 || string(many[rPub]) != "m1" || string(many[rHost]) != "m2" {
		t.Fatalf("GetMany: %+v %v", many, err)
	}
	if err := sc.Delete(ctxA, rPub); err != nil {
		t.Fatal(err)
	}
	val, err := sc.Load(ctxA, rPub, time.Minute, func(context.Context) ([]byte, error) { return []byte("loaded"), nil })
	if err != nil || string(val) != "loaded" {
		t.Fatalf("Load: %q %v", val, err)
	}
	// Unbound context fails closed.
	if _, _, err := sc.Get(t.Context(), rPub); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("unbound Get: %v", err)
	}

	// Private Delete invalidates ALL principal & revision variants in O(1),
	// and large 16KB AuthorityRevision is hashed (never embedded raw into key).
	bigRev := strings.Repeat("A", 16*1024)
	ctxBigAlice := scopedCtxFor(t, "tenant-a", "alice", bigRev)
	ctxBigBob := scopedCtxFor(t, "tenant-a", "bob", "r-bob")
	if err := sc.Set(ctxBigAlice, rPriv, []byte("alice-secret"), time.Minute); err != nil {
		t.Fatalf("16KB AuthorityRevision Set failed: %v", err)
	}
	if err := sc.Set(ctxBigBob, rPriv, []byte("bob-secret"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := sc.Delete(ctxBigAlice, rPriv); err != nil {
		t.Fatal(err)
	}
	if _, hit, err := sc.Get(ctxBigAlice, rPriv); err != nil || hit {
		t.Fatalf("alice private entry must be invalidated: hit=%v err=%v", hit, err)
	}
	if _, hit, err := sc.Get(ctxBigBob, rPriv); err != nil || hit {
		t.Fatalf("bob private entry must also be invalidated via pver: hit=%v err=%v", hit, err)
	}
}

type spyScopedBackend struct {
	inner     *kcache.Memory
	setCalls  atomic.Int32
	setNXCall atomic.Int32
	seenKeys  []string
}

func (s *spyScopedBackend) Backend() string { return "redis" }
func (s *spyScopedBackend) Get(ctx context.Context, k kcache.Key) ([]byte, bool, error) {
	if enc, err := kcache.Encode("pg", k); err == nil {
		s.seenKeys = append(s.seenKeys, enc)
	}
	return s.inner.Get(ctx, k)
}
func (s *spyScopedBackend) Set(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) error {
	s.setCalls.Add(1)
	if enc, err := kcache.Encode("pg", k); err == nil {
		s.seenKeys = append(s.seenKeys, enc)
	}
	return s.inner.Set(ctx, k, v, ttl)
}
func (s *spyScopedBackend) SetNX(ctx context.Context, k kcache.Key, v []byte, ttl time.Duration) (bool, error) {
	s.setNXCall.Add(1)
	if enc, err := kcache.Encode("pg", k); err == nil {
		s.seenKeys = append(s.seenKeys, enc)
	}
	return s.inner.SetNX(ctx, k, v, ttl)
}
func (s *spyScopedBackend) Delete(ctx context.Context, k kcache.Key) error {
	return s.inner.Delete(ctx, k)
}
func (s *spyScopedBackend) DeleteMany(ctx context.Context, keys ...kcache.Key) error {
	return s.inner.DeleteMany(ctx, keys...)
}
func (s *spyScopedBackend) GetMany(ctx context.Context, keys []kcache.Key) (map[kcache.Key][]byte, error) {
	return s.inner.GetMany(ctx, keys)
}
func (s *spyScopedBackend) SetMany(ctx context.Context, items []kcache.Item, ttl time.Duration) error {
	s.setCalls.Add(int32(len(items)))
	return s.inner.SetMany(ctx, items, ttl)
}
func (s *spyScopedBackend) Load(ctx context.Context, k kcache.Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error) {
	s.setCalls.Add(1)
	return s.inner.Load(ctx, k, ttl, load)
}

func TestScopedZeroWriteMissLongTTLAndBoundedKey(t *testing.T) {
	clk := clock.NewSentinelFake()
	mem, err := kcache.NewMemory(64, clk)
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyScopedBackend{inner: mem}
	sc, err := pcache.NewScoped(spy, "app", "v1")
	if err != nil {
		t.Fatal(err)
	}
	bigRev := strings.Repeat("Z", 16*1024)
	ctx := scopedCtxFor(t, "tenant-a", "alice", bigRev)
	rPriv := pcache.Resource{Module: "docs", Kind: "secret", ID: "cold-1", Private: true}

	// Cold Get and GetMany miss MUST perform ZERO Set/SetNX writes.
	if _, hit, err := sc.Get(ctx, rPriv); err != nil || hit {
		t.Fatalf("cold Get: hit=%v err=%v", hit, err)
	}
	if m, err := sc.GetMany(ctx, []pcache.Resource{rPriv}); err != nil || len(m) != 0 {
		t.Fatalf("cold GetMany: %+v err=%v", m, err)
	}
	if spy.setCalls.Load() != 0 || spy.setNXCall.Load() != 0 {
		t.Fatalf("cold Private Get/GetMany must not write pver: set=%d setNX=%d", spy.setCalls.Load(), spy.setNXCall.Load())
	}

	// Long TTL (1h) survives past 15m without premature pver expiry.
	if err := sc.Set(ctx, rPriv, []byte("long-lived"), time.Hour); err != nil {
		t.Fatal(err)
	}
	clk.Advance(15 * time.Minute)
	got, hit, err := sc.Get(ctx, rPriv)
	if err != nil || !hit || string(got) != "long-lived" {
		t.Fatalf("expected 1h private entry to still hit after 15m: hit=%v val=%q err=%v", hit, got, err)
	}
	// Encoded keys must never embed raw 16KB AuthorityRevision and stay bounded.
	for _, ek := range spy.seenKeys {
		if strings.Contains(ek, bigRev) || len(ek) >= 512 {
			t.Fatalf("encoded key leaked raw revision or exceeded bound: len=%d", len(ek))
		}
	}

	// Cover warm batch GetMany for private key, overflow-safe pver TTL, and invalid-TTL guards.
	if m, err := sc.GetMany(ctx, []pcache.Resource{rPriv}); err != nil || string(m[rPriv]) != "long-lived" {
		t.Fatalf("warm private GetMany failed: %+v err=%v", m, err)
	}
	rMax := pcache.Resource{Module: "docs", Kind: "secret", ID: "max-ttl", Private: true}
	if err := sc.Set(ctx, rMax, []byte("max"), time.Duration(1<<62)); err != nil {
		t.Fatalf("Set overflow-safe TTL failed: %v", err)
	}
	if got, hit, err := sc.Get(ctx, rMax); err != nil || !hit || string(got) != "max" {
		t.Fatalf("Get max-ttl failed: hit=%v val=%q err=%v", hit, got, err)
	}
	if err := sc.Set(ctx, rPriv, []byte("bad"), 0); !errors.Is(err, pcache.ErrInvalid) {
		t.Fatalf("Set ttl=0 expected ErrInvalid, got %v", err)
	}
	if err := sc.SetMany(ctx, []pcache.Item{{Resource: rPriv, Value: []byte("bad")}}, 0); !errors.Is(err, pcache.ErrInvalid) {
		t.Fatalf("SetMany ttl=0 expected ErrInvalid, got %v", err)
	}
	if _, err := sc.Load(ctx, rPriv, 0, nil); !errors.Is(err, pcache.ErrInvalid) {
		t.Fatalf("Load ttl=0 expected ErrInvalid, got %v", err)
	}
	if err := sc.Delete(ctx, rMax); err != nil {
		t.Fatalf("Delete rMax failed: %v", err)
	}
	if _, hit, err := sc.Get(ctx, rMax); err != nil || hit {
		t.Fatalf("expected rMax evicted after Delete: hit=%v err=%v", hit, err)
	}

	// Custom WithMinPrivateVersionTTL option validation and behavior.
	if _, err := pcache.NewScoped(spy, "app", "v1", nil); !errors.Is(err, pcache.ErrInvalid) {
		t.Fatalf("nil ScopedOption expected ErrInvalid, got %v", err)
	}
	if _, err := pcache.NewScoped(spy, "app", "v1", pcache.WithMinPrivateVersionTTL(0)); !errors.Is(err, pcache.ErrInvalid) {
		t.Fatalf("zero WithMinPrivateVersionTTL expected ErrInvalid, got %v", err)
	}
	scCustom, err := pcache.NewScoped(spy, "app", "v1", pcache.WithMinPrivateVersionTTL(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	rCustom := pcache.Resource{Module: "docs", Kind: "secret", ID: "custom-floor", Private: true}
	if err := scCustom.Set(ctx, rCustom, []byte("short-floor"), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if got, hit, err := scCustom.Get(ctx, rCustom); err != nil || !hit || string(got) != "short-floor" {
		t.Fatalf("custom floor hit failed: hit=%v val=%q err=%v", hit, got, err)
	}
}

func TestScopedDefaultHostTenantDisjointFromHostResource(t *testing.T) {
	mem, err := kcache.NewMemory(64, clock.NewSentinelFake())
	if err != nil {
		t.Fatal(err)
	}
	sc, err := pcache.NewScoped(mem, "app", "1")
	if err != nil {
		t.Fatal(err)
	}
	hostTenantCtx := scopedCtxFor(t, "host", "alice", "r1")
	rTenant := pcache.Resource{Module: "m", Kind: "k", ID: "1"}
	rPriv := pcache.Resource{Module: "m", Kind: "k", ID: "1", Private: true}
	rHost := pcache.HostResource("m", "k", "1")

	if err := sc.Set(hostTenantCtx, rTenant, []byte("tenant-pub"), time.Minute); err != nil {
		t.Fatalf("Scoped.Set tenant=host: %v", err)
	}
	if err := sc.Set(hostTenantCtx, rPriv, []byte("tenant-priv"), time.Minute); err != nil {
		t.Fatalf("Scoped.Set private tenant=host: %v", err)
	}
	if err := sc.Set(hostTenantCtx, rHost, []byte("host-global"), time.Minute); err != nil {
		t.Fatalf("Scoped.Set HostResource: %v", err)
	}
	if got, hit, err := sc.Get(hostTenantCtx, rTenant); err != nil || !hit || string(got) != "tenant-pub" {
		t.Fatalf("Get tenant=host pub = (%q, %v, %v)", got, hit, err)
	}
	if got, hit, err := sc.Get(hostTenantCtx, rPriv); err != nil || !hit || string(got) != "tenant-priv" {
		t.Fatalf("Get tenant=host priv = (%q, %v, %v)", got, hit, err)
	}
	if got, hit, err := sc.Get(hostTenantCtx, rHost); err != nil || !hit || string(got) != "host-global" {
		t.Fatalf("Get HostResource = (%q, %v, %v)", got, hit, err)
	}
	many, err := sc.GetMany(hostTenantCtx, []pcache.Resource{rTenant, rPriv, rHost})
	if err != nil || string(many[rTenant]) != "tenant-pub" || string(many[rPriv]) != "tenant-priv" || string(many[rHost]) != "host-global" {
		t.Fatalf("GetMany tenant=host = (%+v, %v)", many, err)
	}
	if err := sc.Delete(hostTenantCtx, rTenant); err != nil {
		t.Fatal(err)
	}
	if got, hit, err := sc.Get(hostTenantCtx, rHost); err != nil || !hit || string(got) != "host-global" {
		t.Fatalf("deleting tenant=host resource must not evict HostResource: (%q, %v, %v)", got, hit, err)
	}
	if err := sc.Delete(hostTenantCtx, rPriv); err != nil {
		t.Fatal(err)
	}
	if err := sc.SetMany(hostTenantCtx, []pcache.Item{{Resource: rTenant, Value: []byte("batch-v")}}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, err := sc.Load(hostTenantCtx, rPriv, time.Minute, func(context.Context) ([]byte, error) { return []byte("loaded-priv"), nil }); err != nil || string(got) != "loaded-priv" {
		t.Fatalf("Load private tenant=host = (%q, %v)", got, err)
	}
}
