---
title: 架構護欄（archguard）與 AI 防禦反模式
sidebar_label: 架構護欄與反模式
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
		RootDir:                    ".",
		ModulePath:                 "example.com/myshop",
		SoftDeleteTables:           []string{"books", "orders"},
		DefinedPermissions:         []string{"books.read", "books.write"}, // v0.3.0：可改傳 policyRegistry.Codes()
		EnforceModuleContracts:     true,                                   // v0.5.0
		EnforceClockDiscipline:     true,                                   // v0.7.1：封堵生產碼繞過 kernel/clock
		EnforceTestClockDiscipline: true,                                   // v0.7.1：封堵測試碼牆鐘 time.Sleep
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
| `PAGING_CONTRACT_PURITY` | 限制 `application/paging` 僅依賴 Go 標準庫（禁止內部套件、第三方依賴、`database/sql`、`database/sql/driver` 與 `net/http`） | 無 |
| `PERSISTENCE_NO_APPLICATION_IMPORT` | 禁止 `persistence/*` 反向匯入 `application` 或 `application/paging` | 無 |
| `LAYER_NO_EXAMPLES_IMPORT` | 禁止 production 套件反向匯入 `examples/` | 無 |
| `UOW_NO_RAW_DB_OPEN` / `UOW_NO_BYPASS` | 禁止業務套件直接呼叫 `sql.Open`、`pgxpool.New`、`pgx.Connect*`、`.Begin()`、`.BeginTx()`、`.Conn()`、`.Acquire()`、`.Pool()` 或在 UOW 外直接執行 `QueryRowContext`（`v0.8.0` 補齊） | `//archguard:allow-raw-sql reason=...` |
| `DATAFILTER_SOFT_DELETE_ESCAPE` | 掃描對 `SoftDeleteTables` 的 Raw SQL `SELECT`/`UPDATE` 是否漏寫 `WHERE`/`ON` `deleted_at` 條件（已剔除 SQL 註解、防堵 `SELECT deleted_at` 偽裝，並於 `v0.8.0` 補堵 `WHERE ... OR` 恆真繞過與未過濾的 `UNION` 分支） | `//archguard:allow-soft-delete-escape reason=...` |
| `SEED_NO_DIALECT_SQL` | 禁止在 Seed 檔案裸寫方言專屬 SQL（如 `$1` + `ON CONFLICT`、`INSERT IGNORE`、`INSERT OR IGNORE`） | `//archguard:allow-dialect-sql reason=...` |
| `PERMISSION_UNDEFINED` | （`v0.3.0` 新增）設定 `Config.DefinedPermissions`（例如 `policyRegistry.Codes()`）後，掃描 `policy.Require` 與 `.Authorize` 中的未宣告權限碼 | `//archguard:allow-dynamic-permission reason=...` |
| `I18N_KEY_MISSING` | （`v0.4.0` 新增）設定 `Config.DefinedI18nKeys` 後，靜態掃描缺失的多語系翻譯鍵 | `//archguard:allow-dynamic-i18n reason=...` |
| `MODULE_BRIDGE_ISOLATION` | （`v0.5.0` 新增）防止可選模組（如 `objecttags`、`objectversioning`）在獨立橋接包以外直接耦合其他選用模組 | 無 |
| `MODULE_CONTRACT_MISSING` | （`v0.5.0` 新增，`EnforceModuleContracts: true`）`modules/<name>/` 有 Go 程式卻未定義實作 `ModuleMetadata() module.Metadata` 的型別，防堵「只切資料夾不寫模組契約」 | 無 |
| `MODULE_UNREGISTERED` | （`v0.5.0` 新增，`EnforceModuleContracts: true`）定義了 `ModuleMetadata()` 卻從未透過 `module.Of[...]` 註冊，也未在模組套件外以 `&m.Module{}` 作為根模組組裝（如 `StartRoot`、`ForRoot` 的 `[]any`） | `//archguard:allow-unregistered-module reason=...`（僅限刻意的選用／條件啟用模組） |
| `MODULE_PRIVATE_IMPORT` | （`v0.5.0` 新增，`EnforceModuleContracts: true`）禁止跨模組直接 import 他模組私有子套件（僅允許 `contracts` 或公開契約），並禁止外部直接 import 模組的 `infrastructure/` 或 `database/` | 無 |
| `MODULE_PRIVATE_PORT_EXPORT` | （`v0.5.0` 新增，`EnforceModuleContracts: true`）禁止 `Export(...)` 匯出來自 `infrastructure/`、`database/`、`internal/` 的轉接器型別，或名稱為 `*Repository`／`*DAO` 的持久化 Port；`contracts/` 內的公開介面（如 `contracts.ObjectStore`）不受限制 | 無 |
| `CLOCK_NO_DIRECT_WALL_CLOCK` | （`v0.7.1` 新增，`EnforceClockDiscipline: true`）禁止生產碼直接呼叫 `time.Now`、`time.Since`、`time.Until`（含 import 別名與函式值別名） | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_DIRECT_SLEEP_OR_TIMER` | （`v0.7.1` 新增，`EnforceClockDiscipline: true`）禁止生產碼直接呼叫 `time.Sleep`、`time.After`、`time.AfterFunc`、`time.NewTimer`、`time.NewTicker`、`time.Tick` | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_INLINE_SYSTEM_CLOCK` | （`v0.7.1` 新增，`EnforceClockDiscipline: true`）禁止在業務邏輯內私建 `clock.System()` 或傳字面 `nil` 給 `clock.Effective(nil)`／`clock.EffectiveTimer(nil)`／`clock.Func(nil)`（組裝層 `cmd/`、`bootstrap/` 與 `kernel/clock` 自身除外） | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_SQL_WALL_CLOCK` | （`v0.7.1` 新增，`EnforceClockDiscipline: true`）掃描 Go 內嵌 SQL DML 字串中的 `NOW()`、`CURRENT_TIMESTAMP`、`DATETIME('now')`、`UNIXEPOCH()` 等資料庫牆鐘函式（自動排除 DDL `DEFAULT` 定義） | `//archguard:allow-sql-wall-clock reason=...` |
| `TEST_NO_WALL_CLOCK_WAIT` | （`v0.7.1` 新增，`EnforceTestClockDiscipline: true`）禁止測試檔案（`*_test.go`）使用未標註的 `time.Sleep`／`time.After` 牆鐘等待，強制改用 `*clock.Fake` 或通道同步 | `//archguard:allow-test-wait reason=...`（僅限真實 OS 逾時或外部 Broker I/O 等待） |
| `AI_MODULE_ISOLATION` | （`v0.9.0` 新增）強制 `modules/ai`、`modules/aitools`、`modules/aiagent`、`modules/aiworkspace`、`modules/mcp` 與 `transport/http` 的單向依賴隔離，防止模型 SDK 或核心傳輸層反向耦合 | 無 |
| `MAIL_MODULE_ISOLATION` | （`v0.12.0` 新增）強制核心層不可 import `modules/mail*`、僅 `platform/mail/gomail` 可 import `github.com/wneessen/go-mail`、`modules/mail` 與 `modules/mailtemplate` 保持解耦，且僅 `*/http` 可 import `transport/http` | 無 |

:::tip[New in v0.7.1]
`pangolin new` 生成專案自 `v0.7.1` 起預設於 `archguard_test.go` 同時開啟 `EnforceModuleContracts: true`、`EnforceClockDiscipline: true` 與 `EnforceTestClockDiscipline: true`，並在 `AGENTS.md` 與 `.github/copilot-instructions.md` 納入強制使用 `kernel/clock` 注入的規則。詳見[時鐘與時間控制（Clock DI）](../fundamentals/clock.md)。
:::

## 2. 常見反模式速查

- **反模式 #0 — 把 panGOlin 當一般 Go 工具函式庫，只切資料夾不實作模組契約**：不可把新業務塞進 `internal/` 或在 `main.go` 手動 `NewRepo`/`NewService` 硬串；一律使用 `pangolin module add <name> --preset service` 或於 `modules/<name>/module.go` 實作 `ModuleMetadata()`、`DependsOn()`、`Configure()` 並掛進 `modules/registry.go`，且絕不 `Export` 私有 Repository。
- **繞過 UOW 直接操作 Pool／交易**：改用 `UnitOfWorkManager.Within` + `database.Current(ctx)`。
- **把 DTO 的 `tenant_id` 當作 Owner**：改用 `database.CurrentOwner(ctx)` 或 `database.ResolveOwner(ctx, hint)`。
- **試圖用 `datafilter.Disable` 關閉 Tenant/Scope 隔離**：Tenant/Scope 屬安全邊界不可關閉；跨租戶工作須走獨立受控授權與 `ScopeBinder`。
- **樂觀鎖傳入 `expectedVersion == 0`**：改用 `domain.Versioned`（從 `1` 起算）與 `EntityMeta[T].BuildOptimisticUpdate`。
- **Raw SQL 漏加軟刪除條件**：優先使用 `database.EntityMeta[T]` 或 `persistence/bob.ContextualSoftDeleteMod`。
- **在業務程式或 SQL 中硬寫 `time.Now()`、`time.Sleep()`、`NOW()`**：一律改由建構子注入 `clock.Clock`／`clock.TimerClock`（見[時鐘與時間控制](../fundamentals/clock.md)），測試使用 `*clock.Fake`（推薦 `clock.NewSentinelFake()`）與 `Advance(...)`。

:::tip[New in v0.9.0]
開發期間可另行執行非阻塞的靜態中介順序警告檢查：`pangolin middleware-check -dir .`（或直接呼叫 `tools/archguard.CheckMiddlewareOrder`）。此工具與 `archguard.Check` 的 `Violation` 完全分流，單獨出現順序警告時結束碼為 `0`，不會自動改寫程式碼，也不進入啟動或請求執行期。首版規則包含 `MW_ORDER_RATELIMIT_BEFORE_CLIENT` 與 `MW_ORDER_FEATURE_BEFORE_PROPAGATION`，無法解析或型別不足的套件會列於 `Unanalyzed` 而不誤報。完整順序表與組裝指南見 [HTTP Middleware 組裝與 DI 綁定](../security/http-middleware.md)。
:::


---

## 3. AI 鐵籠模式與外部裁判（`EnforceAppArchitecture` & `pangolin check`）

`v0.10.0` 新增應用程式級硬鎖規則並由外部 CLI **`pangolin check [--json]`**（已整合進 `pangolin doctor` 與 `.githooks/pre-commit`）強制執行：

- `APP_NO_SHADOW_PACKAGES`：僅允許核准骨架目錄（`cmd/*`、`foundation`、`internal/app`、`internal/devidp`、`contracts`、`modules/*`）；starter `books` 已遷至 `modules/books/`。
- `APP_ENTRYPOINT_INTEGRITY`：禁止 `cmd/` 直接匯入或開啟資料庫；`cmd/api/main.go` 須呼叫 `app.Run` / `runtime.StartRoot`。
- `HTTP_NO_UNBOUNDED_MUX_OR_SERVE`：禁止業務套件直接呼叫 `http.ListenAndServe*`、`http.DefaultServeMux`、`http.Handle*`。
- `GOMOD_NO_COMPETING_STACK`：阻擋私引平行 ORM / Router / Config（可於 `pangolin.json` 顯式列例外）。
- `DIRECTIVE_BUDGET_LOCK`：預設 `EnforceZeroEscapeBudget: true`（未核准之 `//archguard:allow-*` 配額為 `0`）。
- `AUTHZ_NO_RBAC_BYPASS` & `AUTHZ_ENDPOINT_REQUIRES_POLICY`：攔截 `IsAdmin` / `HasRole` 與角色字串比對，要求所有 `transport/*Endpoint`（含 `CommandEndpoint`、`QueryEndpoint`、`TypedQueryEndpoint`、HTML、SSE 與串流端點）顯式傳入 `WithPermission`、`WithPublicEntry` 或 `WithEntry`。
- `CheckArchguardTestIntegrity`：若專案根目錄 `archguard_test.go` 被刪除、加上 `//go:build ignore`、呼叫 `t.Skip*` 或關閉必要旗標，立即回報 `ARCHGUARD_TAMPERED`。

:::tip[非阻斷授權設計建議（`CheckAuthzDesign`）]
`pangolin check` 與 `pangolin doctor` 亦會執行非阻斷的 `archguard.CheckAuthzDesign`，若在 `modules/*` 偵測到硬寫且未委派 `policy` 的 `ScopeProvider.Authorize`、`hierarchy.ProviderConfig.AuthorizeFunc` 或 `external.ProviderConfig.CustomAuthorizeEscapeHatch`，會輸出 `[ADVISORY][AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY]`（JSON 模式位於 `"advisories"`），**預設結束碼仍為 `0`**，不會觸發 `DIRECTIVE_BUDGET_LOCK`；若團隊希望在 CI 嚴格阻斷，可在 `pangolin.json` 的 `archguard` 設定 `"strictAuthzDesign": true`。
:::
