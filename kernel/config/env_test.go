package config_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

func TestEnvSourceDotNetStyleAndCollision(t *testing.T) {
	env := []string{
		"PANGOLIN__Database__ConnectionString=postgres://secret@localhost/db",
		"PANGOLIN__Uow__DefaultTimeout=5s",
		"UNRELATED_KEY=ignored",
	}
	src, err := config.EnvSource(env, config.EnvOptions{
		Prefix: "PANGOLIN__",
		Style:  config.EnvStyleDotNet,
	})
	if err != nil {
		t.Fatalf("EnvSource dotnet: %v", err)
	}
	if src.Name != "environment" {
		t.Fatalf("expected source name environment, got %q", src.Name)
	}
	if src.Values["Database:ConnectionString"] != "postgres://secret@localhost/db" {
		t.Fatalf("unexpected ConnectionString: %+v", src.Values)
	}
	if src.Values["Uow:DefaultTimeout"] != "5s" {
		t.Fatalf("unexpected DefaultTimeout: %+v", src.Values)
	}
	if _, ok := src.Values["UNRELATED_KEY"]; ok {
		t.Fatalf("unrelated key should have been filtered out")
	}

	// Case-insensitive collision must fail closed and never leak values.
	colliding := []string{
		"PANGOLIN__Auth__Secret=top-secret-1",
		"PANGOLIN__AUTH__SECRET=top-secret-2",
	}
	_, err = config.EnvSource(colliding, config.EnvOptions{
		Prefix: "PANGOLIN__",
		Style:  config.EnvStyleDotNet,
	})
	if !errors.Is(err, config.ErrDuplicateEnvKey) {
		t.Fatalf("expected ErrDuplicateEnvKey, got %v", err)
	}
	if strings.Contains(err.Error(), "top-secret") {
		t.Fatalf("error must not leak configuration value: %v", err)
	}
}

func TestEnvSourceDoubleUnderscoreUpperAndLoaderIntegration(t *testing.T) {
	env := []string{
		"PANGOLIN__UOW__DEFAULT_TIMEOUT=10s",
		"PANGOLIN__UOW__CLEANUP_TIMEOUT=3s",
		"PANGOLIN__UOW__HOOK_TIMEOUT=2s",
		"PANGOLIN__UOW__MAX_REQUIRES_NEW_DEPTH=4",
	}
	src, err := config.EnvSource(env, config.EnvOptions{
		Prefix: "PANGOLIN__",
		Style:  config.EnvStyleDoubleUnderscoreUpper,
	})
	if err != nil {
		t.Fatalf("EnvSource double_underscore_upper: %v", err)
	}
	reader, err := config.NewLoader(config.StartupRules()).Load([]config.Source{src})
	if err != nil {
		t.Fatalf("Loader.Load: %v", err)
	}
	if v, ok := reader.Lookup("uow.default_timeout"); !ok || v != "10s" {
		t.Fatalf("expected uow.default_timeout=10s, got %q (%v)", v, ok)
	}
	if v, ok := reader.Lookup("uow.max_requires_new_depth"); !ok || v != "4" {
		t.Fatalf("expected uow.max_requires_new_depth=4, got %q (%v)", v, ok)
	}
}

func TestEnvSourceUpperSnakeWithKnownKeys(t *testing.T) {
	env := []string{
		"PANGOLIN_UOW_DEFAULT_TIMEOUT=15s",
		"PANGOLIN_UOW_CLEANUP_TIMEOUT=5s",
		"PANGOLIN_UOW_HOOK_TIMEOUT=2s",
		"PANGOLIN_UOW_MAX_REQUIRES_NEW_DEPTH=3",
	}
	src, err := config.EnvSource(env, config.EnvOptions{
		Prefix:    "PANGOLIN_",
		Style:     config.EnvStyleUpperSnake,
		KnownKeys: config.KnownKeysFromRules(config.StartupRules()),
	})
	if err != nil {
		t.Fatalf("EnvSource upper_snake: %v", err)
	}
	reader, err := config.NewLoader(config.StartupRules()).Load([]config.Source{src})
	if err != nil {
		t.Fatalf("Loader.Load: %v", err)
	}
	if v, ok := reader.Lookup("uow.default_timeout"); !ok || v != "15s" {
		t.Fatalf("expected uow.default_timeout=15s, got %q (%v)", v, ok)
	}
}

func TestEnvSourceRejectsInvalidStyle(t *testing.T) {
	_, err := config.EnvSource([]string{"A=1"}, config.EnvOptions{Style: "unknown"})
	if !errors.Is(err, config.ErrInvalidEnvStyle) {
		t.Fatalf("expected ErrInvalidEnvStyle, got %v", err)
	}
}

func TestEnvSourceFromOSAndEdgeCases(t *testing.T) {
	t.Setenv("PANGOLIN_TEST_OS__APP__NAME", "demo")
	src, err := config.EnvSourceFromOS(config.EnvOptions{
		Prefix: "PANGOLIN_TEST_OS__",
		Style:  config.EnvStyleDoubleUnderscoreUpper,
	})
	if err != nil {
		t.Fatalf("EnvSourceFromOS: %v", err)
	}
	if src.Values["app.name"] != "demo" {
		t.Fatalf("unexpected OS env value: %+v", src.Values)
	}

	// Empty prefix, malformed entries, blank key, case-insensitive dotnet prefix,
	// KnownKeys matching in all three styles, and custom separator.
	src, err = config.EnvSource(
		[]string{"NOEQUALS", "=novalue", "pAng__Db__Host=pg", "pAng__=empty", "OTHER=skip"},
		config.EnvOptions{
			Prefix:    "PANG__",
			Style:     config.EnvStyleDotNet,
			KnownKeys: []string{"db.host"},
		},
	)
	if err != nil {
		t.Fatalf("EnvSource dotnet known keys: %v", err)
	}
	if src.Values["db.host"] != "pg" {
		t.Fatalf("expected canonical db.host=pg, got %+v", src.Values)
	}

	// Double-underscore with KnownKeys & mixed case.
	src, err = config.EnvSource(
		[]string{"APP__Db__Host=mysql", "APP__   =blank"},
		config.EnvOptions{
			Prefix:    "APP__",
			Style:     config.EnvStyleDoubleUnderscoreUpper,
			KnownKeys: []string{"db:host"},
		},
	)
	if err != nil || src.Values["db:host"] != "mysql" {
		t.Fatalf("double underscore known key: src=%+v err=%v", src.Values, err)
	}

	// UpperSnake without KnownKeys and with custom separator.
	src, err = config.EnvSource(
		[]string{"DB_HOST=localhost"},
		config.EnvOptions{
			Style:     config.EnvStyleUpperSnake,
			Separator: "/",
		},
	)
	if err != nil || src.Values["db/host"] != "localhost" {
		t.Fatalf("upper_snake custom sep: src=%+v err=%v", src.Values, err)
	}

	// KnownKeys collision under upper_snake fails closed.
	_, err = config.EnvSource(nil, config.EnvOptions{
		Style:     config.EnvStyleUpperSnake,
		Separator: "-",
		KnownKeys: []string{"a.b", "a-b"},
	})
	if !errors.Is(err, config.ErrDuplicateEnvKey) {
		t.Fatalf("expected ErrDuplicateEnvKey for colliding KnownKeys, got %v", err)
	}
}
