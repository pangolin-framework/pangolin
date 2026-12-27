---
title: 實體擴充欄位（domain.ExtraProperties）
sidebar_label: 實體擴充欄位
description: 使用零外部依賴的 ExtraProperties、HasExtraProperties 與 ExtensionManager，無侵入擴充實體自訂欄位、型別驗證與預設值。
---

> **相關主題**：由多服務架構拆分而出；獨立資料庫路由請見[Per-Tenant 獨立資料庫與混合路由](../platform/multi-service-and-tenant-db.md)。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `domain.ExtraProperties`／`ExtensionManager`。`v0.5.1` 修補 `ExtraProperties` 數值與 `NaN` 驗證邊界。
:::

## 實體擴充欄位（`domain.ExtraProperties`）

`domain` 套件提供零外部依賴的 `ExtraProperties`、`HasExtraProperties` 與 `ExtensionManager`，讓宿主應用無須修改內建模組原始碼即可對實體宣告式擴充自訂欄位、型別驗證與預設值。

```go
package example

import "github.com/pangolin-framework/pangolin/domain"

func registerCustomerFields(mgr *domain.ExtensionManager) error {
	return mgr.Register("customer", domain.PropertyDefinition{
		Name:        "tax_id",
		Type:        domain.PropString,
		Required:    true,
		ExposeInAPI: true,
	})
}
```
