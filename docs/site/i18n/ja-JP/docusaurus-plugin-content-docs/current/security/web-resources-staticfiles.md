---
title: 静的ファイルとモジュール Web リソース（webassets / staticfiles）
sidebar_label: 静的ファイルと Web リソース
description: オプトインの webassets と staticfiles を使い、4 層オーバーライドの公開静的リソースと隔離テンプレートオーバーレイを kernel/options および transport/http.Application と統合します。
---

:::tip[New in v0.9.0]
`0.9.0-dev` ではオプトインの `transport/http/webassets` と `transport/http/staticfiles` を追加しました。未有効時はリソース収集・ディレクトリオープン・静的ルート登録を行いません。
:::

## 1. パッケージと依存境界

| パッケージ | 依存境界 | 責務 |
|---|---|---|
| `transport/http/webassets` | `kernel/vfs` + 標準ライブラリ | モジュール `Resources()` を収集し、公開用・テンプレート用の分離 `*vfs.Overlay` を構築（`OpenDevRoots` 対応） |
| `transport/http/staticfiles` | 標準ライブラリのみ | `func(http.Handler) http.Handler` を返し、外層の `Cache-Control: no-store`（`416` を含む）を保持しつつ ETag と `Vary: Accept-Encoding` に対応 |

## 2. 4 層優先順位と隔離された開発ルート

優先順位は低から高へ**モジュール既定 → 単一テーマ → ホスト → 明示開発ルート**で固定されます。

- 各レイヤは重ね合わせ前に個別検証されるため、下層のパス種別や大文字・小文字の衝突が上層に隠蔽されません。
- 公開静的リソース（`bundle.Public()`）と非公開テンプレート（`bundle.Templates()`）は別々の `*vfs.Overlay` に分離され、テンプレートは静的ルートから公開されません。
- 開発用ディレクトリは `webassets.OpenDevRoots` で非重複の `os.Root` を個別に開き、起動失敗や停止時に呼び出し側が `Close()` を実行してください（冪等・逆順クローズ）。

## 3. `kernel/options` および `transport/http.Application` との統合

`staticfiles.Settings` と `webassets.DevRootsConfig` は `Clone()` と `Validate()` を備えた純粋な値 struct であり、`kernel/options.Add` でそのまま登録できます。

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

## 4. 次のステップ

- `bundle.Templates()` と HTML Endpoints の組み合わせは [HTML テンプレート・MVC・Pages](web-resources-mvc-pages.md) を参照してください。
- ミドルウェア順序やグループ単位のセキュリティヘッダーは [HTTP ミドルウェアと DI バインディング](http-middleware.md) と [型付き起動設定（Options）](../fundamentals/options.md) を参照してください。
