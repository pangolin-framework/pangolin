---
title: "Reorderable Config & Multi-Source Secrets"
sidebar_label: "Secrets & Builder"
description: "Learn panGOlin's dual-mode startup configuration (five-layer NewLoader and reorderable config.Builder), reference-only secret maps, pure-stdlib SecretStores, and pure-Go oskeyring."
---

:::tip[New in v0.12.0]
This page documents the dual-mode configuration, multi-source secrets, and `kernel/config/oskeyring` features (zero new external dependencies, pure Go, no CGO).
:::

> **Where You Are in the Architecture**: `Local Dev / Mounted Volumes / Env Vars` **`[ Resolve & Validate via SecretStore + config.Builder ]`** `→ Immutable config.Reader → Passed to Module Start`
>
> **Prerequisites**: Read **[Configuration](configuration.mdx)** first for the basics of startup config and required-field validation.

---

## 1. Choosing Between the Three Secret & Settings Mechanisms

In panGOlin, secrets and settings with different lifecycles live in distinct packages:

| Need | Recommended Package | Description |
|---|---|---|
| **Startup secret values** (DB passwords, third-party API keys, OAuth client secrets) | `kernel/config` (and `kernel/config/oskeyring`) | Resolved and validated before boot, sealed into a read-only `config.Reader`, never stored in the DB |
| **Runtime encryption/signing key rotation** (HMAC, JWT, field-encryption key versions and revocation) | [`security/keyring`](../security/keyring.md) | Manages multi-version active keys, primary rotation, and revocation |
| **Dynamic per-tenant/user preferences** (optional `Encrypted: true` storage) | [`platform/settings`](../platform/settings.mdx) | Database-backed hierarchical product settings overridden at runtime |

---

## 2. Dual-Mode Startup Configuration Precedence

`kernel/config` keeps the backward-compatible five-layer loader while adding a reorderable builder modeled after ASP.NET Core's `IConfigurationBuilder`:

### Mode A: Fixed Five-Layer `config.NewLoader(rules)`

Ideal when your source layers are simple and you want a locked precedence order from lowest to highest:

```text
defaults < file < secrets < environment < cli
```

Sources produced by `config.SecretSource` or `config.SecretFileSource` default to the name `"secrets"`, placing them above `file` and below `environment`.

### Mode B: Reorderable `config.Builder` (last-in wins)

Use `config.NewBuilder(rules...)` when you want to **freely order multiple JSON files, secret maps, environment providers, and mounted secret directories** by environment. **Providers added later (higher index) override earlier ones**:

- Builder methods: `Add`, `AddSource`, `AddRules`, `Insert`, `Remove`, `Clear`, `Sources`, `SetCaseInsensitive`, `Clone`, `Build`.
- Built-in providers: `StaticProvider`, `SourceToProvider`, `JSONBytesProvider`, `JSONFileProvider`, `EnvProvider`, `EnvSliceProvider`, `KeyPerFileProvider`, `SecretProvider`, `SecretFileProvider`.
- Case sensitivity: case-sensitive by default (matching `NewLoader`); call `SetCaseInsensitive(true)` for ordinal case-insensitive merging and lookups (matching ASP.NET Core).
- With `SetCaseInsensitive(true)`, `Build` returns `ErrInvalidSource` if one provider returns both `Host` and `HOST`. Across providers the later value still wins. The default is case-sensitive.

Common environment orderings:

- **Local development**: `JSONFileProvider("appsettings.json")` → `JSONFileProvider("appsettings.dev.json", optional)` → `SecretFileProvider("appsettings.secrets.json", router)` → `EnvProvider(...)`
- **Production containers**: `JSONFileProvider("appsettings.json")` → `EnvProvider(...)` → `KeyPerFileProvider("/run/secrets", optional)` (or `SecretFileProvider` backed by `DirStore`), so mounted secret files override general env vars

### Host Integration

- Wire the builder into the host using `app.WithConfigBuilder(b)` or `runtime.Options{ConfigBuilder: b}`.
- `ConfigBuilder` is **mutually exclusive** with legacy `app.Sources(...)` / `sources`.
- The host always inserts module `SetDefault` entries (and `app`'s built-in kernel defaults) at index 0 below caller providers, and enforces `config.StartupRules()` before DI seal and `Start`.

---

## 3. Reference-Only Mapping File (`appsettings.secrets.json`)

You can safely commit a JSON/JSONC file to Git when it maps **config keys to opaque secret references and never stores plaintext values**:

```jsonc
{
  // Nested objects flatten using Separator (default ":")
  "database": {
    "password": "file://db_password"
  },
  "oauth": {
    "client_secret": "keyring://oauth/client_secret"
  },
  "stripe": {
    "api_key": "user://stripe_key"
  }
}
```

### Parsing and Validation Rules (`ParseSecretMapJSON` / `ParseSecretMapJSONFile`)

- Supports standard JSON and JSONC comments (`//`, `/* */`).
- Nested objects and array indices join using `SecretMapOptions.Separator` (default `":"`), e.g. `database:password`.
- **Fail-closed rejections**: non-string leaves, empty or blank references, empty objects/arrays, nesting depth > 64, and duplicate keys (`config.ErrSecretInvalidMap` or `config.ErrDuplicateKey`; error messages never echo leaf values).

### Behavior When a Secret Is Missing (`MissingSecretBehavior`)

| Setting | On `ErrSecretNotFound` | On Backend Fault (any other error) |
|---|---|---|
| `config.MissingSecretSkip` (default) | Omits the key so earlier layers remain intact | **Fails closed immediately with `ErrSecretBackend`** |
| `config.MissingSecretFail` | Aborts startup immediately | **Fails closed immediately with `ErrSecretBackend`** |

If multiple config keys point to the same reference within one load call, `SecretSource` deduplicates the lookup and queries the `SecretStore` only once.

---

## 4. Built-in Zero-Dependency `SecretStore`s and `kernel/config/oskeyring`

All built-in stores have zero external dependencies, and `kernel/config/oskeyring` is pure Go with zero CGO:

| Store | Constructor | Purpose, Security & Platform Notes |
|---|---|---|
| `config.MapStore` | `config.NewMapStore(initial)` | Concurrency-safe in-memory store for tests and composition |
| `config.ChainStore` | `config.NewChainStore(stores...)` | Queries stores in order; **falls through ONLY on `config.ErrSecretNotFound`** and fails closed immediately on any other error |
| `config.RouterStore` | `config.NewRouterStore(routes, defaultStore)` | Dispatches RFC 3986 `scheme://ref` lookups to registered stores and scheme-less refs to an optional `defaultStore`; unknown schemes return `config.ErrSecretUnknownScheme` |
| `config.DirStore` | `config.NewDirStore(dir, opts)` | Reads Docker/K8s secret mount directories via `os.OpenRoot`: blocks `..` and escaping symlinks, supports in-root K8s projected symlinks, strips a single trailing `\r\n`/`\n` by default, and caps files at 64 KiB by default (`KeyPerFileProvider` shares the same guardrails) |
| `config.UserSecretsStore` | `config.NewUserSecretsStore(opts)` | Cross-platform `0600` JSON file under `<os.UserConfigDir>/pangolin/secrets/<service>/secrets.json` with atomic temp-file swap; refuses symlinks and corrupted JSON |
| `oskeyring.Store` | `oskeyring.New(opts)` | Native OS credential manager:<br/>• **Windows**: `advapi32.dll` Credential Manager (`oskeyring.WindowsMaxSecretBytes = 2560` bytes cap; larger values return `oskeyring.ErrSecretTooLarge`)<br/>• **macOS**: `/usr/bin/security -i` stdin batch mode with `-X <hex>` (values never appear in argv)<br/>• **Linux**: `secret-tool` (Freedesktop Secret Service D-Bus); headless servers or CI without a D-Bus daemon fail closed with `oskeyring.ErrUnavailable`—fall back to `UserSecretsStore`, `DirStore`, or `EnvProvider` |

### Plugging In a Cloud Secret Manager (Vault / AWS / GCP)

Implement the single-method `config.SecretStore` interface (returning `config.ErrSecretNotFound` when an entry does not exist) and register a scheme (such as `"vault"`, `"aws"`, or `"gcp"`) in `config.NewRouterStore`:

```go
type SecretStore interface {
	Get(ctx context.Context, ref string) (string, error)
}
```

---

## 5. Complete Compilable Examples

### Example 1: Multi-Source `RouterStore` + `ChainStore` + `config.Builder` + `app.WithConfigBuilder`

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/app"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/config/oskeyring"
)

func RunWithBuilder(ctx context.Context, root any) error {
	userStore, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "bookstore"})
	if err != nil {
		return err
	}
	keyringStore, err := oskeyring.New(oskeyring.Options{Service: "bookstore"})
	if err != nil {
		return err
	}
	dirStore, err := config.NewDirStore("/run/secrets", config.DirStoreOptions{Optional: true})
	if err != nil {
		return err
	}
	fallbackChain, err := config.NewChainStore(userStore, keyringStore)
	if err != nil {
		return err
	}
	router, err := config.NewRouterStore(map[string]config.SecretStore{
		"file":    dirStore,
		"user":    userStore,
		"keyring": keyringStore,
	}, fallbackChain)
	if err != nil {
		return err
	}

	b := config.NewBuilder(config.Rule{Key: "database:password", Required: true}).
		SetCaseInsensitive(true).
		Add(
			config.JSONFileProvider("appsettings.json", true, config.JSONOptions{}),
			config.SecretFileProvider("appsettings.secrets.json", router, config.SecretProviderOptions{
				OptionalFile:    true,
				MissingBehavior: config.MissingSecretSkip,
			}),
			config.EnvProvider(config.EnvOptions{
				Prefix: "APP_",
				Style:  config.EnvStyleDotNet,
			}),
			config.KeyPerFileProvider("/run/secrets", config.KeyPerFileOptions{Optional: true}),
		)

	return app.Run(ctx, root, app.WithConfigBuilder(b))
}
```

### Example 2: Fixed Five-Layer `config.NewLoader` with `config.SecretSource`

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/config"
)

func LoadWithFiveLayers(ctx context.Context) (config.Reader, error) {
	store, err := config.NewUserSecretsStore(config.UserSecretsOptions{Service: "bookstore"})
	if err != nil {
		return nil, err
	}
	secretsSrc, err := config.SecretSource(
		ctx,
		map[string]string{"db.password": "db_password"},
		store,
		config.SecretProviderOptions{MissingBehavior: config.MissingSecretFail},
	)
	if err != nil {
		return nil, err
	}
	loader := config.NewLoader([]config.Rule{
		{Key: "app.name", Required: true},
		{Key: "db.password", Required: true},
	})
	return loader.Load([]config.Source{
		{Name: "defaults", Values: map[string]string{"app.name": "Bookstore"}},
		{Name: "file", Values: map[string]string{"app.name": "Bookstore Local"}},
		secretsSrc,
		{Name: "environment", Values: map[string]string{}},
		{Name: "cli", Values: map[string]string{}},
	})
}
```

---

## 6. Common Pitfalls & Security Checklist

- **Never store plaintext secrets in code or logs**: keep production credentials out of `SetDefault`, example configs, Git, structured logs, and CLI arguments.
- **Distinguish missing entries from backend faults**: only `config.ErrSecretNotFound` triggers fallback in `ChainStore` or omission in `MissingSecretSkip`. Permission errors, corrupted JSON, or keyring daemon failures always fail closed.
- **Windows `oskeyring` 2560-byte cap**: store large TLS certificates or service-account JSON payloads in `UserSecretsStore` or `DirStore`.
- **Headless Linux and containers**: without a D-Bus Secret Service daemon, `oskeyring` returns `oskeyring.ErrUnavailable`. Mount `/run/secrets` with `DirStore` / `KeyPerFileProvider` in production, or use `UserSecretsStore` / env vars in CI.
- **Do not combine `app.Sources` and `app.WithConfigBuilder`**: they are mutually exclusive and passing both fails startup immediately.

## Next Steps

- Manage local secrets safely from the command line: **[Local Dev Secrets: `pangolin secrets`](../reference/cli-secrets.md)**.
- Review startup configuration basics and validation rules: **[Configuration](configuration.mdx)**.
- Learn about runtime encryption and signing key rotation: **[Keyring](../security/keyring.md)**.
