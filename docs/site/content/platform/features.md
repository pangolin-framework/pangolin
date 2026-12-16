---
title: Features、方案與配額（Feature Flags, Editions & Quotas）
description: 掌握 panGOlin「權限先於功能」安全鐵律，依照需求選擇 Settings-backed Feature Flags（含 Ceiling 上限收斂）或 SaaS Editions / Plans（PlanEvaluator、HTTP Middleware、三庫持久化與管理端 API）。
---

> **你在架構中的位置**：`已通過 Permission 檢查 →` **`[ platform/features（判斷方案功能開關／配額上限與 SaaS Editions）]`**
>
> **前置建議**：先閱讀[分層設定與 Features（Settings）](settings.mdx)（可執行 `go run ./platform-services`）與[權限與授權總覽](../security/authorization.mdx)。

---

## 1. 核心架構與「權限 vs 功能」分離原則

在多租戶 SaaS 中，最容易混為一談的兩個概念是：
- **Permission（權限）**：決定「**這個使用者**有沒有資格執行這個動作」（安全邊界）。
- **Feature／Edition（功能開關／方案配額）**：決定「**這個客戶購買的方案**開沒開這項功能、最多能建幾筆」（商業邊界）。

`platform/features` 強制執行兩條不可妥協的安全防線：
1. **先驗 Permission，失敗根本不讀設定／方案**：只要定義宣告了 `Permission`，呼叫 `Evaluate` 或 `PlanEvaluator.Resolve` 時一定先跑 `policy.Require(ctx, authz, perm, nil)`；缺權限或權威來源故障直接回絕，絕不會因為 Feature 設為 `true` 就幫使用者放行。
2. **Feature 不反向影響普通 Permission**：某個功能開關關閉，只代表該產品功能或配額不可用，絕不會修改或放寬使用者的權限判定。

### 兩套互補模型：什麼時候用哪一套？

`platform/features` 在同一個套件內提供兩種不同定位的模型，可依應用型態單獨或同時使用：

```text
                       ┌─► 模型 A：features.Service（Settings-backed Feature Flags）
                       │     讀 platform/settings（5–7 層 + ScopeKinds + Ceiling 收斂）
你的業務程式 / Middleware ┤     適合：多組織階層收斂上限、跟隨使用者／組織動態設定的開關
                       │
                       └─► 模型 B：features.PlanEvaluator（SaaS Editions / Plans）
                             讀 EditionStore（Default < Edition < Tenant 三層）
                             適合：標準 SaaS 訂閱方案表（Free / Pro / Enterprise）+ 單租戶客製覆寫 + 管理 API
```

| 比較維度 | 模型 A：`features.Service`（Settings-backed） | 模型 B：`features.PlanEvaluator`（Editions / Plans） |
|---|---|---|
| **資料來源** | `platform/settings`（支援 5–7 層繼承與快取版本收斂） | `features.EditionStore`（`MemoryEditionStore` 或三庫 `features/database`） |
| **支援型別** | `features.Boolean`、`features.Quota`（`>= 0`）、`features.Enum` | `features.Toggle`、`features.Numeric`（可負數代表無限）、`features.Selection` |
| **層級覆寫規則** | 支援 User／Org／Enterprise／Tenant／Global／Config／Default，並可用 `Ceiling: true` 防下層突破上限 | 固定三層：`Default < Edition < Tenant` 覆寫（專注方案定價與客戶例外） |
| **Scope 限制** | 支援 `Definition.ScopeKinds` 白名單 | 聚焦於 Tenant 方案與配額（綁定目前 `ScopeBinding.Ref.TenantID`） |
| **內建 Guard／HTTP** | 透過 `Service.Evaluate(ctx, key)` 取得強型別 `Value` | 內建 `RequireFeature`、`RequireQuota`、`RequireFeatureMiddleware` 與 8 條管理端 HTTP API |

---

## 2. 模型 A：Settings-Backed Feature Flags（`features.Service`）

### 強型別定義與驗證

透過 `features.New(settingsResolver, authorizer, definitions)` 註冊功能清單。每個 `features.Definition` 須指定：
- `Setting`：對應 `platform/settings` 中的設定鍵。
- `Permission`：前置必備權限碼（必填，無權限即拒絕讀取 Settings）。
- `Kind`：三種嚴格強型別之一（型別不符或未知 key 一律回傳 `features.ErrInvalid`／`FEATURE_INVALID`）。
- `ScopeKinds`（選填）：限制允許評估的 Scope Kind（留空表示接受任何已授權 Scope；不符回 `scope.ErrDenied`）。

| `Kind` | 合法 JSON 值 | 直接拒絕的非法值 | 讀取結果欄位 |
|---|---|---|---|
| `features.Boolean` | `true`／`false` | `null`、數字、字串 | `val.Boolean` |
| `features.Quota` | 非負整數（`>= 0`） | 負數、小數、`null` | `val.Quota` |
| `features.Enum` | `Definition.Options` 內列舉的字串 | 不在選項清單內的值 | `val.Enum` |

### 一般覆寫 vs 上限收斂（`Ceiling: true`）

- **一般偏好（`Ceiling: false`，預設）**：直接採用 `settings.Result.Value`（優先序最高層覆寫下層）。
- **商業／安全上限（`Ceiling: true`）**：改由 `settings.Result.Candidates` 把所有候選層（**包含 `Default`**）納入最嚴格收斂，確保 User 或子組織絕無法覆寫突破上層方案限制：

| 型別 | `Ceiling: true` 的收斂規則 | 實務提醒 |
|---|---|---|
| **Boolean** | 所有候選層**全部為 `true`** 才啟用（任一上層 `false` 即關閉） | `Default` 必須設為 `true`（允許最高上限），否則會把全部租戶關死 |
| **Quota** | 取所有候選層的**最小值**（如 Tenant=10、User=50 → 有效配額 `10`） | `Default` 須設為系統允許的最大上限值 |
| **Enum** | 依 `Options` 陣列由低到高的順序，取**最低等級**（如 `["basic", "pro"]` 中，父層 `basic` 會壓住子層 `pro`） | `Options` 必須依等級「由低至高」排列 |

### 範例：定義與評估 Settings-Backed Feature Flags

```go
package example

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/platform/features"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func evaluateSettingsBackedFeatures(
	ctx context.Context,
	resolver features.Resolver,
	authz policy.Authorizer,
) error {
	svc, err := features.New(resolver, authz, map[string]features.Definition{
		"books.limit": {
			Setting:    "books.max_count",
			Permission: "books.read",
			Kind:       features.Quota,
			Ceiling:    true,
			ScopeKinds: []string{"tenant", "org.organization"},
		},
		"books.export": {
			Setting:    "books.export_enabled",
			Permission: "books.export",
			Kind:       features.Boolean,
			Ceiling:    true,
		},
		"books.plan_tier": {
			Setting:    "books.tier",
			Permission: "books.read",
			Kind:       features.Enum,
			Ceiling:    true,
			Options:    []string{"basic", "pro", "enterprise"},
		},
	})
	if err != nil {
		return err
	}

	limit, err := svc.Evaluate(ctx, "books.limit")
	if err != nil {
		return err
	}
	exportFlag, err := svc.Evaluate(ctx, "books.export")
	if err != nil {
		return err
	}
	tier, err := svc.Evaluate(ctx, "books.plan_tier")
	if err != nil {
		return err
	}
	fmt.Printf("quota=%d export=%v tier=%s (ver=%d)\n", limit.Quota, exportFlag.Boolean, tier.Enum, limit.Version)
	return nil
}
```

---

## 3. 模型 B：SaaS 方案與配額管理（Editions / Plans）

:::tip[New in v0.4.0]
`platform/features` 內建完整的 SaaS 方案模型，搭配跨三資料庫 `platform/features/database`（遷移 `4700002_editions.sql`）與 `platform/features/http` 管理端點，讓你直接管理方案套餐、租戶訂閱與單租戶例外覆寫。
:::

### 宣告方案 Feature 目錄（`DefinitionBuilder` & `Registry`）

各模組可透過 `features.NewDefinitionBuilder()` 宣告 `Group` 與 `FeatureDefinition`，並在 `Build()` 時一次驗證群組、名稱唯一性、選項與預設值：

| `ValueKind` 常數 | 欄位與驗證規則 | 說明 |
|---|---|---|
| `features.Toggle` | `"true"` 或 `"false"` | 布林功能開關 |
| `features.Numeric` | 64 位元整數字串；支援 `Min`／`Max` 上下限與自訂 `Validator` | 配額上限；在 `RequireQuota` 中，**負數（`< 0`）代表無上限（unlimited）** |
| `features.Selection` | 必須為 `Options` 清單內的值 | 方案等級或模式選擇（例如 `"free"` / `"pro"` / `"enterprise"`） |

每個 `FeatureDefinition` 還支援：
- `DisplayNameKey`／`DescriptionKey`：對接 `platform/i18n` 多語系鍵。
- `Permission`（選填）：若有設定，所有請求範圍評估方法都會先呼叫 `policy.Require(ctx, authorizer, def.Permission, nil)`。

### 三層解析優先序與評估方法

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

## 4. 跨三庫持久化與管理端 HTTP API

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

## 5. 錯誤參考與生命週期歸屬

| 錯誤變數 | Code 字串 | HTTP 狀態 | 常見原因 |
|---|---|---|---|
| `features.ErrInvalid` | `"FEATURE_INVALID"` | `400` | 未知功能、型別不符、超出 `Min`/`Max` 或未通過 `Validator` |
| `features.ErrNotFound` | `"EDITION_NOT_FOUND"` | `404` | 指派了不存在的 `edition_id` |
| `features.ErrFeatureDisabled` | `"FEATURE_DISABLED"` | `403` | `RequireFeature`／Middleware 檢查到 Toggle 功能為關閉 |
| `features.ErrQuotaExceeded` | `"FEATURE_QUOTA_EXCEEDED"` | `403` | `RequireQuota` 檢查到 `projectedUsage > limit` |
| `scope.ErrDenied` | `"PERMISSION_DENIED"` | `403` | 缺少前置 `Permission`、`ScopeKinds` 不符或跨租戶／非 Host 操作 |

- **生命週期**：`features.Service` 與 `features.PlanEvaluator` 本身皆無背景 goroutine 或需關閉的資源；`*sql.DB` 由 Composition Root 擁有與關閉，Settings 持久化交給底層 Settings Provider。

---

## 下一步

- 前往 **[Scoped Memory Cache](cache.md)**，學習如何讓業務資料快取享有完整的 Scope 隔離與併發防擊穿（Singleflight）保護。
- 回顧 **[權限與授權總覽](../security/authorization.mdx)**，進一步確認 Permission 與 Feature 在應用中的邊界配合。
