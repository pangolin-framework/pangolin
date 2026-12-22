---
title: HTML Views, MVC, and Pages (views / mvc / pages)
sidebar_label: Views, MVC & Pages
description: Use opt-in views, HTMLQueryEndpoint/HTMLCommandEndpoint, mvc, and pages to build isolated server-rendered pages integrated with kernel/options and transport/http.Application.
---

:::tip[New in v0.9.0]
`0.9.0-dev` adds opt-in `transport/http/views`, `transport/http` HTML endpoints, `transport/http/mvc`, and `transport/http/pages`. Public static files and four-layer `webassets` overlays live in [Static Files & Web Assets](web-resources-staticfiles.md).
:::

## 1. Packages and Dependency Boundaries

| Package | Dependencies | Responsibility |
|---|---|---|
| `transport/http/views` | stdlib only | Entry-isolated `html/template` engine with `missingkey=error`, startup trial-render, bounded buffers, and optional dev reload |
| `transport/http` | never imports children | `HTMLQueryEndpoint`, `HTMLCommandEndpoint`, `ScopedHTMLQueryEndpoint`, `ScopedHTMLCommandEndpoint` |
| `transport/http/mvc`, `transport/http/pages` | unidirectional on parent | Explicit controller actions and multi-method pages with `Mount` onto `Application` groups or standalone `Build()` |

## 2. Using `views` with `HTMLQueryEndpoint` and `HTMLCommandEndpoint`

`views.Renderer[T](engine, entryName)` plugs directly into `HTMLQueryEndpoint` and `HTMLCommandEndpoint`. For write endpoints (`HTMLCommandEndpoint`), HTML rendering runs strictly **after confirmed commit**; post-commit render errors, panics, or outputs exceeding `WithMaxHTMLBytes` (default 2 MiB) return `500` with `outcome="committed"` and `operationId`.

```go
package example

import (
	"context"
	"html/template"
	"io/fs"
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
	"github.com/pangolin-framework/pangolin/transport/http/mvc"
	"github.com/pangolin-framework/pangolin/transport/http/pages"
	"github.com/pangolin-framework/pangolin/transport/http/views"
)

type HomeViewModel struct {
	Title string
}

type UpdateTitleReq struct {
	Title string `json:"title"`
}

func RegisterViewOptions(b module.RootBuilder) error {
	return options.Add(b, options.Spec[views.Settings]{
		Defaults: views.DefaultSettings,
		Bind:     func(config.Reader, *views.Settings) error { return nil },
		Validate: func(s views.Settings) error { return s.Validate() },
		Clone:    func(s views.Settings) views.Settings { return s.Clone() },
	})
}

func AssembleHTMLApp(
	templatesFS fs.FS,
	vSettings views.Settings,
	ep *pghttp.Endpoints,
	loadHome func(context.Context, pghttp.QueryInput) (HomeViewModel, error),
	saveHome func(context.Context, pghttp.Input[UpdateTitleReq]) (HomeViewModel, error),
) (http.Handler, error) {
	engine, err := views.New(vSettings.Config(templatesFS, []views.Entry{
		{
			Name:       "alpha.home",
			ResourceID: "alpha",
			Layout:     "Views/alpha/Shared/Layout.html",
			Body:       "Views/alpha/Home/Index.html",
			Partials:   map[string]string{"part": "Views/alpha/Shared/Part.html"},
			Sample:     HomeViewModel{Title: "sample"},
		},
	}, template.FuncMap{}))
	if err != nil {
		return nil, err
	}
	renderHome, err := views.Renderer[HomeViewModel](engine, "alpha.home")
	if err != nil {
		return nil, err
	}

	homeQuery, err := pghttp.HTMLQueryEndpoint(
		ep,
		loadHome,
		renderHome,
		pghttp.WithMaxHTMLBytes(1<<20),
	)
	if err != nil {
		return nil, err
	}
	homeCommand, err := pghttp.HTMLCommandEndpoint(
		ep,
		saveHome,
		renderHome,
		pghttp.WithMaxHTMLBytes(1<<20),
	)
	if err != nil {
		return nil, err
	}

	mvcRouter, err := mvc.NewRouter("/api", "/livez")
	if err != nil {
		return nil, err
	}
	if err := mvcRouter.Add(mvc.Route{Owner: "alpha", Method: "GET", Pattern: "/mvc", Handler: homeQuery}); err != nil {
		return nil, err
	}
	if err := mvcRouter.Add(mvc.Route{Owner: "alpha", Method: "POST", Pattern: "/mvc", Handler: homeCommand}); err != nil {
		return nil, err
	}

	pagesRouter, err := pages.NewRouter("/api", "/livez")
	if err != nil {
		return nil, err
	}
	if err := pagesRouter.Add(pages.Page{Owner: "alpha", Pattern: "/pages/index", Get: homeQuery}); err != nil {
		return nil, err
	}

	app := pghttp.NewApplication()
	pagesGroup := app.Group()
	if err := pagesGroup.Use(pghttp.SecurityHeaders(pghttp.AdminSecurityHeadersConfig())); err != nil {
		return nil, err
	}
	if err := mvcRouter.Mount(pagesGroup); err != nil {
		return nil, err
	}
	if err := pagesRouter.Mount(pagesGroup); err != nil {
		return nil, err
	}
	return app.Build()
}
```

When an action needs a per-request Operation DI scope, use `pghttp.ScopedHTMLQueryEndpoint` or `pghttp.ScopedHTMLCommandEndpoint` with `pghttp.WithScopeCleanupTimeout` to bound cleanup duration.

## 3. Security Highlights and CSRF Boundary

- Mount private HTML routes inside a dedicated group with `AdminSecurityHeadersConfig()` (`Cache-Control: no-store`) while keeping APIs, OIDC discovery, and SignalR outside generic header chains.
- `pages.Router` registers method-agnostic path patterns so `POST` to a GET-only page returns `405` with `Allow: GET, HEAD` instead of falling through to `/`.
- `CookieCredentials` continues to reject cookie-bearing unsafe methods by default; session owners compose a CSRF-verifying extractor via `AuthenticateCredential` and `OneCredential`.
- See also [Static Files & Web Assets](web-resources-staticfiles.md), [HTTP Middleware & DI Binding](http-middleware.md), and [Typed Startup Options](../fundamentals/options.md).
