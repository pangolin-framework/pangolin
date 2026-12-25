---
title: 多服務動態定義儲存（platform/definitions）
sidebar_label: 動態定義儲存
description: 多服務共用平台資料庫時，依 ServiceName 命名空間隔離並持久化權限、設定、功能旗標與多語系定義。
---

> **相關主題**：由多服務架構拆分而出；獨立資料庫路由請見[Per-Tenant 獨立資料庫與混合路由](multi-service-and-tenant-db.md)。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `platform/definitions`（遷移 `4800007_dynamic_definitions.sql`）。`v0.5.1` 新增補丁遷移 `4800013_definitions_v051.sql`（MySQL 大小寫敏感校對序），並改用原生原子 UPSERT。
:::

## 多服務動態定義儲存（`platform/definitions`）

當多個微服務共用同一平台資料庫或集中式管理後台時，`platform/definitions` 讓每個服務於啟動期透過 `Publisher.PublishNamespace` 以獨立 `ServiceName` 命名空間註冊並持久化其權限、設定、功能旗標與多語系定義，各服務更新互不覆蓋，並支援雜湊比對避免無變更寫入與 `CompositeDefinitionReader` 跨服務查詢彙整。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
)

func syncDefinitions(ctx context.Context, store *defdb.Store, bundle definitions.Bundle) (definitions.PublishResult, error) {
	pub, err := definitions.NewPublisher(store, nil)
	if err != nil {
		return definitions.PublishResult{}, err
	}
	return pub.PublishNamespace(ctx, "orders-api", bundle)
}
```
