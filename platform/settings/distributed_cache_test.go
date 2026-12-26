package settings_test

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spySettingsProvider struct {
	*settings.MemoryProvider
	reads atomic.Int32
}

func (p *spySettingsProvider) Read(ctx context.Context, layers []settings.Layer, key string) (settings.Snapshot, error) {
	p.reads.Add(1)
	return p.MemoryProvider.Read(ctx, layers, key)
}

func (p *spySettingsProvider) ReadDetailed(ctx context.Context, layers []settings.Layer, key string) (settings.DetailedSnapshot, error) {
	p.reads.Add(1)
	return p.MemoryProvider.ReadDetailed(ctx, layers, key)
}

type cfgMapReader map[string]string

func (m cfgMapReader) Lookup(k string) (string, bool) {
	v, ok := m[k]
	return v, ok
}

type stubSettingsProv struct{}

func (stubSettingsProv) Kinds() []string { return []string{"tenant"} }
func (stubSettingsProv) Resolve(_ context.Context, pr scope.PrincipalRef, ref scope.ScopeRef) (scope.ScopeBinding, error) {
	return scope.ScopeBinding{Ref: ref, Principal: pr, AuthorityRevision: "1"}, nil
}
func (stubSettingsProv) Authorize(context.Context, scope.ScopeBinding, string) error { return nil }

type allowSettingsAuthz struct{}

func (allowSettingsAuthz) Authorize(context.Context, string) error { return nil }

func TestDistributedSettingsCacheZeroDBReadAndConfigDigest(t *testing.T) {
	reg, err := scope.NewRegistry(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}, stubSettingsProv{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := reg.Bind(t.Context(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	if err != nil {
		t.Fatal(err)
	}

	clk := clock.NewSentinelFake()
	dist, _ := kcache.NewMemory(64, clk)
	platMem, _ := cache.NewMemory("app", "v1", 16)
	base := &spySettingsProvider{MemoryProvider: settings.NewMemoryProvider(nil)}
	cfgData := cfgMapReader{"Settings:site.name": "alpha"}
	cfgProv, err := settings.WithConfiguration(base, cfgData, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := settings.NewWithOptions(cfgProv, platMem, nil, time.Minute,
		settings.WithDefinitions(settings.Definition{
			Key:     "site.name",
			Default: json.RawMessage(`"default"`),
			Inherit: true,
		}),
		settings.WithDistributedCache(dist, settings.WithDistributedCacheTTL(time.Minute)),
	)
	if err != nil {
		t.Fatal(err)
	}

	// First resolve reads DB once; second hits distributed cache with 0 DB reads!
	r1, err := svc.Resolve(ctx, "site.name")
	if err != nil || string(r1.Value) != `"alpha"` {
		t.Fatalf("first Resolve: %s %v", r1.Value, err)
	}
	readsAfterFirst := base.reads.Load()
	r2, err := svc.Resolve(ctx, "site.name")
	if err != nil || string(r2.Value) != `"alpha"` || base.reads.Load() != readsAfterFirst {
		t.Fatalf("expected 0 DB reads on warm distributed cache: before=%d after=%d err=%v", readsAfterFirst, base.reads.Load(), err)
	}

	// Changing startup Config invalidates via ConfigDigest with zero DB polling!
	cfgData["Settings:site.name"] = "beta"
	r3, err := svc.Resolve(ctx, "site.name")
	if err != nil || string(r3.Value) != `"beta"` {
		t.Fatalf("config digest change ignored: %s %v", r3.Value, err)
	}

	// Update invalidates global epoch immediately.
	if _, err := svc.Update(ctx, allowSettingsAuthz{}, "site.name", json.RawMessage(`"tenant-override"`)); err != nil {
		t.Fatal(err)
	}
	r4, err := svc.Resolve(ctx, "site.name")
	if err != nil || string(r4.Value) != `"tenant-override"` {
		t.Fatalf("update did not invalidate distributed cache: %s %v", r4.Value, err)
	}
	// Delete invalidates global epoch and falls back to Config layer.
	if _, err := svc.Delete(ctx, allowSettingsAuthz{}, "site.name"); err != nil {
		t.Fatal(err)
	}
	r5, err := svc.Resolve(ctx, "site.name")
	if err != nil || string(r5.Value) != `"beta"` {
		t.Fatalf("delete did not invalidate distributed cache: %s %v", r5.Value, err)
	}
}
