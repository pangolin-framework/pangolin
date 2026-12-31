package runtime

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/di"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Participant stops admission before draining; cancellation must stop active work.
// Drain must respect its deadline, including during the final cleanup wait.
type Participant interface {
	Quiesce(context.Context) error
	Drain(context.Context) error
	Cancel()
}

type host struct {
	mu            sync.Mutex
	ready         atomic.Bool
	options       Options
	sources       []config.Source
	configBuilder *config.Builder
	participants  []Participant
	started       []module.Module
	rootStarted   []rootStarted
	container     di.Container
	reader        config.Reader
	attempted     bool
	stopped       bool
}

// New creates a one-shot host. A failed/stopped host is replaced, never restarted.
func New(options Options, sources []config.Source, participants ...Participant) (Host, error) {
	if options.DrainTimeout <= 0 || options.CleanupTimeout <= 0 {
		return nil, fmt.Errorf("runtime timeouts must be positive")
	}
	if options.ConfigBuilder != nil && len(sources) > 0 {
		return nil, fmt.Errorf("cannot combine runtime ConfigBuilder with legacy sources")
	}
	h := &host{
		options:       options,
		configBuilder: options.ConfigBuilder.Clone(),
		participants:  append([]Participant(nil), participants...),
	}
	h.options.StartupChecks = append([]func(context.Context, module.Runtime) error(nil), options.StartupChecks...)
	for _, check := range h.options.StartupChecks {
		if check == nil {
			return nil, fmt.Errorf("nil startup check")
		}
	}
	seen := make(map[Participant]bool, len(participants))
	for _, p := range participants {
		if isNilInterface(p) {
			return nil, fmt.Errorf("nil drain participant")
		}
		if reflect.ValueOf(p).Comparable() {
			if seen[p] || p != p {
				return nil, fmt.Errorf("duplicate or invalid drain participant")
			}
			seen[p] = true
		}
	}
	for _, s := range sources {
		v := map[string]string{}
		for k, value := range s.Values {
			v[k] = value
		}
		h.sources = append(h.sources, config.Source{Name: s.Name, Values: v})
	}
	return h, nil
}

type builder struct {
	di.Builder
	defaults map[string]string
}

func (b *builder) SetDefault(k, v string) error {
	if k == "" {
		return fmt.Errorf("empty default key")
	}
	if _, ok := b.defaults[k]; ok {
		return fmt.Errorf("duplicate default %s", k)
	}
	b.defaults[k] = v
	return nil
}

type view struct {
	services di.Resolver
	reader   config.Reader
}

func (v view) Services() di.Resolver { return v.services }
func isNilInterface(value any) bool {
	if value == nil {
		return true
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func contextIsNil(ctx context.Context) bool {
	return isNilInterface(ctx)
}

func (v view) Config() config.Reader { return v.reader }
func (v view) OpenScope(ctx context.Context) (di.Scope, error) {
	if contextIsNil(ctx) {
		return nil, fmt.Errorf("runtime OpenScope requires a context")
	}
	if container, ok := v.services.(di.Container); ok {
		return container.OpenScope(ctx)
	}
	return module.OpenScope(ctx, v.services)
}
func (h *host) Ready() bool { return h.ready.Load() }
func (h *host) Start(ctx context.Context, modules []module.Module) (err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if contextIsNil(ctx) || h.attempted || h.stopped {
		return fmt.Errorf("runtime cannot start")
	}
	h.attempted = true
	defer func() {
		if p := recover(); p != nil {
			h.stopped = true
			_ = h.shutdown(ctx)
			panic(p)
		}
		if err != nil {
			h.stopped = true
			err = errors.Join(err, h.shutdown(ctx))
		}
	}()
	r := module.NewRegistry()
	for _, m := range modules {
		if err = r.Register(m); err != nil {
			return err
		}
	}
	plan, err := r.Plan()
	if err != nil {
		return err
	}
	providers, _ := di.NewRegistry(h.options.CleanupTimeout)
	if err = di.ProvideClock(providers, h.options.Clock); err != nil {
		return err
	}
	if err = di.ProvideUIDGenerator(providers, h.options.UID, nil); err != nil {
		return err
	}
	resolvedCacheOpts := cache.DefaultOptions()
	if err = di.ProvideCacheOptions(providers, &resolvedCacheOpts); err != nil {
		return err
	}
	if err = di.ProvideCache(providers, h.options.Cache, &resolvedCacheOpts); err != nil {
		return err
	}
	b := &builder{Builder: providers, defaults: map[string]string{}}
	for _, phase := range []struct {
		name string
		hook func(module.Module) func(module.Builder) error
	}{
		{"preconfigure", func(m module.Module) func(module.Builder) error { return m.PreConfigure }},
		{"configure", func(m module.Module) func(module.Builder) error { return m.Configure }},
		{"postconfigure", func(m module.Module) func(module.Builder) error { return m.PostConfigure }},
	} {
		for _, m := range plan.Ordered {
			if err = ctx.Err(); err != nil {
				return err
			}
			if hook := phase.hook(m); hook != nil {
				if err = hook(b); err != nil {
					return fmt.Errorf("%s %s: %w", phase.name, m.Name, err)
				}
			}
		}
	}
	if h.reader, err = h.loadConfig(ctx, b.defaults); err != nil {
		return err
	}
	if resolvedCacheOpts, err = resolveCacheOptions(h.options.CacheOptions, h.reader); err != nil {
		return err
	}
	h.container, err = providers.Seal(ctx)
	if err != nil {
		return err
	}
	if err = checkCacheBackend(ctx, h.container, resolvedCacheOpts); err != nil {
		return err
	}
	if err = h.runStartupChecks(ctx); err != nil {
		return err
	}
	if err = h.checkScopeKinds(ctx, plan.Ordered); err != nil {
		return err
	}
	for _, m := range plan.Ordered {
		if err = ctx.Err(); err != nil {
			return err
		}
		if m.Start != nil {
			if err = h.startModule(ctx, view{h.container, h.reader}, m.Start); err != nil {
				return fmt.Errorf("start %s: %w", m.Name, err)
			}
		}
		h.started = append(h.started, m)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	h.ready.Store(true)
	return nil
}
func (h *host) cleanup(ctx context.Context) error {
	h.ready.Store(false)
	base := context.Background()
	if !contextIsNil(ctx) {
		base = context.WithoutCancel(ctx)
	}
	cleanup, cancel := context.WithTimeout(base, h.options.CleanupTimeout)
	defer cancel()
	var err error
	var panicked bool
	var firstPanic any
	runStop := func(stop func(context.Context, module.Runtime) error, rt module.Runtime) {
		defer func() {
			if r := recover(); r != nil {
				if !panicked {
					panicked = true
					firstPanic = r
				}
			}
		}()
		err = errors.Join(err, stop(cleanup, rt))
	}
	for i := len(h.started) - 1; i >= 0; i-- {
		m := h.started[i]
		if m.Stop != nil {
			runStop(m.Stop, view{h.container, h.reader})
		}
	}
	h.started = nil
	for i := len(h.rootStarted) - 1; i >= 0; i-- {
		e := h.rootStarted[i]
		if e.stop != nil {
			runStop(e.stop, view{e.services, e.reader})
		}
	}
	h.rootStarted = nil
	if h.container != nil {
		closeCtx, closeCancel := context.WithTimeout(base, h.options.CleanupTimeout)
		err = errors.Join(err, h.container.Close(closeCtx))
		closeCancel()
		h.container = nil
	}
	if panicked {
		panic(firstPanic)
	}
	return err
}

// mergeDefaults merges module defaults into the defaults layer; a caller
// defaults source keeps its override precedence within the layer.
func (h *host) mergeDefaults(sources []config.Source, defaults map[string]string) []config.Source {
	found := false
	for i, s := range sources {
		if s.Name != "defaults" {
			continue
		}
		v := map[string]string{}
		for k, x := range defaults {
			v[k] = x
		}
		for k, x := range s.Values {
			v[k] = x
		}
		sources[i].Values = v
		found = true
	}
	if !found {
		sources = append(sources, config.Source{Name: "defaults", Values: defaults})
	}
	return sources
}

func (h *host) loadConfig(ctx context.Context, defaults map[string]string) (config.Reader, error) {
	if h.configBuilder != nil {
		b := h.configBuilder.Clone()
		if len(defaults) > 0 {
			if err := b.Insert(0, config.StaticProvider("module.defaults", defaults)); err != nil {
				return nil, err
			}
		}
		return b.Build(ctx, config.StartupRules()...)
	}
	return h.readerWithDefaults(defaults)
}

func (h *host) readerWithDefaults(defaults map[string]string) (config.Reader, error) {
	return config.NewLoader(config.StartupRules()).Load(h.mergeDefaults(append([]config.Source(nil), h.sources...), defaults))
}

func (h *host) runStartupChecks(ctx context.Context) error {
	// Check all declared capabilities before any module can accept work.
	for _, check := range h.options.StartupChecks {
		if err := check(ctx, view{h.container, h.reader}); err != nil {
			return fmt.Errorf("startup compatibility: %w", err)
		}
	}
	return nil
}

func (h *host) checkScopeKinds(ctx context.Context, ordered []module.Module) error {
	for _, m := range ordered {
		if len(m.RequiredScopeKinds) == 0 {
			continue
		}
		value, resolveErr := h.container.Resolve(ctx, scope.RegistryKey)
		if resolveErr != nil {
			return fmt.Errorf("module %s scope registry: %w", m.Name, resolveErr)
		}
		registry, ok := value.(*scope.Registry)
		if !ok || registry == nil {
			return fmt.Errorf("invalid scope registry")
		}
		if err := registry.Require(m.RequiredScopeKinds...); err != nil {
			return fmt.Errorf("module %s: %w", m.Name, err)
		}
	}
	return nil
}
func (h *host) Stop(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if contextIsNil(ctx) {
		return fmt.Errorf("runtime context required")
	}
	if h.stopped {
		return nil
	}
	h.stopped = true
	return h.shutdown(ctx)
}
func (h *host) shutdown(ctx context.Context) error {
	h.ready.Store(false)
	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.options.DrainTimeout)
	defer cancel()
	var err error
	for _, p := range h.participants {
		err = errors.Join(err, p.Quiesce(drain))
	}
	for _, p := range h.participants {
		err = errors.Join(err, p.Drain(drain))
	}
	if err != nil || drain.Err() != nil {
		err = errors.Join(err, drain.Err())
		for _, p := range h.participants {
			p.Cancel()
		}
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), h.options.CleanupTimeout)
		for _, p := range h.participants {
			err = errors.Join(err, p.Drain(cleanup))
		}
		done()
	}
	return errors.Join(err, h.cleanup(ctx))
}
