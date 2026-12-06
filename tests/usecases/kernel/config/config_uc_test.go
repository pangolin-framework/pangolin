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

func TestUC_CFG_04_DotNetEnvFlatteningDuplicateCollisionAndInvalidStyle(t *testing.T) {
	t.Run("happy-dotnet-double-underscore-flattens-to-colon-keys", func(t *testing.T) {
		src, err := config.EnvSource([]string{
			"PANGOLIN__Database__Driver=postgres",
			"PANGOLIN__HTTP__ListenAddr=:8080",
		}, config.EnvOptions{
			Prefix: "PANGOLIN__",
			Style:  config.EnvStyleDotNet,
		})
		if err != nil {
			t.Fatalf("EnvSource: %v", err)
		}
		if src.Values["Database:Driver"] != "postgres" || src.Values["HTTP:ListenAddr"] != ":8080" {
			t.Fatalf("unexpected flattened values: %+v", src.Values)
		}
	})

	t.Run("negative-case-different-duplicate-env-key-returns-ErrDuplicateEnvKey", func(t *testing.T) {
		_, err := config.EnvSource([]string{
			"PANGOLIN__Auth__Secret=secret-one",
			"PANGOLIN__AUTH__SECRET=secret-two",
		}, config.EnvOptions{
			Prefix: "PANGOLIN__",
			Style:  config.EnvStyleDotNet,
		})
		if !errors.Is(err, config.ErrDuplicateEnvKey) {
			t.Fatalf("duplicate env key err = %v, want ErrDuplicateEnvKey", err)
		}
	})

	t.Run("boundary-invalid-env-style-returns-ErrInvalidEnvStyle", func(t *testing.T) {
		_, err := config.EnvSource([]string{"PANGOLIN__A__B=1"}, config.EnvOptions{
			Prefix: "PANGOLIN__",
			Style:  config.EnvNamingStyle("bogus-style"),
		})
		if !errors.Is(err, config.ErrInvalidEnvStyle) {
			t.Fatalf("invalid env style err = %v, want ErrInvalidEnvStyle", err)
		}
	})
}

func TestUC_CFG_05_URLHttpsRejectsHTTPFileAndEmptyHost(t *testing.T) {
	validateHTTPS := config.URL("https")

	t.Run("happy-valid-https-url-passes", func(t *testing.T) {
		if err := validateHTTPS("https://api.example.com:8443/v1"); err != nil {
			t.Fatalf("valid https URL failed: %v", err)
		}
	})

	t.Run("negative-http-file-and-empty-host-rejected", func(t *testing.T) {
		for _, bad := range []string{
			"http://api.example.com/v1",
			"file:///etc/passwd",
			"https:///no-host",
			"",
		} {
			if err := validateHTTPS(bad); err == nil {
				t.Fatalf("URL(%q) unexpectedly passed", bad)
			}
		}
	})

	t.Run("boundary-url-error-never-embeds-userinfo-password", func(t *testing.T) {
		err := validateHTTPS("http://admin:supersecretpw@evil.local/hook")
		if err == nil || strings.Contains(err.Error(), "supersecretpw") {
			t.Fatalf("URL error leaked credential: %v", err)
		}
	})
}

func TestUC_CFG_06_ValidationFailureNeverExposesSecretValue(t *testing.T) {
	loader := config.NewLoader([]config.Rule{
		{Key: "database.dsn", Required: true, Validate: config.URL("postgres")},
	})

	t.Run("negative-invalid-dsn-secret-absent-from-error", func(t *testing.T) {
		_, err := loader.Load([]config.Source{{
			Name:   "environment",
			Values: map[string]string{"database.dsn": "mysql://root:top-secret-pw-99@db.local/app"},
		}})
		if err == nil {
			t.Fatal("expected validation failure")
		}
		if strings.Contains(err.Error(), "top-secret-pw-99") || strings.Contains(err.Error(), "mysql://") {
			t.Fatalf("config error leaked secret value: %v", err)
		}
		if !strings.Contains(err.Error(), "database.dsn") {
			t.Fatalf("expected error to mention key database.dsn: %v", err)
		}
	})

	t.Run("negative-duplicate-env-secret-absent-from-error", func(t *testing.T) {
		_, err := config.EnvSource([]string{
			"APP__Token=raw-secret-alpha",
			"APP__TOKEN=raw-secret-beta",
		}, config.EnvOptions{Prefix: "APP__", Style: config.EnvStyleDotNet})
		if err == nil || strings.Contains(err.Error(), "raw-secret-alpha") || strings.Contains(err.Error(), "raw-secret-beta") {
			t.Fatalf("EnvSource duplicate error leaked secret: %v", err)
		}
	})

	t.Run("happy-valid-postgres-dsn-loads-successfully", func(t *testing.T) {
		r, err := loader.Load([]config.Source{{
			Name:   "environment",
			Values: map[string]string{"database.dsn": "postgres://app:pw@db.local:5432/pangolin"},
		}})
		if err != nil {
			t.Fatalf("valid load failed: %v", err)
		}
		if got, ok := r.Lookup("database.dsn"); !ok || !strings.HasPrefix(got, "postgres://") {
			t.Fatalf("Lookup = (%q, %v)", got, ok)
		}
	})
}

func TestUC_CFG_07_SealedReaderImmutableAgainstExternalMutation(t *testing.T) {
	t.Run("happy-mutating-source-map-and-slice-after-load-does-not-affect-reader", func(t *testing.T) {
		values := map[string]string{"app.name": "pangolin", "app.env": "prod"}
		rules := []config.Rule{
			{Key: "app.name", Required: true},
			{Key: "app.env", Required: true},
		}
		sources := []config.Source{{Name: "defaults", Values: values}}
		loader := config.NewLoader(rules)

		r, err := loader.Load(sources)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}

		// Mutate the original map, slice, and rules slice after sealing.
		values["app.name"] = "tampered"
		delete(values, "app.env")
		sources[0] = config.Source{Name: "defaults", Values: map[string]string{"app.name": "replaced"}}
		rules[0].Key = "corrupted.key"

		if got, ok := r.Lookup("app.name"); !ok || got != "pangolin" {
			t.Fatalf("Lookup(app.name) = (%q, %v), want pangolin", got, ok)
		}
		if got, ok := r.Lookup("app.env"); !ok || got != "prod" {
			t.Fatalf("Lookup(app.env) = (%q, %v), want prod", got, ok)
		}
	})

	t.Run("negative-mutating-known-keys-and-env-slice-leaves-reader-intact", func(t *testing.T) {
		rules := []config.Rule{{Key: "http.addr", Required: true}}
		keys1 := config.KnownKeysFromRules(rules)
		keys1[0] = "evil.key"
		keys2 := config.KnownKeysFromRules(rules)
		if len(keys2) != 1 || keys2[0] != "http.addr" {
			t.Fatalf("KnownKeysFromRules mutated: %v", keys2)
		}

		environ := []string{"APP__HTTP__ADDR=:9090"}
		src, err := config.EnvSource(environ, config.EnvOptions{Prefix: "APP__", Style: config.EnvStyleDotNet})
		if err != nil {
			t.Fatalf("EnvSource: %v", err)
		}
		environ[0] = "APP__HTTP__ADDR=:6666"
		r, err := config.NewLoader(nil).Load([]config.Source{src})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		src.Values["HTTP:ADDR"] = ":7777"
		if got, ok := r.Lookup("HTTP:ADDR"); !ok || got != ":9090" {
			t.Fatalf("Lookup(HTTP:ADDR) = (%q, %v), want :9090", got, ok)
		}
	})

	t.Run("boundary-parsejson-buffer-mutation-after-parse-does-not-affect-reader", func(t *testing.T) {
		raw := []byte(`{"app":{"name":"immutable"}}`)
		r, err := config.ParseJSON(raw)
		if err != nil {
			t.Fatalf("ParseJSON: %v", err)
		}
		for i := range raw {
			raw[i] = 'X'
		}
		if got, ok := r.Lookup("app:name"); !ok || got != "immutable" {
			t.Fatalf("Lookup(app:name) after raw mutation = (%q, %v)", got, ok)
		}
	})
}
