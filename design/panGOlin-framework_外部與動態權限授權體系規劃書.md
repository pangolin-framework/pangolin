# panGOlin-framework 外部與動態權限授權體系規劃書

> **狀態**：`Accepted`（Phase 1 與 Phase 2 核心設計已核准，對應 `feat/dynamic-external-authz`；於 `v1.0.0` 公開契約凍結前交付）  
> **對照基線**：[VERSION](../VERSION) `0.12.0-dev`（建於 `v0.10.0`–`v0.11.1` 自訂階層 SPI／`security/scope/hierarchy` 與 `v0.12.0` `modules/decisions` 之上）  
> **相關決策**：[ADR28](../docs/adr/ADR28-dynamic-external-authorization.md)、[ADR16](../docs/adr/ADR16-apikey-creator-bound-and-policy-composition.md)、[ADR24](../docs/adr/ADR24-middleware-and-options.md)、[ADR27](../docs/adr/ADR27-distributed-cache-injection-and-hotpath.md)

### 核心不妥協原則

1. **零新增根依賴、100% 零 CGO**：根 `go.mod` 維持零新增第三方依賴；核心與純 Go 模組不引入 GitHub / Gitea / GitLab / Kubernetes SDK 或 `golang.org/x/oauth2`。
2. **跨三庫可攜性**：所有持久化 Schema 與查詢同步支援 **PostgreSQL 18.7**（含 `FORCE RLS` 與 `rls_mode = app_only` 雙態）、**MySQL 8.4**（`utf8mb4_bin`）與 **SQLite**（WAL / `_txlock=immediate`）。
3. **歷史遷移不可變**：新增遷移一律採附加式且編號 `< 5000000`，緊接現行最高 `4970006_identity_session_webauthn.sql`，使用 **`4980001`–`4980002`**。
4. **100% 向後相容**：不改動既有 `policy.GrantStore` 18 個方法簽章（[grants.go](../security/policy/grants.go)）；`GrantAuthorizer` 新增欄位全部為選配（零值維持現行行為）。`ProviderKind` 維持封閉四層（`user` / `role` / `tenant` / `system`）。
5. **嚴守模組隔離**：遵守 `tools/archguard` 之 `V012_MODULE_ISOLATION`（[imports.go](../tools/archguard/imports.go)），核心 `security/*` 絕不反向 import `modules/decisions` 或任何業務模組；跨模組整合透過獨立橋接套件 `modules/decisions/policy`。
6. **硬安全紅線與軟架構建議分流**：不將架構偏好（如自訂 `ScopeProvider.Authorize`）納入 `EnforceAppArchitecture: true` 的硬阻斷，避免低階 AI 陷入死循環；改以「API 正門 + CLI 範本 + 非阻斷 Advisory 診斷 + 執行期強制兜底 + AI 規則與文件」五層引導。

---

<a id="s-0"></a>

## §0 問題定義、目標場景與實碼缺口清查

### 0.1 解決的核心問題

Go 生態經常被用於建置基礎設施與開發者平台，例如 **Drone CI / Woodpecker**、**Git Forge**、**Harbor 容器倉庫**、**ArgoCD / Rancher / Kubernetes 控制面**。這類平台除了本地 RBAC 與自訂／平行權限隔離階層（`v0.10.0`–`v0.11.1`）外，還依賴兩類**動態授權**能力：

1. **外部權威即時讀取（External Live Authority）**：即時向關聯的 Git Server 讀取 `pull` / `push` / `admin` 權限，或透過 K8s `SubjectAccessReview`、LDAP / IAM 即時取得該主體對目標資源的能力等級。
2. **屬性與脈絡動態條件（Dynamic ABAC / Rule-Based）**：如「僅限週一至週五 09:00–18:00 允許生產部署」、「高風險操作僅限公司 VPN CIDR」、「分支受保護時須額外通過 CEL 決策表規則」。

### 0.2 非目標（Non-Goals）

- 不在框架核心硬編碼特定第三方平台 SDK 或業務模組名稱（如 `git.repo`、`k8s.cluster`）。
- 不破壞 `Exact-Owner` 資料隔離與 PostgreSQL `FORCE RLS`。
- 不允許外部或動態 `Allow` 突破本地 `User Deny`、`Tenant Deny`、`System Deny`、`HardRestriction` 祖先禁令、父權限 Deny 與 API Key 委派天花板（`identity.CheckDelegation`）。
- 不將低階 AI 引導變成硬阻斷死鎖。

### 0.3 實碼缺口清查（G1–G5）

| # | 實碼位置 | 現行限制 | 痛點 |
|---|---|---|---|
| **G1** | [security/policy/grants.go](../security/policy/grants.go) | `GrantAuthorizer` 只依賴 18 個方法的 `GrantStore`，無輕量唯讀的動態角色／規則貢獻 SPI。 | 下游要保留 `*policy.GrantAuthorizer` 四層求值與 Deny 傳播，被迫手寫 `GrantStore` Decorator。 |
| **G2** | [security/policy/database/store.go](../security/policy/database/store.go)、[grants.go](../security/policy/grants.go) | 查詢 `ProviderRole` 強制同實例 `isTargetScope`；`Manager.SetGrant` 強制以控制面 Scope 呼叫 `ValidateForScope(permission, b.Ref.Kind)`。 | 面對萬級 `git.repo` 無法逐筆複製角色列；無法在 Tenant 後台安全編輯僅適用於 `git.repo` 的模板權限。 |
| **G3** | [security/scope/hierarchy/provider.go](../security/scope/hierarchy/provider.go)、[persistence/uow/manager.go](../persistence/uow/manager.go) | Mode A 強制開 `AuthorityDB` 唯讀 tx 並要求目標存在於 `pangolin.resource_scopes`；`ReadWrite` UOW 會附加 `WithLiveAuthority` 重呼 `scope.Admit`。 | 不適合純外部權威；若無新鮮度視窗，單次寫入會在 1ms 內連打兩次 Git API。 |
| **G4** | [modules/identity/oidc/oidc.go](../modules/identity/oidc/oidc.go) | 專責登入認證，強制要求 `id_token` 且不持久化上游 OAuth2 `access_token` / `refresh_token`。 | 無法支援 GitHub 傳統 OAuth App，缺少加密保存與併發安全換發上游 Token 的模組。 |
| **G5** | [tools/archguard/app_cage.go](../tools/archguard/app_cage.go)、[internal/scaffold/agents_template.go](../internal/scaffold/agents_template.go)、[docs/site/scripts/llms.cjs](../docs/site/scripts/llms.cjs) | 尚無「四級授權決策階梯」、`--preset scope --authority external` 骨架與非阻斷式 `CheckAuthzDesign` 診斷。 | AI 容易挑行數最少但繞過 `GrantAuthorizer` 的純自訂 `ScopeProvider.Authorize` 硬寫分支。 |

---

<a id="s-1"></a>

## §1 總體架構與四級授權決策階梯

```mermaid
flowchart TD
    Req["HTTP / Job / MCP 請求"] --> Authn["Authenticate (JWT / Session / API Key)"]
    Authn --> Tenant["Resolve Tenant"]
    Tenant --> Slug["RouteScopeResolver (URL Slug -> 不可變 ScopeRef)"]
    Slug --> ExtProv["security/scope/external Mode C Provider"]
    ExtProv -->|"UOW 前預取 (platform/httpclient + SSRF + CB)"| ExtAPI["外部權威 (Git Forge / K8s / IAM)"]
    ExtProv -->|"取得加密 Token (併發鎖 Refresh)"| ExtCred["modules/externalcred (Phase 2A)"]
    ExtProv -->|"HMAC 簽章快照 -> AuthorityRevision"| UOW["uow.Manager.Within (DB 交易內 0 網路 I/O)"]
    UOW --> GA["*policy.GrantAuthorizer"]
    GA --> GS["policy.GrantStore (本地四層 Grant & 指派)"]
    GA --> TS["policy.RoleTemplateStore (Scope-Kind 共用模板 / 4980001)"]
    GA --> RR["policy.RoleResolver (驗簽讀取快照 Roles)"]
    GA --> RE["policy.RuleEvaluator / BatchRuleEvaluator"]
    RE -->|"可選橋接 (遵守 V012_MODULE_ISOLATION)"| DecPol["modules/decisions/policy (Phase 2B)"]
    DecPol --> CEL["modules/decisions + decisions/cel (DMN / DAG)"]
    GA --> Anc["scope.Ancestry (多層 / 平行 DAG 治理限制)"]
```

| 順位 | 適用情境 | 標準選型 | 是否經由 `*policy.GrantAuthorizer` |
|---|---|---|---|
| **第 1 順位（首選）** | 外部系統決定角色／能力等級（Git `pull`/`push`/`admin`、K8s `view`/`edit`/`admin`、LDAP/IdP 群組） | **`security/scope/external`** + **`policy.RoleResolver`** + **`RoleTemplateStore`** | 是（完整走四層求值、模板覆寫、Deny 優先與 `EffectivePermissions`） |
| **第 2 順位** | 動態條件／ABAC 或外部單動作直判（時段、IP CIDR、分支保護、K8s SAR、CEL 規則表） | **`policy.RuleEvaluator`**（支援 `BatchRuleEvaluator`）或 **`modules/decisions/policy`** | 是（動態 `Allow`/`Deny` 受硬邊界約束，`Undetermined` 一律 fail-closed） |
| **第 3 順位** | 單筆資料列歸屬／業務狀態檢查 | **`policy.ResourcePolicy`**（配雙權限 `*.update` / `*.update.any`，僅讀 UOW 內 DB 狀態、禁打外部 HTTP） | 是（配合 `policy.Require` 與 `application.Runner`） |
| **第 4 順位（最後退路）** | 極罕見無法對應至 `policy.Registry` 之遺留協定 | **`CustomAuthorizeEscapeHatch`**（必填 `Reason`、啟動 `slog.Warn`、Advisory 提醒） | 否（但**執行期仍強制先過 `identity.CheckDelegation` 與 `policy.RestrictionChecker`**） |

---

<a id="s-2"></a>

## §2 Phase 1A：`security/policy` 動態貢獻 SPI 與 Scope-Kind 共用角色模板

### 2.1 動態角色與動態規則介面（`security/policy/dynamic.go`）

- `RoleResolver`: `ResolveRoles(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef) ([]string, error)`
- `RuleEvaluator`: `Evaluate(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permission string) (Decision, error)`
- `BatchRuleEvaluator`: 內嵌 `RuleEvaluator`，新增 `EvaluateBatch(ctx context.Context, target scope.ScopeRef, principal scope.PrincipalRef, permissions []string) (map[string]Decision, error)`
- `GrantAuthorizer` 新增選配欄位：`TemplateStore RoleTemplateStore`、`RoleResolvers []RoleResolver`、`RuleEvaluators []RuleEvaluator`（未填時 100% 維持既有行為）。

求值硬規則：
1. 永遠先驗 `ValidateForScope`、`identity.CheckDelegation` 與硬邊界（`ProviderSystem`、`ProviderTenant`、`HardRestriction` 祖先、目標 `User` Deny、未覆寫之父權限 Deny）。
2. `RoleResolvers` 回傳的動態角色僅用於當前 `target` 並與 `Store.PrincipalRoleIDs` 聯集去重排序；任一錯誤立即 fail-closed。
3. 同一 `roleID` 覆寫順序：`單一實例 permission_grants > 租戶 role_template_grants > 系統 role_template_grants (tenant_id='')`；跨角色間一律 `Deny` 優先。
4. `RuleEvaluators`（先查父權限動態 `Deny`，再查目標權限）：任一錯誤 fail-closed；任一 `Deny` 立即阻擋（優先於 `Role Allow` 與模板 `Allow`）；僅在無任何本地/祖先/動態顯式拒絕且本地 `User == Abstain` 時才採納動態 `Allow`。
5. `CheckRestrictions`（ADR16）合併 `RoleResolvers` + `TemplateStore` + `RuleEvaluators` 中的 `Deny`，**嚴格忽略所有動態 `Allow`**。
6. `EffectivePermissions` 優先呼叫 `BatchRuleEvaluator.EvaluateBatch` 避免 N+1；任何非 `ErrDenied` 錯誤中止並回傳錯誤，絕不輸出局部結果。

### 2.2 Scope-Kind 共用角色模板（`RoleTemplateStore` + 遷移 `4980001`）

獨立選配介面 `RoleTemplateStore`（8 個方法：`CreateRoleTemplate`、`UpdateRoleTemplate`、`DeleteRoleTemplate`、`GetRoleTemplate`、`ListRoleTemplates`、`SetTemplateGrant`、`ListTemplateGrants`、`SnapshotTemplateRules`），不修改既有 `GrantStore`。

三庫附加遷移 `4980001_policy_role_templates.sql`（PostgreSQL `pangolin_security.role_templates` 與 `role_template_grants`，含 `FORCE RLS` + 系統模板唯讀政策 + deployment/`pangolin_host` 政策；MySQL 8.4 `utf8mb4_bin` 與 SQLite 採 `pangolin_security_role_templates` / `pangolin_security_role_template_grants` 並具 `CHECK` 與複合 `FOREIGN KEY ... ON DELETE CASCADE`）。

- `policy.Manager`：新增 `WithRoleTemplateStore`（自動偵測 `store.(RoleTemplateStore)`）與 7 個管理方法，強制要求呼叫端位於 `tenant` Scope，寫入 Grant 時以 **`targetScopeKind`** 執行 `ValidateForScope`。
- `security/policy/http`：新增 6 條管理端點（`/role-templates/{scope_kind}` CRUD 與 `/grants`），套用 `AdminSecurityHeadersConfig()`。
- `CachedGrantStore`：新增 O(1) epoch 鍵 `tplver` 與 `systplver`，寫入後經 `uow.CacheInvalidateAfterCommit` 失效；動態角色不進 `prver` 快取。

---

<a id="s-3"></a>

## §3 Phase 1B：`security/scope/external` — Mode C 外部權威 `ScopeProvider`

- 與 `security/scope/hierarchy` 的 Mode A（領域自管 DB）、Mode B（宣告式 DB）並列為 **Mode C（外部權威型）**，零 DB 交易強制耦合。
- `CatalogPolicy`: `CatalogNone`（預設，免預建 `resource_scopes`）或 `CatalogRequireActive`（驗證本地 `pangolin.resource_scopes` 為 `active`）。
- `AdmitFreshnessPolicy`: 預設 `FreshnessWithinWindow`（`RequestFreshnessWindow = 2s`，同請求內複用剛簽發且合法的 HMAC 快照，解決 `ReadWrite` UOW `WithLiveAuthority` 雙打外部 API）；可選 `FreshnessAlwaysLiveOnWrite`。
- 併發去重：`singleflight` 合併相同 `(tenant, kind, id, principal)` 查詢，leader 取消不毒害 waiter（對齊 `INV-CACHE-003`）。
- L2 可選短快取（`kcache.Store`）：鍵綁定完整 `(tenant, kind, id, principal.Kind, principal.ID)`，**`MaxStale = 0` fail-closed**（miss 後外部故障絕不回退陳舊 Allow）。
- `ForbidFetchInWriteTx`（預設 `true`）：活躍可寫 UOW 內若無已驗簽快照且企圖發起遠端 `FetchAuthority`，立即 fail-closed 回 `scope.ErrAuthorityUnavailable`。
- 錯誤映射：`401`/`403`/`404` → `scope.ErrDenied`（403）；`429`/`5xx`/timeout/熔斷開啟/網路故障 → `scope.ErrAuthorityUnavailable`（503）。
- 同時實作：`scope.ScopeProvider`、`scope.HierarchyProvider`、`scope.MembershipChecker`、`scope.AnonymousScopeProvider`、`policy.RoleResolver`、`policy.BatchRuleEvaluator`。
- 最後退路 `CustomAuthorizeEscapeHatch`：必填 `CustomAuthorizeReason`、啟動記 `slog.Warn`，且執行期強制先過 `identity.CheckDelegation` 與 `Restrictions.CheckRestrictions`。

---

<a id="s-4"></a>

## §4 Phase 2A：`modules/externalcred` — 通用外部系統連線與 OAuth2／機器憑證庫

- 100% 純 Go 標準庫自建（`net/http` + `crypto/sha256` S256 PKCE + `platform/httpclient` + `security/keyring.EnvelopeEncryptor` + `platform/lock`），新增 `keyring.PurposeExternalCred = "external.credential"`。
- 支援 `oauth2_pkce`（不要求 `id_token`，相容 GitHub OAuth App、Gitea、GitLab、Bitbucket、Harbor）與 `machine_token`（PAT / Bearer / 可插拔 `TokenExchanger`）。
- `AcquireAccessToken`：距到期 `< RefreshLeadTime`（預設 `60s`）時經進程內 `singleflight` + 跨實例 `platform/lock` 序列化、Double-Check DB 最新 `version`、交易外換發 token、樂觀鎖回寫 DB 與 `platform/audit`。
- 提供 `RevokeAccountTokensHook()` 直接掛載至 `modules/identity.Config.OnAccountDeleted` 同交易撤銷憑證。
- 三庫附加遷移 `4980002_externalcred.sql`（`pangolin_externalcred.connections` 與 `principal_tokens`，含 PG `FORCE RLS` + deployment/`pangolin_host` 政策，相容 `WithPostgresRLS(false)`）。

---

<a id="s-5"></a>

## §5 Phase 2B：`modules/decisions/policy` — CEL／決策引擎動態 ABAC 授權橋接

- 獨立橋接子套件（`archguard` `V012_MODULE_ISOLATION` 白名單放行，僅單向依賴 `modules/decisions` 與 `security/policy`）。
- 實作 `policy.RuleEvaluator` 與 `policy.BatchRuleEvaluator`。
- 嚴格三態映射：`allow` → `policy.Allow`（`RestrictOnly: true` 時轉 `Abstain`）、`deny` → `policy.Deny`、`abstain` → `policy.Abstain`、未知輸出 → `ErrInvalid`、**任何 `Undetermined` 一律 fail-closed 回傳包裹 `*decisions.UndeterminedReason` 的錯誤**。

---

<a id="s-6"></a>

## §6 五層防 AI 走歪路體系（非阻斷診斷與文件引導）

1. **L1 API 正門**：`external.NewProvider` 只需 `FetchAuthority` 接 `GrantAuthorizer`，免寫 `Authorize`；最後退路明確命名 `CustomAuthorizeEscapeHatch`。
2. **L2 執行期兜底**：`CustomAuthorizeEscapeHatch` 仍強制先跑 `identity.CheckDelegation` 與 `policy.RestrictionChecker`。
3. **L3 CLI 範本**：`pangolin module add <name> --preset scope --kind <k> --parent <p> --authority external`。
4. **L4 非阻斷靜態診斷**：`tools/archguard.CheckAuthzDesign`（規則 `AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY`），整合進 `pangolin check` / `pangolin doctor` `[ADVISORY]` 區塊，**預設退出碼 `0`、不進 `archguard.Check` 阻斷式 `Violation`、不消耗 `DIRECTIVE_BUDGET_LOCK`**；`pangolin.json` 預留選配 `strictAuthzDesign: false`。
5. **L5 AI 規則與三語系文件**：`internal/scaffold/agents_template.go`、`docs/site/scripts/llms.cjs`、官網三語系 `capability-catalog.md`、專章 `security/dynamic-and-external-authorization.md` + `_snippets/external_authz.go`、`authorization.mdx`、`custom-scope-hierarchy.md`、`definitions-and-grants.md`、`archguard-and-anti-patterns.md`、`cli-module.md`、`docs/guides/anti-patterns.md`。

---

<a id="s-7"></a>

## §7 不變量、驗收案例與端到端旅程

- **不變量**：`INV-EXT-001`–`INV-EXT-006`（登錄於 `tests/quality/invariants.json`）。
- **驗收案例**：`UC-EXT-01`–`UC-EXT-12`（實作於 `tests/usecases/security/externalauthz/`，登錄於 `tests/usecases/manifest.json` 與 `USE_CASES.md`）。
- **端到端旅程**：`JRN-EXT-01`（`tests/usecases/journeys/jrn_ext_01_test.go`，Drone-CI 風格動態 Git 專案授權全鏈路：OAuth2 PKCE → `RouteScopeResolver` → `scope/external` → `RoleTemplateStore` 調整 → 本地 `User Deny` → Creator-bound API Key & Delegated Job 撤權失效 → 外部斷線 `503` → `modules/decisions/policy` CEL 維護時段阻擋）。
- **品質門檻**：T1（新增 production package 逐一 ≥ 90%）、T2（`Fuzz*`）、T3（對抗負測試）、T4（屏障併發 / `-race`）、T5（三庫可攜 / 升級遷移）、T6（`contracts.py check` / `archguard` / 三語系文件）、T7（`Benchmark*`）。
