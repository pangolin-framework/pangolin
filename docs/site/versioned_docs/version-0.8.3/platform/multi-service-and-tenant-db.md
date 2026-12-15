---
title: 多服務部署、動態定義儲存與 Per-Tenant 獨立資料庫
description: 簽章跨服務 Context 傳遞、多服務共用平台 DB 命名空間隔離定義儲存、Per-Tenant 獨立／共享混合資料庫路由，以及無侵入實體擴充欄位（ExtraProperties）。
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `transport/http/propagation`、`platform/definitions`（遷移 `4800007_dynamic_definitions.sql`）、`persistence/tenantdb`（遷移 `4800008_tenant_databases.sql`）與 `domain.ExtraProperties`／`ExtensionManager`，支援模組化單體平滑演進為多服務與獨立資料庫多租戶架構。`v0.5.1` 新增補丁遷移 `4800013_definitions_v051.sql` 與 `4800014_tenantdb_v051.sql`（MySQL 大小寫敏感校對序），並修補 `propagation.Middleware` 預設 fail-closed、`NewRoutingManager` 巢狀 `Required`、`leasedTx` 死鎖／介面轉發、`definitions` 原生 UPSERT 與 `ExtraProperties` 數值／`NaN` 驗證邊界。
:::

## 1. 簽章跨服務 Context 傳遞（`transport/http/propagation`）

拆分微服務後，上游服務可透過 `propagation.NewSigner` 搭配 `&propagation.RoundTripper{Base, Signer}` 自動將當前請求的 `identity`（含管理員代入 `Actor`）、`scope`、`i18n` 語系與 `observability` Trace 資訊封裝為 `X-Pangolin-Context` 簽章標頭；下游服務透過 `propagation.Middleware`（預設 fail-closed 拒絕未帶或重複標頭的請求，並於驗證後清除原始標頭）驗證 `security/keyring`（`HS256`／`EdDSA`）簽章、60 秒短效 TTL、時鐘偏移容忍與呼叫端白名單後還原可信操作情境，杜絕偽造內部標頭。

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func newInternalClient(ring keyring.KeyRing) (*http.Client, error) {
	signer, err := propagation.NewSigner(
		ring,
		"orders-api",
		propagation.WithPurpose(propagation.PurposePropagation),
	)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport: &propagation.RoundTripper{
			Base:   http.DefaultTransport,
			Signer: signer,
		},
	}, nil
}
```

## 2. 多服務動態定義儲存（`platform/definitions`）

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

## 3. Per-Tenant 獨立資料庫與混合路由（`persistence/tenantdb`）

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

## 4. 實體擴充欄位（`domain.ExtraProperties`）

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
