---
title: Static Files and Modular Web Assets (webassets / staticfiles)
sidebar_label: Static Files & Web Assets
description: Use opt-in webassets and staticfiles to build four-layer public static and private template overlays integrated with kernel/options and transport/http.Application.
---

:::tip[New in v0.9.0]
`0.9.0-dev` adds opt-in `transport/http/webassets` and `transport/http/staticfiles`. When not enabled, no resources are collected, no directories are opened, and no static file routes are mounted.
:::

## 1. Packages and Dependency Boundaries

| Package | Dependencies | Responsibility |
|---|---|---|
| `transport/http/webassets` | `kernel/vfs` + stdlib | Collects optional module `Resources()` and builds separate public and template `*vfs.Overlay` instances with `OpenDevRoots` |
| `transport/http/staticfiles` | stdlib only | Returns `func(http.Handler) http.Handler`, preserving outer `Cache-Control: no-store` (including on `416`) with encoding-tagged ETags and `Vary: Accept-Encoding` |

## 2. Four-Layer Precedence and Isolated Dev Roots

Precedence is fixed from lowest to highest: **module defaults -> single optional theme -> host -> explicit dev roots**.

- Each layer is validated individually before overlay assembly so shadowed path, type, or case-alias conflicts cannot be hidden by a higher layer.
- Public static assets (`bundle.Public()`) and private templates (`bundle.Templates()`) live in strictly separate `*vfs.Overlay` instances; templates are never exposed through static routes.
- Open explicit local development directories via `webassets.OpenDevRoots`, which creates non-overlapping `os.Root` handles and requires the caller to invoke `Close()` on startup failure or shutdown (idempotent, reverse order).

## 3. Integrating `kernel/options` and `transport/http.Application`

`staticfiles.Settings` and `webassets.DevRootsConfig` are pure value structs (with `Clone()` and `Validate()`) ready for `kernel/options.Add`:

```go
package example

import (
	"io/fs"
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
	"github.com/pangolin-framework/pangolin/transport/http/staticfiles"
	"github.com/pangolin-framework/pangolin/transport/http/webassets"
)

func RegisterStaticOptions(b module.RootBuilder) error {
	if err := options.Add(b, options.Spec[staticfiles.Settings]{
		Defaults: staticfiles.DefaultSettings,
		Bind: func(r config.Reader, s *staticfiles.Settings) error {
			if raw, ok := r.Lookup("web.static.prefix"); ok {
				s.Prefix = raw
			}
			return nil
		},
		Validate: func(s staticfiles.Settings) error { return s.Validate() },
		Clone:    func(s staticfiles.Settings) staticfiles.Settings { return s.Clone() },
	}); err != nil {
		return err
	}
	return options.Add(b, options.Spec[webassets.DevRootsConfig]{
		Defaults: func() webassets.DevRootsConfig { return webassets.DevRootsConfig{} },
		Bind: func(r config.Reader, c *webassets.DevRootsConfig) error {
			if raw, ok := r.Lookup("web.dev.public_dir"); ok {
				c.PublicDir = raw
			}
			return nil
		},
		Validate: func(c webassets.DevRootsConfig) error { return c.Validate() },
		Clone:    func(c webassets.DevRootsConfig) webassets.DevRootsConfig { return c.Clone() },
	})
}

func MountStaticAssets(
	sources []webassets.ModuleSource,
	hostOverrides fs.FS,
	devCfg webassets.DevRootsConfig,
	sfSettings staticfiles.Settings,
) (http.Handler, func() error, error) {
	devRoots, err := webassets.OpenDevRoots(devCfg)
	if err != nil {
		return nil, nil, err
	}
	opts := []webassets.BuildOption{webassets.WithHost("host", hostOverrides)}
	if pub := devRoots.PublicFS(); pub != nil {
		opts = append(opts, webassets.WithDevPublic(pub))
	}
	bundle, err := webassets.BuildOrdered(sources, opts...)
	if err != nil {
		_ = devRoots.Close()
		return nil, nil, err
	}
	staticMW, err := staticfiles.New(sfSettings.Config(bundle.Public()))
	if err != nil {
		_ = devRoots.Close()
		return nil, nil, err
	}

	app := pghttp.NewApplication()
	if err := app.Handle("/", staticMW(http.NotFoundHandler())); err != nil {
		_ = devRoots.Close()
		return nil, nil, err
	}
	handler, err := app.Build()
	if err != nil {
		_ = devRoots.Close()
		return nil, nil, err
	}
	return handler, devRoots.Close, nil
}
```

## 4. Next Steps

- Pair `bundle.Templates()` with HTML endpoints in [HTML Views, MVC, and Pages](web-resources-mvc-pages.md).
- For middleware ordering and group security headers, see [HTTP Middleware & DI Binding](http-middleware.md) and [Typed Startup Options](../fundamentals/options.md).
