package config_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

func TestUC_CFG_01_LayerPrecedenceAndFallback(t *testing.T) {
	rules := []config.Rule{{Key: "app.mode", Required: true}}
	loader := config.NewLoader(rules)

	defaults := config.Source{Name: "defaults", Values: map[string]string{"app.mode": "default-val"}}
	file := config.Source{Name: "file", Values: map[string]string{"app.mode": "file-val"}}
	env := config.Source{Name: "environment", Values: map[string]string{"app.mode": "env-val"}}
	cli := config.Source{Name: "cli", Values: map[string]string{"app.mode": "cli-val"}}

	t.Run("happy-four-layers-highest-wins-and-fallback-stepwise", func(t *testing.T) {
		// All 4 layers -> cli wins.
		r4, err := loader.Load([]config.Source{defaults, file, env, cli})
		if err != nil {
			t.Fatalf("Load(4 layers): %v", err)
		}
		if got, ok := r4.Lookup("app.mode"); !ok || got != "cli-val" {
			t.Fatalf("4 layers Lookup = (%q, %v), want (cli-val, true)", got, ok)
		}

		// Remove CLI -> environment wins.
		r3, err := loader.Load([]config.Source{defaults, file, env})
		if err != nil {
			t.Fatalf("Load(3 layers): %v", err)
		}
		if got, ok := r3.Lookup("app.mode"); !ok || got != "env-val" {
			t.Fatalf("3 layers Lookup = (%q, %v), want (env-val, true)", got, ok)
		}

		// Remove env -> file wins.
		r2, err := loader.Load([]config.Source{defaults, file})
		if err != nil {
			t.Fatalf("Load(2 layers): %v", err)
		}
		if got, ok := r2.Lookup("app.mode"); !ok || got != "file-val" {
			t.Fatalf("2 layers Lookup = (%q, %v), want (file-val, true)", got, ok)
		}

		// Only defaults -> defaults wins.
		r1, err := loader.Load([]config.Source{defaults})
		if err != nil {
			t.Fatalf("Load(1 layer): %v", err)
		}
		if got, ok := r1.Lookup("app.mode"); !ok || got != "default-val" {
			t.Fatalf("1 layer Lookup = (%q, %v), want (default-val, true)", got, ok)
		}
	})

	t.Run("negative-unknown-layer-or-input-mutation-after-load", func(t *testing.T) {
		// Mutating caller source map after Load must not alter Reader.
		srcMap := map[string]string{"app.mode": "initial"}
		r, err := loader.Load([]config.Source{{Name: "defaults", Values: srcMap}})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		srcMap["app.mode"] = "mutated-after-load"
		if got, _ := r.Lookup("app.mode"); got != "initial" {
			t.Fatalf("Reader mutated after Load: got %q, want initial", got)
		}

		// Unknown layer name fails closed.
		if _, err := loader.Load([]config.Source{{Name: "bogus", Values: map[string]string{"app.mode": "x"}}}); err == nil {
			t.Fatal("expected error for unknown config layer name")
		}
	})

	t.Run("boundary-reverse-source-order-still-respects-layer-precedence", func(t *testing.T) {
		// Even if passed cli before defaults in slice, precedence is defaults < file < env < cli.
		r, err := loader.Load([]config.Source{cli, defaults, env, file})
		if err != nil {
			t.Fatalf("Load(reversed): %v", err)
		}
		if got, _ := r.Lookup("app.mode"); got != "cli-val" {
			t.Fatalf("reversed slice Lookup = %q, want cli-val", got)
		}
	})
}

func TestUC_CFG_02_RequiredKeyMissingOrEmpty(t *testing.T) {
	const secretVal = "super-secret-token-xyz-999"
	rules := []config.Rule{
		{Key: "db.dsn", Required: true},
		{
			Key:      "api.secret",
			Required: true,
			Validate: func(v string) error {
				if len(v) < 32 {
					return errors.New("too short")
				}
				return nil
			},
		},
	}
	loader := config.NewLoader(rules)

	t.Run("happy-all-required-valid", func(t *testing.T) {
		longSecret := secretVal + "-padding-to-32-chars"
		r, err := loader.Load([]config.Source{{
			Name: "environment",
			Values: map[string]string{
				"db.dsn":     "sqlite://mem",
				"api.secret": longSecret,
			},
		}})
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		if got, ok := r.Lookup("db.dsn"); !ok || got != "sqlite://mem" {
			t.Fatalf("Lookup(db.dsn) = (%q, %v)", got, ok)
		}
	})

	t.Run("negative-missing-key-names-key-and-hides-secret", func(t *testing.T) {
		_, err := loader.Load([]config.Source{{
			Name: "environment",
			Values: map[string]string{
				"api.secret": secretVal + "-padding-to-32-chars",
			},
		}})
		if err == nil {
			t.Fatal("expected error when db.dsn is missing")
		}
		if !strings.Contains(err.Error(), "db.dsn") {
			t.Fatalf("error %q should name missing key db.dsn", err.Error())
		}
		if strings.Contains(err.Error(), secretVal) {
			t.Fatalf("error leaked secret value: %q", err.Error())
		}
	})

	t.Run("boundary-empty-required-value-rejected", func(t *testing.T) {
		validSecret := secretVal + "-padding-to-32-chars"
		_, err := loader.Load([]config.Source{{
			Name: "environment",
			Values: map[string]string{
				"db.dsn":     "",
				"api.secret": validSecret,
			},
		}})
		if err == nil {
			t.Fatal("expected error for empty required value")
		}
		if !strings.Contains(err.Error(), "db.dsn") {
			t.Fatalf("error %q should name key db.dsn", err.Error())
		}
		if strings.Contains(err.Error(), validSecret) {
			t.Fatalf("validation error leaked secret value: %q", err.Error())
		}

		// When secret itself fails validation, error names api.secret and never leaks secretVal.
		_, secErr := loader.Load([]config.Source{{
			Name: "environment",
			Values: map[string]string{
				"db.dsn":     "sqlite://mem",
				"api.secret": secretVal,
			},
		}})
		if secErr == nil {
			t.Fatal("expected error for short api.secret")
		}
		if !strings.Contains(secErr.Error(), "api.secret") {
			t.Fatalf("error %q should name key api.secret", secErr.Error())
		}
		if strings.Contains(secErr.Error(), secretVal) {
			t.Fatalf("validation error leaked secret value: %q", secErr.Error())
		}
	})
}

func TestUC_CFG_03_JSONDuplicateKeyAndInvalidJSON(t *testing.T) {
	t.Run("happy-valid-nested-json-flatmap", func(t *testing.T) {
		r, err := config.ParseJSON([]byte(`{
			"Database": {"Driver": "postgres", "Port": 5432},
			"Endpoints": ["http://a", "http://b"]
		}`))
		if err != nil {
			t.Fatalf("ParseJSON: %v", err)
		}
		if v, ok := r.Lookup("database:driver"); !ok || v != "postgres" {
			t.Fatalf("Lookup(database:driver) = (%q, %v)", v, ok)
		}
		if v, ok := r.Lookup("Endpoints:1"); !ok || v != "http://b" {
			t.Fatalf("Lookup(Endpoints:1) = (%q, %v)", v, ok)
		}
	})

	t.Run("negative-duplicate-key-and-invalid-json", func(t *testing.T) {
		_, dupErr := config.ParseJSON([]byte(`{"a": "1", "A": "2"}`))
		if !errors.Is(dupErr, config.ErrDuplicateKey) {
			t.Fatalf("duplicate key err = %v, want ErrDuplicateKey", dupErr)
		}

		_, exactDupErr := config.ParseJSON([]byte(`{"a": 1, "a": 2}`))
		if !errors.Is(exactDupErr, config.ErrDuplicateKey) {
			t.Fatalf("exact duplicate key err = %v, want ErrDuplicateKey", exactDupErr)
		}

		_, badErr := config.ParseJSON([]byte(`{"a": `))
		if !errors.Is(badErr, config.ErrJSON) {
			t.Fatalf("invalid json err = %v, want ErrJSON", badErr)
		}
	})

	t.Run("boundary-trailing-tokens-and-empty-input", func(t *testing.T) {
		_, trailingErr := config.ParseJSON([]byte(`{"a":1}{"b":2}`))
		if !errors.Is(trailingErr, config.ErrJSON) {
			t.Fatalf("trailing JSON err = %v, want ErrJSON", trailingErr)
		}
		_, emptyErr := config.ParseJSON([]byte(``))
		if !errors.Is(emptyErr, config.ErrJSON) {
			t.Fatalf("empty JSON err = %v, want ErrJSON", emptyErr)
		}
	})
}
