package runtime_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/kernel/uid"
)

type rootUIDSvc struct {
	gen uid.Generator
}

func newRootUIDSvc(gen uid.Generator) *rootUIDSvc { return &rootUIDSvc{gen: gen} }

type rootUIDMod struct {
	got     uid.UUID
	replace uid.Generator
}

func (*rootUIDMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "uidmod", Version: "0.1.0"}
}

func (m *rootUIDMod) Configure(b module.RootBuilder) error {
	if m.replace != nil {
		if err := di.ReplaceUIDGenerator(b, m.replace, nil, "module override"); err != nil {
			return err
		}
	}
	return module.AddSingleton(b.Services(), newRootUIDSvc)
}

func (m *rootUIDMod) Start(ctx context.Context, rt module.Runtime) error {
	svc, err := module.Resolve[*rootUIDSvc](ctx, rt.Services())
	if err != nil {
		return err
	}
	m.got, err = svc.gen.NewUUID()
	return err
}

func TestRuntimeBuiltInUIDLegacyAndRoot(t *testing.T) {
	defaults := []config.Source{{Name: "defaults", Values: map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
	}}}

	fakeClk := clock.NewFake(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC))
	seed := uid.MustParse("12345678-1234-7234-8234-123456789abc")

	// Legacy Host.Start with default v7 backed by fakeClk
	var legacyGot uid.UUID
	legacyHost, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
	}, defaults)
	if err != nil {
		t.Fatalf("runtime.New: %v", err)
	}
	if err := legacyHost.Start(t.Context(), []module.Module{{
		Name:    "legacy-uid",
		Version: "0.1.0",
		Start: func(ctx context.Context, rt module.Runtime) error {
			g, err := di.ResolveUIDGenerator(ctx, rt.Services())
			if err != nil {
				return err
			}
			legacyGot, err = g.NewUUID()
			return err
		},
	}}); err != nil {
		t.Fatalf("legacy Start: %v", err)
	}
	if err := legacyHost.Stop(t.Context()); err != nil {
		t.Fatalf("legacy Stop: %v", err)
	}
	if legacyGot.Version() != 7 {
		t.Fatalf("expected v7 UUID, got %s", legacyGot)
	}
	gotMs := int64(legacyGot[0])<<40 | int64(legacyGot[1])<<32 | int64(legacyGot[2])<<24 | int64(legacyGot[3])<<16 | int64(legacyGot[4])<<8 | int64(legacyGot[5])
	if gotMs != fakeClk.Now().UnixMilli() {
		t.Fatalf("legacy v7 ms=%d, want %d", gotMs, fakeClk.Now().UnixMilli())
	}

	// StartRoot with custom Options.UID
	mod := &rootUIDMod{}
	rootHost, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
		UID:            uid.NewFake(seed),
	}, defaults)
	if err != nil {
		t.Fatalf("runtime.New root: %v", err)
	}
	if err := runtime.StartRoot(t.Context(), rootHost, mod); err != nil {
		t.Fatalf("StartRoot: %v", err)
	}
	if err := rootHost.Stop(t.Context()); err != nil {
		t.Fatalf("root Stop: %v", err)
	}
	if mod.got != seed {
		t.Fatalf("root got %s, want %s", mod.got, seed)
	}

	// StartRoot with RootBuilder Replace
	overrideSeed := uid.MustParse("87654321-4321-7321-8321-cba987654321")
	mod2 := &rootUIDMod{replace: uid.NewFake(overrideSeed)}
	rootHost2, err := runtime.New(runtime.Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		Clock:          fakeClk,
	}, defaults)
	if err != nil {
		t.Fatalf("runtime.New root2: %v", err)
	}
	if err := runtime.StartRoot(t.Context(), rootHost2, mod2); err != nil {
		t.Fatalf("StartRoot2: %v", err)
	}
	if err := rootHost2.Stop(t.Context()); err != nil {
		t.Fatalf("root2 Stop: %v", err)
	}
	if mod2.got != overrideSeed {
		t.Fatalf("root2 got %s, want %s", mod2.got, overrideSeed)
	}
}
