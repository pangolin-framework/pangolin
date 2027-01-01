# ADR28：外部與動態權限授權體系（RoleResolver、RuleEvaluator、RoleTemplateStore、Mode C `scope/external`、`externalcred` 與非阻斷 `CheckAuthzDesign`）

- 狀態：Accepted（`feat/dynamic-external-authz`，對齊 `v0.12.0-dev`）
- 責任角色：panGOlin maintainers
- 關聯文件：`design/panGOlin-framework_外部與動態權限授權體系規劃書.md`、ADR16（穩定 Policy 組合）、ADR24（非阻斷靜態診斷）、ADR27（分散式快取與請求 Memo）

## 背景與問題

panGOlin 既有授權架構以封閉四層 `ProviderKind`（`user` / `role` / `tenant` / `system`）與 `security/scope/hierarchy`（本地 DB 自管／宣告式階層）為核心。在基礎設施平台（Drone CI、Git Forge、Harbor、Kubernetes 控制面）場景下存在五項缺口：

1. `GrantAuthorizer` 只依賴 18 個方法的 `GrantStore`，缺乏輕量唯讀的動態角色與規則貢獻介面。
2. `ProviderRole` 強制同實例 `isTargetScope`，且 `Manager.SetGrant` 以控制面 Scope 驗證 `AllowedScopeKinds`，無法在 Tenant 控制面維護供萬級同類子資源（如 `git.repo`）共用的角色模板。
3. Mode A `hierarchy.NewProvider` 強制開 `AuthorityDB` 唯讀交易並要求本地 `pangolin.resource_scopes` 記錄，不適合純外部權威；且 `ReadWrite` UOW `scope.Admit` 會以 `WithLiveAuthority` 重呼 `Resolve`，若無新鮮度視窗會造成單次寫入雙打外部 API。
4. `modules/identity/oidc` 專責登入認證且不持久化上游 OAuth2 Token，無法支援非 OIDC 之 GitHub OAuth App 與旋轉式 Refresh Token。
5. 若直接以 `EnforceAppArchitecture: true` + `DIRECTIVE_BUDGET_LOCK` 硬阻斷自訂 `ScopeProvider.Authorize`，低階 AI 容易陷入試錯死循環。

## 決策

1. **維持封閉四層 `ProviderKind`，以選配唯讀 SPI 擴充 `GrantAuthorizer`（`security/policy`）**：
   - 新增 `RoleResolver`、`RuleEvaluator` 與 `BatchRuleEvaluator`，零破壞既有 `GrantStore` 18 個方法。
   - 動態角色與動態規則一律受硬邊界（API Key 天花板、`ProviderSystem`/`ProviderTenant`/`HardRestriction`/目標 `User` Deny 與父權限 Deny）約束；`CheckRestrictions` 嚴格忽略動態 `Allow`；任何貢獻者故障均 fail-closed。
2. **新增 `RoleTemplateStore` 與三庫附加遷移 `4980001_policy_role_templates.sql`**：
   - 覆寫優先序固定為 `單一實例 permission_grants > 租戶 role_template_grants > 系統 role_template_grants (tenant_id='')`，跨角色 `Deny` 優先。
   - `Manager` 寫入模板 Grant 時強制於 Tenant 控制面並以 `targetScopeKind` 驗證 `AllowedScopeKinds`；`CachedGrantStore` 以 `tplver` / `systplver` 做 O(1) epoch 失效（動態角色絕不進 `prver` 快取）。
3. **新增 Mode C `security/scope/external`（零 DB 交易強制耦合）**：
   - UOW 前預取外部快照並 HMAC-SHA256 簽入 `AuthorityRevision`；UOW 內實作 `RoleResolver` 與 `BatchRuleEvaluator` 僅驗簽讀快照（0 網路 I/O），唯讀與可寫 UOW 缺少有效快照時一律拒絕重新取得。`ForbidFetchInWriteTx` 僅保留來源相容性。
   - 預設 `FreshnessWithinWindow`（`2s`，限同請求 Memo 內複用）避免 `ReadWrite` UOW 雙打外部 API；提供 `FreshnessAlwaysLiveOnWrite`；L2 可選快取採 `MaxStale = 0` fail-closed；`singleflight` 採 leader-cancel 隔離。
   - 最後退路 `CustomAuthorizeEscapeHatch` 必填 `Reason`、啟動記錄 `slog.Warn`，且執行期強制先過 `identity.CheckDelegation` 與 `RestrictionChecker`。
4. **新增純 stdlib `modules/externalcred`（遷移 `4980002_externalcred.sql`、`4980003_oauth_generations.sql`）與 `keyring.PurposeExternalCred`**：
   - 獨立處理非 OIDC OAuth2 PKCE 與機器憑證，走 `platform/httpclient` SSRF 防護與 `keyring.EnvelopeEncryptor` AAD 加密；併發換發採 `singleflight` + `platform/lock` 雙重序列化；提供 `RevokeAccountTokensHook()` 銜接 `identity.Config.OnAccountDeleted`。
5. **新增橋接子套件 `modules/decisions/policy`（嚴守 `V012_MODULE_ISOLATION`）**：
   - 單向依賴 `modules/decisions` 與 `security/policy`；`Undetermined` 一律 fail-closed 回傳錯誤；支援 `RestrictOnly: true`。
6. **比照 ADR24 新增非阻斷 `archguard.CheckAuthzDesign`**：
   - 規則 `AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY` 整合至 `pangolin check` / `pangolin doctor` `[ADVISORY]` 輸出，預設退出碼為 `0`、不進 `archguard.Check` 阻斷式 `Violation`、不觸發 `DIRECTIVE_BUDGET_LOCK`；`pangolin.json` 預留選配 `strictAuthzDesign: false`。

## 授權與兌碼邊界

外部 provider 對非自身 kind 的動態評估不提供角色或決策。L2 命中不能寫入准入使用的請求快照。「最後退路」須注入有效的 `RestrictionChecker`，匿名回呼也須受此檢查，明確拒絕的快照不交給回呼。

`StartOAuth2` 將 verifier 留在伺服器端。`CompleteOAuth2` 在送出請求前按 nonce 一次性取用。多副本共用 `StateSigningKey` 和可原子取用的 `Config.StateStore`。兌碼、刷新和交換機器憑證均須在 UOW 外執行。SQL store 只在沒有 UOW 時允許獨立存取，也會拒絕與綁定租戶不符的操作。

## 後果

- 根 `go.mod` 維持零新增第三方依賴、100% 零 CGO。
- 歷史遷移零修改；新增 `4980001` 至 `4980003` 支援 PostgreSQL（`FORCE RLS` + `app_only`）、MySQL 8.4 與 SQLite。
- `security/policy` 既有 `GrantStore` 實作 100% 原始碼相容；所有既有 `104 / 602` 鎖定測試契約不受影響。

## OAuth 回呼與撤銷的一致性

`OAuthFlowStore` 在授權開始時讀取設定版本、連線刪除次數與主體撤銷次數，將其簽入 state。兌碼前比對版本，兌碼後由同一筆交易鎖定主體版本、鎖定連線並再次比對，才允許寫入。外部請求在交易外完成。即使沒有已綁定 Token，撤銷仍須留下紀錄。連線刪除後保留版本，避免重建同一 ID 時舊 state 再度有效。多副本需共用這些紀錄與一次性 verifier 儲存區。
