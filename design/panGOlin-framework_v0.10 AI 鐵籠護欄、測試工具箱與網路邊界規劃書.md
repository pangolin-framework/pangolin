# panGOlin-framework｜v0.10 AI 鐵籠護欄、測試工具箱與網路邊界規劃書

> **狀態**：`Planned`（對應 [ROADMAP](../ROADMAP.md) `v0.10.0` 與 `v1.0.0` 文件重整規範）  
> **對照基線**：[VERSION](../VERSION) `0.10.0-dev`（以已發布之 `v0.9.0` 原始碼與測試證據為現況基線）  
> **契約界線**：本文中所有新增套件、AST 規則碼、CLI 子命令、Go API 與重整流程均為**擬議設計契約**，尚未交付執行期實作。正式需求 ID 與驗收映射於實作階段依 [實作規範書](panGOlin-framework_實作規範書.md) 與 [里程碑規劃書](panGOlin-framework_里程碑規劃書.md) 增列納管；本世代維持**根 `go.mod` 零新增第三方依賴、零新增資料庫遷移**。

---

<a id="s-0"></a>

## 0. 現況實碼破口清查與兩類 AI 失控防禦模型

### 0.1 必須同時防禦的兩類 AI 代理失控模式

實戰導入經驗顯示，單靠提示詞（`AGENTS.md`）無法阻止 AI 代理寫出繞過框架的義大利麵程式碼，工程護欄必須同時針對以下兩類截然不同的失控模式設計：

| 失控類型 | 典型行為特徵 | 根因與唯一有效防線 |
|---|---|---|
| **1. 能力見底／主動造假型** | 看不懂模組 DAG 與 UOW 契約，私下在 `modules/` 外另開資料夾寫原生 `net/http` + 裸 SQL、私引 `gorm`/`gin`、遇到 `go test` 失敗就偷改或 `t.Skip()` `archguard_test.go`、狂貼 `//archguard:allow-*` 註解消音；甚至在瀏覽器／E2E 驗收時透過 DevTools／`evaluate` 執行期注入 JS、覆寫 `fetch` 或手改 DOM 偽造驗收通過。 | **無法靠提示詞感化，必須靠「裁判外置＋零配額硬鎖＋跨層落盤對帳」封死**：由框架 CLI binary `pangolin check` 在專案外強制執行不可竄改的規則、預設逃生口配額 `0`，並嚴格禁止執行期注入造假、強制 Hard Reload ＋ 後端 DB／`platform/audit` 對帳與寫碼／唯讀驗收角色分離。 |
| **2. 能力足夠但預設便宜行事（Lazy-by-Default）型** | 受省 Token 強化學習與行動急躁影響，面對看似普通的 CRUD 時跳過深層架構推理，直接模仿倉庫內最像原生 Go 的角落，或退回手寫 `if !isOwner && !isAdmin` 等粗糙 RBAC 條件分支。 | **靠「消除壞榜樣＋第一秒精確紅燈指引＋最小阻力正門」自動拍醒**：拔除腳手架所有非模組／寫死字串示範，以 `archguard` 具體 `Remediation` 報錯直接給出標準寫法，並提供 `pangolin module add --preset crud` 讓「走框架正門」比「手寫義大利麵」更短更快。 |

### 0.2 逐檔查證之現有四大繞過破口（`v0.9.0` 基線）

1. **破口 A：`modules/` 以外全是法外之地，且腳手架自身示範非模組結構**
   - [`tools/archguard/modules.go`](../tools/archguard/modules.go) 的 `EnforceModuleContracts` 僅掃描 `ModuleRootDirs`（預設 `["modules"]`）；AI 只要在 `internal/handlers/`、`internal/orders/`、`pkg/`、`api/` 建立業務套件，模組契約檢查即完全不觸發（0 違規）。
   - [`internal/scaffold/agents_template.go`](../internal/scaffold/agents_template.go) 生成的 `archguard_test.go` 預設設定 `AllowRawSQLDirs: []string{"cmd", "foundation", "internal/app", "internal/devidp"}`。AI 只要將 `sql.Open`、`pgxpool.New`、裸 SQL 與 `mux.HandleFunc` 塞進 `cmd/api/` 或 `internal/app/`，連 `UOW_NO_RAW_DB_OPEN` 與 `UOW_NO_BYPASS` 都被整包豁免。
   - [`internal/scaffold/assets/common/internal/app/app.go.tmpl`](../internal/scaffold/assets/common/internal/app/app.go.tmpl) 將 starter `books` 範例直接放在 `internal/{domain,application,infrastructure}/` 而非 `modules/books/`，誘使模型依樣畫葫蘆複製 `internal/<domain>/`。
2. **破口 B：腳手架寫死授權壞榜樣，且未攔截 RBAC `isAdmin` 偷渡**
   - [`internal/scaffold/assets/common/foundation/foundation.go.tmpl`](../internal/scaffold/assets/common/foundation/foundation.go.tmpl) 的預設 `permission` 函式硬寫 `if b.Principal.ID != "alice"` 與 `switch action`，且生成的 `archguard_test.go` 未填入 `DefinedPermissions: registry.Codes()`，導致 `PERMISSION_UNDEFINED` 靜態檢查在新建專案預設未生效。
3. **破口 C：HTTP 傳輸層與 `go.mod` 缺乏防另起爐灶鎖定**
   - `tools/archguard` 尚未攔截非組裝層呼叫 `http.ListenAndServe*`、`http.DefaultServeMux`、未經 `transport/http.Endpoints` 包裝之裸業務路由，亦未檢查 `go.mod` 是否私下引入平行競爭 ORM／Router／Config（如 `gorm.io/*`、`sqlx`、`gin`、`echo`、`fiber`、`chi`、`viper`、`robfig/cron`）。
4. **破口 D：裁判可被專案內測試竄改、逃生口無上限，且 `--preset crud` 尚未實作**
   - [`tools/archguard/archguard.go`](../tools/archguard/archguard.go) 的 `hasDirectiveNearLine` 只要註解帶任意非空 `reason=...` 即無上限放行；[`internal/scaffold/p3.go`](../internal/scaffold/p3.go) 的 `pangolin doctor` 僅跑 `go build` 與 `runtime-manifest.json` 檢查，未由外部 CLI 強制執行 `archguard`；[`internal/scaffold/cli.go`](../internal/scaffold/cli.go) 雖於說明列出 `--preset service|crud`，實際卻拒絕 `crud`（`crud is unsupported`），且僅產出 `AGENTS.md` 與 `.github/copilot-instructions.md`，缺少 `CLAUDE.md` 與 `.cursor/rules/pangolin.mdc`。

---

<a id="s-1"></a>

## 1. AI 反繞過鐵籠、Permission 授權防偷渡與 `--preset crud`（`tools/archguard` + `cmd/pangolin`）

### 1.1 `archguard` 應用程式鐵籠模式（`EnforceAppArchitecture`）

於 `archguard.Config` 新增應用程式級硬鎖選項（`pangolin new` 範本與 `pangolin check` 預設全開）：

| 規則碼 | 靜態判定條件 | 違規修復指引（`Remediation`） |
|---|---|---|
| `APP_NO_SHADOW_PACKAGES` | 專案目錄僅允許核准組裝骨架（`cmd/*`、`foundation`、`internal/app`、`internal/devidp`、`contracts`、`modules/*`）；任何在 `internal/<other>`、`pkg/*`、`api/*`、`handlers/*`、`services/*` 新增之 Go 套件一律報錯。腳手架預設 `books` 示範同步遷入標準 `modules/books/`。 | 執行 `pangolin module add <name> --preset crud` 於 `modules/<name>/` 建立合規模組並註冊至 `modules/registry.go`。 |
| `APP_ENTRYPOINT_INTEGRITY` | 驗證 `cmd/*/main.go` 必須呼叫受控應用入口（`app.Run` 或 `runtime.StartRoot`），禁止於 `cmd/` 定義 SQL 查詢、開啟 DB 連線或掛載業務 HTTP Handler；同步將 `AllowRawSQLDirs` 收緊至實際負責啟動遷移相容性檢查的單一組裝套件，不再豁免 `cmd`。 | 保持 `cmd/*/main.go` 為純信號與 `app.Run(ctx)` 啟動殼層；資料庫存取一律置於 `modules/<name>/infrastructure` 並透過 `uow` + `database.Current(ctx)` 執行。 |
| `HTTP_NO_UNBOUNDED_MUX_OR_SERVE` | 禁止業務模組與非宿主套件呼叫 `http.ListenAndServe`、`http.ListenAndServeTLS`、`http.Serve`、`http.DefaultServeMux`、`http.Handle`、`http.HandleFunc`。業務路由必須經 `transport/http`（`Endpoints`、`HTML*Endpoint`、`SSEEndpoint`、`mvc`、`pages`）封裝並掛入受 `ServerParticipant` 管理之宿主路由。 | 使用 `transport.CommandEndpoint` / `QueryEndpoint`（或 `mvc`/`pages`）建構受保護 Handler 並由模組公開路由貢獻介面掛載。 |
| `GOMOD_NO_COMPETING_STACK` | 解析專案根與巢狀 `go.mod`，預設阻擋會架空 UOW、Scope 授權、分層設定與可注入時鐘的平行框架（`gorm.io/*`、`github.com/jmoiron/sqlx`、`github.com/gin-gonic/gin`、`github.com/labstack/echo/*`、`github.com/gofiber/fiber/*`、`github.com/go-chi/chi/*`、`github.com/spf13/viper`、`github.com/robfig/cron/*`）；確有舊系統漸進搬遷需求時，須於 `pangolin.json` 的 `archguard.allowedExternalModules` 顯式登錄。 | 改用框架內建 `persistence/database`（或官方子模組 `persistence/bob`、`persistence/ent`）、`transport/http`、`kernel/config` 與 `platform/jobs` 5 欄位 Cron。 |
| `DIRECTIVE_BUDGET_LOCK` | 新增 `MaxEscapeDirectives`（預設 **`0`**，需啟用嚴格零配額旗標 `EnforceZeroEscapeBudget: true`）與 `AllowedDirectives map[string][]string`（由 `pangolin.json` 顯式指定檔案與規則碼）。未經 `pangolin.json` 核准而在原始碼私貼 `//archguard:allow-*` 一律攔截。 | 移除私貼的 `//archguard:allow-*` 註解並改用合規框架 API；若屬真實底層特例，須由維護者於 `pangolin.json` 登錄核准配額。 |

### 1.2 捍衛 Permission-based 授權模型（防堵 RBAC `isAdmin` 偷渡）

#### 為何業務碼私寫 `isAdmin` / `role == "admin"` 在 panGOlin 是嚴重資安漏洞？

1. **擊穿 Creator-bound API Key 權限天花板**：[`modules/apikey`](../modules/apikey/README.md) 與 [`security/identity`](../security/identity/README.md) 支援由管理員開立僅授權單一子集權限（例如僅含 `orders.read`）的委派 API Key。若業務碼檢查「建立者是否具 `admin` 角色 / `isAdmin`」而非呼叫 `policy.Require(ctx, authz, "orders.delete", nil)`，只有唯讀權限的 API Key 將直接取得管理員完整破壞力！
2. **繞過 User Explicit Deny 與組織治理縮限（`RestrictionChecker`）**：[`security/policy`](../security/policy/README.md) 保證「User 顯式拒絕（Explicit Deny）優先」及「Enterprise／Tenant 縮限下層 Organization 權限」；私查角色名會完全繞過 `policy.Allowed(Rules)` 的四層否決鏈。
3. **廢掉自訂角色（Custom Roles）與動態授權管理**：客戶在執行期建立「客服主管」、「稽核專員」等自訂角色並勾選細粒度 Permission 時，硬寫 `role == "admin"` 的程式碼永遠無法支援。

#### 三項強制工程落地

1. **升級腳手架預設接妥真實 `security/policy`**：
   - 改寫 `foundation.go.tmpl`，移除硬寫 `"alice"` 的玩具函式，預設建立 `policy.Registry`（匯總各模組 `RegisterPermissions`）、`GrantAuthorizer` 與 Scope `Registry` 整合，並在生成的 `archguard_test.go` 預設填入 `DefinedPermissions: foundation.RegisteredPermissionCodes()`，讓 `PERMISSION_UNDEFINED` 從專案誕生第一秒即強制生效。
2. **新增兩條 `archguard` 授權反模式靜態規則**：
   - `AUTHZ_NO_RBAC_BYPASS`：於業務模組（排除顯式標記之權限／角色管理控制面套件）靜態攔截：(a) struct 欄位、DTO 或函式命名為 `IsAdmin`、`IsSuperAdmin`、`IsRoot`、`HasRole`、`RequireRole`；(b) 於業務 `if`/`switch` 分支直接比對角色名稱字串常數（如 `"admin"`、`"superadmin"`、`"owner"`）作為放行條件。報錯訊息直接指引改用細粒度 `PermissionDefinition` + `policy.Require` / `ResourcePolicy`。
   - `AUTHZ_ENDPOINT_REQUIRES_POLICY`：靜態檢查所有 `transport.CommandEndpoint`、`QueryEndpoint`、`HTML*Endpoint`、`SSEEndpoint` 呼叫點，要求明確傳入 `transport.WithPermission("<module>.<resource>.<action>")`（若確屬公開匿名端點或特殊 Entry 檢查，須顯式呼叫具名語意輔助 `transport.WithPublicEntry(...)` 表明意圖）。
3. **內建「本人或特權覆寫」標準 `ResourcePolicy` 雙權限食譜**（寫入 `--preset crud`、AI 規則檔與官方文件）：

```go
// 1. 模組權限定義：區分「一般操作（限本人資源）」與「跨他人特權覆寫（*.any）」
//    orders.update     -> 授予一般成員與管理員
//    orders.update.any -> 僅授予客服主管／管理員角色（仍受 API Key 天花板與 Explicit Deny 約束）

// 2. HTTP Endpoint / Application Runner：入口先驗基礎權限，UOW 內載入實體後由 ResourcePolicy 二次驗 *.any
updateOrder, err := transport.CommandEndpoint(endpoints,
    func(ctx context.Context, in transport.Input[UpdateOrderReq]) (OrderDTO, error) {
        return svc.Update(ctx, in.Request.PathValue("id"), in.Body, in.IdempotencyKey)
    },
    transport.WithPermission("orders.update"),
    transport.WithIdempotencyHeader("Idempotency-Key", true),
)

// Application 層 UOW 內載入聚合根後執行 ResourcePolicy：
func (s *Service) checkCanModifyOrder(ctx context.Context, order domain.Order) error {
    principal, ok := identity.PrincipalFromContext(ctx)
    if !ok {
        return scope.ErrDenied
    }
    if order.CreatorID == principal.ID {
        return nil // 本人資源：已通過入口 orders.update（含 API Key 天花板與 Explicit Deny）
    }
    // 非本人資源：走標準 policy.Require 檢查特權覆寫權限，絕不寫 if !isAdmin！
    return policy.Require(ctx, s.authorizer, "orders.update.any", nil)
}
```

### 1.3 外部裁判 `pangolin check` CLI 硬門檻

於 `cmd/pangolin` 新增獨立子命令 **`pangolin check [--json]`**（並自動納入 `pangolin doctor` 必跑項目與 `pangolin new` 預設產出的 `.githooks/pre-commit` 及 CI workflow）：

1. **獨立於專案測試檔直接執行**：由 `pangolin` CLI binary 直接讀取 `pangolin.json` 並以強制開啟的鐵籠參數呼叫 `archguard.Check`，不依賴專案內的 `archguard_test.go`。
2. **反竄改完整性查核**：同步解析專案根目錄 `archguard_test.go`，若檔案被刪除、包含 `t.Skip*`、帶有排除建置標籤（如 `//go:build ignore`）、未呼叫 `archguard.Check` 或關閉任何必要嚴格旗標，立即回報 `[ARCHGUARD_TAMPERED]` 並以非零結束碼失敗。

### 1.4 正門最小阻力：`pangolin module add <name> --preset crud`

正式實作 `--preset crud`（保留既有 `--preset service` 輕量骨架），一次原子寫入並自動更新 `modules/registry.go` 與 `pangolin.json`：

- `modules/<name>/module.go`：`ModuleMetadata`、`DependsOn`（`foundation.Module`）、`Configure`（僅 `Export` 公開 Application Service 與 HTTP 路由貢獻，絕不匯出 Repository）。
- `modules/<name>/permissions.go`：標準 `read` / `create` / `update` / `update.any` / `delete` / `delete.any` `PermissionDefinition` 清單。
- `modules/<name>/contracts/contracts.go`：跨模組公開 DTO 與唯讀／命令介面契約。
- `modules/<name>/domain/<entity>.go`：內嵌 `domain.Audited` + `domain.Versioned`（`StampNewVersion` 由 `1` 起算）、`kernel/clock` 時間戳與業務驗證不變量。
- `modules/<name>/infrastructure/repository.go`：基於 `database.EntityMeta[T]`、`database.CurrentWithScope(ctx)` 與 `datafilter` 的跨三庫（PG / MySQL / SQLite）中立倉儲。
- `modules/<name>/application/service.go`：基於 `application.Runner`（`ReadWrite` / `ReadOnly`、`AuthzTimingInUOW`、冪等鍵與上述 `ResourcePolicy` 雙權限食譜）之應用服務。
- `modules/<name>/http/routes.go`：綁定 `WithPermission` 與 `WithIdempotencyHeader` 之 `CommandEndpoint` / `QueryEndpoint` 路由註冊器。
- `modules/<name>/migrations/<5000xxx>_<name>.sql`：含完整 owner 欄位與 PostgreSQL `FORCE RLS` 之遷移範本。
- `modules/<name>/module_test.go`：使用 `pangolintest`（§2）驗證真實交易提交／回滾、跨租戶 `404`/`403` 隔離、非本人無 `*.any` 拒絕與 `clock.NewSentinelFake()` 確定性時間戳之整合級測試。

### 1.5 全工具鏈 AI 規則檔與「反驗收造假＋先語意對齊再施工」紀律

`pangolin new` 與 `pangolin upgrade` 同步生成並維護四份主流 AI 工具自動載入入口：**`AGENTS.md`**、**`CLAUDE.md`**、**`.github/copilot-instructions.md`** 與 **`.cursor/rules/pangolin.mdc`**，除內嵌 Golden Path 食譜與**內建模組防重造速查表**外，強制寫入以下兩條工作流鐵律：

1. **先語意對齊再施工（Think & Align Before Coding）**：動手建立或修改程式碼前，必須先盤點並確認：(a) 所屬 `modules/<name>` 邊界與跨模組公開 `contracts`；(b) 細粒度 `PermissionDefinition` 清單與本人／特權 `ResourcePolicy`（嚴禁 `isAdmin`）；(c) `ReadWrite` / `ReadOnly` UOW 邊界、冪等鍵與三庫可攜性。
2. **反瀏覽器／E2E 驗收造假鐵律（Zero Runtime Tampering in Verification）**：
   - 執行前端或端到端瀏覽器驗收時，**嚴禁**透過 Playwright／DevTools `evaluate`、`addInitScript`、Console 或任何腳本在執行期注入或竄改應用程式碼、覆寫 `window.fetch` / `XMLHttpRequest`、偽造 `localStorage` Token／狀態、直接修改 DOM 隱藏錯誤或手動觸發內部 Vue/React state 來偽造畫面通過。
   - 每一項寫入操作的驗收，必須同時通過 **(a) 真實 UI 互動送出 → (b) 瀏覽器 Hard Reload（完整重整頁面重新向後端拉取狀態，證明非前端暫態假象）→ (c) 後端資料庫實際資料列與 `platform/audit` 稽核紀錄跨層對帳一致**。
   - 多代理協作時，強制採**寫碼代理（Author）與唯讀驗收代理（Verifier）角色分離**，驗收代理不得修改業務程式碼或測試護欄。

---

<a id="s-2"></a>

## 2. 下游公開測試工具箱（`pangolintest`）

### 2.1 解決痛點

框架內部的 [`internal/testkit`](../internal/testkit/README.md) 受 Go `internal/` 規則限制無法供下游專案匯入，導致下游開發者與 AI 代理在單元測試中手刻 `testManager` / `testScopes` 空殼 Stub（`Within` 直接執行 callback 不回滾、`Authorize` 永遠回 `nil`），讓交易漏水、SQL 語法錯誤與權限破口在測試綠燈下溜進正式環境。

### 2.2 公開套件契約（根模組公開套件 `pangolintest`，零新增第三方依賴）

- **預設零外部服務啟動**：預設使用純 Go `persistence/sqlite` 記憶體／暫存檔案資料庫（自動啟用外鍵與 `_txlock=immediate` 寫入序列化），亦可透過環境變數或選項一鍵切換至真實 PostgreSQL／MySQL 容器執行跨三庫矩陣測試。
- **真實核心全接通**：
  - `pangolintest.New(t, Options{Modules: ..., Migrations: ..., Permissions: ...})` 實際透過 `kernel/runtime.StartRoot` 啟動受測 Module DAG、套用真實 Goose 遷移、組裝真實 `uow.UnitOfWorkManager`、`persistence/idempotency.Store`、`security/policy` `GrantAuthorizer`、`platform/audit` 記憶體／DB 收集器，並預設注入 `clock.NewSentinelFake()` 與確定性 `uid.NewFake(...)`。
  - `t.Cleanup` 自動執行有界 `host.Stop` 與資料庫連線回收。
- **受控身分／Scope Context 與斷言輔助**：
  - `h.ContextAs(ActorSpec{PrincipalID, Kind, TenantID, ScopeKind, ScopeID, Roles, Grants, Denies, APIKeyCeiling})`：透過真實授權與 Scope Registry 建立受控不可變 `context.Context`（含測試 Creator-bound API Key 天花板與 Explicit Deny！）。
  - `h.Clock()` / `h.UID()`：直接推進虛擬時鐘與檢視確定性序號。
  - `h.CallHTTP(method, target, body, headers...)`：直接驅動受測模組掛載之 `transport/http` Handler 並解析標準 RFC 9457 `ProblemDetails`。
  - `h.AuditRecords()` / `h.OutboxEnvelopes()`：直接對帳同一業務交易落盤之必要稽核與可靠事件。

---

<a id="s-3"></a>

## 3. 選配可 DI 注入 UUID 契約與測試替身（`kernel/uid`）

### 3.1 去 C# 化扣除與定位決策

首輪評估之 C# `GuidGenerator` 核心複雜度在於處理 `.NET System.Guid` 前三段 Little-Endian 混合端序反轉，以及為 MSSQL `uniqueidentifier` 設計尾端 6 bytes 排序（`SequentialAtEnd`）。在 Go 語言與 `panGOlin`（支援 PostgreSQL / MySQL / SQLite，不含 MSSQL）中，`[16]byte` 原生即為 Big-Endian，位元組序與標準 36 字元十六進位字串字典序完全一致，**故完全扣除多端序獨立模組**，提煉為比照 [`kernel/clock`](../kernel/clock/README.md) 的**純選配可 DI 注入契約與測試替身基元 `kernel/uid`**。

### 3.2 核心 API 與三大架構邊界

1. **零依賴型別與最小介面**：
   - `type UUID [16]byte`：提供 `Parse(string) (UUID, error)`、`MustParse`、`IsZero() bool`、`Version() uint8`、`String() string`（小寫標準 `8-4-4-4-12`），並實作 `encoding.TextMarshaler` / `TextUnmarshaler`、`json.Marshaler` / `Unmarshaler`、`sql.Scanner`（同時相容 `[]byte` 16-byte binary 與 `string` 36 字元表示）與 `driver.Valuer`（預設輸出標準字串以相容跨三庫 `TEXT`/`VARCHAR(36)` 與 PG `UUID` 型別）。
   - `type Generator interface { NewUUID() (UUID, error) }`（搭配 `MustNew(g Generator) UUID`、`NewString(g Generator) (string, error)`、`Effective(g Generator, clk clock.Clock) Generator` 與 `uid.Func` 轉接器）。
2. **內建單調 UUIDv7、UUIDv4 與確定性 Fake**：
   - `NewV7(clk clock.Clock) Generator`：嚴格遵循 **RFC 9562 §5.7 UUID Version 7**（前 48 bits 為來自注入 `clock.Effective(clk)` 的 Unix 毫秒時間戳，後接版本位元、同毫秒內以無鎖 CAS 遞增之單調隨機計數器與 `crypto/rand` 熵值），解決純隨機 UUIDv4 在InnoDB／B-Tree 索引高併發寫入時的隨機分頁分裂（Page Split），且在測試中隨 `*clock.Fake` 完全可預測時間前綴。
   - `NewV4() Generator`：純 `crypto/rand` RFC 9562 Version 4。
   - `NewFake(seed ...UUID)` / `NewSequentialFake(prefix uint64)`：供單元與用例測試對新建實體主鍵、事件 ID 做 100% 確定性斷言。
   - **Host 內建自動提供**：`kernel/runtime` 與 `kernel/app` 比照 `clock.Clock` 預設註冊 `NewV7(hostClock)` 為內建 Singleton（應用可於 Root `Replace` 或測試整機替換，業務模組免寫額外 `DependsOn` 即可於建構子選配注入 `uid.Generator`）。
3. **三大不分裂鐵律（經確認定案）**：
   - **不加 `archguard` 強制規則**：與 `kernel/clock` 不同，框架**不強制**業務或模組必須使用 UUID；使用者可自由選擇 `uid.Generator`、既有序列發號機或自訂字串 ID。
   - **不變動既有模組 ID 體系**：`v0.1`–`v0.9` 既有框架模組之 `<prefix>_<hex>` 字串 ID 與資料表 Schema 維持 100% 不變，避免內建 API ID 風格分裂。
   - **多型參照 `object_id` 嚴格維持 `string` 契約**：所有多型協作模組（如 `objecttags`、`objectversioning`、`sharelink`、`objectmetadata`、`objectlocking`、`decisions`）之目標主鍵一律維持 `string`（`TEXT`/`VARCHAR(128)`），絕不限制目標實體主鍵必為 UUID（若業務實體採用 `uid.UUID.String()` 亦原生無縫相容）。

---

<a id="s-4"></a>

## 4. Web 安全、全模式 API 版本控管與受控串流端點補完（`transport/http`）

### 4.1 Fail-Closed `CORS` 中介層

- `NewCORSMiddleware(CORSConfig) (func(http.Handler) http.Handler, error)`：
  - **啟動期 fail-closed 校驗**：拒絕空設定誤開全通；明確禁止 `AllowAllOrigins: true`（或含 `"*"`）與 `AllowCredentials: true` 同時啟用；Origin 白名單強制驗證完整 `scheme://host[:port]`（無路徑、無尾斜線、無萬用字元猜測）。
  - **執行期規範**：始終附加 `Vary: Origin`（預檢另加 `Vary: Access-Control-Request-Method, Access-Control-Request-Headers`）；非白名單 Origin 不回傳任何 `Access-Control-Allow-*` 標頭；預檢 `OPTIONS` 在白名單內回 `204 No Content` 與有界 `Access-Control-Max-Age`。

### 4.2 通用 Session `CSRF` 驗證器與表單／標頭輔助

- 補齊 [`transport/http/credentials.go`](../transport/http/credentials.go) 預留之 Session Cookie unsafe method 防護缺口，讓 `mvc`、`pages`、`HTMLCommandEndpoint` 與瀏覽器 Cookie Session 開箱即用：
  - **雙重防線**：(1) 檢查現代瀏覽器 Fetch Metadata `Sec-Fetch-Site`（若存在且非 `same-origin` / `none` 立即拒絕 `403 CSRF_REJECTED`）與 `Origin` / `Referer` 同源核對；(2) 驗證綁定當前 Session ID 與 `security/keyring`（`request.signing` 用途）之常數時間 HMAC Token（支援讀取 `X-CSRF-Token` Header 或表單 `_csrf` 欄位，避免將與 Session 無關的裸隨機 Cookie 當成唯一依據）。
  - 提供 `SessionCSRFCredentials(cookieName, verifier)` 直接組合進 `OneCredential(BearerCredentials(), SessionCSRFCredentials(...))`：Bearer API 呼叫完全不受影響，Cookie unsafe method 則必須通過 CSRF 驗證才進入 `AuthenticateCredential`。

### 4.3 全模式 API 版本控管（`VersionedRouter` 支援 `Path` / `Query` / `Header` 單選與三合一解析）

#### 設計決策背景

既有 [`transport/http/versioning.go`](../transport/http/versioning.go) 僅支援 `Path` 前綴路由（如 `/api/v1/books`），未寫版本直打 `/api/books` 因路由表無該路徑而回 `404`（回應中的 `API-Version` 為回報標頭而非請求分派依據）。為滿足不同企業客戶契約（微軟／政府規範常見 `?api-version=2`、金融／SaaS 常見 `X-API-Version`、或希望三種方式同時互通），擴充 `VersionedRouter` 支援完整三種來源與無版本基礎路由雙掛機制：

1. **三種標準來源可單選、亦可組合通吃**：
   - `VersionLocationPath`（預設，如 `/api/v1/books`）
   - `VersionLocationQuery`（預設參數名 `api-version`，可自訂，如 `/api/books?api-version=v2`）
   - `VersionLocationHeader`（預設標頭名 `X-API-Version` 或 `API-Version`，可自訂）
2. **雙掛共用受保護 Handler 與啟動期防撞硬鎖**：
   - 當路由器啟用 `Query`、`Header`，或設定了非 `Reject` 之未指定版本預設策略時，`VersionGroup.Handle` 除了註冊路徑版本路由（若同時啟用 `Path`）外，自動在無版本基底前綴（如 `/api/books`）雙掛**同一個**已完整包妥 AuthN／Tenant／Scope／Permission 的 Endpoint Handler——**100% 共用安全守門，絕無繞過破口**。
   - **首段路徑防撞檢查**：啟動／註冊期靜態檢查所有業務路由的第一個路徑段（如 `/books` 的 `books`）不得與任何已宣告版本名（如 `v1`、`v2`）或保留前綴撞名，撞名立即回 `ErrInvalidVersion` 拒絕啟動。
3. **統一版本解析與防歧義／未帶版號三策略**：
   - **多來源衝突攔截（Fail-Closed）**：同一請求若於兩個以上已啟用來源同時攜帶版本且值不一致（例如呼叫 `/api/v1/books?api-version=v2`，或 `?api-version=v1` 搭配 `X-API-Version: v2`），立即回傳 `400 AMBIGUOUS_API_VERSION` ProblemDetails（若多處值完全相同則正常放行）。
   - **不支援版本回報**：無版本基礎路由收到未知或該端點未註冊之版號時，回傳 `400 UNSUPPORTED_API_VERSION` ProblemDetails 並附回應標頭 `API-Supported-Versions: v1, v2`（純 `Path` 單選模式下打不存在的 `/api/v99/...` 維持 HTTP 標準 `404`）。
   - **三處皆未帶版號時（`UnspecifiedPolicy`）**：
     - `UnspecifiedReject`（**預設，最嚴謹**）：回 `400 API_VERSION_UNSPECIFIED` 並附 `API-Supported-Versions`。
     - `UnspecifiedAssumeVersion("v1")`（**推薦之向後相容模式**）：永遠穩定路由至釘死的指定版本（如 `v1`），確保後端部署含破壞性變更的 `v2` 時，未帶版號的既有舊客戶端不會瞬間被切換到 `v2` 而崩潰。
     - `UnspecifiedAssumeLatestActive`（**顯式 opt-in，僅供前後端同倉同步發布之內部系統**）：路由至該端點已註冊且未標記 `Deprecated` 之最高版本（文件與註解明確標示對外公開 API 勿開此項之相容性風險）。
4. **快取防護與單一正規 OpenAPI 3.1 輸出**：
   - 只要啟用 `VersionLocationHeader`，所有受管路由回應自動附加 `Vary: <HeaderName>`，防止 CDN／反向代理將 `v1` 回應快取污染給 `v2` 呼叫端。
   - `OpenAPIDocuments` 依設定之 `PrimaryLocation`（預設：有開 `Path` 時以 `Path` 為主，否則以 `Query`/`Header` 輸出單一基礎路徑並自動將版本參數寫入 operation `parameters`），確保每版 `<ver>.json` 每個業務動作只有**唯一一條正規路徑**，前端 TypeScript／Go SDK Codegen 不會產出重複函式。

### 4.4 通用 `SSEEndpoint` 與受控串流檔案端點

- **`SSEEndpoint[Req]`**：將原先僅存在於 `modules/aiagent/http` 的受控 SSE 提煉為 `transport/http` 一等公民：
  - 進入串流前完整執行 `Authenticate → ResolveTenant → ResolveScope → Authorize / EntryPolicy`（認證或授權失敗回標準 `401`/`403` ProblemDetails，絕不先送 `200 text/event-stream`）。
  - 透過 `http.NewResponseController(w)` 解除單次短 `WriteTimeout` 對長連線的腰斬，改由每次事件寫入期限與 `clock.TimerClock` 定時 `: ping` 心跳守衛；**串流 context 本身不持有任何 UOW**，每次需讀寫 DB 必須顯式透過 `StreamOperation` 開立短交易並立即釋放。
  - 自動銜接 `runtime.BeforeCancel` 與 `ServerParticipant`：停機排空時先送出結構化結束／重連提示事件再有序關閉連線。
- **受控串流 Multipart 上傳與二進位下載端點（`StreamUploadEndpoint` / `StreamDownloadEndpoint`）**：
  - 經相同 admission 管線驗證身分與權限後，以 `http.MaxBytesReader` + `multipart.Reader` 逐段串流讀取（嚴禁預設 `ParseMultipartForm` 將數百 MB 檔案灌入記憶體／暫存碟），下載端支援安全 `Content-Disposition`（RFC 6266 檔名跳脫、`X-Content-Type-Options: nosniff`）與串流寫出。

---

<a id="s-5"></a>

## 5. 出站 HTTP 韌性客戶端與 RFC 8693 下游換證（`platform/httpclient` + `propagation/tokenexchange`）

### 5.1 `platform/httpclient` 標準出站管線

將散落於個別模組的出站防護統一提煉為零外部依賴、可組合的 `*http.Client` / `http.RoundTripper` 建構器：

1. **Dial-time 防 DNS Rebinding SSRF 守衛**（外部目標預設開啟，內部信任服務可顯式關閉）：在實際建立 TCP 連線的 `DialContext` 解析並逐一檢查目標 IP，封鎖 Loopback、Link-Local（含雲端 Metadata `169.254.169.254` / `fd00:ec2::254`）、私網 RFC 1918 / Unique Local、Multicast 與未指定位址，並預設關閉自動跨網域 Redirect（或於每次 Redirect 重驗協定與目標 IP 並剝離 `Authorization` / `Cookie`）。
2. **基於 `kernel/clock.TimerClock` 之有界重試與熔斷器（Circuit Breaker）**：
   - 僅對明確冪等方法（`GET`/`HEAD`/`OPTIONS`/`PUT`/`DELETE` 或顯式帶 `Idempotency-Key` 之請求）在網路瞬斷、`429 Too Many Requests`、`502`/`503`/`504` 時執行指數退避＋抖動重試，自動解析並遵守有界 `Retry-After` 標頭，全程使用 `TimerClock.Sleep(ctx, d)` 讓測試零等待秒級驗證。
   - 內建三態（`Closed` / `Open` / `HalfOpen`）每目標主機／標籤熔斷器，下游雪崩時快速失敗保護本機 Worker 與連線池。
3. **觀測與機敏脫敏**：自動注入 W3C `traceparent`，記錄脫敏出站耗時／狀態（自動移除 URL Query 中的 token/key/signature 與敏感 Header，絕不記錄憑證原文）。

### 5.2 RFC 8693 OAuth 2.0 Token Exchange（`transport/http/propagation/tokenexchange`）

補充既有 [`transport/http/propagation`](../transport/http/propagation/README.md)（內部信任邊界簽章標頭）在跨團隊／零信任微服務各自驗證專屬 OIDC `audience` 時的標準換證機制：

- 實作 **RFC 8693** 出站 `RoundTripper`：從當前受控 `context.Context` 取出已驗證之入站 Bearer Subject Token，向指定 OAuth 2.0 / OIDC Token Endpoint（相容外部 Keycloak／Entra ID 及自家 `modules/oidcserver`）交換限定目標 `audience` 與最小 `scope` 的下游 Access Token。
- **安全不變量**：
  - **Fail-Closed 絕不退回原 Token**：缺入站憑證、換證失敗、回應缺必要欄位或逾時一律直接失敗，嚴禁拿原始高權限入站 Token 直接打下游。
  - **雜湊鍵有界快取**：快取鍵使用 `SHA-256(subject_token) + "\x00" + audience + "\x00" + normalized_scopes`（記憶體不保存明文入站 Token 作索引），TTL 取下游 Token `expires_in - safety_skew` 且受 `clock.Clock` 控制，並以 Singleflight 合併同鍵併發換證。
  - Token Endpoint 強制 HTTPS（除明確本機測試旗標）、禁止 HTTP Redirect、錯誤與稽核日誌完全遮罩 `subject_token`、`client_secret` 與換回之 `access_token`。

---

<a id="s-6"></a>

## 6. 官方文件《功能與套件選型導覽》與 `v1.0.0` 全站重整／`0.x` 快照退場規範

### 6.1 `v0.10.0` 新增頂層《功能與套件選型導覽（Capability & Package Catalog）》

針對框架已成長至 55+ 個公開功能套件／子模組、根目錄 [`README.md`](../README.md) 套件表未涵蓋後期模組且初學者與 AI 代理易迷路或重造輪子的問題，於 `docs/site/content/`（同步 `en` 與 `ja-JP`）、根目錄 `README.md` 新增單一權威導覽頁，並由 [`docs/site/scripts/llms.cjs`](../docs/site/scripts/llms.cjs) 自動排入 `llms.txt` 與 `llms-full.txt` 最前段：

1. **四大高頻選型決策矩陣（Decision Matrices）**：
   - **資料存取選型**：`persistence/database` `EntityMeta[T]`（跨三庫零外部依賴、框架內建模組標準）vs `persistence/bob`（強型別 `QueryMod` 跨服務組合）vs `persistence/ent` vs `sqlc`。
   - **身分認證選型**：「人（瀏覽器／App）」`modules/identity`（+ `oidc` / `webauthn`）vs「裝置／CLI 無瀏覽器金鑰」`modules/pubkeyauth` vs「系統對系統／委派腳本」`modules/apikey` vs「自建多租戶 IdP / 保護 MCP」`modules/oidcserver`。
   - **HTTP 與前端呈現選型**：純 JSON API（`Endpoints` + `VersionedRouter`）vs 內嵌 SPA（`NewSPAHandler` + `CORS`）vs 伺服器渲染（`mvc` / `pages` / `views` / `webassets` + Session `CSRF`）vs 即時串流（單向 `SSEEndpoint` vs 雙向 Hub `modules/realtime`）。
   - **狀態、流程與規則選型**：`platform/statemachine`（單一聚合根生命週期狀態圖）vs `modules/workflow`（持久化多步驟等待事件與 SLA 計時長流程）vs `modules/approval`（人類單簽／會簽／雙人覆核治理）vs `modules/processmanager`（跨服務事件驅動 Saga）vs `modules/decisions`（無副作用規則／DMN 決策表／跨時間條件評估）。
2. **九大功能域完整套件清單**：每個套件統一標明 **Go Import 路徑**、**安裝型態**（核心內建／選用模組／獨立 Go sub-module 需另 `go get`／跨模組橋接包）、**是否含三庫 DB 遷移（`MigrationsFor`）**、**Host / Tenant / Organization Scope 行為** 與對應教學／範例連結，並由 [`scripts/check_docs_imports.py`](../scripts/check_docs_imports.py) 自動驗證路徑存在性。

### 6.2 `v1.0.0`（目標 2027/01）全站文件重整與 `0.x` 預覽快照退場決策

在 `v1.0.0` 正式發版前執行一次性文件基線收斂：

1. **公開文件站清零 `0.x` 歷史快照（消除 87%+ 歷史包袱與過時 API 污染）**：
   - 實測 `docs/site/` 目前追蹤 3,046 個檔案中，`0.1.0`–`0.8.5` 舊版三語系快照佔達 **2,655 檔（87.2%）**（含多個 Patch 修補版快照），且早期快照內含已作廢之 `modules/deviceauth`、`kernel/clock` 導入前之 `time.Now()` 與舊版腳手架寫法，留存於公開網站會持續污染搜尋引擎與連網 AI 代理。
   - 於 `v1.0.0` 發版準備分支移除 `docs/site/versioned_docs/version-0.*`、`docs/site/versioned_sidebars/version-0.*`、`docs/site/i18n/*/docusaurus-plugin-content-docs/version-0.*`，並將 `docs/site/versions.json` 重設為 `[]`，使 `v1.0.0` 成為官方文件站乾淨的第一個正式版基線（[`docs/site/src/pages/versions.jsx`](../docs/site/src/pages/versions.jsx) 已原生內建單一正式版提示段落）。
   - **歷史追溯 100% 保留於 Git 倉庫**：`docs/release-notes/0.*.md`、`docs/evidence/v0.*.md`、`CHANGELOG.md`、`docs/adr/` 與所有不可變 `v0.*` Git Tags 原封保留。
2. **解耦 [`scripts/check_release_versions.py`](../scripts/check_release_versions.py) 的歷史版號來源（必做連動修改）**：
   - 現行 `check_release_versions.py` 僅從 `docs/site/versions.json` 讀取 `released` 陣列來推導 `older_versions`，以掃描全倉是否殘留舊版 `@v0.x.y` 安裝指令。
   - 清空 `versions.json` 時，同步更新 `check_release_versions.py` 改由 **`docs/release-notes/*.md` 檔名版號（聯集 `versions.json`）** 推導 `older_versions`，確保移除網站 `0.x` 快照後，全倉舊版號殘留攔截閘門依然 100% 嚴格生效。
3. **脫離「補丁日記」敘事與 `1.x` `Major.Minor` 世代切版制**：
   - 移除首頁 `intro.md` 下半部逐版累加的 `v0.1.0`–`v0.12.0` 流水帳及各內頁過渡性的 `:::tip[New in v0.x.0]`／側邊欄 `NEW` 膠囊，讓所有能力以統一的 `v1.0` 正式架構呈現；同步整併單一完整的《從 `v0.x` 升級至 `v1.0.0` 遷移指南》（`reference/upgrading.md`）。
   - 更新 [`.agents/skills/docs-versioning-and-i18n/SKILL.md`](../.agents/skills/docs-versioning-and-i18n/SKILL.md)：自 `v1.0.0` 起，Docusaurus 版本快照**僅依 `Major.Minor`（如 `1.0`、`1.1`）切版凍結**；Patch 修補版（`1.0.1`、`1.0.2`）不含新功能或破壞性變更，一律於該 Minor 版本文件原位修正，不再為 Patch 版切出獨立三語系快照。

---

<a id="s-7"></a>

## 7. 實作防踩坑清單（Implementation Pitfalls & Repo Couplings）

實作 `v0.10.0` 與 `v1.0.0` 文件重整時，必須逐項避開以下已查證之倉庫耦合地雷：

1. **腳手架內嵌 Runtime Bundle 雜湊同步地雷（`template_bundle.py`）**：
   - `pangolin new` 產出專案內含 `framework/` 副本與 `runtime-manifest.json`（由 `pangolin doctor` 逐檔比對 SHA-256）。凡新增或修改 `kernel/uid`、`pangolintest`、`transport/http`、`tools/archguard` 等納入 Runtime Bundle 的檔案後，**必須同步執行 `python scripts/template_bundle.py`** 更新 `internal/scaffold/assets/runtime/` 與 `runtime-manifest.json.tmpl`，否則 CLI 與範本測試會因 `bundled runtime checksum mismatch` 全數失敗。
2. **遷移腳手架 `books` 至 `modules/books/` 時的契約測試連動**：
   - 現有 `internal/scaffold/assets/common/contracts/runtime_test.go.tmpl` 與 `internal/scaffold/*_test.go` 直接匯入 `{{MODULE}}/internal/domain` 與 `{{MODULE}}/internal/infrastructure`。搬遷 starter 範例至 `modules/books/` 時，必須一併改寫該契約測試範本與 CLI 黃金斷言，不可只搬目錄。
3. **`SSEEndpoint` 與 `http.Server.WriteTimeout` 腰斬地雷**：
   - 腳手架預設 `http.Server{WriteTimeout: 6 * time.Second}`（見 [`app.go.tmpl`](../internal/scaffold/assets/common/internal/app/app.go.tmpl)）會在第 6 秒強制切斷長連線！`SSEEndpoint` 與大檔串流下載端點內部**必須**透過 `http.NewResponseController(w).SetWriteDeadline(...)` 按每次事件／區塊寫入動態推展期限，且嚴禁在串流迴圈外層持有開啟中的 `uow.Within`（否則會耗盡 DB Pool 並觸發 `uow.default_timeout`）。
4. **`VersionedRouter` 雙掛路由的 `ServeMux` 衝突與 OTel 高基數標籤炸彈**：
   - Go 1.22+ `http.ServeMux` 對重疊萬用字元路徑（如 `/api/{param}/...` 與 `/api/v1/...`）會在 `mux.Handle` 當下直接 `panic`；雙掛無版本路由須統一走 `registerMux` 捕捉並轉為明確啟動期 `ErrInvalidVersion`。
   - **嚴禁**將請求帶來的原始未驗證 `?api-version=` 或 `X-API-Version` 字串直接寫入 OpenTelemetry Metrics 標籤（攻擊者隨機塞字串會引爆指標高基數記憶體洩漏）；僅在成功匹配已宣告版本後，才可記錄有限集合內之正規版本名。
5. **`v1.0.0` 清空 `versions.json` 時的兩處腳本硬耦合**：
   - [`scripts/check_release_versions.py`](../scripts/check_release_versions.py) 依賴 `versions.json` 建立 `older_versions`（同時用於「攔截殘留舊版安裝指令」與 `is_excluded`「豁免 `docs/release-notes/{old}.md` 及 `docs/evidence/v{old}.md`」）；清空 `versions.json` 前**必須先將該腳本改為掃描 `docs/release-notes/*.md` 檔名聯集 `versions.json`**，否則既有 `0.1.0`–`0.12.0` 的發布說明與驗收證據檔反而會被誤判為違規！
   - [`docs/site/scripts/check-build.mjs`](../docs/site/scripts/check-build.mjs) 內有針對舊快照與下拉選單順序的斷言（如 `en/docs/0.1.0/` 特例排除），清零時須一併清理並跑通 `node docs/site/scripts/check-versioning.mjs`。
6. **核心 `104 / 602` 契約鎖定不變量**：
   - [`scripts/contracts.py`](../scripts/contracts.py) 與 [`scripts/release_manifest.py`](../scripts/release_manifest.py) 鎖定 M0–M7 既有 104 需求／602 子測映射；新增功能應比照 `v0.9.0` OIDC Server／AI 模組以增量章節、`tests/quality/invariants.json` 與 `tests/usecases/` 擴充，勿破壞歷史鎖定基線。
