// Package runtime defines the host port. Bootstrap/DI/drain implementations follow in M1.
package runtime

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/uid"
)

type Options struct {
	DrainTimeout   time.Duration
	CleanupTimeout time.Duration
	// StartupChecks run after providers are sealed and before any Start. Persistence
	// assemblies register schema compatibility and complete Scope inventory here.
	StartupChecks []func(context.Context, module.Runtime) error
	// Clock injects the framework's shared Singleton clock.Clock and
	// clock.TimerClock into the DI container (defaults to clock.System()).
	Clock clock.Clock
	// UID injects the optional shared Singleton uid.Generator into the DI
	// container (defaults to uid.NewV7 backed by the resolved Clock).
	UID uid.Generator
	// Cache injects the optional shared Singleton kernel/cache.Store into the
	// DI container (defaults to bounded kernel/cache.Memory backed by Clock).
	Cache cache.Store
	// CacheOptions overrides host cache defaults before config.Reader overlays cache.*.
	CacheOptions *cache.Options
	// ConfigBuilder supplies an optional reorderable last-in-wins configuration
	// builder. It is mutually exclusive with legacy sources passed to New; module
	// SetDefault entries are always inserted at index 0 below caller providers,
	// and StartupRules are enforced before DI seal and Start.
	ConfigBuilder *config.Builder
}

type Host interface {
	Start(context.Context, []module.Module) error
	Ready() bool
	Stop(context.Context) error
}
