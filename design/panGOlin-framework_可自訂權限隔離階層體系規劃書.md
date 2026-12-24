# panGOlin-framework｜可自訂權限隔離階層體系規劃書（Custom Scope Hierarchy & Scoped Robot SPI）

> **狀態**：`Planned`（對應 [ROADMAP](../ROADMAP.md) `v0.10.0` 核心去硬編碼 SPI 與 `v0.11.0` 自訂階層建構套件／全鏈路驗收；**須於 `v1.0.0` 公開契約凍結前完成**）  
> **對照基線**：[VERSION](../VERSION) `0.10.0-dev`（以已發布之 `v0.9.0` 原始碼與測試證據為查核基線）  
> **契約界線**：本文中所有新增介面、套件（`security/scope/hierarchy`、`persistence/scopecatalog`）、CLI `--preset scope` 與跨模組擴充行為均為**擬議設計契約**，尚未交付執行期實作。所有持久化設計嚴格遵守跨三庫可攜性（PostgreSQL 18.7 `FORCE RLS` / MySQL 8.4 `utf8mb4_bin` / SQLite `_txlock=immediate`）、根 `go.mod` 零新增第三方依賴、歷史遷移不可變（附加遷移 `< 5000000`），且不破壞既有 `104 / 602`（M0–M7）鎖定測試契約。

---

<a id="s-0"></a>

## 0. 問題定義、核心場景與現行實碼瓶頸清查

### 0.1 解決的核心問題

真實企業與開發者平台對「租戶（Tenant）內部的權限、設定、配額與機器人隔離階層」有兩類高頻剛性需求，無法僅靠單一固定命名的 [`modules/organization`](../modules/organization/README.md)（`org.enterprise` / `org.organization`）滿足：

1. **領域專屬階層命名與拓撲替換（不採用 `Organization` 名稱）**：
   - 如醫療體系需要 `hospital.system -> hospital.campus -> hospital.department`、製造業需要 `factory.plant -> factory.line`、容器倉庫（如 Harbor）直接以 `Tenant -> harbor.project` 作為核心隔離邊界。
2. **既有系統「後期掛上」更細一層或多層權限隔離層**：
   - 專案初期以 `tenant-only` 或 `modules/organization` 上線，後期業務演進需由**應用程式開發者在自己的專案程式碼中**新增子隔離層——例如在 `Organization`（或個人 `Tenant`）底下掛上 **`git.repo`（GitHub / Gitea Repository）**、**`harbor.project`（Harbor Project）**，甚至再往下掛 **`workspace.env`（部署環境，第 4 層）**；且從該子層建立的機器人憑證（如 Harbor Project Robot Account、Repo Deploy Token）預設必須**嚴格鎖死於該子層範圍內**，不得外溢至兄弟專案或上層組織。
3. **平行階層（矩陣式多父節點／菱形 DAG）與可設定優先級（Configurable Parallel Precedence）**：
   - 真實企業常存在**平行維度的權限與設定階層**——例如同一父層下並存多個平行子階層（`git.repo`、`harbor.project`、`billing.cost_center`），或單一子節點同時隸屬**兩個以上平行父階層**（矩陣式組織：如某服務環境同時隸屬「金融事業部 `org.department`」與「生產合規分區 `compliance.zone`／`workspace.env`」，或跨部門聯合專案同時掛載主協辦兩個部門）。當多個平行父層同時定義設定值或權限規則時，**開發者（及受授權管理端）必須能明確設定平行階層間的優先級（Priority）與衝突裁決策略**，且共同上層祖先（菱形匯合點，如 `Organization` / `Tenant`）絕不能在解析時「越級搶先」壓過任一低優先級子分支。

### 0.2 非目標（Non-Goals）

- **不在框架核心硬編碼特定業務名稱**（框架不內建名為 `git.repo` 或 `harbor.project` 的業務模組；此二者作為官方驗收案例與參考架構，實際階層由下游開發者透過公開 SPI 自行定義）。
- **不破壞 `Exact-Owner` 資料隔離鐵律**：每筆 `ScopeAware` 業務資料列仍僅屬於唯一一個 `ScopeRef = (TenantID, Kind, ID)`，不在業務表主鍵堆疊 `(org_id, project_id, env_id)` 變動長度欄位，亦不關閉 PostgreSQL `FORCE RLS`（父層交易絕不自動變成子層業務表之 SQL 聯集 `parent-is-not-union`）。
- **不把人類帳號目錄（`modules/identity`）切碎至子階層**：比照 GitHub / Gitea / Harbor，人類帳號（`PrincipalUser`）與登入 Session 維持於 Tenant／全域目錄層；子階層負責管理**成員／團隊角色歸屬（Membership）、權限繼承／縮限、分層設定／配額，以及綁定該階層之服務機器人（`PrincipalService`）**。

### 0.3 現行實碼逐檔清查：已具備之地基 vs 9 處硬編碼／組裝瓶頸

底層核心（[`security/scope`](../security/scope/contracts.go) 開放字串 `ScopeRef.Kind`、[`3100001_scope_catalog.sql`](../persistence/migration/migrations/3100001_scope_catalog.sql) 無 Enum 限制之 `pangolin.resource_scopes`、[`persistence/postgres/resource.go`](../persistence/postgres/resource.go) 動態寫入 `app.scope_kind`/`app.scope_id`、[`platform/cache`](../platform/cache/cache.go) 動態鍵值，以及 `audit` / `idempotency` / `jobs` / `outbox` / `blob` / `webhook` / `sharelink` / `objecttags` / `objectversioning` / `workflow` / `aitools` / `aiagent` / `oidcserver` 表結構）**皆已原生支援任意自訂 `ScopeKind`**。

以下 **9 處實碼瓶頸**是目前阻礙開發者自建或後期掛載新階層的確切位置，須於本規劃逐一解開：

| # | 模組／檔案 | 實碼查證之硬編碼或組裝限制 | 後期自建新階層時造成的故障 |
|---|---|---|---|
| B1 | [`platform/settings/settings.go`](../platform/settings/settings.go)（`order()` 第 194–249 行） | `switch b.Ref.Kind` 僅接受 `"org.organization"`、`"org.enterprise"`、`"tenant"`；其餘一律回 `ErrKindUnsupported`，且硬寫 `parent.Kind != "org.enterprise"` 僅走 1 跳。 | 自訂 `ScopeKind` 呼叫任何 `settings.Resolve`（及依賴它的 `apikey` 格式設定、`features.Service`）當場報錯失敗。 |
| B2 | [`security/policy/grants.go`](../security/policy/grants.go)（`SnapshotRules` / `AuthorizePrincipal`） | DB 表與 PG RLS（按 `tenant_id` 隔離）雖已支援任意 `scope_kind`，但 `GrantAuthorizer` **只查詢當前單一 `target` Scope 的角色與 Grant**，無父層 Scope 走訪機制。 | 如 GitHub `Org Owner` 或 `Org Team` 無法自動繼承底下 500 個 `git.repo` 的管理／讀寫權限，被迫每開一個 Repo 重複複製角色指派列。 |
| B3 | [`modules/apikey/apikey.go`](../modules/apikey/apikey.go) × [`modules/organization/store.go`](../modules/organization/store.go) | `api_keys` 主鍵雖已是 `(tenant_id, scope_kind, scope_id, id)`，但 (1) HTTP 管線先執行 `ResolveScope`，`organization` 要求 `PrincipalService` 必須另寫私表 `scope_grants` 與 `tenant_memberships` 否則 `403`；(2) `k.Scope != expectedTarget` 不支援上層 Org Robot 委派存取底下子 Project。 | 在 Project 建立的 Robot Key 第一關就被 `ResolveScope` 擋死（除非手寫雙表同步膠水碼）；且無法建立跨子專案的 Org 級機器人。 |
| B4 | [`modules/organization/organization.go`](../modules/organization/organization.go) & [`profile.go.tmpl`](../internal/scaffold/assets/organization-enabled/foundation/profile.go.tmpl) | 單一模組直接呼叫 `scope.NewRegistry(identity, tenant, org)` 並獨占/覆寫 `scope.RegistryKey`。 | 無法在安裝 `modules/organization` 的同時，再由開發者自己的 `modules/project` 與 `modules/env` 疊加註冊新 `ScopeProvider`。 |
| B5 | [`3100005_authority_reads.sql`](../modules/organization/migrations/3100005_authority_reads.sql) | PG `pangolin_scope_authority` 讀取 `pangolin.resource_scopes` 的 RLS 寫死 `USING (scope_kind IN ('org.enterprise', 'org.organization'))`。 | 自訂階層模組使用最小權限 `AuthorityDB` 連線查詢 `resource_scopes` 版本號時，被 PG RLS 靜默過濾成 0 筆而判定不存在。 |
| B6 | [`tenant-only/5000000_books.sql.tmpl`](../internal/scaffold/assets/tenant-only/internal/app/migrations/5000000_books.sql.tmpl) | 第 7 行在業務表寫死 `CHECK(scope_kind='tenant')` 與 `CHECK(scope_id=tenant_id)`。 | 初期以 `tenant-only` 起步的專案，後期掛上自訂階層時所有既有業務表均被 SQL `CHECK` 約束拒絕寫入。 |
| B7 | [`platform/ratelimit/http.go`](../platform/ratelimit/http.go) & [`ratelimit.go`](../platform/ratelimit/ratelimit.go) | 第 68 行硬寫 `if b.Ref.Kind == "org.organization"`，無通用自訂 Scope 限流維度。 | 無法針對每個 `harbor.project` 或每個 `git.repo` 設定獨立 API／Pull 限流配額。 |
| B8 | [`modules/aiworkspace/policy_resolver.go`](../modules/aiworkspace/policy_resolver.go) & [`4950003_aiworkspace.sql`](../modules/aiworkspace/database/migrations_postgres/4950003_aiworkspace.sql) | `buildScopeChain` 寫死 `"org.organization"` -> `"org.enterprise"`；PG `tool_policies` `SELECT` RLS 寫死 `OR scope_kind IN ('tenant', 'org.enterprise')`。 | 自訂階層下無法建立 AI Workspace，且 PG `pangolin_app` 讀不到上層自訂父 Scope 的 AI 工具治理政策。 |
| B9 | [`transport/http/pipeline.go`](../transport/http/pipeline.go) & [`security/scope/registry.go`](../security/scope/registry.go) | 缺少將網址可改名路徑段（如 `/projects/{slug}`、`/repos/{owner}/{repo}`）安全轉譯為不可變 `ScopeRef` 之標準元件；`Bind` 一律要求已登入 `user`/`service`，未定義公開專案（`Visibility == Public`）匿名唯讀准入邊界。 | 開發者手寫 Slug 解析易漏快取版本失效或產生 Header/Path 衝突破口；Harbor 公開 Project 匿名 `pull` 無標準安全路徑。 |

---

<a id="s-1"></a>

## 1. 核心開放擴充契約（Open Scope SPI、多模組組裝與多跳 `Ancestry`）

### 1.1 多模組 `ScopeProvider` 貢獻、平行父層優先級與啟動期階層圖（DAG）靜態驗證

打破單一模組壟斷 `scope.Registry` 與「單一父節點樹狀假設」的限制，於 [`security/scope`](../security/scope/registry.go) 新增支援**多父節點平行階層（DAG）與可設定優先級**之多方貢獻組裝契約：

1. **階層邊、平行優先級與衝突策略宣告（`KindRegistration`）**：
   ```go
   // InheritanceMode 定義父子 Scope 之間的權限與治理關係（資料列本身始終維持 Exact-Owner 隔離）。
   type InheritanceMode uint8

   const (
       // GovernanceOnly：父層僅具「治理縮限／Explicit Deny 否決權」與設定/配額繼承，
       // 父層的角色或 Allow 權限「不會」自動獲得子層業務存取權（對齊現行 Enterprise -> Organization 契約）。
       GovernanceOnly InheritanceMode = iota

       // InheritPermissions：父層具備治理縮限與設定繼承，且父層的主體直接授權與標記可繼承之角色（Inheritable Role）
       // 在目標權限 AllowsScopeKind(childKind) 允許時，自動向下繼承至子層（對齊 Organization -> Harbor Project / GitHub Repo）。
       InheritPermissions
   )

   // ParallelConflictMode 定義當同一節點掛載多個「平行父層」且發生 Allow vs Deny 衝突時之裁決策略。
   type ParallelConflictMode uint8

   const (
       // ParallelDenyWins（預設，fail-closed 交集保護）：任一活躍平行父分支出現明確 Explicit Deny 即否決；
       // 無 Deny 時依線性化優先級（Priority 由高至低）採用可繼承之 Allow。
       ParallelDenyWins ParallelConflictMode = iota

       // ParallelPrecedenceOverride（顯式優先級覆寫）：嚴格依平行優先級由高至低裁決，高優先級平行層（例如
       // 專案特遣隊或緊急維運層 Priority=300）之明確 Allow/Deny 可覆寫低優先級平行層（如一般部門 Priority=100）之預設角色決策；
       // 但標記 HardRestriction 之頂層禁令、目標層本人 Explicit Deny 與 API Key 憑證天花板永遠不可被覆寫。
       ParallelPrecedenceOverride
   )

   type ParentEdge struct {
       ParentKind string
       Mode       InheritanceMode
       // Priority 設定此父階層相對於其他平行父階層之預設優先級（數值愈大優先級愈高）。
       // 當 AllowMultipleParents 為 true 時，所有可同時並存之平行 ParentEdge 必須宣告互不相同的明確 Priority。
       Priority   int
       // HardRestriction 為 true 時，此父分支之 Explicit Deny / Restriction 視為不可覆寫硬邊界（即使子層採 ParallelPrecedenceOverride）。
       HardRestriction bool
       // Optional 為 true 時，允許部署環境未安裝該選配父模組（例如 git.repo 同時宣告可掛於
       // "org.organization" [Optional: true] 或 "tenant" [Optional: false]；未裝 organization 時仍可作為個人倉庫運作）。
       Optional   bool
   }

   type KindRegistration struct {
       Kind                 string
       Provider             ScopeProvider
       Parents              []ParentEdge
       // AllowMultipleParents 允許單一子節點實例同時掛載 2 個以上平行父節點（矩陣／菱形 DAG，如 部門 × 環境分級，或跨部門雙父節點）。
       AllowMultipleParents bool
       ParallelConflict     ParallelConflictMode
   }
   ```
2. **啟動期（`Seal` / `Ready` 前）靜態圖形與優先級防歧義硬檢核**：
   - `MaxScopeDepth = 8`、`MaxTotalAncestors = 32`（含 `"tenant"` 根層）：任何註冊之 `Kind` 皆不得為空、`"*"` 或重複註冊。
   - 所有 `Optional: false` 之 `ParentKind` 必須存在對應已註冊 `ScopeProvider`，缺漏立即於 `Start` 前失敗（`SCOPE_KIND_UNSUPPORTED`）。
   - **平行優先級無歧義檢核**：若 `AllowMultipleParents: true` 且宣告 2 條以上 `ParentEdge`，啟動期強制檢查各平行邊之 `Priority` **嚴格互不相等**；若出現相同 `Priority` 平手歧義，立即拒絕啟動（`SCOPE_AMBIGUOUS_PRECEDENCE`），絕不依賴 Go map 或 SQL 回傳隨機順序。
   - 對所有已啟用之 `ParentKind -> Kind` 有向邊執行拓撲排序與深度檢查：**一旦偵測到循環（如 `A -> B -> A`）或最長路徑超過 `MaxScopeDepth`，立即拒絕啟動**。

### 1.2 統一多跳平行 DAG 線性化 `scope.Ancestry`（Kahn 拓撲優先級演算法）

於 `security/scope` 定義支援**多父節點與執行期實例優先級覆寫**之權威父鏈介面，取代全框架所有硬寫 `switch Kind`（並保留單父輔助適配既有 `platform/settings.Ancestry`）：

```go
type ParentLink struct {
    Ref              ScopeRef
    EdgeMode         InheritanceMode
    // InstancePriority 允許開發者或受授權管理 API 在「執行期個別關聯上」調整平行父節點優先級
    // （例如跨部門聯合專案同時掛載兩個同型別 org.department，指定主辦部門 InstancePriority=200、協辦部門 InstancePriority=100；
    // 未指定時為 0，預設繼承靜態 ParentEdge.Priority）。
    InstancePriority int
}

type AncestorNode struct {
    Ref               ScopeRef
    // PositiveReachable 為 true 代表從目標 Scope S_0 至少存在一條「全路徑皆為 InheritPermissions」之有向路徑到達此祖先。
    PositiveReachable bool
    // HardRestriction 為 true 代表從 S_0 到此祖先存在標記 HardRestriction 之治理路徑。
    HardRestriction   bool
}

type HierarchyProvider interface {
    ScopeProvider
    // Parents 僅能從當前已驗證之 ScopeBinding 簽章快照（或同租戶一致性權威快照）回傳 0..N 個直接父節點，
    // 嚴禁讀取未驗證之 HTTP Header / Query / Body hint。
    Parents(ctx context.Context, b ScopeBinding) ([]ParentLink, error)
}
```

- **為什麼菱形平行階層（Diamond DAG）絕對不能用單純 DFS 走訪？（關鍵演算法規範）**：
  - 考慮真實菱形結構：`deploy.service:S1` 同時掛載兩個平行父層——`workspace.env:prod`（`Priority: 200`）與 `git.repo:pay-api`（`Priority: 100`），而這兩個平行父層的共同上層都是 `org.organization:acme`！
  - 若誤用單純深度優先（DFS），走完 `prod (P200)` 會直接往上走到共同祖先 `acme`，排在 `pay-api (P100)` **之前**——導致**祖父層 `acme` 的預設值越級蓋過直接父層 `pay-api` 的設定**！
  - **標準解法：Kahn 拓撲優先級線性化（Topological Priority Linearization，類似 C3 MRO 不變量）**：
    1. 先在有界預算（`<= MaxTotalAncestors`）內展開 $S_0$ 的完整祖先誘導子圖（驗證每條邊合法、同 `TenantID`、同一節點的多個平行 `ParentLink` 若 `(EdgePriority, InstancePriority)` 完全平手立即 fail-closed 回 `ErrAmbiguousPrecedence`）。
    2. 計算子圖內每個節點的入度（有多少子孫指向它）：**只有入度歸零（代表它底下所有子分支都已排入序列）的節點才可進入 Max-Heap 候選佇列**；佇列內嚴格依 **`(有效優先級 EffectivePriority DESC, 距離目標層深度 ASC)`** 彈出下一個節點！
    3. 若佇列排空時尚有節點入度 `> 0`，代表資料庫實例存在循環參照，立即 fail-closed 回 `ErrScopeCycle`；最後若頂端未含 `"tenant"` 則補上唯一租戶根。
  - **三大數學保證**：
    1. **子層永遠高於其自身任何祖先**（`pay-api` 必排在 `acme` 之前，`prod` 亦必排在 `acme` 之前）；
    2. **互不隸屬的平行分支嚴格依設定之優先級排序**（`prod [P200]` 必排在 `pay-api [P100]` 之前，得出唯一確定性序列：`S1 -> prod [P200] -> pay-api [P100] -> acme -> tenant`）；
    3. **菱形共同祖先去重只出現一次**，且其 `PositiveReachable` 取所有通往該祖先路徑之聯集（只要有一條純 `InheritPermissions` 路徑即為可正向繼承）。
- **快照版本與優先級變更連帶失效鐵律**：子層 `ScopeBinding.AuthorityRevision` 簽章內容**必須包含整個祖先 DAG 所有節點在 `pangolin.resource_scopes` 的 `version`、各平行邊之 `(EdgePriority, InstancePriority)` 與 `tenant_memberships.revision`**；開發者或管理端一旦在執行期調整平行階層優先級並遞增子層 `scopecatalog.BumpVersion`，設定與權限快取於下一毫秒立即重新按新優先級生效！

### 1.3 中立目錄輔助 `persistence/scopecatalog`、刪除保護與拔除腳手架 `CHECK` 鎖死

1. **`persistence/scopecatalog` 公開交易輔助套件**：
   - 提供方言中立（PG / MySQL / SQLite）的 `Register(ctx, ref)`、`SetState(ctx, ref, state)`（`active` / `suspended` / `archived`）、`BumpVersion(ctx, ref)` 與 `GetStateVersion(ctx, ref)`，**強制透過 `database.Current(ctx)` 參與當前可寫 UOW**，讓下游開發者在自己的 `ProjectRepository.Create` / `Transfer` / `Archive` 交易內一行同步 `pangolin.resource_scopes`。
2. **PG `pangolin_scope_authority` 附加遷移（`4960001_scope_authority_open_catalog.sql`）**：
   - 為中立目錄表 `pangolin.resource_scopes` 新增 `FOR SELECT TO pangolin_scope_authority USING (true)` Policy（不賦予任何業務表權限），解除 [`3100005`](../modules/organization/migrations/3100005_authority_reads.sql) 僅能讀 `org.*` 的限制。
3. **多方貢獻刪除保護（`scope.UseChecker` Registry）**：
   - 任何業務模組或子階層模組可向宿主註冊 `UseChecker`（檢查該 `ScopeRef` 下是否仍有子 Scope、業務資料列或未完成 Outbox/Inbox/Jobs），搭配 `FOREIGN KEY (tenant_id, scope_kind, scope_id) REFERENCES pangolin.resource_scopes ON DELETE RESTRICT` 雙重防止誤刪仍有資料的父層。
4. **拔除腳手架業務表 `CHECK(scope_kind='tenant')`**：
   - 修正 `pangolin new`（含 `tenant-only` 範本）與 `pangolin module add --preset crud` 生成之遷移檔，**全面移除業務表上的 `CHECK(scope_kind='tenant')`**，統一由 `pangolin.resource_scopes` 複合外鍵與執行期 `scope.Registry` 把關，實現「初期 `tenant-only` 上線、後期掛載任意新階層時既有業務表**零 `ALTER TABLE`**」。

---

<a id="s-2"></a>

## 2. 九大受影響模組連動改造契約

### 2.1 `modules/identity` 與 `Private / Internal / Public` 三級可見性邊界

- **人類帳號不切碎**：`pangolin_identity.accounts` 與 `sessions` 維持現狀（無須修改 Schema）。
- **同租戶內部公開（`Internal` Visibility，如公司內部公開 Repo / Harbor Internal Project）**：
  - 呼叫者仍須通過正常認證（`PrincipalUser`）與租戶資格檢查；自訂階層 `Provider.Resolve` 見目標節點為 `Internal` 時，即使呼叫者不在專案直屬成員表內，亦動態簽發內建唯讀角色（如 `internal_reader`）之 `ScopeBinding`。
- **未登入匿名公開唯讀（`Public` Visibility，如 Harbor Public Project 匿名 `docker pull` / 公開 Git Repo `clone`）**：
  - **預設全封閉（Fail-Closed）**：一般端點與所有 `CommandEndpoint` / `ReadWrite` UOW 一律拒絕匿名主體。
  - **雙重顯式 Opt-in 放行**：僅當 (1) 讀取端點顯式宣告 `transport.WithAnonymousAllowed(tenantResolver)` 安裝受限主體 `PrincipalRef{Kind: "anonymous", ID: "anonymous"}`，**且** (2) 目標 `ScopeProvider` 實作 `AnonymousScopeProvider` 驗證該節點 `Visibility == Public` 並僅授予公開唯讀角色時，`scope.Registry.Bind` 才准予建立唯讀綁定；任何寫入交易（`uow.ReadWrite`）遇到 `Principal.Kind == "anonymous"` 在 UOW 入口硬性拒絕（`ErrDenied`）。

### 2.2 `security/policy`（`GrantAuthorizer` 平行／跨層優先級裁決、上層否決與 `ExtendScopeKinds`）

在不改動 `4300001` / `4800025` 資料表的前提下，為 `GrantAuthorizer` 選配注入支援平行 DAG 線性化之 `Ancestry`（未注入時 100% 維持現行單層行為）：

1. **線性化多層與平行分支裁決優先序（針對 §1.2 Kahn 拓撲優先級線性化序列 $S_0\text{ [target]} \to S_1 \to \dots \to S_k\text{ [tenant]}$）**：
   - **不可突破之硬邊界（永遠最先檢查）**：
     - 委派憑證天花板（`identity.CheckDelegation` / API Key `Permissions` 上限）、`ProviderSystem` / `ProviderTenant` 禁令、任何 `HardRestriction == true` 祖先分支之 `Explicit Deny`／`Restrictions`，以及目標層 $S_0$ 對呼叫者之明確 `Deny`，**在任何模式下皆直接回傳 `scope.ErrDenied`**。
   - **依 `ParallelConflictMode` 處理平行父分支決策**：
     - **`ParallelDenyWins`（預設）**：先掃描所有祖先 $S_1 \dots S_k$，任一活躍分支對目標 `permission`（或其父權限 `Registry.Ancestors(permission)`）存在未被同節點更高優先權覆寫之 `Explicit Deny` 即回 `scope.ErrDenied`；通過後，先看 $S_0$，再依線性化優先級順序 $S_1 \to \dots \to S_k$ 查找第一個 `PositiveReachable == true` 且 `AllowsScopeKind(S_0.Kind)` 之正向 `Allow`（含 `ProviderUser` 與 `Inheritable: true` 之 `ProviderRole`）。
     - **`ParallelPrecedenceOverride`（顯式優先級覆寫）**：在通過上述硬邊界後，嚴格依線性化優先級順序 $S_0 \to S_1 \to \dots \to S_k$ 逐節點評估：若高優先級平行分支 $S_1$（如 `Priority: 300` 特遣專案層）已得出明確決策（`Allow` 或 `Deny`，其中 `Allow` 仍須 `S_1.PositiveReachable && AllowsScopeKind`），**立即採用 $S_1$ 之決策返回**，不再被低優先級平行分支 $S_2$（如 `Priority: 100` 一般部門層）之預設角色 `Deny`/`Allow` 干擾；若 $S_1$ 為 `Abstain` 才繼續往 $S_2 \dots S_k$ 回退。
   - **`GovernanceOnly` 斷路保護**：任何僅經由 `GovernanceOnly` 邊到達之祖先（`PositiveReachable == false`，如 `Enterprise -> Organization`），其正向角色與 `Allow` 永遠不向下生效，100% 守住 M2/A77 隔離契約。
2. **`EffectivePermissions(ctx)` 完全對齊**：`GET /permissions/effective` 與 `Manager.EffectivePermissions` 使用同一條多跳鏈路批次快照計算，確保前端 UI 權限清單與後端 `Authorize` 裁決 100% 一致（延續 `v0.8.5` 保證）。
3. **後期掛載擴充口 `DefinitionBuilder.ExtendScopeKinds(kind string, codesOrGroups ...string)`**：
   - 當開發者後期新增自訂階層（如 `"harbor.project"`），若某既有模組先前將權限限定於 `AllowedScopeKinds: ["org.organization"]`，開發者可於應用啟動組裝期顯式呼叫 `ExtendScopeKinds` 合法擴充（仍受父子權限 `AllowedScopeKinds` 相容性檢查與啟動 Provenance 紀錄約束，免改舊模組原始碼）。

### 2.3 `modules/apikey` × `security/identity`（Harbor Project Robot 與選配子樹委派）

1. **`identity.Result` 攜帶一等 `KeyScopeConstraint`**：
   - 無論 `AuthorityModeIndependentService`（Harbor Project Robot / Repo Deploy Token）或 `AuthorityModeCreatorBound`，`apikey.Verify` 皆於已驗證之 `identity` Context 安裝不可竄改的 `BoundScope` 與 `ScopePolicy`（預設 **`ScopePolicyExact`**；選配 `ScopePolicySubtree` 或 `ScopePolicyAllowlist`）。
2. **Project Robot 零膠水自動准入**：
   - 在 `ScopeRef = (T, "harbor.project", "proj-a")` 內呼叫 `apikey.Service.Create` 時：
     - 建立者必須在 `proj-a` 同時擁有 `apikeys.manage` 及欲發放之**全部權限**（天花板保護）；
     - 當外部 CI 持該 Robot Key 呼叫 API 時，若請求未帶 `X-Scope-*` 且路由未指定其他 Scope，`ScopeSelector` 可直接採用憑證已驗證之 `BoundScope`（若 URL 路由指向 `proj-b` 而拿 `proj-a` Robot Key 呼叫，於路由比對與 `authorizeLoadedKey` 雙重攔截回 `403`）；
     - `hierarchy.Provider`（及升級後之 `modules/organization`）對 `PrincipalService("apikey:<id>")` 直接查驗 `pangolin.resource_scopes` 處於 `active` 且與已驗證 `identity` 之 `ScopePolicy` 吻合即簽發准入快照，**徹底免除手工雙寫 `scope_grants` 與 `tenant_memberships`**！
3. **選配 Org 級跨子專案機器人（`ScopePolicySubtree` / `ScopePolicyAllowlist`）**：
   - 針對 Harbor System/Org Robot 或 GitHub Org Fine-Grained Token（建於 `org-a`，允許存取 `org-a` 底下全部或指定幾個 `harbor.project`）：`authorizeLoadedKey` 透過 `scope.Ancestry` 即時驗證當前請求綁定之 `proj-1` 的活躍祖先鏈確實包含 `k.Scope`（`org-a`），且在 `Allowlist` 內；**一旦 `proj-1` 被轉移出 `org-a`，該 Org Robot 對 `proj-1` 的存取權在下一毫秒立即自動失效**！

### 2.4 `platform/settings` 與 `platform/features`（N 層設定繼承與單調配額天花板）

- **`platform/settings`**：移除 `settings.go` 硬寫 `switch`，改由 `scope.Ancestry` 動態產出解析順序：
  `user`（若未設 `DisallowUserLayer`）→ `LayerName(S_0.Kind)` → `LayerName(S_1.Kind)` → … → `tenant` → `global` → `config` → `default`。加密設定 AAD `settingAAD` 本已包含 `(TenantID, Kind, ID, UserKind, UserID, Key)`，天然防止跨自訂專案剪貼密文！
- **`platform/features`**：
  - `features.Service`（`Ceiling: true`）直接受惠於 `settings.Result.Candidates` 完整父鏈，自動實現多層單調配額上限（例如 `Tenant = 100 GiB`、`Org = 40 GiB`、`Harbor Project = 10 GiB` 取最小值 `10 GiB`；Project 管理員即使將自身設定改為 `80 GiB`，仍受上層 `40 GiB` 硬封頂）。
  - `features.PlanEvaluator` 維持 SaaS 商業方案歸屬 `Tenant`，並新增輔助 `RequireScopedQuota(ctx, planFeature, scopedCapSetting, projectedUsage)` 一行同時卡關租戶商業總方案與子專案分配額度。

### 2.5 `platform/ratelimit`、`modules/aiworkspace`、`modules/mcp` 與 `transport/http.RouteScopeResolver`

1. **`platform/ratelimit`**：新增 `DimensionScope`（計數鍵 `scope:<tenant>:<kind>:<id>`，Rule 可選填 `ScopeKind` 僅對特定階層如 `"harbor.project"` 生效）；既有 `DimensionOrganization` 除匹配 `b.Ref.Kind == "org.organization"` 外，若父鏈含 `"org.organization"` 亦可選配歸戶至所屬組織總桶，防止藉開立多個子 Project 繞過組織總限流！
2. **`modules/aiworkspace` & `modules/mcp`**：`aiworkspace.PolicyResolver.buildScopeChain` 改走 `scope.Ancestry`；新增 PG 附加遷移 `4960002_aiworkspace_ancestry_rls.sql` 將 `pangolin_aiworkspace.tool_policies` 之 `SELECT` Policy 放寬為同租戶可讀取父層策略列（`INSERT/UPDATE/DELETE` 維持嚴格精確 `app.scope_kind` + `app.scope_id`）；`mcp.ScopeSelector` 新增語意別名 `ScopeModeMultiScope` 並支援自訂階層探索工具。
3. **`transport/http.RouteScopeResolver`（可改名 URL Slug → 不可變 `ScopeRef`）**：
   - 支援從標準路徑參數（如 `/projects/{project_slug}/...` 或 `/orgs/{org_slug}/repos/{repo_slug}/...`）提取業務 Slug，經租戶隔離快取（綁定 `resource_scopes.version` 與短效負快取）反查不可變 `ScopeRef{TenantID, Kind, ImmutableID}` 後呼叫 `scope.Registry.Bind`。
   - 若請求同時攜帶 `X-Scope-Kind` / `X-Scope-ID` Header 且與路由解析出之 `ScopeRef` 不一致，立即 fail-closed 回 `400 SCOPE_HINT_CONFLICT`；嚴禁從 Request Body 讀取任何 Scope 欄位。

---

<a id="s-3"></a>

## 3. 下游開發者自建階層雙模式套件（`security/scope/hierarchy` + CLI `--preset scope`）

為讓應用程式開發者**不碰框架原始碼即可自己建立新階層**，提供兩種開箱即用模式：

### 3.1 模式 A：領域自管型（Domain-Owned Custom Scope — 適用 `git.repo`、`harbor.project`）

開發者擁有自己的業務資料表（如 `app_projects` 含 `id, tenant_id, parent_scope_kind, parent_scope_id, slug, visibility, storage_limit, ...` 與 `app_project_members`），透過 `hierarchy.NewProvider` 將底層安全協定一次接齊：

```go
// 下游專案自己的 modules/project/scope_provider.go
provider, err := hierarchy.NewProvider(hierarchy.ProviderConfig{
    Kind: "harbor.project",
    Parents: []scope.ParentEdge{
        {ParentKind: "org.organization", Mode: scope.InheritPermissions, Optional: true},
        {ParentKind: "tenant",           Mode: scope.GovernanceOnly},
    },
    AuthorityDB: authorityDB, // 自動優先參與同租戶 active UOW database.Current(ctx)，免 SQLite 死鎖
    Dialect:     dialect,
    Tenants:     tenantAuthority,
    Permissions: grantAuthorizer,
    // 開發者只需專注查自己的領域表，其餘 HMAC 快照簽章、父鏈活躍檢查、Catalog 版號與 Project Robot 准入全由引擎處理！
    LoadNode: func(ctx context.Context, q hierarchy.Queryer, ref scope.ScopeRef, principal scope.PrincipalRef) (hierarchy.NodeSnapshot, error) {
        return repo.LoadProjectAdmission(ctx, q, ref.TenantID, ref.ID, principal)
    },
})
```

### 3.2 模式 B：宣告式純隔離層（Turnkey Declarative Scope — 適用 `workspace.env`、`hospital.department`）

當開發者不需要在階層節點上掛複雜業務欄位，只想快速建立一層或數層自訂名稱的權限／設定／機器人隔離層時：
- 直接以程式碼宣告 `hierarchy.NewDeclarativeModule(hierarchy.DeclarativeSpec{ Kind: "workspace.env", Parents: ..., StaticRoles: ... })`（共用三庫中立泛用節點與成員表 `pangolin_scopes.*`，遷移區間 `4960003`），或執行 CLI **`pangolin module add <name> --preset scope --kind <kind> [--parent <parent_kind>]`** 自動生成完整合規模組與 `pangolintest` 驗收測試。

---

<a id="s-4"></a>

## 4. 分階段交付路線圖（鎖定於 `v1.0.0` 契約凍結前完成）

| 里程碑版本 | 交付範圍 | 資料庫遷移與相容性 |
|---|---|---|
| **`v0.10.0`（核心 SPI 與去硬編碼基座）** | 1. `security/scope` 多模組 `KindRegistration`、平行多父層優先級與衝突策略（`ParallelDenyWins` / `ParallelPrecedenceOverride`）、啟動期階層 DAG 防環／防平手歧義檢查與 Kahn 拓撲優先級線性化 `Ancestry`<br>2. 解開 `platform/settings`、`security/policy.GrantAuthorizer`（含 `Inheritable` 角色與 `ExtendScopeKinds`）、`modules/apikey`（`KeyScopeConstraint` 與同 Scope Robot 自動准入）、`platform/features`、`platform/ratelimit`（`DimensionScope`）、`modules/aiworkspace`、`modules/mcp` 之硬編碼<br>3. `transport/http.RouteScopeResolver`、顯式 `Public` 匿名唯讀邊界，以及**拔除腳手架業務表 `CHECK(scope_kind='tenant')`** | 核心 Go 契約升級；僅含極薄 PG RLS 修正（或隨 `v0.11.0` `4960001`–`4960002` 落地，記憶體／三庫既有表結構 0 破壞） |
| **`v0.11.0`（自建階層套件、CLI 與全鏈路驗收）** | 1. `persistence/scopecatalog` 與 `security/scope/hierarchy`（支援模式 A 領域自管型與模式 B 宣告式純隔離層）<br>2. `modules/organization` 升級接入多模組 `ScopeProvider` 共存與多方 `UseChecker`<br>3. CLI `pangolin module add <name> --preset scope`<br>4. 完整執行並通過 §5 全部 `UC-SH-01`–`UC-SH-18` 與 `JRN-SH-01` / `JRN-SH-02` 真三庫驗收 | 三庫附加遷移 `4960001`–`4960003`（嚴格 `< 5000000`，既有歷史遷移 0 修改） |

---

<a id="s-5"></a>

## 5. 正式驗收案例目錄（Use Cases）、跨模組不變量與「核對是否成功」判定準則

> **強制測試規範**：本節所有驗收案例嚴格遵守 [`tests/usecases/USE_CASES.md`](../tests/usecases/USE_CASES.md) **R1–R14 鐵律**——一律走公開 API 黑箱測試（`*_test` package）、雙租戶雙胞胎夾具（`t-alpha` / `t-beta` 同 ID 與大小寫變體）、每題具備 **4 類斷言**（① `errors.Is`/`errors.As` 精確錯誤碼 ② **獨立連線／獨立 UOW** 讀回持久化狀態 ③ Audit / Outbox / Cache 副作用有或無 ④ 失敗路徑零殘留）、跨三庫矩陣（`S` SQLite / `P` PostgreSQL 18.7 `FORCE RLS` `pangolin_app` / `M` MySQL 8.4），以及屏障併發（`>= 8` goroutines + `-race -count=3`）與注入式 `kernel/clock`（零 `time.Sleep`）。

### 5.1 模組級使用案例清單（`UC-SH-01`–`UC-SH-18`）

| UC ID | 優先序／層級 | 對應測試函式與必測變體（`t.Run`） | 刺激情境與 **4 類必驗結果（Oracle）** |
|---|---|---|---|
| **`UC-SH-01`** | `[P0][U]` | `TestUC_SH_01_MultiModuleProviderDAG`<br>• `four-layer-valid-dag`<br>• `duplicate-kind-rejected`<br>• `missing-required-parent-rejected`<br>• `optional-parent-absent-ok`<br>• `cycle-and-max-depth-rejected` | 多模組分別貢獻 `tenant`、`org.organization`、`harbor.project`、`workspace.env` → 封存成功且 `Ancestors` 順序精確；重複註冊同一 `Kind`、缺少必填 `ParentKind`、`A -> B -> A` 循環或深度 `> 8` → **於任何模組 `Start` 執行前失敗**（以 spy 計數斷言 `started == 0`），錯誤明確點名違規 `Kind` 路徑；`git.repo` 宣告 `org.organization (Optional: true)` + `tenant` 時，不裝 `organization` 仍可正常啟動服務個人倉庫。 |
| **`UC-SH-02`** | `[P0][I:S/P/M]` | `TestUC_SH_02_DomainOwnedCustomScopeLifecycle`<br>• `custom-hierarchy-without-org-module`<br>• `uow-rollback-leaves-no-catalog-row`<br>• `in-use-blocks-delete`<br>• `inventory-blocks-provider-removal` | **完全不載入 `modules/organization`**，由測試模擬下游開發者自建 `hospital.campus -> hospital.department` 領域表與 `hierarchy.NewProvider` → ① 建立節點並寫入業務資料成功，UOW 中途回滾時獨立連線查 `pangolin.resource_scopes` 與領域表皆為 **0 殘留**；② 該科別下有業務資料或未送出 Outbox 時刪除科別回 `ErrInUse`；③ DB 已有 `hospital.department` 資料卻移除該 Provider 重啟時，`CheckInventory` 於 `Ready` 前攔截回 `SCOPE_MIGRATION_REQUIRED`。 |
| **`UC-SH-03`** | `[P0][I:S/P/M]` | `TestUC_SH_03_LateAddedLayerZeroAlterTable`<br>• `phase1-tenant-and-org-baseline`<br>• `phase2-attach-project-and-env-zero-alter`<br>• `twin-tenant-same-id-isolation` | **「後期掛上新階層」跨階段升級驗收**：Phase 1 僅啟用 `tenant` + `organization` 並寫入業務表、Settings、Roles、API Keys；Phase 2 **對既有業務表與平台表執行零 `ALTER TABLE`**，直接掛上開發者新增之 `harbor.project` 與第 4 層 `workspace.env` → ① Phase 1 既有 `tenant`/`org` 資料讀寫與權限 100% 無損；② Phase 2 新建 `workspace.env` 可在同一張業務表、Settings 表、Roles 表、API Key 表正常寫入與查詢；③ `t-alpha` 與 `t-beta` 建立相同 ID `proj-1` / `env-prod` 互不串讀。 |
| **`UC-SH-04`** | `[P0][I:S/P/M]` | `TestUC_SH_04_AncestrySnapshotAndReparentInvalidation`<br>• `personal-to-orgA-to-orgB-transfer`<br>• `parent-suspend-invalidates-child-uow`<br>• `forged-parent-hint-rejected` | **GitHub Repo 跨父節點搬移與父狀態連動**：`git.repo:R1` 初建於個人 `tenant`（Owner `alice`）並寫入 Issue／Blob／Audit，隨後將 `R1` 轉移至 `org-a`，再轉移至 `org-b` → ① 獨立連線查驗業務表 `owner_scope_id` 零改寫，`resource_scopes.version` 單調遞增；② 轉移提交後，`org-a` 管理員持既有 Token 存取 `R1` 於**下一個請求立即 `403`**（快取與舊 `AuthorityRevision` 全失效），`org-b` 管理員立即獲權；③ 停用父層 `org-b` 當下，子層 `R1` 與第 4 層 `env` 同步拒絕新 UOW `Admit`（`403`）。 |
| **`UC-SH-05`** | `[P0][I:S/P/M]` | `TestUC_SH_05_PolicyInheritanceModesAndExplicitDeny`<br>• `governance-only-blocks-positive-cascade`<br>• `inherit-permissions-cascades-roles`<br>• `non-inheritable-role-stays-local`<br>• `ancestor-explicit-deny-vetoes-child-allow`<br>• `effective-permissions-exact-match`<br>• `extend-scope-kinds-audited` | 在 4 層架構 `Enterprise --(GovernanceOnly)--> Org --(InheritPermissions)--> Project --(InheritPermissions)--> Env` 驗證 `GrantAuthorizer`：① Enterprise `owner` **不能**讀寫 Org/Project 資料（`403`，守住 A77），但 Enterprise 對某權限設 `Deny` 時可成功封鎖底下 Org/Project/Env；② Org `owner`（`Inheritable: true`）無須在 Project/Env 建角色指派即可操作 Project/Env，而 Org `billing_only`（`Inheritable: false`）不外溢至 Project；③ Org 或 Project 層設 `Explicit Deny` 時，即使 Env 層對該 User 設 `Allow` 仍必回 `403`；④ `Manager.EffectivePermissions` 回傳集合與逐一呼叫 `Authorize` 結果 100% 相等；⑤ 透過 `ExtendScopeKinds` 擴充既有權限至 `workspace.env` 成功且留存啟動紀錄。 |
| **`UC-SH-06`** | `[P0][H:S/P/M]` | `TestUC_SH_06_HarborProjectRobotExactIsolation`<br>• `create-and-use-without-manual-grants`<br>• `ceiling-prevents-privilege-escalation`<br>• `cross-project-parent-child-denied`<br>• `revoke-and-worker-revalidate-fenced` | **Harbor Project Robot Account 端到端驗收**：於 `harbor.project:proj-a` 建立 `AuthorityModeIndependentService` Robot Key（前綴由 `proj-a` Settings 設定為 `hb_pa_`）→ ① **免手寫任何 `scope_grants`**，Robot 直接帶 Key 呼叫 `proj-a` 端點（含省略 `X-Scope-*` 自動綁定 `proj-a`）回 `200`；② 建立者缺 `artifacts.delete` 時嘗試發給 Robot 回 `403 APIKEY_PERMISSION_ESCALATION` 且 DB 零寫入；③ 持 `proj-a` Robot 打隔壁 `proj-b`、上層 `org-a`、下層 `env-1` 或 `t-beta` 全部 `403`；④ 撤銷 Robot 或封存 `proj-a` 後，HTTP 請求與背景 Worker `Revalidate(LockRow: true)` 立即拒絕。 |
| **`UC-SH-07`** | `[P1][H:S/P/M]` | `TestUC_SH_07_ParentScopeSubtreeAndAllowlistRobot`<br>• `org-subtree-robot-accesses-children`<br>• `org-allowlist-robot-restricted`<br>• `reparented-child-immediately-revoked` | 於 `org-a` 建立 `ScopePolicySubtree` 與 `ScopePolicyAllowlist([proj-1])` 兩種上層機器人 → Subtree Robot 可操作 `org-a` 下 `proj-1`、`proj-2` 但打 `org-b` 之 `proj-9` 回 `403`；Allowlist Robot 打 `proj-2` 回 `403`；當 `proj-1` 轉移給 `org-b` 提交後，`org-a` 的兩種 Robot 對 `proj-1` 立即回 `403`。 |
| **`UC-SH-08`** | `[P0][I:S/P/M]` | `TestUC_SH_08_CreatorBoundKeyAcrossCustomHierarchy`<br>• `inherited-member-creates-repo-pat`<br>• `parent-org-removal-revokes-child-pat`<br>• `identity-suspend-revokes-all-layers` | 使用者 Bob 憑 `org-a` 繼承權限在 `git.repo:R1` 開立 `AuthorityModeCreatorBound` 個人 Token → 當 Bob 被移出父層 `org-a`（即使 `R1` 毫無異動）或在 `modules/identity` 被停權時，該 Token 在 `R1` 的下一次認證與背景工作重驗立即失敗（`401`/`403`）。 |
| **`UC-SH-09`** | `[P0][I:S/P/M]` | `TestUC_SH_09_MultiHopSettingsResolutionAndLock`<br>• `eight-layer-precedence-and-fallback`<br>• `disallow-user-layer-and-locked-config`<br>• `encrypted-aad-blocks-cross-project-copy` | 驗證 `User > workspace.env > harbor.project > org.organization > tenant > global > config > default` 完整解析鏈與 `Inspect().Chain`：逐層寫入與刪除皆精準回退；`DisallowUserLayer: true` 阻擋 User 覆寫專案政策；`IsLocked` 鎖定鍵禁止任何自訂子層修改；將 `proj-a` 的加密設定密文直接用 SQL 複製到 `proj-b` 時，因 AAD 綁定 `(tenant, kind, id)` 解密必失敗拒絕（防剪貼攻擊）。 |
| **`UC-SH-10`** | `[P0][I:S/P/M]` | `TestUC_SH_10_HierarchicalFeatureQuotaCeiling`<br>• `monotonic-quota-min-across-layers`<br>• `parent-tightening-immediately-caps-child` | `features.Service`（`Ceiling: true`）於 `Tenant(100) -> Org(40) -> Project(10)` 取 `10`；若 Project 自行調高設定為 `80`，有效配額仍被父層 `Org(40)` 封頂；當父層 Org 臨時收緊為 `5` 時，Project 下一次評估立即降為 `5`（零過期快取逃逸）。 |
| **`UC-SH-11`** | `[P1][H]` | `TestUC_SH_11_RateLimitCustomScopeDimension`<br>• `per-project-isolation`<br>• `parent-org-aggregate-cap` | `ratelimit` 綁定 `DimensionScope(ScopeKind: "harbor.project", Limit: 5)` 與 `DimensionOrganization(Limit: 8)`：`proj-a` 打滿 5 次回 `429` 時，同組織 `proj-b` 仍可通過 3 次（第 4 次觸發組織總上限 8 次回 `429`），證明子專案隔離與防開多專案洗配額同時成立。 |
| **`UC-SH-12`** | `[P0][H:S/P/M]` | `TestUC_SH_12_RouteSlugResolverAndRenameSafety`<br>• `nested-slug-org-and-repo-resolution`<br>• `rename-and-slug-reuse-no-cross-read`<br>• `header-vs-route-conflict-400`<br>• `body-owner-injection-ignored` | `RouteScopeResolver` 解析 `/orgs/{org}/repos/{repo}/issues`：① 正常將 `acme/backend` 解析為不可變 `ScopeRef{T, "git.repo", repoUUID}`；② `backend` 改名為 `legacy`，另建新 Repo 取名 `backend` 後，打 `/orgs/acme/repos/backend/issues` 絕不會讀到舊 Repo 資料或快取；③ URL 為 `acme/backend` 卻帶 `X-Scope-ID: other-uuid` 回 `400 SCOPE_HINT_CONFLICT`；④ Body 偷塞 `"scope_id"` 無法改變寫入歸屬。 |
| **`UC-SH-13`** | `[P1][H:S/P/M]` | `TestUC_SH_13_PublicInternalPrivateVisibility`<br>• `private-members-only`<br>• `internal-same-tenant-readonly`<br>• `public-anonymous-optin-read-only`<br>• `public-anonymous-write-hard-blocked` | `harbor.project` 三種可見性：`Private` 拒絕同租戶非成員（`403`）與匿名（`401`）；`Internal` 允許 `t-alpha` 任一活躍員工唯讀 `pull`（`200`），但拒絕 `push`（`403`）與跨租戶 `t-beta` 員工（`403`）；`Public` 僅在標記 `WithAnonymousAllowed` 之唯讀端點放行匿名 `pull`（`200`），匿名打任何寫入端點或未標記端點一律回 `401`/`403` 且 DB 零異動。 |
| **`UC-SH-14`** | `[P0][I:P]` | `TestUC_SH_14_PostgresForceRLSAndAuthorityRoleMatrix`<br>• `authority-role-reads-custom-kinds`<br>• `app-role-exact-owner-zero-leak`<br>• `aiworkspace-ancestry-policy-rls`<br>• `app-only-rls-mode-parity` | **真實 PostgreSQL 18.7 雙姿態（預設三角色 `FORCE RLS` 與選配單帳號 `app_only`，見 [v0.10 規劃書 §7](panGOlin-framework_v0.10%20AI%20鐵籠護欄、測試工具箱與網路邊界規劃書.md#s-7)）實測**：① `enforced` 下 `ValidateAppRole` 通過，`pangolin_scope_authority` 可正常讀取 `scope_kind = 'harbor.project'` 之 `resource_scopes`；② 在 `pangolin_app` 綁定 `org-a` 或 `proj-a` 的交易內故意執行不帶 `WHERE` 的裸 `SELECT * FROM business_items`，**回傳列數嚴格只含當前單一精確 Scope（看不到子層 `proj-a` 或兄弟 `proj-b` 任何一列）**；③ `pangolin_app` 在 `workspace.env` 下可經 RLS 讀取上層 `harbor.project` 之 `aiworkspace.tool_policies`，但嘗試 `UPDATE` 父層策略列被 PG RLS 直接拒絕；④ `rls_mode = app_only` 單一普通帳號下，自訂／平行階層之應用層讀寫隔離與 `enforced` 業務結果 100% 一致。 |
| **`UC-SH-15`** | `[P0][I:S/P/M]` | `TestUC_SH_15_BarrierConcurrencyRaceAndRevocation`<br>• `16-goroutines-write-transfer-revoke` | `ucharness.Barrier(16)` 於 `-race -count=3` 下同時放行：子層 `proj-1` 業務寫入、父層 `org-a` 撤銷成員角色、`proj-1` 跨組織搬移、Project Robot 撤銷與 `Settings` 更新 → 零 panic、零 data race、零 SQLite `_txlock=immediate` 死鎖，且撤銷／搬移線性化點之後零越權成功寫入。 |
| **`UC-SH-16`** | `[P1][C]` | `TestUC_SH_16_CLIScaffoldPresetScopeAndArchGuard`<br>• `new-app-then-add-scope-and-crud` | 真實執行 `pangolin new` → `pangolin module add project --preset scope --kind harbor.project` → `pangolin module add artifact --preset crud` → 執行 `pangolin check` 與生成專案之 `go test ./...` 全綠通過，且生成之 SQL 遷移不含 `CHECK(scope_kind='tenant')`。 |
| **`UC-SH-17`** | `[P0][I:S/P/M]` | `TestUC_SH_17_DiamondParallelHierarchyAndPrecedence`<br>• `diamond-kahn-linearization-no-grandparent-leapfrog`<br>• `equal-priority-parallel-edges-rejected`<br>• `same-kind-dual-parents-instance-priority`<br>• `dynamic-priority-update-invalidates-cache` | **平行菱形階層（Diamond DAG）與優先級調整驗收**：建構 `deploy.service:S1` 同時隸屬平行父層 `workspace.env:prod (Priority=200)` 與 `git.repo:pay-api (Priority=100)`，兩者共同上層皆為 `org.organization:acme` → ① 驗證 `Ancestors` 與 `settings.Inspect().Chain` 線性化順序嚴格為 `User > S1 > prod(200) > pay-api(100) > acme > tenant`（**共同祖父 `acme` 絕不越級排在 `pay-api` 之前**，且只出現一次）；② 當 `prod` 未設值、`pay-api` 設 `timeout=30`、`acme` 設 `timeout=90` 時，必取 `pay-api` 的 `30`；當 `prod` 亦設 `timeout=10` 時，必取高優先級 `prod` 的 `10`；③ 跨部門專案同時掛兩個同型別 `org.department`（主辦 `InstancePriority=200`、協辦 `InstancePriority=100`）時依實例優先級裁決，若設相同優先級則寫入／解析 fail-closed 回 `SCOPE_AMBIGUOUS_PRECEDENCE`；④ 執行期將主辦／協辦優先級對調並提交 UOW 後，下一次 `settings.Resolve` 與 `policy.Authorize` 立即反映新優先級（零舊快取殘留）。 |
| **`UC-SH-18`** | `[P0][I:S/P/M]` | `TestUC_SH_18_ParallelConflictModesAndCeilingIntersection`<br>• `parallel-deny-wins-default`<br>• `parallel-precedence-override-respects-hard-restriction`<br>• `parallel-quota-ceilings-always-intersect-min` | **平行父層權限衝突策略與雙軸配額交集驗收**：`S1` 同時掛載高優先級 `taskforce:tf-1 (Priority=300)` 與低優先級 `org.department:dept-a (Priority=100)` → ① 預設 `ParallelDenyWins` 下，即使 `tf-1` 給 `Allow`，只要 `dept-a` 有明確 `Deny` 即回 `403`；② 顯式設定 `ParallelPrecedenceOverride` 時，`tf-1 (P300)` 之明確 `Allow` 可覆寫 `dept-a (P100)` 之角色 `Deny`（回 `200`），**但**若第三條平行合規軸 `compliance.zone:pci (Priority=50, HardRestriction=true)` 或上層 `Tenant` 設 `Deny`，或呼叫者持受限 API Key，仍必被硬邊界攔截回 `403`；③ `features.Service (Ceiling: true)` 在平行雙軸（`dept-a` 配額 `40 GiB`、`compliance.zone` 配額 `15 GiB`）下，無論優先級高低，永遠取嚴格交集最小值 `15 GiB`。 |

### 5.2 兩大真實平台端到端驗收旅程（`JRN-SH-01`、`JRN-SH-02`）

1. **`JRN-SH-01 [P0][H:S/P/M]`（`TestJRN_SH_01_HarborProjectAndScopedRobotJourney` — Harbor 模型全鏈路驗收）**：
   - 完整串聯：`Tenant (100 GiB)` → `Organization (40 GiB)` → 建立 `Harbor Project A (Private, 10 GiB)` 與 `Project B (Public)` → 於 Project A 指派 `developer`、建立專屬前綴 `hb_pa_` 之 Project Robot → Robot 推送 Artifact 觸發 `features` 配額檢查、同交易寫入 `platform/audit` 與 `modules/webhook`（僅觸發 Project A 訂閱，Project B 零收到）→ 超出 `10 GiB` 回 `403 FEATURE_QUOTA_EXCEEDED` → Project B 匿名唯讀 `pull` 成功但匿名 `push` 拒絕 → 撤銷 Robot 即時斷流。
2. **`JRN-SH-02 [P0][H:S/P/M]`（`TestJRN_SH_02_GitRepoTransferAndFourLayerEnvJourney` — GitHub / 多環境四層模型全鏈路驗收）**：
   - 完整串聯：使用者 `alice` 於個人 `Tenant` 下建立 `git.repo:app-repo` → 寫入 Issue 與排程 `platform/jobs` → 將 `app-repo` 轉移至 `org.organization:acme`（驗證既有 Issue 零改寫且 `acme` Team 成員透過 `InheritPermissions` 自動獲得 Repo 權限）→ 於 `app-repo` 下後期掛載第 4 層 `workspace.env:prod` → 在 `prod` 設定嚴格部署政策與 `Explicit Deny` 覆寫一般開發者推送權限 → 背景 Job 與 Outbox 事件於 `workspace.env:prod` 重新授權執行並通過獨立連線對帳。

### 5.3 跨模組不變量登錄（`INV-SH-001`–`INV-SH-009`）與「核對是否成功」硬性清單

實作交付時，以下 9 條不變量必須正式登錄至 [`tests/quality/invariants.json`](../tests/quality/invariants.json) 並綁定上述 UC 測試證據：

| 不變量 ID | 核心安全／一致性承諾（禁止出現之狀態） | 綁定驗收測試 |
|---|---|---|
| `INV-SH-001` | **階層圖無環與存在性**：未註冊必填父 `Kind`、重複 `Kind` 或存在有向環／超深之組裝，絕不得進入 `Start` 或 `Ready`。 | `UC-SH-01`、`UC-SH-02` |
| `INV-SH-002` | **Exact-Owner 與 `parent-is-not-union`**：在任何父層 Scope 開啟之交易，透過一般 Repository 或 PG `pangolin_app` 絕不得讀寫子層或兄弟層之業務資料列。 | `UC-SH-03`、`UC-SH-14` |
| `INV-SH-003` | **父鏈版本連帶失效**：任一祖先節點停用、撤權或子節點跨父搬移（Re-parent）提交後，舊 `AuthorityRevision` 與舊快取於下一個頂層操作必失效，零越權殘留。 | `UC-SH-04`、`UC-SH-08`、`UC-SH-15` |
| `INV-SH-004` | **上層 `Deny` 絕對優先與 `GovernanceOnly` 斷路**：上層 `Explicit Deny` 永遠否決下層 `Allow`；正向授權絕不跨越 `GovernanceOnly` 邊界（守住 `Enterprise -> Org` 隔離）。 | `UC-SH-05`、`JRN-SH-02` |
| `INV-SH-005` | **Scoped Robot 圍欄**：`ScopePolicyExact` 機器人絕不得通過任何非自身 `ScopeRef` 之 `ResolveScope` 或 `Authorize`；`Subtree` 機器人於子節點移出該父樹後立即失權。 | `UC-SH-06`、`UC-SH-07`、`JRN-SH-01` |
| `INV-SH-006` | **多層配額單調封頂與 AAD 隔離**：子層設定絕不得突破父層 `Ceiling: true` 上限或 `IsLocked` 鎖定值；跨自訂專案複製加密設定密文必解密失敗。 | `UC-SH-09`、`UC-SH-10` |
| `INV-SH-007` | **Slug 改名零串讀與匿名唯讀硬邊界**：Slug 改名／重用絕不讀到前任 Scope 資料；`anonymous` 主體絕不得進入任何非 `Public` Scope 或任何 `ReadWrite` UOW。 | `UC-SH-12`、`UC-SH-13` |
| `INV-SH-008` | **後期掛載零 `ALTER TABLE` 相容性**：既有 `ScopeAware` 業務表與平台表在新增自訂 `ScopeKind` 前後，無須修改欄位或約束即可跨三庫並行讀寫新舊階層。 | `UC-SH-03`、`UC-SH-16` |
| `INV-SH-009` | **平行階層拓撲保序與優先級決定性**：在多父節點菱形／矩陣 DAG 中，任一子分支必排於其自身祖先之前（禁止共同祖先越級覆寫低優先級子分支）；平行分支嚴格依明確 `(EdgePriority, InstancePriority)` 排序且拒絕平手歧義；平行 `Ceiling: true` 配額永遠取交集最嚴格值。 | `UC-SH-17`、`UC-SH-18` |

#### 核對是否成功之 7 項硬性驗收門檻（Exit Verification Checklist）

實作完成後，必須逐項執行並核對以下 7 項結果全數成立，方可標記完成：
1. **三庫實測全綠（禁 Skip）**：`PANGOLIN_UC_REQUIRE_ALL_ENGINES=1` 下，`UC-SH-01`–`UC-SH-18` 與 `JRN-SH-01`、`JRN-SH-02` 在 **SQLite、PostgreSQL 18.7（`pangolin_app` + `FORCE RLS`）、MySQL 8.4（`utf8mb4_bin`）** 全部 `PASS`（0 `fail`、0 `t.Skip`）。
2. **併發與競態檢測**：`go test -race -count=3 ./security/scope/... ./security/policy/... ./platform/settings/... ./modules/apikey/... ./tests/usecases/...` 零 race、零死鎖。
3. **既有 M0–M7 回歸零破壞**：`tenant-only`、`organization-enabled`、`replacement-contract` 三大既有 Profile 與 `104 / 602` 契約測試全數維持綠燈（特別核對 A77 `Enterprise` 不取得 `Organization` 內容權限未因新增 `InheritPermissions` 而退化）。
4. **不變量與證據鏈閉環**：`INV-SH-001`–`INV-SH-009` 全數寫入 `tests/quality/invariants.json` 與 `tests/usecases/manifest.json`，通過 `python scripts/verify.py` / `usecase_evidence.py` 查核。
5. **T1–T7 覆蓋率與 Fuzz**：新增套件 `security/scope/hierarchy`、`persistence/scopecatalog` 及修改套件原始 statement coverage 逐一 **≥ 90.00%**（全倉 **≥ 92.00%**）；補齊 `FuzzRouteScopeResolver` 與 `FuzzScopeAncestryChain` 原生 Fuzz 測試。
6. **CLI 與腳手架黃金驗證**：`UC-SH-16` 子程序實測 `pangolin new` + `pangolin module add --preset scope` + `pangolin check` 零違規，且 `python scripts/template_bundle.py` 同步無誤。
7. **三語系文件與可編譯範例**：官方文件站（`zh-Hant` / `en` / `ja-JP`）補齊《自訂權限隔離階層與專案機器人開發指南》，內附完整可編譯 Go 範例並通過 `python scripts/check_docs_imports.py`。

---

<a id="s-6"></a>

## 6. 實作防踩坑清單（Implementation Pitfalls）

1. **`AuthorityRevision` 漏簽祖先版本號導致「父層撤權、子層快取繼續放行」地雷**：
   - `hierarchy.Provider` 計算子層 `ScopeBinding.AuthorityRevision` 時，**必須將整條活躍祖先鏈每一層的 `(ScopeRef, catalog.version)` 與 `tenant_memberships.revision` 一併納入 HMAC 簽章**！若只簽子層自己的 `version`，當管理員從父層 `Organization` 移除某員工或停用父層時，子層 `Project` 的 `AuthorityRevision` 不變，`platform/cache`（`Private: true`）與執行中快取就會發生幽靈放行。
2. **跨父節點搬移（Transfer Repo / Project）忘記同交易遞增子節點 `resource_scopes.version` 地雷**：
   - 將 `git.repo:R1` 從 `org-a` 搬移到 `org-b` 時，雖然業務表 `owner_scope_id` 不用改，但**必須在同一個可寫 UOW 內呼叫 `scopecatalog.BumpVersion(ctx, R1)`**，否則舊 `org-a` 時期簽發的 `R1` 快照與 OIDC `CatalogMembership` durable grant 不會立即失效。
3. **SQLite 單寫連線下 `RouteScopeResolver` / `hierarchy.Provider` 旁路死鎖地雷**：
   - 在已開啟同租戶 UOW 的情境下（例如 Use Case 內部呼叫 `CheckMembership`、`AuthorizeCreator` 或巢狀重驗），`hierarchy.Provider` 與 `scopecatalog` **必須無條件優先檢查並複用 `database.Current(ctx)`**；未處於 UOW 時才走唯讀 `AuthorityDB`（SQLite 設定 `?mode=ro` 獨立讀取池），否則在 SQLite `_txlock=immediate` 下必發生自我死鎖。
4. **`GovernanceOnly` 與 `InheritPermissions` 混用時的斷路邊界地雷**：
   - 在 `Enterprise --(GovernanceOnly)--> Org --(InheritPermissions)--> Project` 三層鏈路中：`Org` 的可繼承角色可以流向 `Project`，但 `Enterprise` 的角色因為在 `Enterprise -> Org` 這條邊被 `GovernanceOnly` 斷路，**絕不能穿越 `Org` 隔代流進 `Project`**！反之，`Enterprise` 的 `Explicit Deny` 縮限則**必須**穿透全鏈路封鎖 `Org` 與 `Project`。此不對稱斷路邏輯必須以 `UC-SH-05` 專門斷言鎖死。
5. **不可改動 `tests/fixtures/modules.json` 既有 Bookstore Profile 名單地雷**：
   - [`scripts/contracts.py`](../scripts/contracts.py) 第 309 行硬性檢查 M2 Bookstore fixture 的 `tenant-only` 與 `organization-enabled` 兩個 Profile 名單。自訂階層與四層架構測試應建於 `security/scope/hierarchy`、`tests/usecases/security/scope/` 與 `tests/usecases/journeys/`，切勿竄改歷史 M2 fixture JSON。
6. **未驗證 `X-Scope-Kind` 灌入 OpenTelemetry Metrics 造成高基數記憶體爆炸地雷**：
   - 攻擊者可偽造隨機字串 `X-Scope-Kind: <random-uuid>`；任何可觀測性指標（Metrics）僅在 `scope.Registry.IsRegisteredKind(kind)` 為真時才可將 `kind` 寫入有限集合標籤，未註冊者一律歸類為 `"unsupported"`，且**永遠禁止**將 `scope_id` 或原始 `{slug}` 放入 Metrics 標籤。
7. **背景 `platform/jobs` 與 `events/inbox` 重授權脫離 HTTP Request 地雷**：
   - 背景 Worker 執行排程或消費事件時，只有持久化的 `ScopeRef = (TenantID, Kind, ID)` 與 `PrincipalRef`（無 `*http.Request`、無 URL Slug）。因此開發者在 `hierarchy.ProviderConfig.LoadNode` 中**只能依賴 `(TenantID, ScopeRef, PrincipalRef)` 查詢資料庫**，嚴禁依賴任何 HTTP 層 context 值，確保背景任務與 HTTP 請求享有一模一樣的階層授權與撤權保護。
8. **菱形平行父層誤用單純 DFS 導致「共同祖父越級蓋過低優先級父層」地雷**：
   - 實作 `scope.Registry.Ancestors` 時，**嚴禁**以簡單遞迴 DFS 展開多父節點（否則高優先級分支走到底時會把共同上層 `Organization`/`Tenant` 排在低優先級平行父層之前！）。必須實作 §1.2 之**入度歸零＋Max-Heap 優先級佇列（Kahn 拓撲優先級線性化）**，並以 `UC-SH-17` 菱形案例鎖死驗證。
