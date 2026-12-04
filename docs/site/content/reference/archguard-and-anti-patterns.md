---
title: 架構護欄（archguard）與 AI 防禦反模式
description: 使用零依賴 go/ast 工具 tools/archguard 自動守護分層邊界、UOW 與 SoftDelete 濾鏡，並檢視常見反模式與生成專案內附 AGENTS.md。
---

:::tip[New in v0.2.0]
本頁介紹 **v0.2.0** 新增功能（不包含於 `v0.1.0`）。
:::

隨著團隊擴編與 AI 編碼代理大量參與開發，僅靠文件約定不足以防止架構漂移。`v0.2.0` 提供三層工程護欄：

1. **自動化靜態測試護欄（`tools/archguard`）**
2. **啟動期／執行期可操作錯誤訊息**（直接指出原因與修法，且 HTTP 邊界絕不外洩內部細節）
3. **CLI 專案範本預設內附 `AGENTS.md`**（`pangolin new` 自動產生專案級 AI 代理規範）

## 1. 在測試套件加入 `tools/archguard`

`tools/archguard` 基於 Go 標準 `go/ast`，零外部依賴，可直接放進專案的 `archguard_test.go` 在 `go test ./...` 中把關：

```go
package app_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func TestArchitectureGuardrails(t *testing.T) {
	violations, err := archguard.Check(archguard.Config{
		RootDir:            ".",
		ModulePath:         "example.com/myshop",
		SoftDeleteTables:   []string{"books", "orders"},
		DefinedPermissions: []string{"books.read", "books.write"}, // v0.3.0：可改傳 policyRegistry.Codes()
	})
	if err != nil {
		t.Fatalf("archguard failed: %v", err)
	}
	for _, v := range violations {
		t.Error(v.String())
	}
}
```

### 內建規則一覽

| 規則代碼 | 檢查內容 | 顯式逃生口（需附理由） |
|---|---|---|
| `LAYER_DOMAIN_PURITY` | 禁止 `domain/` 匯入 `database/sql`、`net/http`、DB driver 或 `persistence/`、`transport/` | 無（強制純淨） |
| `LAYER_APPLICATION_BOUNDARY` | 禁止 `application/` 匯入具體 DB driver 或 `transport/http` | 無 |
| `LAYER_NO_EXAMPLES_IMPORT` | 禁止 production 套件反向匯入 `examples/` | 無 |
| `UOW_NO_RAW_DB_OPEN` / `UOW_NO_BYPASS` | 禁止業務套件直接呼叫 `sql.Open`、`pgxpool.New`、`.BeginTx()` 或 `.Pool()` | `//archguard:allow-raw-sql reason=...` |
| `DATAFILTER_SOFT_DELETE_ESCAPE` | 掃描對 `SoftDeleteTables` 的 Raw SQL `SELECT`/`UPDATE` 是否漏寫 `WHERE`/`ON` `deleted_at` 條件（已剔除 SQL 註解並防堵 `SELECT deleted_at` 欄位偽裝） | `//archguard:allow-soft-delete-escape reason=...` |
| `SEED_NO_DIALECT_SQL` | 禁止在 Seed 檔案裸寫方言專屬 SQL（如 `$1` + `ON CONFLICT`、`INSERT IGNORE`、`INSERT OR IGNORE`） | `//archguard:allow-dialect-sql reason=...` |
| `PERMISSION_UNDEFINED` | （`v0.3.0` 新增）設定 `Config.DefinedPermissions`（例如 `policyRegistry.Codes()`）後，掃描 `policy.Require` 與 `.Authorize` 中的未宣告權限碼 | `//archguard:allow-dynamic-permission reason=...` |

:::tip[New in v0.3.0]
`v0.3.0` 修復了 `v0.2.0` 中 `archguard` 可被 import 別名、函式值（如 `open := sql.Open`）、SQL 註解或 `SELECT deleted_at` 投射欄位繞過的審計缺陷，強制所有逃生註解須帶非空 `reason=...`，並新增 `PERMISSION_UNDEFINED` 靜態權限碼掃描。
:::

## 2. 常見反模式速查

- **繞過 UOW 直接操作 Pool／交易**：改用 `UnitOfWorkManager.Within` + `database.Current(ctx)`。
- **把 DTO 的 `tenant_id` 當作 Owner**：改用 `database.CurrentOwner(ctx)` 或 `database.ResolveOwner(ctx, hint)`。
- **試圖用 `datafilter.Disable` 關閉 Tenant/Scope 隔離**：Tenant/Scope 屬安全邊界不可關閉；跨租戶工作須走獨立受控授權與 `ScopeBinder`。
- **樂觀鎖傳入 `expectedVersion == 0`**：改用 `domain.Versioned`（從 `1` 起算）與 `EntityMeta[T].BuildOptimisticUpdate`。
- **Raw SQL 漏加軟刪除條件**：優先使用 `database.EntityMeta[T]` 或 `persistence/bob.ContextualSoftDeleteMod`。
