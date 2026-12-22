---
title: 模組資源疊層（kernel/vfs）
sidebar_label: 資源疊層（VFS）
description: 使用零依賴的 io/fs.FS 疊層器依 Module DAG 順序掛載模組內嵌資源，支援 OpenAll 逐層合併與開發期 os.DirFS 覆寫。
---

:::tip[New in v0.2.0]
本頁介紹 **v0.2.0** 新增功能（不包含於 `v0.1.0`）。
:::

`kernel/vfs` 提供極薄、零外部依賴且完全符合 Go 標準庫 `io/fs.FS` 的資源疊層器（Overlay）。它讓各模組以 `embed.FS` 攜帶自己的靜態資源（例如多語系 JSON、郵件範本或預設設定），由應用層依 **Module DAG 拓撲順序** 疊加，並在開發期直接掛載本機目錄（`os.DirFS`）覆寫。

## 核心設計

- **標準介面相容**：`*vfs.Overlay` 完整實作 `fs.FS`、`fs.ReadDirFS`、`fs.ReadFileFS` 與 `fs.StatFS`，並通過 `testing/fstest.TestFS` 合規測試。
- **啟動期封存、執行期不可變**：透過 `Builder` 或 `BuildOrdered` 組裝後即封存，無鎖並發安全。
- **高優先覆寫 + `OpenAll`/`ReadAll` 逐層合併**：
  - `Open` / `ReadFile` 回傳最高優先序層（應用／開發覆寫蓋過底層模組）。
  - `OpenAll` / `ReadAll` 由**底層模組 → 上層應用 → 開發覆寫**依序回傳每一層的同名檔案，供多語系或範本做逐 key 合併。
- **防路徑穿越**：所有 prefix 與查詢路徑嚴格遵守 `io/fs.ValidPath`，拒絕 `..` 與反斜線。

## 使用範例

```go
package app

import (
	"embed"
	"encoding/json"
	"os"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
)

func buildOverlay(coreFS, appFS embed.FS, devOverrideDir string) (*vfs.Overlay, error) {
	var overrides []vfs.MountSpec
	if devOverrideDir != "" {
		overrides = append(overrides, vfs.MountSpec{
			Layer: "dev-override",
			FS:    os.DirFS(devOverrideDir),
		})
	}
	return vfs.BuildOrdered(
		[]string{"core", "bookstore"},
		map[string][]vfs.MountSpec{
			"core":      {{Prefix: "locales", FS: coreFS}},
			"bookstore": {{Prefix: "locales", FS: appFS}},
		},
		overrides...,
	)
}

func loadMergedLocale(ov *vfs.Overlay, path string) (map[string]string, error) {
	layers, err := ov.ReadAll(path)
	if err != nil {
		return nil, err
	}
	merged := map[string]string{}
	for _, layer := range layers {
		if err := json.Unmarshal(layer.Data, &merged); err != nil {
			return nil, err
		}
	}
	return merged, nil
}
```
