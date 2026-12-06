package module

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/di"
)

type hardenContract interface{ ID() string }

type hardenImplA struct{}

func (*hardenImplA) ID() string { return "A" }

type hardenImplB struct{}

func (*hardenImplB) ID() string { return "B" }

type hardenImplC struct{}

func (*hardenImplC) ID() string { return "C" }

type hardenDirectVal struct{}

func (hardenDirectVal) ID() string { return "direct" }

type hardenPrivateIface interface{ Label() string }

type hardenForeignOp struct{}

func (*hardenForeignOp) Label() string { return "foreign-op" }

type hardenLocalSingle struct{}

func (*hardenLocalSingle) Label() string { return "local-single" }

type hardenLocalOp struct{}

func (*hardenLocalOp) Label() string { return "local-op" }

type hardenConsumer struct{ label string }

type hardenGenericMod[T any] struct{}

type hardenGenericSvc[T any] struct{ v T }

func TestFinishCallPreservesCleanupOnError(t *testing.T) {
	c, err := NewComposition(planOf(Module{Name: "app"}), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("partial init failed")
	cleanupErr := errors.New("partial cleanup failed")
	var cleanupCalls atomic.Int32
	s, err := c.Services("app")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(func() (*hardenImplA, func(context.Context) error, error) {
		return nil, func(ctx context.Context) error {
			cleanupCalls.Add(1)
			if ctx == nil || ctx.Err() != nil {
				t.Errorf("cleanup context invalid: %v", ctx)
			}
			return cleanupErr
		}, cause
	}); err != nil {
		t.Fatal(err)
	}
	container, err := c.Seal(context.Background())
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	defer container.Close(context.Background())

	_, err = container.Resolve(context.Background(), Service[*hardenImplA]())
	if !errors.Is(err, cause) || !errors.Is(err, cleanupErr) {
		t.Fatalf("expected joined cause and cleanupErr, got %v", err)
	}
	if got := cleanupCalls.Load(); got != 1 {
		t.Fatalf("cleanup calls = %d, want 1", got)
	}
}

func TestReplaceContractAtomicityDirectProviderAndStrandedBinding(t *testing.T) {
	t.Run("collision check fails before mutating existing implementations", func(t *testing.T) {
		plan := planOf(
			Module{Name: "owner"},
			Module{Name: "other"},
			Module{Name: "replacer", DependsOn: []Dependency{{Name: "owner", VersionConstraint: "=0.1.0"}}},
		)
		c, err := NewComposition(plan, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		register(t, c, "owner", func(s Services) {
			if err := s.Export(Contract[hardenContract]()); err != nil {
				t.Fatal(err)
			}
			if err := s.Add(func() *hardenImplA { return &hardenImplA{} }, Singleton()); err != nil {
				t.Fatal(err)
			}
		})
		register(t, c, "other", func(s Services) {
			// Unrelated registration of *hardenImplB not participating in hardenContract.
			if err := s.Add(func() *hardenImplB { return &hardenImplB{} }, Singleton()); err != nil {
				t.Fatal(err)
			}
		})
		sRep, err := c.Services("replacer")
		if err != nil {
			t.Fatal(err)
		}
		if err := sRep.ReplaceContract(Contract[hardenContract](), func() *hardenImplB { return &hardenImplB{} }, "collides with other", Singleton()); err == nil {
			t.Fatal("expected duplicate service collision error")
		}
		// Because collision was checked BEFORE mutation, owner's *hardenImplA MUST remain active and Seal must succeed!
		container, err := c.Seal(context.Background())
		if err != nil {
			t.Fatalf("Seal failed after rejected ReplaceContract (mutation leaked): %v", err)
		}
		defer container.Close(context.Background())
		got, err := container.Resolve(context.Background(), Contract[hardenContract]())
		if err != nil {
			t.Fatalf("Resolve after rejected ReplaceContract: %v", err)
		}
		if got.(hardenContract).ID() != "A" {
			t.Fatalf("expected original implementation A, got %q", got.(hardenContract).ID())
		}
	})

	t.Run("replacing low-level direct provider deletes direct entry so Seal succeeds", func(t *testing.T) {
		plan := planOf(
			Module{Name: "owner"},
			Module{Name: "replacer", DependsOn: []Dependency{{Name: "owner", VersionConstraint: "=0.1.0"}}},
		)
		c, err := NewComposition(plan, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Provide("owner", di.Provider{
			Key:      Contract[hardenContract](),
			Lifetime: di.Singleton,
			Factory:  func(context.Context, di.Resolver) (any, di.Cleanup, error) { return hardenDirectVal{}, nil, nil },
		}); err != nil {
			t.Fatal(err)
		}
		register(t, c, "owner", func(s Services) {
			if err := s.Export(Contract[hardenContract]()); err != nil {
				t.Fatal(err)
			}
		})
		register(t, c, "replacer", func(s Services) {
			if err := s.ReplaceContract(Contract[hardenContract](), func() *hardenImplC { return &hardenImplC{} }, "replace low-level provider", Singleton()); err != nil {
				t.Fatalf("ReplaceContract over direct provider: %v", err)
			}
		})
		container, err := c.Seal(context.Background())
		if err != nil {
			t.Fatalf("Seal after replacing direct provider: %v", err)
		}
		defer container.Close(context.Background())
		got, err := container.Resolve(context.Background(), Contract[hardenContract]())
		if err != nil {
			t.Fatalf("Resolve replaced direct provider: %v", err)
		}
		if got.(hardenContract).ID() != "C" {
			t.Fatalf("expected C, got %q", got.(hardenContract).ID())
		}
	})

	t.Run("collapsing multiple bound candidates clears stranded public and pre-export bindings", func(t *testing.T) {
		for _, bindBeforeExport := range []bool{false, true} {
			name := "export-then-bind"
			if bindBeforeExport {
				name = "bind-then-export"
			}
			t.Run(name, func(t *testing.T) {
				plan := planOf(
					Module{Name: "owner"},
					Module{Name: "replacer", DependsOn: []Dependency{{Name: "owner", VersionConstraint: "=0.1.0"}}},
				)
				c, err := NewComposition(plan, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				register(t, c, "owner", func(s Services) {
					if err := s.Add(func() *hardenImplA { return &hardenImplA{} }, Singleton()); err != nil {
						t.Fatal(err)
					}
					if err := s.Add(func() *hardenImplB { return &hardenImplB{} }, Singleton()); err != nil {
						t.Fatal(err)
					}
					if bindBeforeExport {
						if err := s.Bind(Contract[hardenContract](), (*hardenImplA)(nil)); err != nil {
							t.Fatal(err)
						}
						if err := s.Export(Contract[hardenContract]()); err != nil {
							t.Fatal(err)
						}
					} else {
						if err := s.Export(Contract[hardenContract]()); err != nil {
							t.Fatal(err)
						}
						if err := s.Bind(Contract[hardenContract](), (*hardenImplA)(nil)); err != nil {
							t.Fatal(err)
						}
					}
				})
				register(t, c, "replacer", func(s Services) {
					if err := s.ReplaceContract(Contract[hardenContract](), func() *hardenImplC { return &hardenImplC{} }, "collapse to single impl", Singleton()); err != nil {
						t.Fatalf("ReplaceContract: %v", err)
					}
				})
				container, err := c.Seal(context.Background())
				if err != nil {
					t.Fatalf("Seal failed with stranded binding: %v", err)
				}
				defer container.Close(context.Background())
				got, err := container.Resolve(context.Background(), Contract[hardenContract]())
				if err != nil {
					t.Fatal(err)
				}
				if got.(hardenContract).ID() != "C" {
					t.Fatalf("expected C, got %q", got.(hardenContract).ID())
				}
			})
		}
	})
}

func TestCheckLaunderingReplacesPrivateAliasInsteadOfAppending(t *testing.T) {
	t.Run("foreign unexported operation provider does not cause false laundering on local private singleton alias", func(t *testing.T) {
		plan := planOf(Module{Name: "foreign"}, Module{Name: "local"})
		c, err := NewComposition(plan, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		// Foreign module registers an unexported Operation-lifetime low-level provider under hardenPrivateIface.
		if err := c.Provide("foreign", di.Provider{
			Key:      Contract[hardenPrivateIface](),
			Lifetime: di.Operation,
			Factory: func(context.Context, di.Resolver) (any, di.Cleanup, error) {
				return &hardenForeignOp{}, nil, nil
			},
		}); err != nil {
			t.Fatal(err)
		}
		// Local module has its own Singleton implementation and Singleton consumer of hardenPrivateIface.
		register(t, c, "local", func(s Services) {
			if err := s.Add(func() *hardenLocalSingle { return &hardenLocalSingle{} }, Singleton()); err != nil {
				t.Fatal(err)
			}
			if err := s.Add(func(p hardenPrivateIface) *hardenConsumer {
				return &hardenConsumer{label: p.Label()}
			}, Singleton()); err != nil {
				t.Fatal(err)
			}
		})
		container, err := c.Seal(context.Background())
		if err != nil {
			t.Fatalf("unexpected false laundering rejection: %v", err)
		}
		defer container.Close(context.Background())
		got, err := container.Resolve(context.Background(), Service[*hardenConsumer]())
		if err != nil {
			t.Fatal(err)
		}
		if got.(*hardenConsumer).label != "local-single" {
			t.Fatalf("expected local-single, got %q", got.(*hardenConsumer).label)
		}
	})

	t.Run("local private operation implementation is still rejected when captured by singleton", func(t *testing.T) {
		plan := planOf(Module{Name: "local"})
		c, err := NewComposition(plan, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		register(t, c, "local", func(s Services) {
			if err := s.Add(func() *hardenLocalOp { return &hardenLocalOp{} }, Operation()); err != nil {
				t.Fatal(err)
			}
			if err := s.Add(func(p hardenPrivateIface) *hardenConsumer {
				return &hardenConsumer{label: p.Label()}
			}, Singleton()); err != nil {
				t.Fatal(err)
			}
		})
		if _, err := c.Seal(context.Background()); err == nil {
			t.Fatal("expected laundering error when local singleton captures local private operation")
		}
	})
}

func TestDerivedModuleNameAndCanonicalTokenNameNoSlicingCorruption(t *testing.T) {
	tInt := reflect.TypeFor[hardenGenericMod[int]]()
	tStr := reflect.TypeFor[hardenGenericMod[string]]()
	nameInt := derivedModuleName(tInt, "")
	nameStr := derivedModuleName(tStr, "")
	if nameInt != tInt.PkgPath()+"."+tInt.Name() {
		t.Fatalf("derivedModuleName(int) = %q, want %q", nameInt, tInt.PkgPath()+"."+tInt.Name())
	}
	if nameStr != tStr.PkgPath()+"."+tStr.Name() {
		t.Fatalf("derivedModuleName(string) = %q, want %q", nameStr, tStr.PkgPath()+"."+tStr.Name())
	}
	if nameInt == nameStr {
		t.Fatalf("generic module instantiations collided: %q", nameInt)
	}

	sInt := reflect.TypeFor[hardenGenericSvc[int]]()
	sStr := reflect.TypeFor[hardenGenericSvc[string]]()
	tokInt := canonicalTokenName(sInt)
	tokStr := canonicalTokenName(sStr)
	if tokInt != sInt.PkgPath()+"."+sInt.Name() {
		t.Fatalf("canonicalTokenName(int) = %q, want %q", tokInt, sInt.PkgPath()+"."+sInt.Name())
	}
	if tokStr != sStr.PkgPath()+"."+sStr.Name() {
		t.Fatalf("canonicalTokenName(string) = %q, want %q", tokStr, sStr.PkgPath()+"."+sStr.Name())
	}
	if tokInt == tokStr {
		t.Fatalf("generic token instantiations collided: %q", tokInt)
	}
	if canonicalTokenName(nil) != "<nil>" {
		t.Fatalf("canonicalTokenName(nil) = %q", canonicalTokenName(nil))
	}
	if got := canonicalTokenName(reflect.TypeFor[*hardenGenericSvc[int]]()); got != "*"+tokInt {
		t.Fatalf("pointer canonicalTokenName = %q, want %q", got, "*"+tokInt)
	}
}

func TestModuleCompositionConcurrency(t *testing.T) {
	plan := planOf(
		Module{Name: "owner"},
		Module{Name: "replacer", DependsOn: []Dependency{{Name: "owner", VersionConstraint: "=0.1.0"}}},
	)
	c, err := NewComposition(plan, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	register(t, c, "owner", func(s Services) {
		if err := s.Export(Contract[hardenContract]()); err != nil {
			t.Fatal(err)
		}
		if err := s.Add(func() *hardenImplA { return &hardenImplA{} }, Singleton()); err != nil {
			t.Fatal(err)
		}
	})
	register(t, c, "replacer", func(s Services) {
		if err := s.ReplaceContract(Contract[hardenContract](), func() *hardenImplC { return &hardenImplC{} }, "concurrent test", Singleton()); err != nil {
			t.Fatal(err)
		}
	})
	container, err := c.Seal(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer container.Close(context.Background())
	res, err := c.LifecycleResolver("replacer")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				got, err := res.Resolve(context.Background(), Contract[hardenContract]())
				if err != nil || got.(hardenContract).ID() != "C" {
					t.Errorf("concurrent Resolve = %v, %v", got, err)
				}
				if log := c.ReplacementLog(); len(log) != 1 {
					t.Errorf("concurrent ReplacementLog len = %d", len(log))
				}
			}
		}()
	}
	wg.Wait()
}
