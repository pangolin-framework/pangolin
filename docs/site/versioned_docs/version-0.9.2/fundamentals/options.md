---
title: 強型別啟動設定（Options）
sidebar_label: 強型別設定
description: 使用 kernel/options 為 Root 模組宣告強型別、不可變且具安全錯誤診斷的啟動設定，並理解與 kernel/config 及 platform/settings 的分工。
---

:::tip[New in v0.9.0]
`kernel/options` 是 **v0.9.0** 新增的純選配啟動設定層，僅依賴 Go 標準函式庫、`kernel/module` 與 `kernel/config`。既有模組維持零強制遷移，且 `Host.Start`、`config.Reader` 與 `app.Run` 公開介面不變。
:::

## 1. 與 `kernel/config`、`platform/settings` 的分工

| 層級 | 責任 | 生命週期 |
|---|---|---|
| [`kernel/config`](configuration.mdx) | 載入並驗證分層鍵值來源（`defaults < file < environment < cli`） | 啟動期載入一次，轉為只讀 `config.Reader` |
| **`kernel/options`（本頁）** | 將 `config.Reader` 綁定為模組強型別快照 `Options[T]`，提供預綁定委派、驗證與深層拷貝隔離 | `StartRoot` 內物化一次，凍結為私有 Singleton |
| [`platform/settings`](../platform/settings.mdx) | 多租戶／使用者的動態偏好與產品設定 | 執行期可按租戶／使用者覆寫與變更 |

## 2. 在 `StartRoot` 中的執行時機與優先序

在 [Root 裝配與啟動流程](application-startup.mdx) 中，`StartRoot` 依下列順序執行：

`PreConfigure → Configure → PostConfigure → readerWithDefaults → Options 物化 → Seal → StartupChecks → Start → Ready`

`options.Add` 註冊的回呼會在 `readerWithDefaults` 成功後、`comp.seal` 之前依註冊順序同步執行一次。單一設定型別 `T` 的最終值依固定優先序覆寫：

`Defaults() < Configure 委派（依切片順序） < SetDefault < defaults < file < environment < cli`

任何物化階段失敗或 panic 都會中止 `StartRoot`，不會進入 `Start` 或宣告 `Ready`。

## 3. 完整範例：註冊與消費 `Options[T]`

以下範例示範如何在 Root 模組的 `Configure` 中註冊強型別 `Options[Config]`，並讓同模組內的 Singleton 透過 [DI](dependency-injection.mdx) 注入唯讀快照存取器 `options.Options[Config]`：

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

若需要於測試或無 DI 場景建立凍結快照，也可使用 `options.NewStatic(value, clone)`。

## 4. 隔離保證與可見性

- **強制 `Clone` 隔離**：`kernel/options` 會在 `Defaults()` 回傳後、`Configure` 委派全部執行後、`Validate` 傳入副本時、凍結快照時，以及**每一次呼叫 `opts.Value()`** 時呼叫 `Spec.Clone`，避免外部指標、slice 或 map 參照污染已凍結狀態。
- **預設私有 Singleton**：`options.Add[T]` 只會註冊模組私有的 Singleton `options.Options[T]`，刻意不註冊裸 `T`。跨模組共享時，owner 模組必須顯式 `Export` 並由消費模組在 `DependsOn` 宣告直接相依。
- **不暴露寫入控制權**：消費端只拿到 `Options[T].Value()`，無法修改內部快照。

## 5. 安全錯誤診斷

`kernel/options` 回傳的 `*options.Error` 會實作 `Unwrap()` 對應下列分類錯誤（可用 `errors.Is` 判別）：

| 分類錯誤 | 代表階段／情境 |
|---|---|
| `ErrInvalidSpec` | `Defaults`、`Bind`、`Validate`、`Clone` 為 `nil` 或 `Configure` 內含 `nil` 元素 |
| `ErrUnsupportedBuilder` | 非 `StartRoot` builder、builder 為 `nil` 或註冊視窗已關閉 |
| `ErrConfigure` | `Configure` 委派回傳錯誤或 panic |
| `ErrBind` | `Bind` 回傳錯誤、收到 `nil` reader 或 panic |
| `ErrValidate` | `Validate` 回傳錯誤或 panic |
| `ErrFreeze` | `Defaults` 或 `Clone` 階段 panic |
| `ErrNotMaterialized` | 物化完成前嘗試解析 `Options[T]` |

錯誤訊息只包含分類、`Owner`、型別名稱、`Stage` 與受控欄位／代碼，**絕不會洩漏原始設定值、任意 callback 錯誤文字或 panic payload**。若需回報欄位級診斷，請在 `Configure`、`Bind` 或 `Validate` 中回傳（或包裝）`options.NewFieldError(field, code)`。

## 6. 首版排除項目與回退

- **首版不包含**：綁定後通用 `PostConfigure` 變異勾子、新的 `Named` Options API（需要多組實例請使用 `di.NewKey` 或不同 Go 型別）、每請求 `Snapshot` 重綁，以及熱更新 `Monitor`。
- **回退方式**：移除 `options.Add` 與消費端轉接、恢復原 `Config` 結構與來源映射後重建 Host 即可，無需資料遷移或回填。
