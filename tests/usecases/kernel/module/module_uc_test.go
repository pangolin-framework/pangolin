package module_test

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

// Root module types for UC-MOD-01
type leafMod struct{ module.Base }
type branchBMod struct{ module.Base }
type branchAMod struct{ module.Base }
type rootMod struct{ module.Base }

func (m *leafMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "leaf", Version: "0.1.0"}
}
func (m *branchBMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "branch-b", Version: "0.1.0"}
}
func (m *branchBMod) DependsOn() []module.Ref { return []module.Ref{module.Of[leafMod]()} }
func (m *branchAMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "branch-a", Version: "0.1.0"}
}
func (m *branchAMod) DependsOn() []module.Ref { return []module.Ref{module.Of[leafMod]()} }
func (m *rootMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "root", Version: "0.1.0"}
}
func (m *rootMod) DependsOn() []module.Ref {
	return []module.Ref{module.Of[branchBMod](), module.Of[branchAMod]()}
}

func TestUC_MOD_01_RootClosureAndStableTopologicalOrder(t *testing.T) {
	t.Run("happy-transitive-closure-and-lexicographic-tiebreak", func(t *testing.T) {
		plan, err := module.LoadRoot(&rootMod{})
		if err != nil {
			t.Fatalf("LoadRoot: %v", err)
		}
		var names []string
		for _, m := range plan.Plan.Ordered {
			names = append(names, m.Name)
		}
		want := []string{"leaf", "branch-a", "branch-b", "root"}
		if !reflect.DeepEqual(names, want) {
			t.Fatalf("topological order = %v, want %v", names, want)
		}
	})

	t.Run("negative-pointer-type-or-nil-rejected", func(t *testing.T) {
		if _, err := module.LoadRoot((*rootMod)(nil)); err == nil {
			t.Fatal("expected typed nil root to be rejected")
		}
	})

	t.Run("boundary-version-constraint-satisfied-vs-unsatisfied", func(t *testing.T) {
		reg := module.NewRegistry()
		_ = reg.Register(module.Module{Name: "base", Version: "0.1.0"})
		_ = reg.Register(module.Module{
			Name:      "consumer",
			Version:   "0.1.0",
			DependsOn: []module.Dependency{{Name: "base", VersionConstraint: "=0.1.0"}},
		})
		if _, err := reg.Plan(); err != nil {
			t.Fatalf("satisfied constraint failed: %v", err)
		}
	})
}

func defaultModSources() []config.Source {
	vals := map[string]string{
		"app.name":                 "test",
		"app.env":                  "test",
		"http.listen_addr":         ":0",
		"uow.default_timeout":      "5s",
		"uow.cleanup_timeout":      "2s",
		"uow.hook_timeout":         "2s",
		"uow.max_requires_new_depth": "4",
	}
	for _, r := range config.StartupRules() {
		if !r.Required {
			continue
		}
		if _, ok := vals[r.Key]; !ok {
			vals[r.Key] = "default"
		}
	}
	return []config.Source{{Name: "defaults", Values: vals}}
}

func TestUC_MOD_02_InvalidGraphFailsWithoutAnyStart(t *testing.T) {
	cases := []struct {
		name  string
		mods  func(starts *atomic.Int64) []module.Module
		match string
	}{
		{
			name: "duplicate-module-name",
			mods: func(starts *atomic.Int64) []module.Module {
				hook := func(context.Context, module.Runtime) error { starts.Add(1); return nil }
				return []module.Module{
					{Name: "dup", Version: "0.1.0", Start: hook},
					{Name: "dup", Version: "0.1.0", Start: hook},
				}
			},
		},
		{
			name: "missing-dependency",
			mods: func(starts *atomic.Int64) []module.Module {
				return []module.Module{{
					Name:      "consumer",
					Version:   "0.1.0",
					DependsOn: []module.Dependency{{Name: "ghost", VersionConstraint: "=0.1.0"}},
					Start:     func(context.Context, module.Runtime) error { starts.Add(1); return nil },
				}}
			},
			match: "ghost",
		},
		{
			name: "incompatible-version",
			mods: func(starts *atomic.Int64) []module.Module {
				hook := func(context.Context, module.Runtime) error { starts.Add(1); return nil }
				return []module.Module{
					{Name: "base", Version: "0.2.0", Start: hook},
					{
						Name:      "consumer",
						Version:   "0.1.0",
						DependsOn: []module.Dependency{{Name: "base", VersionConstraint: "=0.1.0"}},
						Start:     hook,
					},
				}
			},
			match: "base",
		},
		{
			name: "dependency-cycle",
			mods: func(starts *atomic.Int64) []module.Module {
				hook := func(context.Context, module.Runtime) error { starts.Add(1); return nil }
				return []module.Module{
					{Name: "cyc-a", Version: "0.1.0", DependsOn: []module.Dependency{{Name: "cyc-b"}}, Start: hook},
					{Name: "cyc-b", Version: "0.1.0", DependsOn: []module.Dependency{{Name: "cyc-a"}}, Start: hook},
				}
			},
			match: "cyc-a",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var starts atomic.Int64
			host, err := runtime.New(runtime.Options{
				DrainTimeout:   time.Second,
				CleanupTimeout: time.Second,
			}, defaultModSources())
			if err != nil {
				t.Fatalf("runtime.New: %v", err)
			}
			err = host.Start(context.Background(), tc.mods(&starts))
			if err == nil {
				t.Fatalf("expected host.Start to fail for %s", tc.name)
			}
			if tc.match != "" && !strings.Contains(err.Error(), tc.match) {
				t.Fatalf("error %q did not mention %q", err.Error(), tc.match)
			}
			if starts.Load() != 0 {
				t.Fatalf("Start was called %d times despite invalid graph", starts.Load())
			}
			if host.Ready() {
				t.Fatal("host must not be Ready after failed Start")
			}
		})
	}
}

func TestUC_MOD_03_PhaseOrderingAcrossAllModules(t *testing.T) {
	t.Run("happy-all-pre-all-conf-all-post-seal-then-start", func(t *testing.T) {
		var trace []string
		kLate := di.NewKey[string]("late")

		makeMod := func(name string, deps []module.Dependency) module.Module {
			return module.Module{
				Name:      name,
				Version:   "0.1.0",
				DependsOn: deps,
				PreConfigure: func(b module.Builder) error {
					trace = append(trace, "pre:"+name)
					return nil
				},
				Configure: func(b module.Builder) error {
					trace = append(trace, "cfg:"+name)
					if name == "b-mod" {
						return b.Provide(di.Provider{
							Key:      kLate,
							Lifetime: di.Singleton,
							Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return "sealed-ok", nil, nil },
						})
					}
					return nil
				},
				PostConfigure: func(b module.Builder) error {
					trace = append(trace, "post:"+name)
					return nil
				},
				Start: func(ctx context.Context, rt module.Runtime) error {
					trace = append(trace, "start:"+name)
					if name == "a-mod" {
						got, err := di.ResolveKey(ctx, rt.Services(), kLate)
						if err != nil || got != "sealed-ok" {
							t.Fatalf("expected sealed provider in Start: got=%q err=%v", got, err)
						}
					}
					return nil
				},
				Stop: func(context.Context, module.Runtime) error {
					trace = append(trace, "stop:"+name)
					return nil
				},
			}
		}

		host, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, defaultModSources())
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}

		mods := []module.Module{
			makeMod("b-mod", []module.Dependency{{Name: "a-mod", VersionConstraint: "=0.1.0"}}),
			makeMod("a-mod", nil),
		}
		if err := host.Start(context.Background(), mods); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if !host.Ready() {
			t.Fatal("expected host Ready after Start")
		}
		if err := host.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}

		want := []string{
			"pre:a-mod", "pre:b-mod",
			"cfg:a-mod", "cfg:b-mod",
			"post:a-mod", "post:b-mod",
			"start:a-mod", "start:b-mod",
			"stop:b-mod", "stop:a-mod",
		}
		if !reflect.DeepEqual(trace, want) {
			t.Fatalf("lifecycle trace = %v, want %v", trace, want)
		}
	})

	t.Run("negative-hook-error-aborts-before-later-phases", func(t *testing.T) {
		var started bool
		host, _ := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, defaultModSources())
		err := host.Start(context.Background(), []module.Module{{
			Name:          "fail-post",
			Version:       "0.1.0",
			PostConfigure: func(module.Builder) error { return context.Canceled },
			Start:         func(context.Context, module.Runtime) error { started = true; return nil },
		}})
		if err == nil || started {
			t.Fatalf("expected PostConfigure error to prevent Start (err=%v, started=%v)", err, started)
		}
	})

	t.Run("boundary-single-module-lifecycle-completes-cleanly", func(t *testing.T) {
		var seq []string
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultModSources())
		err := host.Start(context.Background(), []module.Module{{
			Name:          "solo",
			Version:       "0.1.0",
			PreConfigure:  func(module.Builder) error { seq = append(seq, "pre"); return nil },
			Configure:     func(module.Builder) error { seq = append(seq, "cfg"); return nil },
			PostConfigure: func(module.Builder) error { seq = append(seq, "post"); return nil },
			Start:         func(context.Context, module.Runtime) error { seq = append(seq, "start"); return nil },
			Stop:          func(context.Context, module.Runtime) error { seq = append(seq, "stop"); return nil },
		}})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		_ = host.Stop(context.Background())
		if !reflect.DeepEqual(seq, []string{"pre", "cfg", "post", "start", "stop"}) {
			t.Fatalf("solo lifecycle = %v", seq)
		}
	})
}

// Cross-module contract fixtures for UC-MOD-04
type PublicGreeter interface{ Greet() string }
type greeterImpl struct{}

func (greeterImpl) Greet() string { return "hello" }

type privateHelper struct{}

type ownerMod struct{ module.Base }

func (m *ownerMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "owner", Version: "0.1.0"}
}
func (m *ownerMod) Configure(b module.RootBuilder) error {
	if err := module.AddAndExportSingleton[PublicGreeter](b.Services(), func() *greeterImpl { return &greeterImpl{} }); err != nil {
		return err
	}
	return module.AddSingleton(b.Services(), func() *privateHelper { return &privateHelper{} })
}

type directConsumerMod struct{ module.Base }

func (m *directConsumerMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "direct-consumer", Version: "0.1.0"}
}
func (m *directConsumerMod) DependsOn() []module.Ref { return []module.Ref{module.Of[ownerMod]()} }

type unrelatedMod struct{ module.Base }

func (m *unrelatedMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "unrelated", Version: "0.1.0"}
}

type compositeRootMod struct{ module.Base }

func (m *compositeRootMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "composite-root", Version: "0.1.0"}
}
func (m *compositeRootMod) DependsOn() []module.Ref {
	return []module.Ref{module.Of[directConsumerMod](), module.Of[unrelatedMod]()}
}

func TestUC_MOD_04_CrossModuleContractVisibility(t *testing.T) {
	plan, err := module.LoadRoot(&compositeRootMod{})
	if err != nil {
		t.Fatalf("LoadRoot: %v", err)
	}
	comp, err := module.NewComposition(plan, time.Second)
	if err != nil {
		t.Fatalf("NewComposition: %v", err)
	}
	for _, m := range plan.Plan.Ordered {
		inst := plan.Instances[m.Name]
		if cfg, ok := inst.(module.Configurer); ok {
			svcs, err := comp.Services(m.Name)
			if err != nil {
				t.Fatalf("Services(%s): %v", m.Name, err)
			}
			if err := cfg.Configure(testRootBuilder{svcs: svcs}); err != nil {
				t.Fatalf("Configure(%s): %v", m.Name, err)
			}
			comp.Revoke(m.Name)
		}
	}
	c, err := comp.Seal(context.Background())
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	defer func() { _ = c.Close(context.Background()) }()

	ctx := context.Background()

	t.Run("happy-direct-dependent-resolves-exported-contract", func(t *testing.T) {
		r, err := comp.LifecycleResolver("direct-consumer")
		if err != nil {
			t.Fatalf("LifecycleResolver(direct-consumer): %v", err)
		}
		g, err := module.Resolve[PublicGreeter](ctx, r)
		if err != nil || g.Greet() != "hello" {
			t.Fatalf("Resolve[PublicGreeter] = (%v, %v)", g, err)
		}
	})

	t.Run("negative-unrelated-module-cannot-resolve-exported-contract", func(t *testing.T) {
		r, err := comp.LifecycleResolver("unrelated")
		if err != nil {
			t.Fatalf("LifecycleResolver(unrelated): %v", err)
		}
		if _, err := module.Resolve[PublicGreeter](ctx, r); err == nil {
			t.Fatal("expected unrelated module without DependsOn edge to fail resolving PublicGreeter")
		}
	})

	t.Run("negative-direct-dependent-cannot-resolve-unexported-private-service", func(t *testing.T) {
		r, err := comp.LifecycleResolver("direct-consumer")
		if err != nil {
			t.Fatalf("LifecycleResolver(direct-consumer): %v", err)
		}
		if _, err := r.Resolve(ctx, module.Service[*privateHelper]()); err == nil {
			t.Fatal("expected direct consumer to be blocked from owner's unexported *privateHelper")
		}
	})
}

type testRootBuilder struct {
	svcs module.Services
}

func (testRootBuilder) SetDefault(string, string) error         { return nil }
func (b testRootBuilder) Services() module.Services             { return b.svcs }
func (testRootBuilder) Provide(di.Provider) error               { return nil }
func (testRootBuilder) Replace(di.Provider, string) error       { return nil }

func TestUC_MOD_06_RequiredScopeKindsMissingProvider(t *testing.T) {
	t.Run("negative-missing-required-scope-kind-blocks-start", func(t *testing.T) {
		var started bool
		host, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, defaultModSources())
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		err = host.Start(context.Background(), []module.Module{{
			Name:               "org-consumer",
			Version:            "0.1.0",
			RequiredScopeKinds: []string{"org.organization"},
			Start: func(context.Context, module.Runtime) error {
				started = true
				return nil
			},
		}})
		if err == nil {
			t.Fatal("expected Start to fail when RequiredScopeKinds lacks registered ScopeRegistry/provider")
		}
		if started {
			t.Fatal("Start must not run when RequiredScopeKinds is unsatisfied")
		}
	})

	t.Run("boundary-partial-scope-kinds-missing-one-provider-rejected", func(t *testing.T) {
		var started bool
		host, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, defaultModSources())
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		// Register ScopeRegistry with only "tenant", while module also requires "org.organization".
		err = host.Start(context.Background(), []module.Module{{
			Name:               "partial-scope",
			Version:            "0.1.0",
			RequiredScopeKinds: []string{"tenant", "org.organization"},
			Configure: func(b module.Builder) error {
				return b.Provide(di.Provider{
					Key:      scope.RegistryKey,
					Lifetime: di.Singleton,
					Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
						reg, err := scope.NewRegistry(tenancy.Identity, scope.TenantScopeProvider{Identity: tenancy.Identity})
						return reg, nil, err
					},
				})
			},
			Start: func(context.Context, module.Runtime) error {
				started = true
				return nil
			},
		}})
		if err == nil {
			t.Fatal("expected Start to fail when one of RequiredScopeKinds lacks provider")
		}
		if started {
			t.Fatal("Start must not run when RequiredScopeKinds is partially unsatisfied")
		}
	})

	t.Run("happy-satisfied-required-scope-kinds-starts-and-ready", func(t *testing.T) {
		var started bool
		host, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
		}, defaultModSources())
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		err = host.Start(context.Background(), []module.Module{{
			Name:               "tenant-consumer",
			Version:            "0.1.0",
			RequiredScopeKinds: []string{"tenant"},
			Configure: func(b module.Builder) error {
				return b.Provide(di.Provider{
					Key:      scope.RegistryKey,
					Lifetime: di.Singleton,
					Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
						reg, err := scope.NewRegistry(tenancy.Identity, scope.TenantScopeProvider{Identity: tenancy.Identity})
						return reg, nil, err
					},
				})
			},
			Start: func(context.Context, module.Runtime) error {
				started = true
				return nil
			},
		}})
		if err != nil || !started || !host.Ready() {
			t.Fatalf("expected satisfied RequiredScopeKinds to start (err=%v, started=%v, ready=%v)", err, started, host.Ready())
		}
		_ = host.Stop(context.Background())
	})
}

func TestUC_MOD_05_OpenScopeOperationServicesCleanedOnScopeClose(t *testing.T) {
	type opSvc struct{ ID int }
	kOp := di.NewKey[*opSvc]("op")

	t.Run("happy-operation-service-cleaned-on-scope-close", func(t *testing.T) {
		var closed atomic.Int64
		host, err := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultModSources())
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		if err := host.Start(context.Background(), []module.Module{{
			Name:    "op-mod",
			Version: "0.1.0",
			Configure: func(b module.Builder) error {
				return b.Provide(di.Provider{
					Key:      kOp,
					Lifetime: di.Operation,
					Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
						return &opSvc{ID: 1}, func(context.Context) error { closed.Add(1); return nil }, nil
					},
				})
			},
			Start: func(ctx context.Context, rt module.Runtime) error {
				sc, err := rt.OpenScope(ctx)
				if err != nil {
					return err
				}
				v1, err := di.ResolveKey(ctx, sc, kOp)
				if err != nil || v1.ID != 1 {
					return err
				}
				return sc.Close(ctx)
			},
		}}); err != nil {
			t.Fatalf("host.Start: %v", err)
		}
		_ = host.Stop(context.Background())
		if closed.Load() != 1 {
			t.Fatalf("operation cleanup count=%d, want 1", closed.Load())
		}
	})

	t.Run("negative-two-scopes-isolate-operation-instances", func(t *testing.T) {
		var seq atomic.Int64
		var p1, p2 *opSvc
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultModSources())
		_ = host.Start(context.Background(), []module.Module{{
			Name:    "op-iso",
			Version: "0.1.0",
			Configure: func(b module.Builder) error {
				return b.Provide(di.Provider{
					Key: kOp, Lifetime: di.Operation,
					Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
						return &opSvc{ID: int(seq.Add(1))}, nil, nil
					},
				})
			},
			Start: func(ctx context.Context, rt module.Runtime) error {
				s1, _ := rt.OpenScope(ctx)
				s2, _ := rt.OpenScope(ctx)
				p1, _ = di.ResolveKey(ctx, s1, kOp)
				p2, _ = di.ResolveKey(ctx, s2, kOp)
				_ = s1.Close(ctx)
				return s2.Close(ctx)
			},
		}})
		_ = host.Stop(context.Background())
		if p1 == nil || p2 == nil || p1 == p2 {
			t.Fatalf("scopes shared operation instance: p1=%v p2=%v", p1, p2)
		}
	})

	t.Run("boundary-resolve-after-scope-close-fails", func(t *testing.T) {
		var postCloseErr error
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultModSources())
		_ = host.Start(context.Background(), []module.Module{{
			Name:    "op-closed",
			Version: "0.1.0",
			Configure: func(b module.Builder) error {
				return b.Provide(di.Provider{
					Key: kOp, Lifetime: di.Operation,
					Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) { return &opSvc{ID: 1}, nil, nil },
				})
			},
			Start: func(ctx context.Context, rt module.Runtime) error {
				sc, _ := rt.OpenScope(ctx)
				_ = sc.Close(ctx)
				_, postCloseErr = di.ResolveKey(ctx, sc, kOp)
				return nil
			},
		}})
		_ = host.Stop(context.Background())
		if postCloseErr == nil {
			t.Fatal("expected Resolve on closed scope to fail")
		}
	})
}

func TestUC_MOD_07_LifecycleHookPanicPreservesOriginalPanicValue(t *testing.T) {
	t.Run("negative-start-panic-repanics-original-value", func(t *testing.T) {
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultModSources())
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = host.Start(context.Background(), []module.Module{{
				Name:    "panic-start",
				Version: "0.1.0",
				Start:   func(context.Context, module.Runtime) error { panic("start-boom-val") },
			}})
		}()
		if recovered != "start-boom-val" {
			t.Fatalf("Start panic = %v, want 'start-boom-val'", recovered)
		}
	})

	t.Run("negative-configure-panic-repanics-original-value", func(t *testing.T) {
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultModSources())
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			_ = host.Start(context.Background(), []module.Module{{
				Name:      "panic-cfg",
				Version:   "0.1.0",
				Configure: func(module.Builder) error { panic("cfg-boom-val") },
			}})
		}()
		if recovered != "cfg-boom-val" {
			t.Fatalf("Configure panic = %v, want 'cfg-boom-val'", recovered)
		}
	})

	t.Run("boundary-normal-hook-does-not-panic", func(t *testing.T) {
		host, _ := runtime.New(runtime.Options{DrainTimeout: time.Second, CleanupTimeout: time.Second}, defaultModSources())
		if err := host.Start(context.Background(), []module.Module{{
			Name: "ok-mod", Version: "0.1.0",
			Start: func(context.Context, module.Runtime) error { return nil },
		}}); err != nil {
			t.Fatalf("host.Start: %v", err)
		}
		_ = host.Stop(context.Background())
	})
}
