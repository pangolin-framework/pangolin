---
title: HTML 模板、MVC 與 Pages（views / mvc / pages）
sidebar_label: HTML 模板、MVC 與 Pages
description: 使用選配的 views、HTMLQueryEndpoint／HTMLCommandEndpoint、mvc 與 pages 建立隔離且安全的伺服器渲染頁面，並整合 kernel/options 與 transport/http.Application。
---

:::tip[New in v0.9.0]
`0.9.0-dev` 新增純選配的 `transport/http/views`、`transport/http` HTML Endpoints、`transport/http/mvc` 與 `transport/http/pages`。公開靜態檔與四層 `webassets` 疊層已拆至 [靜態檔與 Web 資源](web-resources-staticfiles.md)。
:::

## 1. 套件與依賴邊界

| 套件 | 依賴邊界 | 用途 |
|---|---|---|
| `transport/http/views` | 僅標準庫 | 依入口邏輯路徑隔離 `html/template`，`missingkey=error`、啟動期試算渲染、有界緩衝與開發期重載 |
| `transport/http` | 不匯入子套件 | `HTMLQueryEndpoint`、`HTMLCommandEndpoint`、`ScopedHTMLQueryEndpoint`、`ScopedHTMLCommandEndpoint` |
| `transport/http/mvc`、`transport/http/pages` | 單向依賴父套件 | 顯式註冊 Controller 動作與多方法 Page，`Mount` 進 `Application` 群組或獨立 `Build()` |

## 2. 使用 `views` 與 HTML Endpoints（`HTMLQueryEndpoint` / `HTMLCommandEndpoint`）

`views.Renderer[T](engine, entryName)` 可直接轉接給 `HTMLQueryEndpoint` 與 `HTMLCommandEndpoint`。寫入端點（`HTMLCommandEndpoint`）在交易確認 **Commit 成功後** 才執行 HTML 渲染；若 Commit 後發生渲染錯誤、panic 或超過 `WithMaxHTMLBytes`（預設 2 MiB），會回傳 `500` 並帶有 `outcome="committed"` 與 `operationId`。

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

若需要每請求開啟隔離的 Operation DI scope，可改用 `pghttp.ScopedHTMLQueryEndpoint` 與 `pghttp.ScopedHTMLCommandEndpoint`，並透過 `pghttp.WithScopeCleanupTimeout` 限定清理逾時。

## 3. 安全重點與 CSRF 邊界

- 私有頁面建議掛入獨立群組並套用 `AdminSecurityHeadersConfig()`（含 `Cache-Control: no-store`），讓 API、OIDC 探索端點與 SignalR 留在通用標頭鏈外。
- `pages.Router` 以無方法路徑註冊，因此僅支援 `GET` 的頁面收到 `POST` 時會回傳 `405` 與 `Allow: GET, HEAD`，不會落入 `/` 靜態檔分支。
- `CookieCredentials` 預設拒絕帶 Cookie 的 unsafe method；需要 Cookie 寫入時，請由 session 擁有者透過 `AuthenticateCredential` 與 `OneCredential` 注入完成 CSRF 驗證的 extractor。
- 詳見 [靜態檔與 Web 資源](web-resources-staticfiles.md)、[HTTP Middleware 組裝與 DI 綁定](http-middleware.md) 與 [強型別啟動設定（Options）](../fundamentals/options.md)。
