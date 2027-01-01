---
title: 選擇版本與安全升級指南
sidebar_label: 升級指南
description: 說明如何固定 panGOlin 版本依賴、升級前的標準檢查，以及透過 pangolin upgrade 安全升級生成專案。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **你在架構中的位置**：`版本治理與維護` **`[ 鎖定正式版本 Tag → 預覽升級影響（upgrade plan）→ 備份遷移 → 驗證與回滾預案 ]`**

本文件對應開發中的 **panGOlin v0.12.0-dev**（最新已發布正式版為 **`v0.11.1`**；已發布之 `v0.11.0`、`v0.10.0`、`v0.9.2`、`v0.9.1`、`v0.8.5`、`v0.8.3`、`v0.8.2`、`v0.8.1`、`v0.7.1`、`v0.6.0`、`v0.5.1`、`v0.4.0`、`v0.3.0`、`v0.2.0` 與 `v0.1.0` 完整文件保留於頁首版本選單中；`v0.7.0` 與 `v0.9.0` 已宣告 `retract`，分別由 `v0.7.1` 與 `v0.9.1` 及後續版本取代）。未來發布新版本後，歷史版本文件與程式碼範例將會凍結保留。

---

## 從 `v0.11.1` 升級至 `v0.12.0-dev`（預覽：決策引擎、WebAuthn/Passkeys、SCIM 2.0、密鑰 Builder、Mode C 外部授權與統一分頁 DTO）

:::tip[New in v0.12.0-dev]
`v0.12.0-dev` 建構於 `v0.11.1` 之上，交付五大主軸：(1) 決策與規則模組（`modules/decisions`、`modules/decisions/cel`、`modules/decisions/stateful`、`modules/decisions/ai`、`modules/workflow/cel`）；(2) WebAuthn/Passkeys（`modules/identity/webauthn`）與 SCIM 2.0（`modules/scim`）；(3) 可重排 `config.Builder`、多來源 `SecretStore` 與純 Go `kernel/config/oskeyring`；(4) 動態與外部權限授權 Mode C（ADR28、`security/scope/external`、`modules/externalcred`、`modules/decisions/policy`）；(5) 統一分頁契約、Keyset SQL 與強型別 Query DTO（ADR29、`application/paging`、`TypedQueryEndpoint`）。同時維持 `workflow.StepSpec` 與 `identity.Session` 既有值語意與結構形狀相容（改採獨立 `ConditionalDefinitionSpec`／`ConditionalStepSpec`／`ConditionalDefinitionStore` 與 `SessionAuthenticationStore` 介面）。**尚未發布正式 `v0.12.0` tag，正式專案仍應固定 `@v0.11.1`。**
:::

1. **附加型遷移（`4970001`–`4970006` 與 `4980001`–`4980003`，僅套用啟用模組）**：
   - `4970001_decisions.sql`（`modules/decisions/database`，三庫）
   - `4970002_decisions_cel.sql`（`modules/decisions/cel/database`，三庫）
   - `4970003_decisions_stateful.sql`（`modules/decisions/stateful/database`，三庫）
   - `4970004_identity_webauthn.sql`（`modules/identity/webauthn/database`，三庫）
   - `4970005_scim.sql`（`modules/scim/database`，三庫）
   - `4970006_identity_session_webauthn.sql`（`modules/identity/database`，三庫；新增 `session_authentications` 表以同交易記錄驗證方法證據）
   - `4980001_policy_role_templates.sql`（`security/policy/database`，三庫；三層角色模板覆寫）
   - `4980002_externalcred.sql`（`modules/externalcred/database`，三庫；無 `id_token` S256 PKCE OAuth2 與機器憑證庫）
   - 請先套用 `4980003_oauth_generations.sql`，再一起升級所有副本並重新開始待完成的授權。自訂 PKCE 儲存區須實作 `OAuthFlowStore`。撤銷帳號憑證、更新連線或刪除後重建同一 ID 都會使舊回呼失效。服務在兌碼前與寫入時分別核對版本。權杖回應可省略 `expires_in`，提供時須為可表示的正整數秒數。
2. **可重排組態、多來源 Secrets 與 `oskeyring`**：
   - 保留向後相容的五層 `config.NewLoader`（`defaults < file < secrets < environment < cli`），新增可重排 `config.Builder` 與 `app.WithConfigBuilder`（與 `app.Sources` 互斥，同時傳入會拒絕啟動）。
   - 新增純標準庫 `SecretStore` 家族（`MapStore`、`ChainStore`、`RouterStore`、`DirStore`、`UserSecretsStore`、`KeyPerFileProvider`）與純 Go 零 CGO `kernel/config/oskeyring`（Windows 單筆上限 2560 bytes；Linux 無 D-Bus 環境回傳 `ErrUnavailable`），搭配 CLI [`pangolin secrets`](cli-secrets.md)。詳見[可重排組態與多來源密鑰](../fundamentals/secrets.md)。
3. **動態與外部權限授權（Mode C，ADR28）**：
   - 新增 `security/scope/external`（交易外預取並以 HMAC-SHA256 簽入 `ScopeBinding.AuthorityRevision`，禁止在 UOW 內重新擷取快照）、`policy.RoleResolver`／`RuleEvaluator`／`BatchRuleEvaluator`／`RoleTemplateStore`、`modules/externalcred`（`keyring.PurposeExternalCred`）與 `modules/decisions/policy`（`RestrictOnly: true`，`Undetermined` fail-closed）。
   - CLI 新增 `pangolin module add <name> --preset scope --kind <KIND> --parent <PARENT> --authority external`；`pangolin check` 與 `pangolin doctor` 執行非阻斷式 `archguard.CheckAuthzDesign`（可於 `pangolin.json` 顯式啟用 `"strictAuthzDesign": true`）。詳見[動態與外部權限授權](../security/dynamic-and-external-authorization.md)。
4. **統一分頁契約與強型別 Query DTO（ADR29）**：
   - 新增純標準庫 `application/paging`（由 `PAGING_CONTRACT_PURITY` 把關）、`persistence/database` `WhereBuilder.KeysetAfter`／`EntitySelect.After`（由 `PERSISTENCE_NO_APPLICATION_IMPORT` 把關）、`transport/http` `DecodeQuery`／`TypedQueryEndpoint`（納入 `AUTHZ_ENDPOINT_REQUIRES_POLICY`），以及 `VersionedRouter` 自動編譯 OpenAPI 3.1 DTO Schema。
   - 五個內建模組新增選配 `Paged*Store` 介面（保留既有 Store 介面）：`modules/identity`、`modules/filemanagement`、`modules/objectversioning`、`security/policy` 與 `platform/features`；`--preset crud` 直接產生完整分頁 DTO 垂直切片。詳見[統一分頁契約與 Query DTO](../data/paging-and-dto.md)。
5. **驗證快取契約與自癒行為**：
   - 自訂 `identity.Store` 或 `apikey.Store` 包裝層必須轉發 `AuthSnapshotValidator`／`KeySnapshotValidator`；未轉發時，`NewService` 會輸出警告並停用快取直接讀取 Store。
   - 正向快取命中仍會執行一次輕量級 `SELECT 1` 即時核對（`ValidateAuthSnapshot`／`KeySnapshotCurrent`），確保寫入端失去快取連線時其他實例仍可立即拒絕已撤銷或已輪替的憑證。
   - `modules/internal/authcache.Guard` 在版本鍵刪除與輪替皆失敗時，將漏失的鍵排入上限 4096 筆的待補清單並暫時略過快取；快取恢復後透過 `BypassOrRecover` 自動單一執行補清並恢復快取（超出上限才會永久略過以保護記憶體）。
   - `kernel/cache.Key` 零值序列化為 JSON `null`，頂層 `null` 反序列化為無操作，維持既有結構選填欄位的相容性。
6. **生命週期、回呼與查詢行為強化**：
   - `identity.Service.ActivateAccountSystem` 嚴格限制僅能從 `StateSuspended` 轉回 `StateActive`（對 `StateActive` 保持冪等，拒絕 `StatePending` 與 `StateRejected` 以防繞過審核流程）。SCIM `CreateUser` 改為顯式帶入 `InitialState: identity.StateActive`。
   - 所有 `identity.Config.OnSessionRevoked` 與 `apikey.Config.OnRevoked` 回呼統一透過 `uow.AfterCommit` 延後至交易提交後執行；`apikey/database.Store.RevokeCreatorBoundByUser` 改以寫入鎖定分批重讀迴圈與 `secret_hash` 條件更新，確保並發建立／輪替時不遺漏回傳已撤銷金鑰。
   - `oidcserver.Server.RevokeSubjectGrants` 使用既有加密 Store 維護有效主體索引（新租戶於首次建立 Client 或 DCR 註冊自動啟用，舊租戶於 `RevokeSubjectGrants` 有界回填，`Cleanup` 僅負責回收過期項目），將穩態撤銷收斂為 `O(K)` 查詢且免新增 SQL 遷移。
   - `persistence/database.WhereBuilder.Not` 收到 `nil` 或空群組時改為附加 `1 = 0`（fail-closed），避免意外放寬條件。

---

## 從 `v0.11.0` 升級至 `v0.11.1`（權威快照複用與單租戶快取相容性修補）

:::tip[New in v0.11.1]
`v0.11.1` 為自 `main`（`v0.11.0`）分出之 hotfix 修補版本，修正兩項缺陷：(1) `security/scope/hierarchy` 於 UOW 外解析時同時占用兩條 `AuthorityDB` 連線導致並行死鎖與快照不一致（改透過 `internal/readsnapshot` 跨 `modules/organization` 與 `tenancy/database.Authority.Check` 沿用單一唯讀快照 `*sql.Tx`）；(2) `kernel/cache.NewKey` 拒絕保留分區 `"host"` 導致預設單租戶 `tenancy.DefaultHostTenantID`（`"host"`）快取失敗（改以未匯出 `host bool` 旗標與 `Partition` 分離，維持 `:t:host:` 與 `:h:` 結構隔離）。**零資料庫遷移變更、零新增第三方依賴。**
:::

1. **更新根模組與選配子模組**（僅升級或安裝有使用的項目）：
   ```sh
   go get github.com/pangolin-framework/pangolin@v0.11.1
   # 選配子模組（同版 v0.11.1 tag）：
   # modules/ai/openai, modules/identity/oidc, modules/mcp, modules/oidcserver,
   # persistence/bob, persistence/ent, platform/blob/s3, platform/cache/redis,
   # platform/tabular/excel
   ```
2. **CLI 專案升級**：安裝 `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1`，於生成專案根目錄依 [Runtime 升級](cli-upgrade.md) 執行 `pangolin upgrade`。
3. **相容性與遷移**：無需執行資料庫遷移；`tenancy.DefaultHostTenantID` 維持 `"host"`，既有資料與快取設定完全相容。完整清單見 [0.11.1 發布說明](https://github.com/pangolin-framework/pangolin/blob/v0.11.1/docs/release-notes/0.11.1.md)。

---

## 從 `v0.10.0` 升級至 `v0.11.0`（企業合規、業務協作、分散式快取與維運控制面）

:::tip[New in v0.11.0]
`v0.11.0` 建構於 `v0.10.0` 之上，交付可自訂／宣告式權限階層（`security/scope/hierarchy`、`persistence/scopecatalog`、`--preset scope`）、PII 欄位加密與稽核差異（`security/pii`、`platform/audit`）、物件中繼資料／簽出鎖／分享連結 v2、郵件與站內通知、檔案管理與表格匯出入（`platform/tabular` + 隔離子模組 `platform/tabular/excel`）、審批與動態工作流、Host 控制面與 Events／Jobs HTTP 配接層，以及統一分散式快取抽象 `kernel/cache`（ADR27、12 條熱路徑快取、`platform/cache.NewScoped`、`platform/cache/redis.Module` 與 `platform/settings.ResolveTenant`）。**根 `go.mod` 零新增第三方依賴、零修改歷史遷移檔。**
:::

1. **更新根模組與選配子模組**（僅升級或安裝有使用的項目；`.xlsx` 串流讀寫隔離於獨立子模組 `platform/tabular/excel`）：
   ```sh
   go get github.com/pangolin-framework/pangolin@v0.11.1
   # 選配子模組（同版 v0.11.1 tag）：
   # modules/ai/openai, modules/identity/oidc, modules/mcp, modules/oidcserver,
   # persistence/bob, persistence/ent, platform/blob/s3, platform/cache/redis,
   # platform/tabular/excel
   ```
2. **CLI 專案升級**：安裝 `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1`，於生成專案根目錄依 [Runtime 升級](cli-upgrade.md) 執行 `pangolin upgrade`。
3. **附加型遷移（`4959999` PG/MySQL 與 `4960001`–`4960018`，僅套用啟用模組）**：
   - `4960001_scope_authority_open_catalog.sql`（`persistence/scopecatalog`，僅 PostgreSQL）
   - `4960002_aiworkspace_ancestry_rls.sql`（`modules/aiworkspace/database`，僅 PostgreSQL）
   - `4960003_declarative_scopes.sql`（`security/scope/hierarchy/database`，三庫）
   - `4960004_objectmetadata.sql`（`modules/objectmetadata/database`，三庫）
   - `4960005_objectlocking.sql`（`modules/objectlocking/database`，三庫）
   - `4960006_sharelink_v2.sql`（`modules/sharelink/database`，三庫）
   - `4960007_notification.sql`（`modules/notification/database`，三庫）
   - `4960008_filemanagement.sql`、`4960015_filemanagement_scoped_parent.sql`、`4959999_filemanagement_recover_parents.sql`（PG/MySQL）、`4960017_filemanagement_recover_parents.sql`（SQLite）
   - `4960009_workflow_dynamic.sql`（`modules/workflow/database`，三庫）
   - `4960010_approval.sql`、`4960014_approval_stage_round.sql`、`4960018_approval_pending_rounds.sql`（`modules/approval/database`，三庫）
   - `4960011_tenantmanagement.sql`（`modules/tenantmanagement/database`，三庫）
   - `4960012_jobs_cron_control.sql`、`4960013_jobs_cron_owner_controls.sql`、`4960016_jobs_cron_backfill.sql`（`platform/jobs/database`，三庫）
4. **快取、控制面與遷移檢查**：
   - 新增可選 HTTP 控制面與中介層：`modules/tenantmanagement/http`（強制 `Host-only`）、`events/http`（死信檢視／重送與 trace 驗證）、`platform/jobs/http`（UOW 內取消／重送與 Cron 控制），以及 `modules/sharelink/http` 短碼端點與 `SuspendMiddleware()`。
   - 多實例部署建議掛載 `platform/cache/redis.Module` 並設定 `cache.require_distributed=true`；外部更新 `pangolin_security.tenant_memberships` 時必須呼叫 `tenancy.InvalidateTenantMembership`。
   - 開發期未回填或被竄改的 Cron 遷移將被 `migration.ErrIncompatible` fail-closed 拒絕。
   - 完整清單見 [0.11.0 發布說明](https://github.com/pangolin-framework/pangolin/blob/v0.11.0/docs/release-notes/0.11.0.md)。

---

## 從 `v0.9.2` 升級至 `v0.10.0`（AI 鐵籠、Scope DAG SPI、PG RLS 雙態、`pangolintest` 與網路邊界）

:::tip[New in v0.10.0]
`v0.10.0` 完整包含全部 `v0.9.2` `modules/pubkeyauth` 修補，並交付 AI 反繞過與 Permission 授權鐵籠（`tools/archguard` + `pangolin check` + `--preset crud` + `modules/books/`）、可自訂／平行權限隔離階層核心 SPI、PostgreSQL RLS 雙態模式（`enforced | app_only` + `reconcile-rls`）、公開測試工具箱 `pangolintest`、選配 `kernel/uid`、CORS／CSRF／全模式 API 版本控管／SSE／串流端點、`platform/httpclient`／RFC 8693 換證與三語系《功能與套件選型導覽》。**根 `go.mod` 零新增第三方依賴、零修改歷史 `.sql` 遷移檔、零新增資料庫遷移。**
:::

1. **更新根模組與選配子模組**：請直接依上方「從 `v0.11.0` 升級至 `v0.11.1`」安裝最新 `v0.11.1` 套件與 CLI。
2. **CLI 專案升級**：請直接使用上方 `v0.11.1` CLI 並依 [Runtime 升級](cli-upgrade.md) 執行 `pangolin upgrade`（`upgrade runtime` 會同步維護 `AGENTS.md`、`CLAUDE.md`、`.github/copilot-instructions.md` 與 `.cursor/rules/pangolin.mdc` 四份 AI 規則檔）。
3. **組態與行為檢查**：
   - 既有 PostgreSQL 專案預設維持 `database.postgres.rls_mode = enforced`（`FORCE RLS` 與三角色分離）；僅於單一 Owner 雲端託管庫或舊系統共用同座資料庫漸進搬遷時顯式設定 `PANGOLIN_POSTGRES_RLS_MODE=app_only`。
   - `pangolin module add <name> --preset crud --depends persistence,authorization` 已正式實作；若既有測試斷言 `--preset crud` 失敗，請改測未知 preset（例如 `--preset unknown`）。
   - `modules/books/` 為新專案預設示範目錄，且已移除 `tenant-only` 業務表上寫死的 `CHECK(scope_kind='tenant')`。
   - 完整清單見 [0.10.0 發布說明](https://github.com/pangolin-framework/pangolin/blob/v0.10.0/docs/release-notes/0.10.0.md)。

---

## 從 `v0.9.1` 升級至 `v0.9.2`（`pubkeyauth` 擁有者帳號即時活性修補）

:::tip[New in v0.9.2]
`v0.9.2` 為 `main` 上的安全修補版本，修復已停權或非啟用帳號仍可透過 `modules/pubkeyauth` 裝置公鑰通過驗證、簽發挑戰或完成註冊／輪換的缺陷（已於 `v0.6.0` 作廢的 `modules/deviceauth` 明確排除在外）。**零資料庫遷移、零新增第三方依賴。**
:::

1. **更新根模組與選配子模組**：請直接依上方「從 `v0.11.0` 升級至 `v0.11.1`」安裝最新 `v0.11.1` 套件與 CLI。
2. **CLI 專案升級**：請直接使用上方 `v0.11.1` CLI 並依 [Runtime 升級](cli-upgrade.md) 執行 `pangolin upgrade`。
3. **組態必要更新（`modules/pubkeyauth` fail-closed）**：
   - `pubkeyauth.Config.Accounts`（`pubkeyauth.AccountChecker`）現改為**預設必填**：`NewService` 若收到 `nil` 或 typed-nil 會直接回傳 `ErrAccountCheckerRequired`。
   - `*modules/identity.Service` 直接實作 `CheckAccountActive(ctx, tenantID, accountID) error`，可直接傳入 `Accounts: idSvc`（零包裝、零跨模組 import）；另可選配 `Membership: scopeRegistry` 同步重驗 `Key.Scope` 成員資格。
   - 僅在無本地帳號生命週期或純協定單元測試時，才顯式傳入 `pubkeyauth.WithoutAccountCheck()`（仍會拒絕空白或未 trim 的主體識別）。
   ```go
   svc, err := pubkeyauth.NewService(pubkeyauth.Config{
       Store:      store,
       Accounts:   idSvc,         // *identity.Service directly satisfies AccountChecker
       Membership: scopeRegistry, // optional: revalidates Key.Scope membership
   })
   ```
4. **驗證順序、錯誤映射與管理清退**：
   - 驗證順序固定為：`!key.Revoked` → Ed25519 簽章（防止未持私鑰者探測帳號狀態）→ `Accounts`（及選配 `Membership`）即時活性檢查 → `ConsumeChallenge`（失敗時絕不更新 `last_used_at`）。
   - `Verify`（`security/identity.Verifier`）會將停權／非啟用擁有者映射為 `secid.ErrUnauthenticated`；權威來源故障則保留 `ErrAuthorityUnavailable`（及 `scope.ErrAuthorityUnavailable`）。
   - `authorizeUserScope` 收緊要求非空且已 trim 的 `PrincipalUser`（即使已傳入 `authz`）。
   - 新增 `Service.RevokeOwnerKeys(ctx, authz, owner, reason) (int, error)` 供離職／刪帳一次撤銷該帳號名下所有有效金鑰（不變更 `pubkeyauth.Store` 介面）。
   - 完整清單見 [0.9.2 發布說明](https://github.com/pangolin-framework/pangolin/blob/v0.9.2/docs/release-notes/0.9.2.md)。

---

## 從 `v0.8.5` 升級至 `v0.9.1`（取代並 `retract v0.9.0`）

:::tip[New in v0.9.1]
`v0.9.1` 正式取代 `v0.9.0`（因 `design/` 兩份規劃書檔名含頓號 `、` 導致 Go 建立模組 zip 失敗，根模組與全部 8 個可發布子模組均已宣告 `retract v0.9.0`，並在 CI／Pre-Push／Release 加入真實 `go get` 端對端驗證），完整交付 `v0.9` 世代能力：Nested UOW 與不可變 `domain.ValueObject`（ADR22）、選配 Headless `modules/oidcserver` 子模組（ADR23）、選配 `kernel/options` 與 HTTP Middleware 組裝（ADR24）、選配 MVC／Pages／靜態檔／隔離模板與模組 Web 資源（ADR25）、四層隔離 AI Agent／工具治理／Workspace／多組織單一安裝 MCP 堆疊（ADR26）、`persistence/ent` 子模組及多項下游強化。根 `go.mod` 未新增任何第三方套件（僅將既有 `filippo.io/edwards25519 v1.2.0` 由 indirect 升為直接依賴），既有 15 個模組零強制遷移。
:::

1. **更新根模組與選配子模組**：請直接依上方「從 `v0.11.0` 升級至 `v0.11.1`」安裝最新 `v0.11.1` 套件與 CLI（勿使用已撤回的 `v0.9.0`）。
2. **附加型三方言遷移**（僅在啟用對應模組時套用）：
   - `4930002_identity_username_policy.sql`（`modules/identity/database`；`CaseSensitiveUsername` 預設 `false`，啟用前請先離線對帳）
   - `4940001_oidc_records.sql`（`modules/oidcserver/database`，選配）
   - `4950001_aitools_approvals.sql`（`modules/aitools/database`，選配）
   - `4950002_aiagent.sql`（`modules/aiagent/database`，選配）
   - `4950003_aiworkspace.sql`（`modules/aiworkspace/database`，選配）
3. **組態與行為檢查**：
   - `uow.max_nested_depth` 與 `uow.max_nested_count` 為選填，預設 `8`／`128`；若明示則僅接受正整數。
   - 若使用 `modules/oidcserver`，升級前確認既有 RP 是否依賴 ID Token 的 `tenant_id`（預設省略，可按 Client 設定 `includeTenantID: true`）。
   - `transport/http.ServerParticipant.Wrap` 在 Quiesce 後回傳 `503` Problem Details（`SERVICE_DRAINING`、`Retry-After: 1`）。
   - 歷史清單見 [0.9.1 發布說明](https://github.com/pangolin-framework/pangolin/blob/v0.9.1/docs/release-notes/0.9.1.md)。

---

## 從 `v0.8.3` 升級至 `v0.8.5`

更新 Go 模組，或使用 v0.8.5 CLI [升級內附 Runtime](cli-upgrade.md)。無需資料庫遷移。若前端依[有效權限清單](../security/authorization.mdx)顯示按鈕，請重新取得清單，確認受組織治理限制的操作已隱藏。

## 從 `v0.8.2` 升級至 `v0.8.3`

1. 先備份資料庫，讓 Runner 與已啟用的模組一起升級。保留預設的亂序補跑，部署時先執行遷移，再啟動新版服務。嚴格遞增模式會拒絕補跑低版號。
2. **MySQL 8.4** 套用 [Organization 與 Jobs 遷移](../data/migrations.md) 前先停止相關寫入。`3100000` 與 `4000000` 處理父表已改用 `utf8mb4_bin` 的情況。若先前 `3100002` 遇到 3780，直接重跑部署。若父子 ID 大小寫不符，先對帳，保留原表與遷移紀錄。
3. **PostgreSQL** 保留原 Tenant 遷移來源並補跑 `3100005`。依[組織權限說明](../security/organizations.md)設定獨立唯讀帳號。新範本可用 `PANGOLIN_SCOPE_AUTHORITY_DSN`，未設定時沿用既有連線。
4. **既有 CLI 專案** 執行 [Runtime 升級](cli-upgrade.md) 後，核對根目錄 `go.mod`。如需專用讀取帳號，請對照新版組織範本的 `foundation/profile.go`、`compose.yaml` 和 `deploy/init/002-organization.sql`，在既有資料庫另行設定角色。升級不會覆寫這些專案檔案。

---

## 從 `v0.8.1` 升級至 `v0.8.2`：下游產品導入缺口修補、列鎖與 API Key 分頁

:::tip[New in v0.8.2]
`v0.8.2` 針對下游真實產品導入 `v0.8.1` 的回饋完成 5 項框架缺口修補（詳見 ADR21），維持根 `go.mod` 零新增第三方依賴，並透過單一附加索引遷移 **`4930001_apikey_list_indexes.sql`** 支援 API Key 分頁查詢。
:::

| 領域 | `v0.8.2` 修補與擴充重點 | 升級注意 |
|---|---|---|
| **Migration 跨命名空間補跑與完整集合檢查**（`persistence/migration`） | `New`／`NewPostgres` 新增 `Option` 擴充；預設啟用受 SHA-256 雜湊保護的 `WithAllowOutOfOrder(true)` 支援框架與產品分區版號補跑；新增唯讀 `CheckModulesCompatibility(ctx, modules)` 與 `WithRequiredModules`／`WithTableNames`／`WithLockKey` | 零資料庫遷移；若單一來源專案需恢復嚴格遞增檢查，請顯式傳入 `migration.WithAllowOutOfOrder(false)`；建議啟動檢查改掛 `CheckModulesCompatibility` |
| **`application.Runner` UOW 內授權時機**（`application`） | 新增 `AuthzTiming`（預設 `AuthzTimingInUOW`，於開啟 UOW 後、冪等重播前執行）讓 DB-backed Authorizer 可讀取 `database.Current(txCtx)` 或加列鎖；支援 `WithAuthzTiming` 與個別 `CommandSpec`/`QuerySpec.AuthzTiming` | 零資料庫遷移；`Authorizer` 現預設收到交易 `context.Context`；若需開啟 DB 交易前即攔截無狀態權限，請設定 `AuthzTimingBeforeUOW` 或 `AuthzTimingBeforeAndInUOW` |
| **跨三庫列鎖與 PostgreSQL 交易諮詢鎖**（`persistence/database`、`persistence/postgres`、`persistence/bob`） | 新增 `database.RowLock`、`Dialect.RowLockClause`、`QuerySpec.Lock`、`EntitySelect[T].ForUpdate/ForShare/...`（自動路由 `QueryWrite`/`QueryRowWrite` 強制 `ReadWrite` UOW）、誠實能力旗標 `RowLockWaitOptions`/`TransactionAdvisoryLock`、`postgres.AdvisoryXactLock` 與 `bob.RowLockGuardMod` | 純新增 API；SQLite 對 `NoWait`／`SkipLocked` 誠實回傳 `ErrCapabilityRequired` |
| **API Key 分頁查詢與複合索引**（`modules/apikey`、`modules/apikey/database`） | 保留既有 `List`／`ListByCreator`，新增 `Service.ListPage`／`ListByCreatorPage`（綁定 Scope／Creator／篩選條件之 keyset `Cursor` 或有界 `Offset`）與 `Store.ListPage` | 套用 **`4930001_apikey_list_indexes.sql`**（若啟用 `modules/apikey/database`）；**自訂 `apikey.Store` 實作須補齊 `ListPage(ctx, target, PageQuery)`** |
| **OIDC `subject` 嚴格驗證**（`modules/identity/oidc`） | 新增 `oidc.ValidateSubject`（`MaxSubjectLength = 255`）並移除解綁與 `DBStore` 所有靜默 `strings.TrimSpace`，對前後空白或控制字元一律回傳 `ErrInvalid` | 零資料庫遷移；先前依賴自動修剪空白的呼叫端須改傳精確 `subject` |

---

## 從 `v0.8.0` 升級至 `v0.8.1`：認證邊界修補與 CLI 範本修正

:::tip[New in v0.8.1]
`v0.8.1` 是 `v0.8.0` 的零新依賴、零新資料庫遷移、零破壞性 API 修補版本：收緊 `modules/identity` Session 閒置逾時排他邊界與全數檢查通過後才觸達、保留 `modules/identity/oidc` `IssuerURL` 尾端斜線以符合 OpenID Connect Discovery 1.0 §4.3 精確比對，並修正 `pangolin new` 生成 `README.md` 版本號渲染。
:::

| 領域 | `v0.8.1` 修補重點 | 升級注意 |
|---|---|---|
| **Identity Session 閒置逾時與觸達時機**（`modules/identity`、`modules/identity/database`） | 將 `isSessionIdleExpired` 改為排他截止邊界（`now >= LastSeenAt + IdleTimeout` 即判定逾時，與絕對 `ExpiresAt` 一致）；`VerifySession`、`checkTokenAccountStatus` 與 `Refresh` 補齊 `ctx.Err()` 與主體核對，僅於所有檢查（含 Refresh 簽發 Access Token）通過後才呼叫 `Store.TouchSession` | 零資料庫遷移；當請求時間剛好等於 `LastSeenAt + IdleTimeout` 時改判逾時。若呼叫端於 `VerifySession` 後仍有自訂拒絕檢查，請於 `ReadWrite` UOW 內執行並回滾，或先於 `ReadOnly` UOW 驗證 |
| **OIDC `IssuerURL` 尾端斜線精確比對**（`modules/identity/oidc`） | `normalizeAndSealProvider` 改為僅去除前後空白、原樣保留 `IssuerURL` 尾端 `/`；`HandleCallback` 與 `validateTicketAgainstProvider` 同步改採逐字精確比對，符合 OIDC Discovery 1.0 §4.3（支援 Auth0、Entra ID、Keycloak 等帶尾端 `/` 之發行者） | 零資料庫遷移；若 IdP 探索文件 `issuer` 包含尾端 `/`，可直接寫入含尾端 `/` 的 `IssuerURL`；既有不含尾端 `/` 的設定不受影響 |
| **CLI 範本與三語系文件同步**（`internal/scaffold`、`docs/site`） | 修正 `pangolin new` 生成之 `README.md` 透過 `{{VERSION}}` 動態渲染當前 CLI 版本號（取代舊硬寫 `0.1.0`）；同步三語系 `v0.8` 特性與子模組安裝文件 | 透過 `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1` 更新 CLI 後即可生效 |

---

## 從 `v0.7.1` 升級至 `v0.8.0`：Creator-bound API Key、多模組交易圍欄／RLS 全面加固與防回歸治理

:::tip[New in v0.8.0]
`v0.8.0` 針對 `modules/apikey`、`security/policy`、`security/scope`、`tenancy`、`modules/organization`、`modules/identity` 與 `platform/jobs` 進行有控制的破壞性安全升級（詳見 ADR16）：明確區分 `AuthorityModeIndependentService` 與 `AuthorityModeCreatorBound` 持久化模式、移除含具體型別斷言且無法回傳錯誤的舊版 `svc.Authorizer(base)`、新增公共 `policy.PrincipalAuthorizer`／`policy.RestrictionChecker` 與 `scope.MembershipChecker`、以及可信背景 Worker 的 `Revalidate` + `Store.GetForShare` 交易線性化 Guard。新 Schema 以跨三庫附加遷移 **`4920001_apikey_authority_mode.sql`** 交付（既有金鑰明確回填為 `'independent_service'`，不靜默重解）。
:::

| 領域 | `v0.8.0` 變更重點 | 升級注意（含破壞性變更） |
|---|---|---|
| **雙模式 API Key 與顯式組合**（`modules/apikey`、`modules/apikey/database`） | 新增 `AuthorityModeIndependentService`／`AuthorityModeCreatorBound`、`NewCreatorAuthority`、`CurrentKey`、`KeyPrincipalID`、`Revalidate` 與 `Store.GetForShare`；移除舊版 `svc.Authorizer(base)`，全面改為 `svc.NewAuthorizer(apikey.AuthorizerConfig{...}) (policy.Authorizer, error)` | 套用 **`4920001_apikey_authority_mode.sql`**；`apikey.Config` 必須明示 `DefaultMode`（啟用 `CreatorBound` 須注入 `CreatorAuthority`）；將 `svc.Authorizer(base)` 改為 `svc.NewAuthorizer(...)` 並處理 `error`；自訂 `apikey.Store` 須補齊 `AuthorityMode` 與 `GetForShare` |
| **穩定 Policy 組合與統一父層拒絕**（`security/policy`） | 新增 `PrincipalAuthorizer`、`RestrictionChecker` 與 `RulesExplicitlyDenied`；`*policy.GrantAuthorizer` 統一跨 User／Role／Tenant／System 四層父權限顯式拒絕阻擋語意 | 透明 decorator 包裝 `Authorizer` 不再改變授權結果；若原系統依賴 Role／Tenant 層父權限 Deny 不阻擋子權限，請檢視權限設定 |
| **中立主體資格與活性查詢**（`security/scope`、`tenancy`、`modules/organization`、`modules/identity`） | 新增 `scope.MembershipChecker`（由 `scope.Registry`、`tenancy.Provider`、`organization.Provider`/`Store` 實作）與 `identity.Service.CheckAccountActive` | 純新增 API，零破壞性變更 |
| **API Key 背景工作委派重驗**（`platform/jobs`、`platform/jobs/database`、`platform/jobs/postgres`） | `jobs.Job` 新增非機密 `CredentialID`，`Delegated: true` 原生支援 `Actor.Kind == "service" && CredentialID != ""` 並於 `Enqueue` 核對綁定關係 | 零資料庫遷移；Worker 於 `CheckActor` 與最終 `uow.ReadWrite` 交易內呼叫 `apikey.Service.Revalidate(..., LockRow: true)` |
| **OIDC 核准帳號與 UOW 原子提交**（`modules/identity/oidc`） | 演進 `CompleteUnboundCreate` 回傳 `(CreateResult, error)`（含 `CreateAuthenticated`／`CreatePendingApproval`），待審核帳號回傳 `err == nil` 讓外層 `uow.Within` 原子提交 `Account`＋`ExternalLink`，且於驗證前不預燒 `LinkTicket` | **破壞性簽章變更**：將 `tokens, acc, err := oidcSvc.CompleteUnboundCreate(...)` 改為 `res, err := oidcSvc.CompleteUnboundCreate(...)` 並依 `res.Status` 判斷 `CreateAuthenticated` 或 `CreatePendingApproval` |
| **Blob 硬配額、上傳租約與防呆**（`platform/blob`、`platform/blob/database`） | 將 `QuotaReserveStore`、`CommittedTransitionStore`、`ExpiredStagedClaimStore` 與新 `StateUploading` 上傳租約 fencing（`ReserveAndInsertUploading`／`RenewUploadLease`／`CompleteUpload`／`ClaimExpiredOrphan`）直接收斂為 `blob.MetadataStore` 必要契約；`Stage`／`Overwrite` 於活躍 UOW 內直接 fail-closed，另提供 UOW 內兩階段 `OverwriteFromStaged`；宣告 `QuotaFeature` 缺少 `WithQuotaChecker` 於 `Register` 即拒絕 | 套用 **`4920002_blob_quota.sql`** 與 **`4920003_blob_upload_lease.sql`**（含 SQLite 12-step 重建）；**破壞性介面變更**：自訂 `blob.MetadataStore` 須實作完整原子契約；呼叫端須確保 `Stage` 置於 `uow.Within` 之外 |
| **OIDC 信任世代隔離與多來源角色所有權**（`modules/identity/oidc`、`security/policy`、`security/policy/database`） | `OIDC` 新增 `ProviderConfig.Generation`、`ExternalLink.IssuerURL`/`ProviderGeneration`、`RotateProviderTrust` 與 `ErrIssuerChangeDenied`（有既有連結時禁止就地修改 `IssuerURL`/`ClientID`），`CompleteUnboundCreate`/`CompleteUnboundBindForAccount` 重驗 `AllowedGroups` 與信任世代；`policy.RoleAssignment` 新增一級公民 `Origin` 與原子 `SyncOriginRoles`／`UnassignRoleByOrigin`，搭配穩定鎖列防止空集合併發競態，讓手動指派與多 IdP 角色來源互不覆寫 | 套用 **`4920004_oidc_issuer_generation.sql`**、**`4920005_policy_role_assignment_origin.sql`** 與 **`4920006_policy_origin_lock.sql`**（既有歷史角色指派須明確對帳）；**破壞性介面變更**：`oidc.Store` 連結查詢方法新增 `generation` 參數與 `CountProviderLinks`；`policy.GrantStore` 新增 `UnassignRoleByOrigin` 與 `SyncOriginRoles` |
| **OIDC 設定 revision、provider incarnation 與實例級 link fence；Blob 硬租約、墓碑圍欄重驗與清理所有權；版本修剪交易墓碑**（`modules/identity/oidc`、`platform/blob`、`platform/blob/database`、`modules/objectversioning/blob`） | `ProviderConfig` 新增 `Revision`（整份設定的樂觀並行 token）與 `Incarnation`（刪除重建不重用的身分），`AuthState`／`LinkTicket` 綁定 `ProviderIncarnation`；`ExternalLink` 新增不可變 `LinkID` 與 `RoleOrigin()`，新增 `Config.LinkTx` 讓 callback、create／bind 與 unbind 在 Store 與 RoleStore 共用交易內執行，且無論是否掛載 `RoleStore` 均通過 `(link_id, account_id)` 實例級 link fence（`UpdateLinkSyncedRoles`／`VerifyLink`／`DeleteLink`）。Blob 上傳租約改為硬租約，`MarkDeleting` 拒絕 `StateUploading`，`Stage` 清理前先經 `AbandonUpload` 驗證所有權，GC 回收墓碑透過 `FinalizeOrphan` 重驗圍欄未遭延長。`modules/objectversioning/blob.PruneCleanup` 改於活躍可寫 UOW 內檢查共享版本引用並原子寫入 `StateDeleting` 墓碑（不於提交前刪實體 bytes） | 套用 **`4920008_oidc_provider_revision.sql`** 與 **`4920009_oidc_link_id.sql`**；**破壞性變更**：更新 provider 必須回傳讀到的 `Revision` 與 `Incarnation`（否則 `ErrConflict`），`oidc.Store` 的 `CompareAndSwapProvider` 第三參數改為 expected revision、新增 `VerifyLink(ctx, link)` 並將 `UpdateLinkSyncedRoles`／`DeleteLink` 改收 `ExternalLink`；`blob.MetadataStore` 的 `CompleteUpload` 新增 `now`、`ClaimExpiredOrphan` 新增 fence 時間並新增 `AbandonUpload` 與 `FinalizeOrphan`。升級時進行中的 OIDC 登入需重新開始。`modules/objectversioning/blob` 的 `BeforeOverwrite` 與 `PruneCleanup` 皆要求活躍可寫 UOW（standalone `Container.Overwrite` 回傳 `UOW_REQUIRED`，請改用 UOW 外 `Stage` ＋ UOW 內 `OverwriteFromStaged`；修剪後實體 bytes 由背景 `Registry.CollectOrphans` 回收）。`security/policy/database` 在 UOW 外的所有讀寫（entry policy 授權讀取與未包 UOW 之管理 API）在 PostgreSQL 均以 store 自有短交易帶入 binding 的 RLS 範圍並於三庫單一交易提交。詳見 ADR18、ADR19 與 ADR20 |
| **發號機、Settings、Webhook、公鑰、APIKey 與 Router 加固**（`modules/{serialnumber,webhook,pubkeyauth,apikey}`、`platform/{settings,cache/redis}`、`kernel/clock`、`transport/http`、`tools/archguard`） | `pubkeyauth.Store.ConsumeChallenge` 直接強制 `expectedFingerprint` 原子驗證（移除無指紋舊法與可選 `CheckedChallengeStore`）；`webhook.Store` 收斂為單交易 `FinalizeDelivery`（同時嚴格檢查 `lease_until > now`、更新 delivery 與熔斷器）並移除三段分離舊法；`settings/database.RunAtomic` 於活躍 UOW 失敗／panic 自動標記 `SetRollbackOnly`，且 `MemoryProvider`/`database.Store` 交易視圖關閉後回傳 `ErrTxClosed`；`serialnumber.SettingsStore` 直接嵌入 `settings.AtomicProvider` 並新增 `MigrateV050CountersStrict`（含 `DryRun`/`Strict` 與 PG `BYPASSRLS` 預檢）；`VersionedRouter` 註冊期攔截正規化 OpenAPI 路徑碰撞並新增 `RouteMeta.ExcludeFromOpenAPI`/`OpenAPIPath`；`apikey.NewWorkerRevalidateRequest` 提供預設 `LockRow: true` 的可審查建構器（`LockRow` 線性化金鑰撤銷，Creator 活性／角色屬操作內授權快照）；`archguard` 補強 `WHERE ... OR` 恆真與 `UNION` 分支軟刪除檢查 | **破壞性介面變更**：自訂 `pubkeyauth.Store`、`webhook.Store`、`serialnumber.SettingsStore` 須對齊收斂後的單一原子介面；若同一版本路由正規化後碰撞 OpenAPI 路徑，請顯式設定 `ExcludeFromOpenAPI` 或 `OpenAPIPath`；自 `v0.5.0` 升級且使用發號機者建議以 `MigrateV050CountersStrict(..., V050MigrationOptions{DryRun: true, Strict: true})` 預檢 |
| **PostgreSQL 角色啟動檢查、Outbox／Inbox、TenantDB、DI 與 ArchGuard 加固**（`persistence/{postgres,tenantdb}`、`events/{outbox,inbox,nats}`、`kernel/di`、`tools/archguard`） | 新增 `postgres.ValidateAppRole`／`(*Resource).ValidateAppRole`／`ErrUnsafeRole`／`WithOwnedSchemas`／`WithForceRLSTables`（檢查 `NOSUPERUSER`、`NOBYPASSRLS`、禁止任何 `MEMBER` 提權與表擁有權並已接入啟動檢查）；`outbox.Policy.Validate()` 收緊強制 `SendTimeout < Lease`；`tenantdb.RouterConfig` 新增 `RequireDedicated` 嚴格模式；`inbox.Receiver` 新增 `ReceiveWithReject` 搭配 `nats.Delivery.Reject(ctx)`；`kernel/di` 隔離 Singleton 建構與請求 scope 取消／值；`archguard` 補攔 `.Begin()`、`.Conn()`／`.Acquire()` 與 `pgx.Connect*` 並依規則拆檔 | **行為收緊**：若既有設定或測試的 `outbox.Policy` 滿足 `SendTimeout >= Lease`，升級後 `Policy.Validate()` 將拒絕啟動，請將 `SendTimeout` 調為嚴格小於 `Lease`；PostgreSQL 環境套用 **`4920007_jobs_worker_enqueue.sql`**（授予 worker 排程下一筆 Job 最小欄位權限） |

---

## 升級至 `v0.7.1`：統一可 DI 注入時鐘（`kernel/clock`）、反繞過靜態檢查與 `retract v0.7.0`

:::tip[New in v0.7.1]
`v0.7.1` 正式取代 `v0.7.0`（根模組與 4 個可發布子模組 `go.mod` 均已宣告 `retract v0.7.0`，解決早期重打 tag 導致的 `sum.golang.org` 校驗不一致），導入全框架統一可 DI 注入的 **`kernel/clock`**（`Clock`／`TimerClock`／`System()`／`*Fake`）與 Host 內建 Singleton 自動注入、`events/postgres` 與 `platform/jobs/postgres` 全部 23 處 SQL `now()` 參數化、**`tools/archguard`** 五條時鐘反繞過規則，以及嚴格兩段式發版 pre-push 硬鎖。零新增資料庫遷移。
:::

| 領域 | `v0.7.1` 變更重點 | 升級注意 |
|---|---|---|
| **統一可 DI 時鐘介面**（`kernel/clock`、`kernel/di`、`kernel/module`、`kernel/runtime`、`kernel/app`） | 新增零依賴 `kernel/clock`（`Clock`／`TimerClock`／`System()`／`*Fake`／`NewSentinelFake()`／`clock.Func`）；`kernel/runtime` 透過 `ProvideBuiltIn` 自動將 `clock.Clock` 與 `clock.TimerClock` 註冊為 Host 內建 Singleton（支援 `app.WithClock`／`runtime.Options.Clock`），所有模組建構子免寫 `DependsOn` 即可直接注入 | 既有呼叫 `WithClock(fn)` 或設定 `Clock: fn`（原為 `func() time.Time`）的程式，請改傳入 `clock.Clock` 或以 `clock.Func(fn)` 轉接 |
| **全倉硬寫牆鐘與 SQL `now()` 清零**（`events/*`、`platform/*`、`persistence/*`、`security/*`、`modules/*`、`observability`） | 全框架 30 組既有時鐘選項統一升級為 `clock.Clock`，並為先前硬寫或半套的 17 個組件補齊可注入時鐘；`events/postgres`（14 處）與 `platform/jobs/postgres`（9 處）DML `now()` 全面改由 `s.clock.Now().UTC()` 參數化 | 零資料庫遷移；測試改用 `*clock.Fake`／`clock.NewSentinelFake()` 即可零 `time.Sleep` 驗證過期與租約 |
| **時鐘反繞過靜態護欄**（`tools/archguard`、`internal/scaffold`） | 新增 5 條靜態規則（`CLOCK_NO_DIRECT_WALL_CLOCK`、`CLOCK_NO_DIRECT_SLEEP_OR_TIMER`、`CLOCK_NO_INLINE_SYSTEM_CLOCK`、`CLOCK_NO_SQL_WALL_CLOCK`、`TEST_NO_WALL_CLOCK_WAIT`）與嵌套 Go 子模組動態掃描；`pangolin new` 預設開啟 `EnforceClockDiscipline` 與 `EnforceTestClockDiscipline` | 合法使用 OS 逾時或外部 Broker 等待時，明確加上 `//archguard:allow-wall-clock reason=...` 或 `//archguard:allow-test-wait reason=...` |
| **Go Module Retract 與兩段式發版硬鎖** | 根 `go.mod` 與全部 4 個可發布子模組加入 `retract v0.7.0`；`.githooks/pre-push` 禁止刪改已發布 tag、禁止同次推送 `main` 與 tag、禁止根 tag 一次推超過 3 個 tag | 直接固定至 `@v0.7.1` 即可，勿使用已撤回的 `v0.7.0` |

---

## 從 `v0.6.0` 升級至 `v0.7.0`：UOW 全模組對齊、企業身份／OIDC／權限／公鑰／API Key 與離線稽核強化

:::tip[New in v0.7.0]
`v0.7.0` 修復 OIDC `RequireApproval` 漏寫 `ExternalLink` 與多模組 DB Store 繞過 `persistence/uow`（造成 SQLite `MaxOpen(1)` 死鎖或無法同交易回滾）的核心問題，並直接演進 `identity.Store`、`policy.GrantStore`、`pubkeyauth.Store` 與 `apikey.Store` 介面。所有既有的 `3000001`–`4900002` 遷移維持不可變，新 Schema 以附加跨三庫遷移 **`4910001`–`4910004`** 交付（應用層遷移基準維持 `5000000+` 不變）。
:::

| 領域 | `v0.7.0` 變更重點 | 升級注意 |
|---|---|---|
| **UOW 交易感知對齊**（`identity/database`、`identity/oidc`、`pubkeyauth/database`、`apikey/database`、`keyring/database`、`settings/database`） | 六組 DB Store 全面自動感知 `persistence/database.Current(ctx)`，單一 UOW 內跨模組讀寫於 SQLite `MaxOpen(1)` 不死鎖且可原子回滾；`settings/database` 變更通知延遲至 `uow.Committed` 後派送 | 若自訂實作 `identity.Store`、`policy.GrantStore`、`pubkeyauth.Store` 或 `apikey.Store`，須補齊新增介面方法 |
| **帳號生命週期與選填 Email**（`modules/identity`、`modules/identity/database`） | 修復 `ChangePassword`／`RevokeAllOtherSessions` 保留當前 Session（`KeepSessionID`）後既有 Access Token 被誤判撤銷的問題；支援 `AllowOptionalEmail`（多筆空 Email 共存）、`UpdateProfile`／`AdminUpdateAccount`（保留 `Revision`）、`DeleteAccount` + `OnAccountDeleted`、`ResetPassword`／`ResetPasswordSystem`、`RegisterRequest.InitialState`、`CreateExternalAccountWithOptions`、動態 `TTLResolver`、`IdleTimeout`、`SessionTouchInterval` 與自訂 `Permissions` | 啟用者套用 **`4910001_identity_optional_email.sql`**（SQLite 採安全 12-step 重建保留所有外鍵子表） |
| **企業 OIDC 與綁定流程**（`modules/identity/oidc`） | 修復 `CompleteUnboundCreate` 在 `RequireApproval` 下先落地 `ExternalLink`；新增 `AllowPrivateNetworks`／`AllowLoopback`、每 Provider `CAPEM`／`InsecureSkipVerify`／`HTTPClientForProvider`、`AllowedGroups`、`RegistrationMode`、可替換 `StateStore`、`PeekLinkTicket`、`CompleteUnboundBindForAccount`、`ListAccountLinks` 與 `UnbindAccountLink` | 啟用者套用 **`4910002_oidc_enterprise.sql`** |
| **權限反查與級聯刪除**（`security/policy`、`security/policy/database`） | 新增 `GetRoleByName`、`RoleHolderCounts`、`RoleHolders`、`ListRoleAssignments`、`DeleteRoleCascade` 與 `WithPermissionCodes` | 零資料庫遷移 |
| **公鑰認證、API Key 與離線稽核**（`modules/pubkeyauth`、`modules/apikey`、`platform/audit`） | `pubkeyauth` 新增 `RevokeKeyWithReason`、`ListKeysForOwner`、`GetEnrollmentForViewer`、`AllowPaddedBase64`、`AllowEmptyDeviceLabel`、`PermissionManage`；`apikey` 新增標準 Base62 前綴／長度設定連動、`RevokeWithReason`、`ListByCreator`、`AllowEmptyName`、`Permissions`；`audit` 新增 `PreviewArchiveBefore`、`ChainReport.ArchivedThroughSeq`/`ArchivedArchiveID` 與 `VerifyArchiveChain` | 啟用者分別套用 **`4910003_pubkeyauth_revoke_meta.sql`** 與 **`4910004_apikey_revoke_reason.sql`**；`audit` 零新遷移 |

---

## 從 `v0.5.1` 升級至 `v0.6.0`：公鑰帶外認證新模組與稽核四層正交擴充

:::tip[New in v0.6.0]
`v0.6.0` 新增標準化的 **`modules/pubkeyauth`**（Public-Key Challenge-Response Authentication with Out-of-Band Enrollment + RFC 10027 Section 6.1.16 反向確認碼）、宣告舊版 **`modules/deviceauth`** 作廢，並以四層正交擴充強化 **`platform/audit`** 與 **`platform/audit/http`**。所有既有 `3000001`–`4800035` 遷移維持不可變，新功能以附加遷移 **`4900001_pubkeyauth.sql`** 與 **`4900002_audit_v060.sql`** 交付。
:::

| 領域 | `v0.6.0` 變更重點 | 升級注意 |
|---|---|---|
| **公鑰帶外註冊與挑戰—回應認證**（`modules/pubkeyauth`、`modules/pubkeyauth/database`、`security/identity`） | 新設獨立認證模組，嚴格實作 Public-Key Challenge-Response Authentication with Out-of-Band Enrollment：註冊期不回傳確認碼、瀏覽器核准依政策於核准當下產生一次性確認碼（`awaiting_confirmation` → `ConfirmEnrollment`）、手動匯入公鑰（`ImportKey`）、可設定 `Protocol`（Audience / Domain Tag / 3 標頭 / 編碼）、先驗 Ed25519 簽章再原子消耗單次 32-byte Challenge、雙重證明輪換與 `security/identity.PublicKeyKind` | 啟用者套用 **`4900001_pubkeyauth.sql`**；`migration.New` 上限保持 `5000000` |
| **舊版裝置認證模組作廢**（`modules/deviceauth`、`modules/deviceauth/database`） | 標註 Go `// Deprecated:` 與文件棄用警語；保留套件與既有測試以確保自 `v0.5.1` 平滑編譯升級，不再新增功能 | 新專案與既有部署請改遷至 [`modules/pubkeyauth`](../security/auth-modules/pubkey-auth.md) |
| **稽核四層正交擴充**（`platform/audit`、`platform/audit/http`） | `Record.Extra` 整合 `domain.ExtraProperties` 與 `ExtensionManager`、fail-closed 敏感鍵防護與 `WithExtraRedactor`、`WithEnricher`、`WithWriteHook`、跨三庫 B-Tree 索引表 `record_attributes`（`WithIndexedProperties`）、`Actions[]`／`Attributes`／`seq` Keyset `Cursor`/`Order`、`ExportWithCursor`、`WithCSVExtraColumns`、`pangolin-audit-v3`（空 `Extra` 與 `v2` 位元級一致）、`WithEntryHasher`/`WithGenesisHash`/`WithLegacyVerifyHashers`，以及 `platform/audit/http` 自訂標頭／參數／投影選項 | 啟用 `audit.Manager` 的部署套用 **`4900002_audit_v060.sql`**（已收錄於 `audit.ChainMigrationsFor(engine)`）；`audit.Migrations` 維持 `3000002` 不變 |

---

## 從 `v0.5.0` 升級至 `v0.5.1`：安全與正確性強化補丁與附加遷移

:::tip[New in v0.5.1]
`v0.5.1` 為全倉庫（涵蓋 `v0.5.0` 與 `v0.1.0`–`v0.4.0` 全部既有模組）安全、正確性與七維度測試驗收標準強化補丁版本。所有已發布之 `3000001`–`4800008` 遷移檔案均嚴格維持不可變，全部資料庫補強一律透過向後相容附加補丁遷移 **`4800009`–`4800035`** 套用，既有的 `v0.5.0` 資料庫可零重灌平滑升級。
:::

| 領域 | `v0.5.1` 強化重點 | 升級注意 |
|---|---|---|
| **發號機與三庫序列**（`modules/serialnumber`、`platform/sequence`） | 新增可變寬字盤靜態單射性證明（`AMBIGUOUS_DISK_SYMBOLS`）、DP `Start` 解析、長度前綴 `CounterKey`、96-bit `StructureHash`、三庫 `int64` 溢位保護、MySQL 無死鎖單語句 UPSERT、`PermissionManageGlobal` 與安全分頁上限 | 套用 **`4800009_sequence_v051.sql`**（PG Host RLS + MySQL `utf8mb4_bin`）；既有非單射自訂字盤將於編譯期被拒絕 |
| **物件版本、標籤、Blob 與狀態機**（`modules/objectversioning`、`modules/objecttags`、`platform/blob`、`platform/statemachine`） | 版本管理三表補齊完整 `(tenant_id, scope_kind, scope_id)` 擁有者隔離與原生原子 `UpsertLabel`；`objecttags` 讀寫統一執行 `CheckVisible`；`blob` 封鎖路徑穿越並僅於交易提交後觸發刪除；狀態機補齊 `CanFire`/`PermittedTriggers` 租戶檢查與失敗 fail-closed | 套用 **`4800010_objectversioning_v051.sql`** 與 **`4800033_blob_v051.sql`** |
| **工作流與 Saga**（`modules/workflow`、`modules/processmanager`） | 修復 `Suspend`/`Resume` 閘門、交易回滾狀態污染、跨事件配送競態與補償錯誤遺失；`processmanager` 補齊 `ScheduleTimeout` 真實 `jobs/database.Store` 寫入、提交後卸載取消與完整 Scope 擁有者隔離 | 套用 **`4800011_workflow_v051.sql`** 與 **`4800012_processmanager_v051.sql`** |
| **跨服務傳播、UOW 路由、定義庫、多庫與擴充屬性**（`transport/http/propagation`、`persistence/uow`、`persistence/tenantdb`、`platform/definitions`、`domain`） | `propagation.Middleware` 改為預設 fail-closed（缺標頭回 401，舊寬鬆行為需顯式設 `AllowMissingHeader: true`）；修正 `NewRoutingManager` 巢狀 `Required` 與 `leasedTx.Commit` 死鎖／鉤子轉發；`Impersonate` 自動清理殘留 UOW／Scope／Tenancy；`definitions` 改為原生原子 UPSERT；強化 `ExtraProperties` `int64`/`NaN`/`Inf` 邊界與 `archguard` 跨模組偵測 | 套用 **`4800013_definitions_v051.sql`** 與 **`4800014_tenantdb_v051.sql`**；公開路由若共用 `propagation.Middleware` 請確認設定 `AllowMissingHeader: true` |
| **核心引擎、權限、組織治理與認證模組**（`persistence/*`、`security/*`、`tenancy`、`modules/{organization,identity,apikey,deviceauth}`） | 修補 `persistence/bob` SQL `OR` 優先級隔離、`mysql.Open` 強制 `ClientFoundRows`/`ParseTime`/`UTC`、`sqlite` 嚴格 `_foreign_keys=1`、`policy` Deny 優先級與 PG `FORCE RLS`、`organization` 三庫永久 `ownerless` 觸發器與 `Resume()` 擁有者驗證、`identity` 原子 TOTP 防重放與 Session 修訂號、`oidc` SSRF／`email_verified` 防護、`apikey` 旋轉權限上限＋CAS，以及 `deviceauth` `confirm_code_hash` 遮罩與防爆破 | 套用 **`4800015`–`4800018`**、**`4800024`–`4800025`**、**`4800027`–`4800030`**；開啟 `log_bin=ON` 之 MySQL 8.4 執行 `4800017` 建立觸發器需具備 `SUPER` 或於參數群組設定 `log_bin_trust_function_creators = 1` |
| **事件、排程、稽核、SaaS 模組與 CLI**（`events/*`、`modules/realtime`、`platform/{audit,jobs,settings,i18n,features}`、`modules/{webhook,sharelink}`、`internal/scaffold`） | `audit` 升級 `pangolin-audit-v2` 長度前綴雜湊／PG `FORCE RLS`／防 MySQL 1213 死鎖與 CSV 注入中和；`jobs` Cron 先入列與鎖序 `Purge`；`events/inbox` 防隊頭阻塞；`webhook` 同租戶跨 Scope 隔離與 SSRF 防護；`sharelink` 納入 UOW；`i18n` 拒絕主機 `Local` 時區；`scaffold` 備份符號連結防護 | 套用 **`4800019`–`4800023`**、**`4800026`**、**`4800031`–`4800032`**、**`4800034`–`4800035`** |

### `v0.5.1` 附加補丁遷移一覽（不改動既有 `3000001`–`4800008`）

- **`v0.5.0` 模組補丁（`4800009`–`4800014`）**：`4800009_sequence_v051.sql`、`4800010_objectversioning_v051.sql`、`4800011_workflow_v051.sql`、`4800012_processmanager_v051.sql`、`4800013_definitions_v051.sql`、`4800014_tenantdb_v051.sql`
- **核心租戶、Scope、組織與冪等（`4800015`–`4800018`）**：`4800015_tenancy_v051.sql`（MySQL）、`4800016_scope_catalog_v051.sql`（MySQL）、`4800017_organization_v051.sql`（MySQL／SQLite）、`4800018_idempotency_v051.sql`（MySQL）
- **事件、排程與稽核雜湊鏈（`4800019`–`4800023`）**：`4800019_events_v051.sql`、`4800020_jobs_v051.sql`、`4800021_jobs_cron_v051.sql`、`4800022_audit_v051.sql`（MySQL）、`4800023_audit_chain_v051.sql`
- **金鑰、權限、設定與認證（`4800024`–`4800030`）**：`4800024_keyring_v051.sql`、`4800025_permissions_v051.sql`、`4800026_settings_v051.sql`、`4800027_identity_v051.sql`、`4800028_identity_oidc_v051.sql`、`4800029_apikey_v051.sql`、`4800030_deviceauth_v051.sql`
- **i18n、Editions、Blob、Webhook 與 ShareLink（`4800031`–`4800035`）**：`4800031_i18n_v051.sql`、`4800032_editions_v051.sql`、`4800033_blob_v051.sql`、`4800034_webhook_v051.sql`、`4800035_sharelink_v051.sql`

---

## 從 `v0.2.0` 升級至 `v0.3.0`：重要缺陷修正與新遷移

:::tip[New in v0.3.0]
`v0.3.0` 除新增身分認證與 API 治理模組外，亦完整修復 `v0.2.0` 程式碼審計發現的 18 項核心缺陷（`PGL-001`–`PGL-018`），涵蓋高併發容量背壓、UOW 資源回收、樂觀鎖溢位、DataFilter 安全邊界、SQLite 併發與 `archguard` 繞過防堵。
:::

| 領域 | 修正的 `v0.2.0` 缺陷與強化行為 | 升級注意 |
|---|---|---|
| **Outbox／Inbox／Jobs 併發容量背壓**（`events/database`、`platform/jobs/database`） | 修正 `v0.2.0` 在多工併發寫入時以 `COUNT(*)` 判斷容量可能導致超收的競態；改採獨立 $O(1)$ `queue_counters` 原子行鎖控制配額並於 `Purge`／終態時同步回收，三資料庫（PostgreSQL／MySQL／SQLite）一致生效 | 須套用新遷移 **`3200003_events_capacity.sql`** 與 **`4000002_jobs_capacity.sql`** |
| **UOW `Begin` 異常資源回收與 Typed-Nil 防護**（`persistence/uow`） | 修正自訂 `Resource.Begin` 回傳錯誤但同時帶出已開啟 `Transaction`、或回傳 Go typed-nil interface 時可能發生的連線洩漏與 panic；現在一律於有界 `CleanupTimeout` 內自動 `Rollback`／`Release` | 無破壞性變更，自動生效 |
| **樂觀鎖版本溢位防護**（`domain`、`persistence/database`） | 新增 `domain.ErrVersionOverflow` 與 `domain.ValidateNextVersion`，防止 `Version == math.MaxInt64` 遞增時靜默溢位為負數 | `NextVersion` 遇溢位改回 `ErrVersionOverflow` |
| **DataFilter 嚴格型別與安全邊界保護**（`persistence/datafilter`） | 淘汰 `v0.2.0` 依賴型別名稱字串的啟發式判斷，改以顯式 `datafilter.RegisterProtected[F]()`、內嵌型別遞迴檢查與能力介面契約鎖定 `scope`／`tenancy`／`database.Owner`；拒絕多層指標（`**T`）與非具名型別，且不再誤擋名稱含 `tenant` 的合法業務型別 | 若有自訂安全邊界型別，請於初始化註冊 `datafilter.RegisterProtected[T]()` |
| **SQLite 連線池預設強化**（`persistence/sqlite`） | 檔案型 SQLite 自動附加 `_pragma=busy_timeout(5000)` 與 `_pragma=journal_mode(WAL)`（保留強制 `foreign_keys(1)`），消除並發讀寫立即回傳 `SQLITE_BUSY` 的問題 | 呼叫端可透過 DSN 參數覆寫 `busy_timeout`／`journal_mode`，但不可關閉 `foreign_keys` |
| **`tools/archguard` 語意強化與權限碼檢查** | 強化 import 別名與函式值追蹤、過濾 SQL 註解並要求 `deleted_at` 必在 `WHERE`/`ON` 條件子句內（防堵 `SELECT deleted_at` 與註解偽裝繞過）、強制逃生註解須帶非空 `reason=...`，並新增 `DefinedPermissions` 未定義權限碼檢查（`PERMISSION_UNDEFINED`） | 既有逃生註解若缺少 `reason=...` 需補上明確理由 |
| **`kernel/vfs` Typed-Nil 防護與資料競爭修復** | `MountLayer` 攔截 typed-nil `fs.FS` 防止執行期 panic；同步修復 `kernel/module` 與 `security/keyring` 併發測試資料競爭，並補齊 8 項核心效能基準測試（`Benchmark`） | 無破壞性變更 |

### `v0.3.0` 新增框架資料庫遷移編號一覽

- **核心容量修復（既有專案升級必裝）**：`3200003_events_capacity.sql`（`events/database`）、`4000002_jobs_capacity.sql`（`platform/jobs/database`）
- **新選用模組（依啟用項目安裝）**：`4200001_keyring.sql`、`4300001_permissions.sql`、`4300002_settings.sql`、`4400001_identity.sql`、`4400002_identity_oidc.sql`、`4500001_apikey.sql`、`4600001_deviceauth.sql`（應用自身遷移仍自 `5000000` 起算）

---

## 1. 如何穩定固定依賴？

- **標準 Go 專案**：透過 `go get github.com/pangolin-framework/pangolin@v0.11.1` 在 `go.mod` 固定具體發行版本，並將 `go.mod` 與 `go.sum` 一同納入版本控制，確保團隊與 CI 使用完全一致的相依版本。
- **CLI 生成專案**：確保安裝的 `pangolin` CLI（`go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1`）、內附 `framework/` 與 `runtime-manifest.json` 維持同版一致；升級時一律透過目標版本的 `pangolin upgrade` 完成三路比對與雜湊驗證。

---

## 2. 升級任何應用前的 4 項標準檢查

1. 核對目標版本文件與 API／必要設定差異（並確認**事件 `SchemaVersion` 與框架版本獨立**——升級框架絕不可原地改寫既有事件格式）。
2. 先在隔離測試環境更新依賴並執行完整測試套件。
3. 確認資料庫 Schema 相容性；若有結構變更，務必先依[備份、還原與升級檢查](../platform/backup-restore.md)建立並驗證備份。
4. 確認回滾預案後，先跑部署遷移，再滾動更新 API 與 Worker。

---

## 3. CLI 生成專案的安全升級工作流（`pangolin upgrade`）

對於以 `pangolin new` 建立的專案，框架提供「**先預覽、零靜默覆寫、自動備份、可驗證回滾**」的四步升級流程（使用目標版本的同源 CLI 於生成專案根目錄執行；完整參數、預期輸出與回滾命令見[安全升級 CLI 手冊](cli-upgrade.md)）：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 步驟 1：只讀預覽版本差異與逐檔變更分類（零寫入）
pangolin upgrade plan

# 步驟 2：只讀乾跑檢查衝突與缺檔；有衝突回非零結束碼（零寫入）
pangolin upgrade --dry-run

# 步驟 3：無衝突時安全套用新版 framework/ 與 manifest（自動備份至 .pangolin-backup/<UTC>/）
pangolin upgrade runtime

# 步驟 4：只讀驗證版本、全部 checksum，並以 -mod=readonly 執行 build / test / vet
pangolin upgrade verify
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 步驟 1：只讀預覽版本差異與逐檔變更分類（零寫入）
pangolin upgrade plan

# 步驟 2：只讀乾跑檢查衝突與缺檔；有衝突回非零結束碼（零寫入）
pangolin upgrade --dry-run

# 步驟 3：無衝突時安全套用新版 framework/ 與 manifest（自動備份至 .pangolin-backup/<UTC>/）
pangolin upgrade runtime

# 步驟 4：只讀驗證版本、全部 checksum，並以 -mod=readonly 執行 build / test / vet
pangolin upgrade verify
```

</TabItem>
</Tabs>

### 看懂 `plan` 的 7 種三路比對分類

| 分類 | 代表狀態（Base / Local / Target） | `upgrade runtime` 行為 |
|---|---|---|
| `unchanged` | 三者完全一致 | 保持不動 |
| `update` | 你沒改過此檔，新版有更新 | 安全更新至目標版 |
| `keep` | 你本地內容已與新版一致 | 保留本地檔案 |
| `add` | 新版新增的受管檔案 | 自動補入 |
| `remove` | 基準版有、你沒改過、目標版已移除 | 安全移除 |
| `conflict` | 你與目標版都改過此檔，或你刪除了有差異的受管檔 | **拒絕套用**，僅列出路徑與 SHA-256（不洩漏檔案內容），絕不靜默覆寫 |
| `missing` | 基準版與目標版相同，但你本地刪除了此受管檔 | **拒絕套用**，提示補回或處理 |

- 若 `runtime` 帶來新的 SQL Migration，升級並驗證完成後請執行 `go run ./cmd/migrate`，再啟動 API。
- 若套用中途出錯，CLI 會自動嘗試從 `.pangolin-backup/<UTC>/` 還原並附上明確的回滾指令（Windows PowerShell 與 Bash 手動還原步驟見[安全升級 CLI 手冊](cli-upgrade.md#2-自動回復與手動回滾)）。
- **仍須人工審查的項目**：`plan` 摘要中的 API／Migration／設定數量變化僅供分類參考，DB Migration、事件 Schema 相容性、Profile 切換與第三方相容性仍須工程師人工 Review。

### 組織 Profile 不可靠改設定檔切換
`tenant-only` 與 `organization` 擁有不同的依賴圖與資料庫 Schema，不能只改 `pangolin.json` 切換。既有專案啟用組織須執行[前向遷移與 Inventory 檢查](../data/migrations.md)；API 啟動若發現資料庫 Profile 不符會直接拒絕 Ready。
