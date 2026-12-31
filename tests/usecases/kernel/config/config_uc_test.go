package config_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/config/oskeyring"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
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

func TestUC_CFG_08_BuilderOrderedOverrideAndReordering(t *testing.T) {
	ctx := context.Background()

	t.Run("happy-last-in-wins-and-insert-remove-reorder", func(t *testing.T) {
		b := config.NewBuilder().
			Add(config.StaticProvider("base", map[string]string{"app.name": "base", "app.env": "dev"})).
			Add(config.StaticProvider("override", map[string]string{"app.env": "staging"}))
		if err := b.Insert(len(b.Sources()), config.StaticProvider("top", map[string]string{"app.env": "prod"})); err != nil {
			t.Fatalf("Insert: %v", err)
		}
		r, err := b.Build(ctx)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if got, _ := r.Lookup("app.env"); got != "prod" {
			t.Fatalf("app.env = %q, want prod", got)
		}
		if err := b.Remove(len(b.Sources()) - 1); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		r2, err := b.Build(ctx)
		if err != nil {
			t.Fatalf("Build after remove: %v", err)
		}
		if got, _ := r2.Lookup("app.env"); got != "staging" {
			t.Fatalf("app.env after remove = %q, want staging", got)
		}
	})

	t.Run("negative-nil-context-nil-provider-and-out-of-range-index", func(t *testing.T) {
		b := config.NewBuilder()
		if _, err := b.Build(nil); !errors.Is(err, config.ErrInvalidSource) {
			t.Fatalf("nil ctx Build = %v", err)
		}
		if err := b.Insert(0, nil); !errors.Is(err, config.ErrInvalidSource) {
			t.Fatalf("nil provider Insert = %v", err)
		}
		if err := b.Remove(0); !errors.Is(err, config.ErrInvalidSource) {
			t.Fatalf("out-of-range Remove = %v", err)
		}
	})

	t.Run("boundary-five-layer-loader-keeps-secrets-between-file-and-env", func(t *testing.T) {
		loader := config.NewLoader(nil)
		r, err := loader.Load([]config.Source{
			{Name: "defaults", Values: map[string]string{"k": "d"}},
			{Name: "file", Values: map[string]string{"k": "f"}},
			{Name: "secrets", Values: map[string]string{"k": "s"}},
		})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got, _ := r.Lookup("k"); got != "s" {
			t.Fatalf("expected secrets to override file, got %q", got)
		}
		r2, err := loader.Load([]config.Source{
			{Name: "file", Values: map[string]string{"k": "f"}},
			{Name: "secrets", Values: map[string]string{"k": "s"}},
			{Name: "environment", Values: map[string]string{"k": "e"}},
		})
		if err != nil {
			t.Fatalf("Load with env: %v", err)
		}
		if got, _ := r2.Lookup("k"); got != "e" {
			t.Fatalf("expected env to override secrets, got %q", got)
		}
	})
}

type ucFailingSecretStore struct{ err error }

func (f ucFailingSecretStore) Get(context.Context, string) (string, error) { return "", f.err }

func TestUC_CFG_09_MultiSourceSecretsRoutingChainAndFailClosed(t *testing.T) {
	ctx := context.Background()

	t.Run("happy-router-and-chain-resolve-multi-source-secrets", func(t *testing.T) {
		primary := config.NewMapStore(map[string]string{"db.pass": "pw-primary"})
		fallback := config.NewMapStore(map[string]string{"mail.key": "key-fallback"})
		chain, err := config.NewChainStore(primary, fallback)
		if err != nil {
			t.Fatalf("NewChainStore: %v", err)
		}
		router, err := config.NewRouterStore(map[string]config.SecretStore{"chain": chain, "local": primary}, nil)
		if err != nil {
			t.Fatalf("NewRouterStore: %v", err)
		}
		src, err := config.SecretSource(ctx, map[string]string{
			"db:pass":  "local://db.pass",
			"mail:key": "chain://mail.key",
		}, router, config.SecretProviderOptions{})
		if err != nil {
			t.Fatalf("SecretSource: %v", err)
		}
		if src.Values["db:pass"] != "pw-primary" || src.Values["mail:key"] != "key-fallback" {
			t.Fatalf("unexpected resolved values: %+v", src.Values)
		}
	})

	t.Run("negative-backend-error-never-falls-through-and-unknown-scheme-fails", func(t *testing.T) {
		chain, _ := config.NewChainStore(ucFailingSecretStore{err: errors.New("boom")}, config.NewMapStore(map[string]string{"k": "dev-pw"}))
		if _, err := chain.Get(ctx, "k"); err == nil || strings.Contains(err.Error(), "dev-pw") {
			t.Fatalf("ChainStore must fail closed without leaking fallback: %v", err)
		}
		router, _ := config.NewRouterStore(map[string]config.SecretStore{"mem": config.NewMapStore(nil)}, nil)
		if _, err := router.Get(ctx, "vault://k"); !errors.Is(err, config.ErrSecretUnknownScheme) {
			t.Fatalf("expected ErrSecretUnknownScheme, got %v", err)
		}
	})

	t.Run("boundary-invalid-secret-map-rejects-non-string-and-empty-ref", func(t *testing.T) {
		if _, err := config.ParseSecretMapJSON([]byte(`{"db":{"pass":123}}`), config.SecretMapOptions{}); !errors.Is(err, config.ErrSecretInvalidMap) {
			t.Fatalf("non-string leaf = %v", err)
		}
		if _, err := config.ParseSecretMapJSON([]byte(`{"db":{"pass":""}}`), config.SecretMapOptions{}); !errors.Is(err, config.ErrSecretInvalidMap) {
			t.Fatalf("empty ref = %v", err)
		}
	})
}

func TestUC_CFG_10_DirAndUserSecretsStoreBoundaries(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	t.Run("happy-dir-and-user-secrets-crud-and-list", func(t *testing.T) {
		secDir := filepath.Join(tmp, "k8s-secrets")
		if err := os.MkdirAll(secDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secDir, "db_pass"), []byte("k8s-pw\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ds, err := config.NewDirStore(secDir, config.DirStoreOptions{})
		if err != nil {
			t.Fatalf("NewDirStore: %v", err)
		}
		if v, err := ds.Get(ctx, "db_pass"); err != nil || v != "k8s-pw" {
			t.Fatalf("DirStore.Get = %q err=%v", v, err)
		}

		us, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "uc-app", BaseDir: filepath.Join(tmp, "us")})
		if err != nil {
			t.Fatalf("NewUserSecretsStore: %v", err)
		}
		if err := us.Set(ctx, "api.token", "tok-123"); err != nil {
			t.Fatalf("UserSecretsStore.Set: %v", err)
		}
		if v, err := us.Get(ctx, "api.token"); err != nil || v != "tok-123" {
			t.Fatalf("UserSecretsStore.Get = %q err=%v", v, err)
		}
		if err := us.Clear(ctx); err != nil {
			t.Fatalf("UserSecretsStore.Clear: %v", err)
		}
	})

	t.Run("negative-dir-store-blocks-traversal-and-user-secrets-refuses-corrupt-json", func(t *testing.T) {
		secDir := filepath.Join(tmp, "sec-neg")
		_ = os.MkdirAll(secDir, 0o700)
		ds, _ := config.NewDirStore(secDir, config.DirStoreOptions{})
		if _, err := ds.Get(ctx, "../escape"); err == nil {
			t.Fatal("expected traversal rejection")
		}

		us, _ := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "corrupt", BaseDir: filepath.Join(tmp, "us-neg")})
		_ = os.MkdirAll(filepath.Dir(us.Path()), 0o700)
		_ = os.WriteFile(us.Path(), []byte(`{invalid`), 0o600)
		if _, err := us.Get(ctx, "k"); !errors.Is(err, config.ErrSecretBackend) {
			t.Fatalf("corrupted file error = %v", err)
		}
	})

	t.Run("boundary-optional-missing-dir-returns-not-found-and-empty-list", func(t *testing.T) {
		ds, err := config.NewDirStore(filepath.Join(tmp, "absent"), config.DirStoreOptions{Optional: true})
		if err != nil {
			t.Fatalf("optional NewDirStore: %v", err)
		}
		if _, err := ds.Get(ctx, "k"); !errors.Is(err, config.ErrSecretNotFound) {
			t.Fatalf("optional Get = %v", err)
		}
		if list, err := ds.List(ctx); err != nil || len(list) != 0 {
			t.Fatalf("optional List = %v err=%v", list, err)
		}
	})
}

func TestUC_CFG_11_OSKeyringContractAndRuntimeConfigBuilder(t *testing.T) {
	ctx := context.Background()

	t.Run("happy-runtime-uses-config-builder-and-enforces-startup-rules", func(t *testing.T) {
		var got string
		h, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
			ConfigBuilder: config.NewBuilder().Add(
				config.StaticProvider("defaults", map[string]string{
					"uow.default_timeout":        "5s",
					"uow.cleanup_timeout":        "2s",
					"uow.hook_timeout":           "1s",
					"uow.max_requires_new_depth": "4",
				}),
				config.SecretProvider(map[string]string{"svc:token": "tok"}, config.NewMapStore(map[string]string{"tok": "rt-secret"}), config.SecretProviderOptions{}),
			),
		}, nil)
		if err != nil {
			t.Fatalf("runtime.New: %v", err)
		}
		err = h.Start(ctx, []module.Module{{
			Name:    "m",
			Version: "1.0.0",
			Start: func(_ context.Context, rt module.Runtime) error {
				got, _ = rt.Config().Lookup("svc:token")
				return nil
			},
		}})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer h.Stop(ctx)
		if got != "rt-secret" {
			t.Fatalf("svc:token = %q, want rt-secret", got)
		}
	})

	t.Run("negative-oskeyring-rejects-blank-service-and-runtime-rejects-mixed-sources", func(t *testing.T) {
		if _, err := oskeyring.New(oskeyring.Options{Service: "   "}); !errors.Is(err, oskeyring.ErrInvalidInput) {
			t.Fatalf("oskeyring.New blank service = %v", err)
		}
		if _, err := runtime.New(runtime.Options{
			DrainTimeout:   time.Second,
			CleanupTimeout: time.Second,
			ConfigBuilder:  config.NewBuilder(),
		}, []config.Source{{Name: "defaults", Values: nil}}); err == nil {
			t.Fatal("expected mutual exclusion error")
		}
	})

	t.Run("boundary-oskeyring-validates-control-chars-and-windows-limit-constant", func(t *testing.T) {
		if oskeyring.WindowsMaxSecretBytes != 2560 {
			t.Fatalf("WindowsMaxSecretBytes = %d, want 2560", oskeyring.WindowsMaxSecretBytes)
		}
		s, err := oskeyring.New(oskeyring.Options{Service: "uc-cfg-11-service"})
		if err != nil {
			t.Fatalf("oskeyring.New: %v", err)
		}
		if _, err := s.Get(ctx, "bad\nref"); !errors.Is(err, oskeyring.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for control char ref, got %v", err)
		}
	})
}
