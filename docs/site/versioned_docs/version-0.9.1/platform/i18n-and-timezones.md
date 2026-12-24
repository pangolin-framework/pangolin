---
title: Runtime 多語系與租戶時區
sidebar_label: 多語系與時區
description: 建於 kernel/vfs 的模組化多語系疊層合併、資源繼承、BCP-47 協商、DB 動態覆寫、租戶時區與 archguard 缺翻譯檢查。
---

:::tip[New in v0.4.0]
`v0.4.0` 新增 `platform/i18n` 與跨三資料庫的 `platform/i18n/database`（遷移 `4700001_i18n.sql`），並在 `tools/archguard` 加入建置期缺翻譯鍵檢查（`I18N_KEY_MISSING`）。
:::

## 模組化 VFS 疊層合併與資源繼承

各模組將 JSON 語系檔掛載進 `kernel/vfs.Overlay`。下游模組只需在相同虛擬路徑掛載要覆寫的少數 key，`i18n.Manager` 會依 Module DAG 拓撲順序呼叫 `overlay.ReadAll` 逐 key 合併；查詢順序為：

`租戶 DB 動態覆寫` → `系統 DB 動態覆寫` → `VFS 合併資源` → `繼承的 BaseResources`（每一層皆套用 BCP-47 語系回退鏈，例如 `zh-Hant-TW → zh-Hant → en`）。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/vfs"
	"github.com/pangolin-framework/pangolin/platform/i18n"
)

func initI18n(overlay *vfs.Overlay, store i18n.OverrideStore) (*i18n.Manager, error) {
	return i18n.NewManager(overlay, "en", []string{"en", "zh-Hant", "ja"}, []i18n.Resource{
		{Name: "common", VirtualPath: "locales/common"},
		{Name: "orders", VirtualPath: "locales/orders", BaseResources: []string{"common"}},
	}, i18n.WithOverrideStore(store))
}

func greet(ctx context.Context, mgr *i18n.Manager) string {
	return mgr.T(ctx, "orders", "greeting", map[string]any{"name": "Ada"})
}
```

## HTTP 語系協商、租戶時區與 ArchGuard 檢查

- **`i18n.Middleware(mgr)`**：以官方 `golang.org/x/text/language` 解析 `?lang=` 與 `Accept-Language`，綁定語系與該租戶的 IANA 時區（純 stdlib `time/tzdata`）至 `context.Context`（透過 `i18n.LocaleFromContext`、`i18n.TimezoneFromContext` 讀取）。
- **版本化快取失效**：透過 `platform/i18n/database` 寫入覆寫或更新租戶時區時原子遞增版本號，各節點自動失效重建快取。
- **建置期防漏鍵**：將 `mgr.Keys()` 傳入 `archguard.Config.DefinedI18nKeys`，即可在測試期攔截未定義的翻譯鍵（`I18N_KEY_MISSING`），並可搭配 `mgr.CheckCompleteness()` 確認各語系無漏翻。
