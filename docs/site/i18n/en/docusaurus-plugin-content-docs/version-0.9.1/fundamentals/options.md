---
title: Typed Startup Options
sidebar_label: Typed Options
description: Declare strongly typed, immutable startup options for Root modules with kernel/options, safe sanitized diagnostics, and clear boundaries with kernel/config and platform/settings.
---

:::tip[New in v0.9.0]
`kernel/options` is an opt-in startup options layer introduced in **v0.9.0**. It depends only on the Go standard library, `kernel/module`, and `kernel/config`. Existing modules require zero migration, and the public `Host.Start`, `config.Reader`, and `app.Run` APIs remain unchanged.
:::

## 1. Boundaries with `kernel/config` and `platform/settings`

| Layer | Responsibility | Lifecycle |
|---|---|---|
| [`kernel/config`](configuration.mdx) | Loads and validates layered key-value sources (`defaults < file < environment < cli`) | Loaded once at startup into read-only `config.Reader` |
| **`kernel/options` (this page)** | Binds `config.Reader` into a typed module snapshot `Options[T]` with pre-bind delegates, validation, and clone isolation | Materialized once inside `StartRoot` and frozen as a private Singleton |
| [`platform/settings`](../platform/settings.mdx) | Dynamic tenant/user preferences and product settings | Mutable at runtime with per-tenant/user overrides |

## 2. Execution Timing and Precedence in `StartRoot`

Within the [Root startup sequence](application-startup.mdx), `StartRoot` executes:

`PreConfigure → Configure → PostConfigure → readerWithDefaults → Options materialization → Seal → StartupChecks → Start → Ready`

Callbacks registered via `options.Add` run synchronously once, in registration order, after `readerWithDefaults` succeeds and before `comp.seal`. The final value of `T` follows fixed precedence:

`Defaults() < Configure delegates (slice order) < SetDefault < defaults < file < environment < cli`

Any failure or panic during materialization aborts `StartRoot` before `Start` runs or `Ready` is reported.

## 3. Complete Example: Registering and Consuming `Options[T]`

This example registers typed `Options[Config]` inside a Root module's `Configure` hook and injects the read-only accessor `options.Options[Config]` into a module-private Singleton via [DI](dependency-injection.mdx):

```go
package example

import (
	"slices"
	"strconv"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

type Config struct {
	Limit int
	Tags  []string
}

func cloneConfig(v Config) Config {
	v.Tags = slices.Clone(v.Tags)
	return v
}

type Module struct {
	ConfigureDefaults []options.Configure[Config]
}

type Service struct {
	opts options.Options[Config]
}

func (s *Service) Limit() int {
	return s.opts.Value().Limit
}

func (m *Module) Configure(b module.RootBuilder) error {
	if err := options.Add(b, options.Spec[Config]{
		Defaults: func() Config {
			return Config{Limit: 10, Tags: []string{"default"}}
		},
		Configure: m.ConfigureDefaults,
		Bind: func(r config.Reader, v *Config) error {
			if raw, ok := r.Lookup("quota.limit"); ok {
				n, err := strconv.Atoi(raw)
				if err != nil {
					return options.NewFieldError("quota.limit", "invalid_int")
				}
				v.Limit = n
			}
			return nil
		},
		Validate: func(v Config) error {
			if v.Limit < 1 {
				return options.NewFieldError("quota.limit", "non_positive")
			}
			return nil
		},
		Clone: cloneConfig,
	}); err != nil {
		return err
	}
	return module.AddSingleton(b.Services(), func(opts options.Options[Config]) *Service {
		return &Service{opts: opts}
	})
}
```

For tests or standalone usage without DI, construct a frozen snapshot with `options.NewStatic(value, clone)`.

## 4. Isolation Guarantees and Visibility

- **Mandatory `Clone` isolation**: `kernel/options` invokes `Spec.Clone` after `Defaults()`, after running all `Configure` delegates, before passing the value to `Validate`, when freezing the snapshot, and on **every `opts.Value()` call**. Retained pointers, slices, or maps cannot mutate the frozen snapshot.
- **Private Singleton by default**: `options.Add[T]` registers only a module-private Singleton `options.Options[T]` and intentionally omits bare `T`. Sharing across modules requires an explicit `Export` on the owner and a direct `DependsOn` edge on the consumer.
- **Read-only consumption**: Consumers only receive `Options[T].Value()` and cannot mutate internal state.

## 5. Safe Error Diagnostics

`*options.Error` unwraps to one of these sentinel categories for `errors.Is`:

| Sentinel Error | Stage / Condition |
|---|---|
| `ErrInvalidSpec` | `Defaults`, `Bind`, `Validate`, or `Clone` is `nil`, or `Configure` contains a `nil` element |
| `ErrUnsupportedBuilder` | Non-`StartRoot` builder, `nil` builder, or registration already closed |
| `ErrConfigure` | A `Configure` delegate returned an error or panicked |
| `ErrBind` | `Bind` returned an error, received a `nil` reader, or panicked |
| `ErrValidate` | `Validate` returned an error or panicked |
| `ErrFreeze` | Panic during `Defaults` or `Clone` |
| `ErrNotMaterialized` | Resolving `Options[T]` before materialization completed |

Errors include only the category, `Owner`, type name, `Stage`, and controlled field/code markers—they **never leak raw configuration values, arbitrary callback error text, or panic payloads**. Return (or wrap) `options.NewFieldError(field, code)` from `Configure`, `Bind`, or `Validate` when callers need safe field-level diagnostics.

## 6. First-Version Exclusions and Rollback

- **Excluded in v1**: Post-bind generic `PostConfigure` mutation hooks, a new `Named` Options API (use `di.NewKey` or distinct Go types instead), per-request `Snapshot` rebinding, and hot-reload `Monitor` subscriptions.
- **Rollback**: Remove `options.Add` and consumer adapters, restore the previous `Config` struct and source mappings, and rebuild the Host. No data migration or backfill is required.
