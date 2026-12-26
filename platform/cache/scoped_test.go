package cache_test

import (
	"context"
	"errors"
	"strings"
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
