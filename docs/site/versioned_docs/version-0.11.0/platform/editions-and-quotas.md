---
title: SaaS 方案與配額（Editions & Quotas）
sidebar_label: SaaS 方案與配額
description: 使用 features.PlanEvaluator、跨三資料庫 platform/features/database 與 platform/features/http 的 8 條管理端 API，管理 SaaS 訂閱方案、租戶指派與單租戶例外覆寫。
---

> **你在架構中的位置**：`已通過 Permission 檢查 →` **`[ platform/features（模型 B：SaaS Editions / Plans 與配額管理）]`**
>
> **前置建議**：先閱讀 **[功能旗標（features.Service）](features.md)** 掌握「權限先於功能」安全鐵律與模型 A／B 比較表，並搭配[分層設定（Settings）](settings.mdx)與[權限與授權總覽](../security/authorization.mdx)。

:::tip[New in v0.4.0]
`platform/features` 內建完整的 SaaS 方案模型，搭配跨三資料庫 `platform/features/database`（遷移 `4700002_editions.sql`）與 `platform/features/http` 管理端點，讓你直接管理方案套餐、租戶訂閱與單租戶例外覆寫。
:::

---

## 1. 宣告方案 Feature 目錄（`DefinitionBuilder` & `Registry`）

各模組可透過 `features.NewDefinitionBuilder()` 宣告 `Group` 與 `FeatureDefinition`，並在 `Build()` 時一次驗證群組、名稱唯一性、選項與預設值：

| `ValueKind` 常數 | 欄位與驗證規則 | 說明 |
|---|---|---|
| `features.Toggle` | `"true"` 或 `"false"` | 布林功能開關 |
| `features.Numeric` | 64 位元整數字串；支援 `Min`／`Max` 上下限與自訂 `Validator` | 配額上限；在 `RequireQuota` 中，**負數（`< 0`）代表無上限（unlimited）** |
| `features.Selection` | 必須為 `Options` 清單內的值 | 方案等級或模式選擇（例如 `"free"` / `"pro"` / `"enterprise"`） |

:::note[`Min` / `Max` / `Validator` 只放「領域有效範圍」，不放「可調管理政策」]
例如百分比 `0～100`、TCP Port `0～65535`（或在 `RequireQuota` 允許負數無上限時的 `>= -1`）屬於領域不變量，應設在 `Min`／`Max`／`Validator`；而**上傳容量 `50 MiB`、掃描逾時 `120 秒`**屬於可隨方案與營運調整的管理政策，請放進 `DefaultValue` 或各 Edition 覆寫，不要寫死成 `Max` 上限阻礙未來調整。
:::

每個 `FeatureDefinition` 還支援：
- `DisplayNameKey`／`DescriptionKey`：對接 `platform/i18n` 多語系鍵。
- `Permission`（選填）：若有設定，所有請求範圍評估方法都會先呼叫 `policy.Require(ctx, authorizer, def.Permission, nil)`。

---

## 2. 三層解析優先序與評估方法

`features.PlanEvaluator` 嚴格依 **`Default < Edition < Tenant`**（租戶單獨覆寫優先於所屬方案，再優先於定義預設值）解析功能值，並回傳包含生效來源 `Source`（`"default"` / `"edition"` / `"tenant"`）與 `EditionID` 的 `features.ResolvedFeature`：

| 方法 | 執行前提 | 行為與錯誤回傳 |
|---|---|---|
| `Resolve(ctx, name)` | 須有 `scope.Current(ctx)`；若 `def.Permission != ""` 會先驗權限 | 回傳 `ResolvedFeature` |
| `IsEnabled` / `GetNumeric` / `GetSelection` | 呼叫 `Resolve` 並核對 `Kind` | 型別不符回 `ErrInvalid` |
| `RequireFeature(ctx, name)` | 驗證 `Toggle` 必須為 `true` | 關閉時回 `features.ErrFeatureDisabled`（`403 FEATURE_DISABLED`） |
| `RequireQuota(ctx, name, projectedUsage)` | `projectedUsage >= 0`；讀取 `Numeric` 上限 | 若 `limit >= 0 && projectedUsage > limit` 回 `features.ErrQuotaExceeded`（`403 FEATURE_QUOTA_EXCEEDED`）；`limit < 0` 視為無上限 |
| `ResolveForTenant` / `GetNumericForTenant` | 傳入明確 `tenantID`（**略過使用者層級 `def.Permission` 檢查**） | 專供已完成授權的背景 Job、內部配額閘門或管理 API 檢視使用 |
| `features.RequireFeatureMiddleware(eval, name)` | 保護 HTTP Handler 的標準中介層 | 缺權限回 `403 ACCESS_DENIED`；功能關閉回 `403 FEATURE_DISABLED`（皆採 RFC 9457 `application/problem+json`） |

### 範例：定義 Editions、指派租戶方案與執行配額／Middleware 保護

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupAndUsePlans(ctx context.Context, authz policy.Authorizer, nextHandler http.Handler) (http.Handler, error) {
	// 1. 宣告 SaaS Feature 目錄（含預設值、上下限與前置權限）
	minSeats := int64(1)
	maxSeats := int64(10000)
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{
			Name:           "billing",
			DisplayNameKey: "features.billing.title",
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.export",
			Group:        "billing",
			Kind:         features.Toggle,
			DefaultValue: "false",
			Permission:   "billing.export",
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.seats",
			Group:        "billing",
			Kind:         features.Numeric,
			DefaultValue: "5",
			Min:          &minSeats,
			Max:          &maxSeats,
		}).
		Add(features.FeatureDefinition{
			Name:         "billing.tier",
			Group:        "billing",
			Kind:         features.Selection,
			DefaultValue: "free",
			Options:      []string{"free", "pro", "enterprise"},
		}).
		Build()
	if err != nil {
		return nil, err
	}

	// 2. 建立 EditionStore（正式環境改用 platform/features/database.NewStore）
	store := features.NewMemoryEditionStore()
	if err := store.UpsertEdition(ctx, features.Edition{
		ID:          "ed-pro",
		Code:        "pro",
		DisplayName: "Pro Plan",
		Features: map[string]string{
			"billing.export": "true",
			"billing.seats":  "50",
			"billing.tier":   "pro",
		},
	}); err != nil {
		return nil, err
	}
	if err := store.AssignTenantEdition(ctx, "tenant-a", "ed-pro"); err != nil {
		return nil, err
	}
	// 為特定客戶調整客製座位上限覆寫（優先序最高）
	if err := store.SetTenantOverride(ctx, "tenant-a", "billing.seats", "100"); err != nil {
		return nil, err
	}

	// 3. 建立 PlanEvaluator 並在 Use Case 檢查功能與配額
	eval, err := features.NewPlanEvaluator(reg, store, authz)
	if err != nil {
		return nil, err
	}
	if err := eval.RequireFeature(ctx, "billing.export"); err != nil {
		return nil, err
	}
	if err := eval.RequireQuota(ctx, "billing.seats", 42); err != nil {
		return nil, err
	}
	if _, err := eval.GetSelection(ctx, "billing.tier"); err != nil {
		return nil, err
	}

	// 4. 或直接以 HTTP Middleware 保護路由
	return features.RequireFeatureMiddleware(eval, "billing.export")(nextHandler), nil
}
```

---

## 3. 跨三庫持久化與管理端 HTTP API

### 資料庫遷移與 `EditionStore`（`platform/features/database`）

透過 `featuresdb.MigrationsFor(engine)` 取得對應引擎的 SQL 遷移（`4700002_editions.sql`、`4800032_editions_v051.sql`；詳見[部署資料庫遷移](../data/migrations.md)）。會在 Schema `pangolin_features` 建立四張表：
- `editions`（方案主檔：`id`、`code` 唯一、`display_name`、`description`、`updated_at`）
- `edition_features`（方案功能值：`edition_id`、`feature_name`、`feature_value`）
- `tenant_editions`（租戶所屬方案綁定：`tenant_id`、`edition_id`、`assigned_at`）
- `tenant_overrides`（租戶單項覆寫：`tenant_id`、`feature_name`、`feature_value`、`updated_at`）

### 管理權限與 HTTP 路由（`platform/features/http`）

在 `policy.NewRegistry` 加入 `policy.DefinitionProviderFunc(features.RegisterPermissions)` 即可註冊內建管理權限：
- `features.PermissionEditionsRead`（`"features.editions.read"`）
- `features.PermissionEditionsManage`（`"features.editions.manage"`）

`featureshttp.NewHandler(reg, store, eval, authz)` 會自動套用 `transport.AdminSecurityHeadersConfig()`（含 `Cache-Control: no-store`）、64 KiB JSON 上限、trailing-token 拒絕與 RFC 9457 `application/problem+json` 錯誤格式，並嚴格區分 **Host 管理員**（綁定 `tenancy.DefaultHostTenantID` `"host"` 租戶 Scope）與 **一般租戶**：

| HTTP 方法與路徑 | 所需權限 | 存取邊界 | 說明與回應 |
|---|---|---|---|
| `GET /editions/definitions` | `features.editions.read` | 任何已授權 Scope | 列出所有註冊的 `groups` 與 `definitions`（`200`） |
| `GET /editions` | `features.editions.read` | 任何已授權 Scope | 分頁列出方案（`?limit=100&offset=0`，`limit` 上限 `500`）（`200`） |
| `PUT /editions/{id}` | `features.editions.manage` | **僅限 Host 管理員** | 建立或更新方案並驗證每個 Feature 值；成功回 `200` |
| `DELETE /editions/{id}` | `features.editions.manage` | **僅限 Host 管理員** | 刪除方案及關聯設定；成功回 `204` |
| `PUT /tenants/{tenantID}/edition` | `features.editions.manage` | **Host 或該租戶本人** | 指派方案 `{"edition_id":"..."}`；成功回 `204`，方案不存在回 `404` |
| `GET /tenants/{tenantID}/features` | `features.editions.read` | **Host 或該租戶本人** | 依 `Default < Edition < Tenant` 解析回傳該租戶全部功能清單（`200`） |
| `PUT /tenants/{tenantID}/features/{name}` | `features.editions.manage` | **Host 或該租戶本人** | 設定租戶覆寫 `{"value":"..."}` 並依定義驗證；成功回 `204` |
| `DELETE /tenants/{tenantID}/features/{name}` | `features.editions.manage` | **Host 或該租戶本人** | 移除租戶覆寫，退回所屬方案或預設值；成功回 `204` |

### 完整範例：接上三庫 `EditionStore`、`PlanEvaluator` 與管理 HTTP API

```go
package example

import (
	"database/sql"
	"net/http"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/features"
	featuresdb "github.com/pangolin-framework/pangolin/platform/features/database"
	featureshttp "github.com/pangolin-framework/pangolin/platform/features/http"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupPersistentEditionsHTTP(
	db *sql.DB,
	dialect dbport.Dialect,
	authz policy.Authorizer,
) (*features.Registry, *features.PlanEvaluator, http.Handler, error) {
	// 1. 註冊管理權限碼（也可併入專案主 policy.NewRegistry）
	if _, err := policy.NewRegistry(policy.DefinitionProviderFunc(features.RegisterPermissions)); err != nil {
		return nil, nil, nil, err
	}

	// 2. 宣告方案 Feature 目錄
	reg, err := features.NewDefinitionBuilder().
		AddGroup(features.Group{Name: "catalog", DisplayNameKey: "features.catalog.title"}).
		Add(features.FeatureDefinition{
			Name:         "catalog.bulk_import",
			Group:        "catalog",
			Kind:         features.Toggle,
			DefaultValue: "false",
			Permission:   "books.write",
		}).
		Build()
	if err != nil {
		return nil, nil, nil, err
	}

	// 3. 取得引擎對應遷移 FS 並建立跨三庫 EditionStore
	_ = featuresdb.MigrationsFor(dialect.Effective().Engine)
	store, err := featuresdb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. 建立 PlanEvaluator 與管理端 HTTP Handler
	eval, err := features.NewPlanEvaluator(reg, store, authz)
	if err != nil {
		return nil, nil, nil, err
	}
	handler, err := featureshttp.NewHandler(reg, store, eval, authz)
	if err != nil {
		return nil, nil, nil, err
	}
	return reg, eval, handler, nil
}
```

---

## 4. 錯誤參考與生命週期歸屬

| 錯誤變數 | Code 字串 | HTTP 狀態 | 常見原因 |
|---|---|---|---|
| `features.ErrInvalid` | `"FEATURE_INVALID"` | `400` | 未知功能、型別不符、超出 `Min`/`Max` 或未通過 `Validator` |
| `features.ErrNotFound` | `"EDITION_NOT_FOUND"` | `404` | 指派了不存在的 `edition_id` |
| `features.ErrFeatureDisabled` | `"FEATURE_DISABLED"` | `403` | `RequireFeature`／Middleware 檢查到 Toggle 功能為關閉 |
| `features.ErrQuotaExceeded` | `"FEATURE_QUOTA_EXCEEDED"` | `403` | `RequireQuota` 檢查到 `projectedUsage > limit` |
| `scope.ErrDenied` | `"PERMISSION_DENIED"` | `403` | 缺少前置 `Permission` 或跨租戶／非 Host 操作 |

- **生命週期**：`features.PlanEvaluator` 本身無背景 goroutine 或需關閉的資源；`*sql.DB` 由 Composition Root 擁有與關閉。

---

## 下一步

- 回到 **[功能旗標（features.Service）](features.md)**，了解如何搭配 Settings 階層繼承與 `Ceiling: true` 上限收斂。
- 前往 **[快取與短期狀態](cache.md)**，學習如何讓業務資料快取享有完整的 Scope 隔離與併發防擊穿（Singleflight）保護。
- 回顧 **[權限與授權總覽](../security/authorization.mdx)**，進一步確認 Permission 與 Feature 在應用中的邊界配合。
