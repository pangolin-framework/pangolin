---
title: Per-Tenant 獨立資料庫與混合路由（persistence/tenantdb）
sidebar_label: Per-Tenant 資料庫
description: 信封加密租戶 DSN 目錄、有界連線池快取（PoolCache）、去重遷移與種子，以及嚴格專屬庫模式的混合路由。
---

> **本篇已拆分**：原整合頁面的其他三個主題已獨立成篇——[跨服務 Context 傳遞（`transport/http/propagation`）](../security/http-propagation.md)、[動態定義儲存（`platform/definitions`）](dynamic-definitions.md)與[實體擴充欄位（`domain.ExtraProperties`）](../domain/extra-properties.md)。

:::tip[New in v0.5.0 · Updated in v0.5.1 · v0.8.0]
`v0.5.0` 新增 `persistence/tenantdb`（遷移 `4800008_tenant_databases.sql`），支援模組化單體平滑演進為獨立資料庫多租戶架構。`v0.5.1` 新增補丁遷移 `4800014_tenantdb_v051.sql`（MySQL 大小寫敏感校對序），並修補 `NewRoutingManager` 巢狀 `Required` 與 `leasedTx` 死鎖／介面轉發問題。自 `v0.8.0` 起另支援 `RequireDedicated: true` 嚴格專屬庫模式。
:::

## Per-Tenant 獨立資料庫與混合路由（`persistence/tenantdb`）

企業級 SaaS 常需「一般租戶共用共享庫、大型關鍵客戶獨享專屬 DB」的混合部署。`persistence/uow` 新增向後相容的 `ResourceResolver` 與 `NewRoutingManager`，搭配 `persistence/tenantdb` 提供完整解方：

- **信封加密 DSN 目錄**：租戶專屬連線字串經 `security/keyring` 信封加密後保存於平台庫（`4800008_tenant_databases.sql`／`4800014_tenantdb_v051.sql`），絕不於日誌或 API 外洩明文憑證。
- **有界連線池快取（`PoolCache`）**：具最大連線池上限（LRU）與閒置回收（`IdleTTL`），並保護執行中交易不會在驅逐時被強行關閉。
- **去重遷移、資料種子與嚴格專屬模式**：`MigrateAll` 與 `SeedAll` 自動依目標 DSN 去重，一次完成共享庫與所有獨立租戶庫的 Schema 升級與初始資料種入；自 `v0.8.0` 起可於 `RouterConfig` 設定 `RequireDedicated: true`，對未設定專屬庫的租戶 fail-closed 拒絕而不退回共享庫。

```go
package example

import (
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func wireTenantRouter(
	store *tdbstore.Store,
	shared dbport.Resource,
	enc keyring.EnvelopeEncryptor,
	cache *tenantdb.PoolCache,
) (uow.UnitOfWorkManager, error) {
	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: shared,
		DefaultDriver:   dbport.EnginePostgres,
		Store:           store,
		Encryptor:       enc,
		Cache:           cache,
	})
	if err != nil {
		return nil, err
	}
	return uow.NewRoutingManager(router, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
	})
}
```
