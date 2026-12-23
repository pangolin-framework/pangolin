---
title: 功能旗標（Feature Flags / features.Service）
sidebar_label: 功能旗標
description: 掌握 panGOlin「權限先於功能」安全鐵律，使用 Settings-backed Feature Flags（含 Ceiling 上限收斂）與 ScopeKinds 控管動態功能開關與階層上限。
---

> **你在架構中的位置**：`已通過 Permission 檢查 →` **`[ platform/features（Settings-backed Feature Flags 與 Ceiling 上限收斂）]`**
>
> **前置建議**：先閱讀[分層設定與 Features（Settings）](settings.mdx)（可執行 `go run ./platform-services`）與[權限與授權總覽](../security/authorization.mdx)。
>
> **相關頁面**：模型 B **SaaS Editions / Plans**（`PlanEvaluator`、跨三庫 `platform/features/database` 與 8 條管理端 HTTP API）已獨立移至 **[SaaS 方案與配額](editions-and-quotas.md)**。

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

> 本頁說明**模型 A（`features.Service`）**；若需要標準 SaaS 訂閱方案表與管理端 API，請直接前往 **[SaaS 方案與配額（模型 B）](editions-and-quotas.md)**。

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

:::warning[切勿將 `Ceiling: true` 誤用於「領域有效範圍」或「可調管理政策」]
- **領域有效範圍（Domain know-how）**：例如百分比 `0～100`、TCP Port `0～65535`，應寫在 `settings.Definition.Validate`（或模型 B 的 `FeatureDefinition.Min`／`Max`），**不是** `Ceiling`。
- **可調管理政策**：例如上傳容量 `50 MiB`、掃描逾時 `120 秒` 是管理員需要能**往上調高也能往下調低**的政策值。若你把 `50 MiB` 或 `120 秒` 寫進 `settings.Definition.Default` 並開啟 `Ceiling: true`，所有租戶都會被永久壓死在 `50 MiB`／`120 秒` 以下，永遠調不上去！這類政策請用一般 `platform/settings`（`Ceiling: false` + `DisallowUserLayer: true` + `Validate` 只驗 `> 0`）或模型 B **`PlanEvaluator`**（`Default < Edition < Tenant` 雙向可調）。
- **`Ceiling: true` 僅適用於**「下層只准更嚴格、絕不准放寬」且 `Default` 已設為真實系統上限的單調限制（例如布林總開關 `Default: true`、百分比上限 `Default: 100`）。
:::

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

## 3. 錯誤參考與生命週期歸屬

| 錯誤變數 | Code 字串 | HTTP 狀態 | 常見原因 |
|---|---|---|---|
| `features.ErrInvalid` | `"FEATURE_INVALID"` | `400` | 未知功能、型別不符或列舉值不在 `Options` 清單內 |
| `scope.ErrDenied` | `"PERMISSION_DENIED"` | `403` | 缺少前置 `Permission` 或 `ScopeKinds` 不符 |

> 模型 B（`PlanEvaluator`）的額外錯誤碼（`ErrNotFound`、`ErrFeatureDisabled`、`ErrQuotaExceeded`）與 `*sql.DB` 擁有權請見 **[SaaS 方案與配額](editions-and-quotas.md)**。

- **生命週期**：`features.Service` 本身無背景 goroutine 或需關閉的資源；Settings 持久化交給底層 Settings Provider。

---

## 下一步

- 前往 **[SaaS 方案與配額（Editions & Quotas）](editions-and-quotas.md)**，使用 `PlanEvaluator`、`platform/features/database` 與 8 條管理端 HTTP API 管理 Free / Pro / Enterprise 訂閱方案。
- 前往 **[快取與短期狀態](cache.md)**，學習如何讓業務資料快取享有完整的 Scope 隔離與併發防擊穿（Singleflight）保護。
- 回顧 **[權限與授權總覽](../security/authorization.mdx)**，進一步確認 Permission 與 Feature 在應用中的邊界配合。
