package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

type cfgBuilderRootMod struct {
	gotTimeout string
	gotSecret  string
	gotMode    string
	optsVal    cfgSecretOpts
}

type cfgSecretOpts struct {
	Secret string
	Mode   string
}

func (c cfgSecretOpts) Clone() cfgSecretOpts { return c }

func (m *cfgBuilderRootMod) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "cfg_builder_root", Version: "0.12.0-dev"}
}

func (m *cfgBuilderRootMod) Configure(b module.RootBuilder) error {
	if err := b.SetDefault("uow.default_timeout", "3s"); err != nil {
		return err
	}
	if err := b.SetDefault("uow.cleanup_timeout", "2s"); err != nil {
		return err
	}
	if err := b.SetDefault("uow.hook_timeout", "1s"); err != nil {
		return err
	}
	if err := b.SetDefault("uow.max_requires_new_depth", "4"); err != nil {
		return err
	}
	if err := b.SetDefault("app.mode", "module-default"); err != nil {
		return err
	}
	return options.Add(b, options.Spec[cfgSecretOpts]{
		Defaults: func() cfgSecretOpts { return cfgSecretOpts{Mode: "spec-default"} },
		Bind: func(r config.Reader, dst *cfgSecretOpts) error {
			if v, ok := r.Lookup("api:secret"); ok {
				dst.Secret = v
			}
			if v, ok := r.Lookup("app.mode"); ok {
				dst.Mode = v
			}
			return nil
		},
		Validate: func(v cfgSecretOpts) error {
			if v.Secret == "" {
				return options.NewFieldError("secret", "required")
			}
			return nil
		},
		Clone: func(v cfgSecretOpts) cfgSecretOpts { return v.Clone() },
	})
}

func (m *cfgBuilderRootMod) Start(ctx context.Context, rt module.Runtime) error {
	m.gotTimeout, _ = rt.Config().Lookup("uow.default_timeout")
	m.gotSecret, _ = rt.Config().Lookup("api:secret")
	m.gotMode, _ = rt.Config().Lookup("app.mode")
	val, err := module.Resolve[options.Options[cfgSecretOpts]](ctx, rt.Services())
	if err != nil {
		return err
	}
	m.optsVal = val.Value()
	return nil
}

func TestConfigBuilderStartAndStartRoot(t *testing.T) {
	ctx := context.Background()
	store := config.NewMapStore(map[string]string{"api.secret": "secret-from-store"})

	cb := config.NewBuilder().Add(
		config.StaticProvider("file", map[string]string{"uow.default_timeout": "9s", "app.mode": "file"}),
		config.SecretProvider(map[string]string{"api:secret": "api.secret"}, store, config.SecretProviderOptions{}),
		config.StaticProvider("env", map[string]string{"app.mode": "env"}),
	)

	// StartRoot + kernel/options binding.
	h, err := New(Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		ConfigBuilder:  cb,
	}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Mutating caller builder after New must not affect host.
	cb.Clear()

	rootMod := &cfgBuilderRootMod{}
	if err := StartRoot(ctx, h, rootMod); err != nil {
		t.Fatalf("StartRoot: %v", err)
	}
	defer h.Stop(ctx)

	if rootMod.gotTimeout != "9s" || rootMod.gotMode != "env" || rootMod.gotSecret != "secret-from-store" {
		t.Fatalf("unexpected resolved config: timeout=%q mode=%q secret=%q", rootMod.gotTimeout, rootMod.gotMode, rootMod.gotSecret)
	}
	if rootMod.optsVal.Secret != "secret-from-store" || rootMod.optsVal.Mode != "env" {
		t.Fatalf("unexpected options value: %+v", rootMod.optsVal)
	}

	// Legacy Host.Start path with ConfigBuilder.
	var legacyTimeout string
	legacyHost, err := New(Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		ConfigBuilder: config.NewBuilder().Add(
			config.StaticProvider("defaults", map[string]string{
				"uow.default_timeout":        "6s",
				"uow.cleanup_timeout":        "2s",
				"uow.hook_timeout":           "1s",
				"uow.max_requires_new_depth": "3",
			}),
		),
	}, nil)
	if err != nil {
		t.Fatalf("legacy New: %v", err)
	}
	err = legacyHost.Start(ctx, []module.Module{{
		Name:    "m",
		Version: "1.0.0",
		Configure: func(b module.Builder) error {
			return b.SetDefault("uow.default_timeout", "2s")
		},
		Start: func(_ context.Context, rt module.Runtime) error {
			legacyTimeout, _ = rt.Config().Lookup("uow.default_timeout")
			return nil
		},
	}})
	if err != nil {
		t.Fatalf("legacy Start: %v", err)
	}
	defer legacyHost.Stop(ctx)
	if legacyTimeout != "6s" {
		t.Fatalf("expected builder override 6s over SetDefault 2s, got %q", legacyTimeout)
	}

	// Combining ConfigBuilder with legacy sources fails closed.
	_, err = New(Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		ConfigBuilder:  config.NewBuilder(),
	}, []config.Source{{Name: "defaults", Values: map[string]string{"a": "b"}}})
	if err == nil || !strings.Contains(err.Error(), "cannot combine") {
		t.Fatalf("expected mutual exclusion error, got %v", err)
	}

	// Canceled ctx stops builder loading before Start.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	ch, err := New(Options{
		DrainTimeout:   time.Second,
		CleanupTimeout: time.Second,
		ConfigBuilder:  config.NewBuilder().Add(config.StaticProvider("x", nil)),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.Start(canceled, []module.Module{{Name: "m", Version: "1.0.0"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
