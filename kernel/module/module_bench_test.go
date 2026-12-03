package module_test

import (
	"fmt"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/module"
)

func BenchmarkModuleGraphBuild(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reg := module.NewRegistry()
		_ = reg.Register(module.Module{Name: "core", Version: "1.0.0"})
		for m := 0; m < 10; m++ {
			deps := []module.Dependency{{Name: "core", VersionConstraint: "=1.0.0"}}
			if m > 0 {
				deps = append(deps, module.Dependency{Name: fmt.Sprintf("mod_%d", m-1), VersionConstraint: "=1.0.0"})
			}
			_ = reg.Register(module.Module{
				Name:      fmt.Sprintf("mod_%d", m),
				Version:   "1.0.0",
				DependsOn: deps,
			})
		}
		if _, err := reg.Plan(); err != nil {
			b.Fatal(err)
		}
	}
}

func FuzzModuleRegistryRegisterAndPlan(f *testing.F) {
	f.Add("mod_a", "1.0.0", "mod_b", ">=1.0.0")
	f.Add("mod_a", "invalid-ver", "mod_a", "=1.0.0")
	f.Add("", "0.1.0", "", "")
	f.Fuzz(func(t *testing.T, name, ver, dep, constraint string) {
		reg := module.NewRegistry()
		_ = reg.Register(module.Module{
			Name:    name,
			Version: ver,
			DependsOn: []module.Dependency{
				{Name: dep, VersionConstraint: constraint},
			},
		})
		_, _ = reg.Plan()
	})
}
