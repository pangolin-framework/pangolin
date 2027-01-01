# Permission 與 Resource Policy

`Allowed(Rules)` 對單一 Scope 的權威快照套用 User deny 優先，之後依 User、Role、Tenant、System 尋找允許，預設拒絕。Feature／Settings 不參與授權，Role 不跨 owner 傳播。`RulesExplicitlyDenied(Rules)`、`PrincipalAuthorizer`（對明示 `(target, principal)` 做正向授權評估而不覆寫 `context.Context` 身分，父層顯式拒絕依 `Allowed(Rules)` 優先序於未被高優先層 Allow 覆寫時阻擋子權限）與 `RestrictionChecker`（僅執行縮限與跨四層顯式／父層拒絕檢查，絕不單獨授予正向權限）提供穩定的公共組合契約，並由 `*GrantAuthorizer` 統一實作。

敏感 Application Use Case 呼叫 `Require(ctx, authorizer, permission, resourcePolicy)`；authorizer 由 constructor 注入，通常為 Scope Registry。必須具有可信 binding，所有必要檢查皆通過才放行。Resource Policy 在 UOW 中載入資源後執行；錯誤保留 cause，由 Manager 回滾。套件沒有持有資源，無關閉責任。

驗證：倉庫根目錄執行 `go test ./security/policy`。權威快照與上層治理限制由所選 Provider 負責，不能把客戶端 DTO 當作 Rules。

`Host.Run` 是獨立控制面 Port：明示 target Tenant／action，先驗 Host Policy 與必要 Audit，才呼叫受限制 Query Port。不安裝空 Tenant／萬用 binding，不授予一般業務連線 bypass；Audit 失敗就拒絕執行。

## 有效權限清單

在同一個可信 Scope binding 下，`Manager.EffectivePermissions(ctx)` 依權限碼排序，只列出 Registry 已宣告、適用此 Scope 且通過 `Require(ctx, mgr.Authorizer(), code, nil)` 的權限。一般拒絕會略過該項，授權來源故障或取消會讓整次查詢失敗。呼叫端仍須在操作時檢查特定資源。

`NewManager(store, registry, nil)` 使用 `GrantAuthorizer`，只評估同一 Scope 的 Grant 與父權限拒絕。若組織治理由 Scope Registry 執行，第三個參數請傳入該 Registry。自訂授權器會逐項收到檢查，請留意大型權限集的查詢成本。

## 動態授權 SPI 與 Scope-Kind 角色模板

- `RoleResolver`、`RuleEvaluator` 與 `BatchRuleEvaluator` 為選配唯讀貢獻介面，掛載於 `GrantAuthorizer.{RoleResolvers, RuleEvaluators}`；零值維持既有行為不變。
- `RoleTemplateStore`（遷移 `4980001_policy_role_templates.sql`）提供跨三庫共用的 Scope-Kind 角色模板（不改動既有 `GrantStore` 18 個方法）。同角色覆寫優先序為 `單一實例 permission_grants > 租戶 role_template_grants > 系統 role_template_grants (tenant_id='')`；跨角色間仍採 `Deny` 優先。
- `Manager` 管理模板時必須位於 `tenant` Scope，並以 `targetScopeKind` 驗證權限碼的 `AllowedScopeKinds`。
- 外部權威整合請優先使用 `security/scope/external`（Mode C），勿於 `ScopeProvider.Authorize` 硬寫規則。

## 分頁列表

`Manager.ListRolesPage(ctx, paging.PageRequest)` 與 `Manager.ListRoleAssignmentsPage(ctx, paging.PageRequest)` 分別依 `(name, role_id)` 與 `(role_id, principal_kind, principal_id, origin)` 提供有界 Offset／Keyset Cursor 分頁，cursor 綁定 scope 與資源類型。`security/policy/database`、`MemoryGrantStore` 與 `CachedGrantStore` 實作選配 `PagedGrantStore` 介面（未實作之自訂 Store 自動 fallback 至 `paging.SlicePage`）。HTTP `GET /roles` 在帶入 `limit`／`offset`／`cursor` 時回傳分頁回應（含 `has_more`／`next_cursor`），無參數時維持既有回應形狀。

動態授權對目標權限和父權限都會檢查系統與租戶的明確拒絕，列舉有效權限時也套用相同規則。 靜態四層的 `Allowed` 判定順序不變。

共用授權器會依 provider 的 `Kinds() []string` 判斷是否適用。未宣告 kind 的動態規則仍套用至所有 scope。已綁定租戶的 Memory、SQL 與快取 Store 僅允許存取該租戶的角色模板，系統預設模板可讀。跨租戶或寫入系統模板回傳 `scope.ErrDenied`。測試可執行 `go test ./security/policy/...`。
