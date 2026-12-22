---
title: 靜態檔與模組 Web 資源（webassets / staticfiles）
sidebar_label: 靜態檔與 Web 資源
description: 使用選配的 webassets 與 staticfiles 建立四層覆寫的公開靜態資源與隔離模板疊層，並結合 kernel/options 與 transport/http.Application。
---

:::tip[New in v0.9.0]
`0.9.0-dev` 新增純選配的 `transport/http/webassets` 與 `transport/http/staticfiles`。未啟用時不會收集資源、不開目錄，也不會掛載任何靜態檔路由。
:::

## 1. 套件與依賴邊界

| 套件 | 依賴邊界 | 用途 |
|---|---|---|
| `transport/http/webassets` | `kernel/vfs` + 標準庫 | 收集模組 `Resources()` 並輸出分離的公開與模板兩個 `*vfs.Overlay`，支援 `OpenDevRoots` |
| `transport/http/staticfiles` | 僅標準庫 | 回傳 `func(http.Handler) http.Handler`，保留外層 `Cache-Control: no-store`（含 `416`）並支援 ETag／`Vary: Accept-Encoding` |

## 2. 固定四層覆寫優先序與開發根隔離

覆寫優先序由低至高固定為：**模組預設 → 單一可選主題 → 宿主 → 明示開發根**。

- 每一層在疊加前會先單獨掃描，避免低層的型別或大小寫衝突被高層靜默遮蔽。
- 公開靜態資源（`bundle.Public()`）與私有模板（`bundle.Templates()`）各自使用獨立 `*vfs.Overlay`，模板檔不會出現在靜態檔路由中。
- 本機開發覆寫請透過 `webassets.OpenDevRoots` 為公開與模板目錄各自開啟互不重疊的 `os.OpenRoot`，並在啟動失敗或停機時由外層組裝者呼叫 `Close()`（冪等、反序關閉）。

## 3. 整合 `kernel/options` 與 `transport/http.Application`

`staticfiles.Settings` 與 `webassets.DevRootsConfig` 皆為純值 struct（提供 `Clone()` 與 `Validate()`），可直接透過 `kernel/options.Add` 綁定：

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

## 4. 下一步

- 接著搭配 [HTML 模板、MVC 與 Pages](web-resources-mvc-pages.md) 使用 `bundle.Templates()` 與 HTML Endpoints。
- 關於外層 middleware 順序與群組標頭，請見 [HTTP Middleware 組裝與 DI 綁定](http-middleware.md) 與 [強型別啟動設定（Options）](../fundamentals/options.md)。
