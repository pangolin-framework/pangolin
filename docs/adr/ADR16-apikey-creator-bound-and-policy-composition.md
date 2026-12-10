# ADR16：Creator-bound API Key 授權、穩定 Policy 組合與非同步憑證重驗

- 狀態：定案（於 `v0.8.0-dev` 實作）
- 關聯規範：`design/panGOlin-framework_實作規範書.md` §7.13、`security/policy`、`security/scope`、`tenancy`、`modules/organization`、`modules/identity`、`modules/apikey`、`platform/jobs`

## 背景與問題

在 `v0.7.1` 中，`modules/apikey` 僅支援「建立／輪替當下」的 permission ceiling 檢查，執行期授權並存在兩項根本缺口：

1. **缺乏使用時 Creator-bound 授權模式**：`Service.Verify` 與 `keyAuthorizer.Authorize` 僅檢查金鑰自身狀態、ceiling 與 `service:apikey:<id>` 主體上的顯式拒絕，不會持續重驗持久化 `Creator` 的目前帳號活性、scope membership／admission 與目前有效權限。當產品需要「使用者授權給自動化工具、且權限隨建立者即時失效」時，移除建立者的 Allow grant 無法自動讓既有金鑰失效。
2. **具體型別特殊分支導致 Policy 組合語意不穩定**：舊版 `(*apikey.Service).Authorizer(base policy.Authorizer) policy.Authorizer` 沒有 `error` 回傳值（無法於啟動／建構期 fail-closed），且對 `*policy.GrantAuthorizer` 採具體型別斷言只檢查顯式拒絕，對其他 `policy.Authorizer` 則直接轉呼叫正向授權。將同一個 `*policy.GrantAuthorizer` 包入單純轉發的 logging／tracing decorator 就會靜默翻轉授權結果；此外 `GrantAuthorizer.Authorize` 與 `apikey` 在父權限（ancestor）顯式拒絕的檢查層級也存在漂移。
3. **非同步工作與交易線性化缺口**：`platform/jobs.Registry.Validate` 強制 `Delegated == true` 僅限 `Actor.Kind == "user"`，缺乏 API Key 觸發背景工作以 `CredentialID`（不存明文 secret）在可信 worker 路徑與最終寫入交易內重新驗證與加鎖的正式契約。

## 決策

### 1. 明確分離 Policy 正向主體授權與縮限契約（`security/policy`）

- 新增公開介面：
  - `policy.PrincipalAuthorizer`：`AuthorizePrincipal(ctx, target, principal, permission) error`，不需修改 `context.Context` 身分即可評估任意 `(target, principal)` 的正向權限。
  - `policy.RestrictionChecker`：`CheckRestrictions(ctx, target, principal, permission) error`，僅執行縮限檢查（scope kind 合法性、User／Role／Tenant／System 顯式拒絕與父權限顯式拒絕），絕不單獨授予正向權限。
- 匯出 `policy.RulesExplicitlyDenied(r Rules) bool`，並統一 `(*policy.GrantAuthorizer).Authorize`、`AuthorizePrincipal`、`EffectivePermissions` 與 `CheckRestrictions` 的父權限顯式拒絕語意：正向評估（`Authorize`／`AuthorizePrincipal`／`EffectivePermissions`）於父層符合 `RulesExplicitlyDenied(ancRules) && !Allowed(ancRules)` 時阻擋子權限（保留 `Allowed(Rules)` 的高優先層 Allow 覆寫語意），而 `CheckRestrictions` 則對任何顯式拒絕（目標或父層）一律嚴格阻擋。

### 2. 中立主體 Membership 與活性查詢 Port（零跨模組耦合）

- `security/scope` 新增 `MembershipChecker` 介面（`CheckMembership(ctx, principal, ref) (string, error)`），並於 `(*scope.Registry).CheckMembership` 提供單一權威路由：未認證 `Verify` 路徑允許 `ctx` 尚未攜帶身分，但凡 `ctx` 已帶有不同租戶的已綁定 Scope（`Current(ctx)`）或已認證身分（`IdentityReader`）皆嚴格回傳 `ErrDenied` 以防跨租戶探測。靜態的 `scope.TenantScopeProvider` **刻意不實作** `scope.MembershipChecker`，缺少即時 `tenancy.Provider` 時 fail-closed 回傳 `ErrAuthorityUnavailable`，絕不以靜態 revision 充當可變 membership 權威。
- `tenancy.Provider`（`"tenant"`，含 `tenancy/database.Authority` 與 `tenancy/postgres.Authority`）與 `modules/organization.Store`／`Provider`（`"org.enterprise"`、`"org.organization"`）各自實作 `scope.MembershipChecker`，不要求 `Identity(ctx) == principal`，也不公開偽造 `Identity(ctx)` 的 setter 或濫用 `Impersonator`；於同租戶 active UOW 交易內查詢時自動參與現行 `database.Current(ctx)`／`postgres.Current(ctx, false)` 交易，避免 SQLite 單連線死鎖並確保 PostgreSQL `uow.Serializable` 一致快照。
- `modules/identity.Service` 新增 `CheckAccountActive(ctx, tenantID, accountID) error`，依即時儲存狀態驗證帳號為 `StateActive`。

### 3. 顯式雙模式 API Key 與有控制破壞性 API 升級（`modules/apikey`）

- 定義兩種明確持久化模式（`authority_mode` 透過三庫 migration `4920001_apikey_authority_mode.sql` 寫入 `pangolin_security.api_keys`，既有資料明確回填為 `'independent_service'`，絕不靜默重解）：
  - `AuthorityModeIndependentService`（`"independent_service"`）：獨立服務憑證；受 key 活性、ceiling、可選 `Restrictions` 與可選 `ServicePolicy` 約束。
  - `AuthorityModeCreatorBound`（`"creator_bound"`）：每次 `Verify`、`Authorize`、`Rotate`、`CurrentKey` 與 `Revalidate` 皆受 key 活性、creator 活性、creator 目前 scope admission、creator 目前有效權限、key ceiling 與額外縮限的邏輯 `AND` 交集約束；移除 creator 原 Allow grant 即刻拒絕，不需逐筆寫入 Deny。`CreatorAuthority.AuthorizeCreator(ctx, target, creator, permissions...) (string, error)` 單次檢查建立者活性與 membership 後評估多項權限，消除重複與 N+1 查詢；`Verify` 於 `FindBySecretHash` 非 `ErrNotFound` 故障或建立者權威故障時保留 `ErrAuthorityUnavailable` cause（與 `secid.ErrUnauthenticated` 透過 `errors.Join` 組合）。
- **破壞性變更**：
  1. `apikey.Config` 必填 `DefaultMode`（可搭配 `AllowedModes`）；只要允許 `AuthorityModeCreatorBound` 就強制要求非 nil `CreatorAuthority`，缺漏於 `NewService`／`NewCreatorAuthority` 啟動拒絕（`ErrCreatorAuthorityRequired`），並以 `Service.Config.CreatorAuthority` 為全生命週期單一事實來源。
  2. 移除舊版 `(*Service).Authorizer(base policy.Authorizer) policy.Authorizer`，全面改為 `(*Service).NewAuthorizer(cfg AuthorizerConfig) (policy.Authorizer, error)`，明確分離 `Base`、`ServicePolicy` 與 `Restrictions`（建立者權威統一由 `Service.Config.CreatorAuthority` 注入），徹底根除具體型別斷言與透明 decorator 行為翻轉。
  3. 禁止 API Key 主體（`service:apikey:*`）遞迴建立 `creator_bound` 金鑰；提供 `KeyPrincipalID` 與 `(*Service).CurrentKey(ctx)` 供應用領域 `ResourcePolicy` 安全讀取可信金鑰中繼資料（不將業務資源模型硬編碼進框架）。
  4. `apikey.Store` 正式新增 `GetForShare(ctx, target, keyID)`（PG／MySQL 採 `SELECT ... FOR SHARE`，SQLite 採 `sqlite.Resource` ReadWrite `writeSem` 與 WAL 單寫序列化，且強制位於 active `uow.ReadWrite` 交易內）。

### 4. 可信 Worker 憑證重驗與交易線性化 Guard（`modules/apikey` + `platform/jobs`）

- `modules/apikey` 提供 `(*Service).Revalidate(ctx, RevalidateRequest) (RevalidatedKey, error)`（將 `ServicePolicy` 與 `Restrictions` 直接納於 `RevalidateRequest`，消除無效的 `Base` 死欄位），僅接受綁定至 `Target` 且為非 API Key 的可信內部 `PrincipalService` worker 呼叫（明示拒絕未驗證、外部使用者與 `service:apikey:*` 主體）；搭配 `LockRow: true` 於最終敏感寫入的 `uow.ReadWrite` 交易內取得金鑰共享列鎖，與併發 `RevokeWithReason`／`Rotate` 嚴格線性化，且不須保存明文 secret，也不另建跨表全域單調 revision 熱點表。
- `platform/jobs.Job` 新增非機密欄位 `CredentialID`（存放於 JSON `document`，無需 jobs DB migration，並採嚴格識別字字元集白名單驗證）；`Registry.Validate` 允許 `Delegated == true` 用於 `Actor.Kind == "user"` 或 `Actor.Kind == "service" && CredentialID != ""`；`jobs.ValidateEnqueueBinding` 共用於 `jobs/database.Store.Enqueue` 與 `jobs/postgres.Store.Enqueue`，強制核對 API Key 呼叫端不得偽造他人 `CredentialID`。

## 三庫交易線性化邊界

| 引擎 | 撤銷金鑰 vs 最終寫入線性化機制 | 跨表（帳號停權／拔權）強序列化指引 |
|---|---|---|
| PostgreSQL 18.7 | `GetForShare`（`SELECT ... FOR SHARE`）與 `RevokeWithReason`（`UPDATE` 排他列鎖）嚴格序列化 | 需要跨 `api_keys`／`accounts`／`permission_grants` 強線性化時，使用 `uow.Serializable` 或同交易重驗 |
| MySQL 8.4 | `GetForShare`（`SELECT ... FOR SHARE`）與 `RevokeWithReason` 排他列鎖嚴格序列化 | 同交易內於 `FOR SHARE` 鎖後重驗或搭配適當隔離級別 |
| SQLite (WAL) | `sqlite.Resource` 的 `writeSem` 與 WAL 單寫交易鎖天然序列化所有 `uow.ReadWrite` 寫入 | 所有 `uow.ReadWrite` 寫交易（含撤銷、停權、改權、最終提交）皆循序執行 |

> 外部 IdP 群組／帳號狀態變更的同步延遲屬外部同步 SLA，本契約保證的是本地資料庫提交後之即時生效與交易線性化，不宣稱未同步前即可知悉遠端 IdP 狀態。

## 升級遷移指引（`v0.7.1` -> `v0.8.0`）

1. 執行三庫新增式 migration `4920001_apikey_authority_mode.sql`（既有金鑰自動標為 `'independent_service'`）。
2. 在 `apikey.Config` 明示 `DefaultMode`（既有獨立服務部署填 `apikey.AuthorityModeIndependentService`；若啟用 `apikey.AuthorityModeCreatorBound` 須同時透過 `apikey.NewCreatorAuthority(...)` 注入 `Liveness`、`Membership` 與 `Permissions`）。
3. 將所有 `svc.Authorizer(base)` 改為 `authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{Base: ..., Restrictions: ..., ServicePolicy: ...})` 並處理啟動錯誤（`CreatorAuthority` 統一設定於 `apikey.Config`）。
4. 自訂 `apikey.Store` 實作補上 `authority_mode` 欄位讀寫與 `GetForShare(ctx, target, keyID)`。
