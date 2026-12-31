package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

type builderAppRoot struct {
	gotMode   string
	gotSecret string
	gotUOW    string
}

func (r *builderAppRoot) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "builder_app_root", Version: "0.12.0-dev"}
}

func (r *builderAppRoot) Configure(b module.RootBuilder) error {
	return b.SetDefault("app.mode", "module-default")
}

func (r *builderAppRoot) Start(_ context.Context, rt module.Runtime) error {
	r.gotMode, _ = rt.Config().Lookup("app.mode")
	r.gotSecret, _ = rt.Config().Lookup("api:secret")
	r.gotUOW, _ = rt.Config().Lookup("uow.default_timeout")
	return nil
}

func TestAppWithConfigBuilder(t *testing.T) {
	store := config.NewMapStore(map[string]string{"api.secret": "app-secret"})
	cb := config.NewBuilder().Add(
		config.StaticProvider("file", map[string]string{"app.mode": "file"}),
		config.SecretProvider(map[string]string{"api:secret": "api.secret"}, store, config.SecretProviderOptions{}),
		config.StaticProvider("override", map[string]string{"app.mode": "override", "uow.default_timeout": "12s"}),
	)

	root := &builderAppRoot{}
	ctx, cancel := context.WithCancel(context.Background())
	err := app.Run(ctx, root,
		app.WithConfigBuilder(cb),
		app.OnReady(cancel),
	)
	if err != nil {
		t.Fatalf("app.Run: %v", err)
	}
	if root.gotMode != "override" || root.gotSecret != "app-secret" || root.gotUOW != "12s" {
		t.Fatalf("unexpected resolved config: mode=%q secret=%q uow=%q", root.gotMode, root.gotSecret, root.gotUOW)
	}

	// Nil builder rejected.
	if err := app.Run(context.Background(), &builderAppRoot{}, app.WithConfigBuilder(nil)); err == nil {
		t.Fatal("expected error for nil ConfigBuilder")
	}
	// Duplicate builder rejected.
	if err := app.Run(context.Background(), &builderAppRoot{}, app.WithConfigBuilder(config.NewBuilder()), app.WithConfigBuilder(config.NewBuilder())); err == nil {
		t.Fatal("expected error for duplicate WithConfigBuilder")
	}
	// Mixing Sources and WithConfigBuilder rejected.
	err = app.Run(context.Background(), &builderAppRoot{},
		app.Sources(config.Source{Name: "environment", Values: map[string]string{"k": "v"}}),
		app.WithConfigBuilder(config.NewBuilder()),
	)
	if err == nil || !strings.Contains(err.Error(), "cannot combine") {
		t.Fatalf("expected mutual exclusion error, got %v", err)
	}
}
