---
title: HTML テンプレート・MVC・Pages（views / mvc / pages）
sidebar_label: テンプレート・MVC・Pages
description: オプトインの views、HTMLQueryEndpoint／HTMLCommandEndpoint、mvc、pages を用いて隔離されたサーバーレンダリングページを構成し、kernel/options および transport/http.Application と統合します。
---

:::tip[New in v0.9.0]
`0.9.0-dev` ではオプトインの `transport/http/views`、`transport/http` HTML Endpoints、`transport/http/mvc`、`transport/http/pages` を追加しました。公開静的ファイルと 4 層 `webassets` オーバーレイは [静的ファイルと Web リソース](web-resources-staticfiles.md) に分離されています。
:::

## 1. パッケージと依存境界

| パッケージ | 依存境界 | 責務 |
|---|---|---|
| `transport/http/views` | 標準ライブラリのみ | エントリごとに隔離された `html/template` エンジン（`missingkey=error`、起動時試描画、上限付きバッファ、開発時リロード） |
| `transport/http` | 子パッケージを import しない | `HTMLQueryEndpoint`、`HTMLCommandEndpoint`、`ScopedHTMLQueryEndpoint`、`ScopedHTMLCommandEndpoint` |
| `transport/http/mvc`、`transport/http/pages` | 親パッケージへの単方向依存 | 明示的な Controller アクションと複数メソッド Page。`Application` グループへの `Mount` と独立 `Build()` |

## 2. `views` と HTML Endpoints（`HTMLQueryEndpoint` / `HTMLCommandEndpoint`）の利用

`views.Renderer[T](engine, entryName)` は `HTMLQueryEndpoint` と `HTMLCommandEndpoint` にそのまま渡せます。書き込み端点の `HTMLCommandEndpoint` は**コミット確認後**に HTML 描画を実行し、コミット後の描画失敗・panic・`WithMaxHTMLBytes`（既定 2 MiB）超過時には `outcome="committed"` と `operationId` を含む `500` を返します。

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

リクエストごとの Operation DI スコープが必要な場合は、`pghttp.ScopedHTMLQueryEndpoint` と `pghttp.ScopedHTMLCommandEndpoint` を利用し、`pghttp.WithScopeCleanupTimeout` でクリーンアップ上限時間を指定できます。

## 3. セキュリティ要点と CSRF 境界

- 非公開ページは専用グループに `AdminSecurityHeadersConfig()`（`Cache-Control: no-store`）を適用し、API・OIDC ディスカバリ・SignalR は汎用ヘッダーチェーンの外に保ちます。
- `pages.Router` はメソッド非指定パスで登録するため、`GET` のみのページへの `POST` は `/` にフォールスルーせず `405` と `Allow: GET, HEAD` を返します。
- `CookieCredentials` は引き続き Cookie 付き unsafe method を拒否します。必要な場合はセッション所有者が `AuthenticateCredential` と `OneCredential` 経由で CSRF 検証済み extractor を注入してください。
- 詳細は [静的ファイルと Web リソース](web-resources-staticfiles.md)、[HTTP ミドルウェアと DI バインディング](http-middleware.md)、[型付き起動設定（Options）](../fundamentals/options.md) を参照してください。
