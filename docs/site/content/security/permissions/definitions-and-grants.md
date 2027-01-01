---
title: 權限定義、角色、四層授權與多來源同步
sidebar_label: 權限定義與角色
description: 學習如何使用 DefinitionBuilder 宣告權限階層與 Scope 限制、透過 tools/archguard 在編譯測試期揪出打錯的權限碼、管理角色與四層 Grant，以及安全隔離多來源角色指派（Origin）。
---

> **你在架構中的位置**：`Composition Root & 業務模組宣告 →` **`[ policy.Registry + GrantStore + GrantAuthorizer + scope.Registry ]`**
>
> **前置建議**：先閱讀[權限與授權總覽](../authorization.mdx)。

---

## 1. 用 `DefinitionProvider` 宣告權限定義與階層

在 panGOlin 中，權限碼不是散落各處的魔術字串，而是在啟動組裝期由各業務模組透過 `policy.DefinitionProvider` 集中宣告，再由 `policy.NewRegistry` 建構成**不可變的權限定義目錄（`*policy.Registry`）**。

`DefinitionBuilder.Build()` 會在服務收進任何流量前自動驗證所有結構不變條件：
- **必填與唯一性**：`Code`、`Group` 不可為空；重複註冊相同 `Code` 或衝突群組定義一律失敗（`ErrConflict`）。
- **階層與循環偵測**：若宣告 `Parent`，父權限必須存在（否則回 `ErrUndefinedPermission`），且禁止自我參照或循環相依（`ErrInvalid`）。
- **Scope Kind 只能收斂、不可放寬**：若父權限設定了 `AllowedScopeKinds`（例如 `["tenant", "org.organization"]`），子權限就**必須**明確宣告且只能是父權限的子集合；子權限留空或新增父權限未許可的 Scope Kind 會在 `Build()` 直接失敗！

| 內建管理權限常數 | 權限碼字串 | 預設用途 |
|---|---|---|
| `policy.PermissionPermissionsRead` | `"permissions.read"` | 讀取權限定義、角色清單、指派紀錄與 Grant |
| `policy.PermissionPermissionsManage` | `"permissions.manage"` | 建立／更新／刪除角色、指派角色與修改 Grant（`Parent` 為 `permissions.read`） |

呼叫 `policy.RegisterManagementPermissions` 即可一併註冊上述內建管理群組與權限碼。

### 搭配 `tools/archguard` 靜態掃描未宣告權限碼

將 `reg.Codes()` 傳入測試的 `archguard.Config.DefinedPermissions`（詳見 [架構護欄參考](../../reference/archguard-and-anti-patterns.md)），`go test` 會掃描所有 `policy.Require` 與 `.Authorize` 呼叫中的字串常數／常值；只要把 `"books.write"` 誤打成 `"book.write"`，立即在單元測試階段報出 `PERMISSION_UNDEFINED`（僅刻意動態組合的少數情境可用 `//archguard:allow-dynamic-permission reason=...` 註解豁免）。

---

## 2. 四層 Grant 與 `GrantAuthorizer`

### 四層授權來源（`ProviderKind`）與鍵值格式

每筆 `policy.Grant` 將一個 `Decision`（`Allow`、`Deny`、`Abstain`）綁定到精確的 `(Scope, Provider, ProviderKey, Permission)`。注意：**寫入 `policy.Abstain` 等同刪除該筆 Grant 紀錄**。

| `ProviderKind` 常數 | 儲存鍵值（`ProviderKey`） | `Scope` 規定 | 說明 |
|---|---|---|---|
| `policy.ProviderUser` | 建議使用 `policy.PrincipalKey(p)`（產生 `"user:<id>"` 或 `"service:<id>"`；亦相容舊版純 `user` ID） | 必須為有效的非空 `ScopeRef` | 針對單一使用者或服務主體的個人覆寫（`Deny` 與 `Allow` 皆高於角色層） |
| `policy.ProviderRole` | `role_id`（必須屬於同一 `ScopeRef`） | 必須為有效的非空 `ScopeRef` | 授予自訂或靜態角色的權限集合 |
| `policy.ProviderTenant` | `TenantID`（`Manager.SetGrant` 會自動正規化為當前租戶 ID） | 必須為有效的非空 `ScopeRef` | 整個租戶或該 Scope 的預設基準決定 |
| `policy.ProviderSystem` | 固定 `"system"` | **必須為空 `scope.ScopeRef{}`** | 全系統預設／總開關（僅能透過 `GrantStore` 或 Host 控制面設定，不可由租戶管理 API 修改） |

### `GrantAuthorizer` 的三個授權介面

`*policy.GrantAuthorizer{Store, Registry}` 同時實作三個互補介面：
1. **`policy.Authorizer`**（`Authorize(ctx, permission)`）：依目前可信 `scope.Current(ctx)` 評估呼叫者權限。
2. **`policy.PrincipalAuthorizer`**（`AuthorizePrincipal(ctx, target, principal, permission)`）：在不更動 `ctx` 身分的前提下，評估任意 `(target, principal)` 的正向授權，供背景 Worker、Delegation 或 `modules/apikey` 等組合使用。
3. **`policy.RestrictionChecker`**（`CheckRestrictions(ctx, target, principal, permission)`）：只負責嚴格收斂檢查（Scope Kind 是否合法，以及該權限與所有祖先在 User／Role／Tenant／System 四層是否出現顯式 `Deny`），**永遠不會自行放行**。

### 將 `GrantAuthorizer` 接進 `scope.Registry` 與 `policy.Manager`

以下完整範例示範如何宣告權限階層、建立 `GrantAuthorizer`、將其掛進 `tenancy.Provider.Permission` 與 `scope.Registry`，並正確傳入 `policy.NewManager`：

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func setupAuthorizerAndScopeRegistry(
	store policy.GrantStore,
	authority tenancy.Authority,
) (*policy.Registry, *policy.GrantAuthorizer, *scope.Registry, *policy.Manager, error) {
	// 1. 建構不可變權限定義註冊表
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{
				Name:        "books",
				DisplayName: "書籍管理",
			}).
				Add(policy.PermissionDefinition{
					Code:              "books.read",
					Group:             "books",
					DisplayName:       "瀏覽書籍",
					AllowedScopeKinds: []string{"tenant", "org.organization"},
				}).
				Add(policy.PermissionDefinition{
					Code:              "books.write",
					Group:             "books",
					Parent:            "books.read", // 若 books.read 被顯式 Deny，子權限 books.write 也會一併被拒絕
					DisplayName:       "編輯書籍",
					AllowedScopeKinds: []string{"org.organization"},
				})
			return nil
		}),
	)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 啟動期核對程式碼依賴的所有權限碼都已宣告
	if err := reg.ValidateCodes("books.read", "books.write"); err != nil {
		return nil, nil, nil, nil, err
	}

	// 2. 建立 GrantAuthorizer，並將其接進 tenancy.Provider.Permission
	authz := &policy.GrantAuthorizer{
		Store:    store,
		Registry: reg,
	}
	scopeReg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority: authority,
		Permission: func(ctx context.Context, _ scope.ScopeBinding, permission string) error {
			return authz.Authorize(ctx, permission)
		},
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 3. 若實際操作會經過 scope.Registry 套用組織治理限制，請將 scopeReg 傳入 NewManager（而非 nil），
	//    讓 EffectivePermissions 同步反映上層限制；若無額外包裝則傳 nil 使用預設 GrantAuthorizer。
	mgr, err := policy.NewManager(store, reg, scopeReg)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return reg, authz, scopeReg, mgr, nil
}
```

> **解讀 `EffectivePermissions(ctx)`（v0.8.5 行為）**：`mgr.EffectivePermissions(ctx)` 只回傳已註冊、適用目前 `ScopeBinding.Ref.Kind`，且通過 `policy.Require(ctx, mgr.Authorizer(), code, nil)` 的權限碼列表。例如租戶禁止 `permissions.read` 時，有效清單仍回傳 `200` 並自動移除該項，而查詢定義（`ListDefinitions`）則回傳 `403`；若底層授權來源發生故障，整次查詢會直接失敗回錯（fail-closed）。操作資源時仍需另外檢查 Resource Policy。

---

## 3. 自訂角色管理與稽核查詢

每個角色 `policy.Role` 歸屬於單一精確 `ScopeRef`，具備以下核心保護：
- **同 Scope 唯一名稱**：建立（`CreateRole`）與更新（`UpdateRole`）會對 `Name` 做**不分大小寫**的唯一性檢查（資料庫層儲存 `name_norm`）。
- **樂觀鎖併發控制**：角色建立起始為 `Version = 1`；更新時必須傳入 `expectedVersion > 0`，版本不符一律回傳 `policy.ErrConflict`。
- **靜態角色保護**：`IsStatic == true` 的系統內建角色不可重新命名，也不可透過 `DeleteRole` 或 `DeleteRoleCascade` 刪除（回傳 `policy.ErrStaticRole`）。
- **安全刪除 vs 級聯刪除**：
  - `DeleteRole`：只要仍有任何主體被指派該角色，即拒絕刪除並回傳 `policy.ErrRoleInUse`。
  - `DeleteRoleCascade`：在同一筆資料庫交易內原子清除該角色的「所有角色指派 + 所有角色 Grant + 角色本體」（仍受 `IsStatic` 保護）。
- **不分大小寫反查與避免 N+1 查詢**：
  - `GetRoleByName(ctx, target, name)`：以**不分大小寫**（`strings.ToLower`／`name_norm`）精確比對目前 Scope 內的角色名稱。
  - `RoleHolderCounts(ctx, target)`：單次聚合查詢回傳 `map[roleID]int`（跨所有 `Origin` 統計不重複主體數），消除角色管理列表的 N+1 查詢。
  - `RoleHolders(ctx, target, roleID)` 與 `ListRoleAssignments(ctx, target)`：查看特定角色或整個 Scope 的完整成員指派明細（含 `Origin`）。

---

## 4. 多來源角色所有權（`Origin`）

在企業應用中，使用者的角色常同時來自「管理員後台手動指派」與「多個 OIDC / SAML / SCIM 外部身分提供者（IdP）登入同步」。如果沒有來源隔離，每次 OIDC 登入重新同步群組角色時，就會不小心把管理員手動加上的角色全部洗掉。

`policy.RoleAssignment` 自 `v0.8.0` 起內建一級欄位 **`Origin`**（最長 `policy.MaxOriginLength = 128` bytes；留空時由 `policy.NormalizeOrigin` 自動正規化為 `policy.OriginManual = "manual"`）：

- `AssignRole` 與 `UnassignRole` 預設操作 `OriginManual`。
- `UnassignRoleByOrigin` 只移除指定 `origin` 的那筆指派，絕不影響其他來源。
- `SyncOriginRoles(ctx, target, principal, origin, desiredRoleIDs)`：在同一個交易中原子對比該 `origin` 現有的角色集合並套用最小差異（保留未變動指派的 `AssignedAt`，並透過 `role_origin_locks` 穩定鎖列防止空集合併發登入的競態條件），只更新該 `origin` 名下的角色，**完全不碰 `manual` 或其他 IdP 的角色**。
- `PrincipalRoleIDs(ctx, target, principal)` 自動回傳所有有效 `Origin` 的聯集（去重並排序）。

> 與 `modules/identity/oidc` 的群組角色映射整合方式，可參考 [外部登入（OIDC）](../auth-modules/oidc.md)。

### 完整範例：角色生命週期、四層 Grant 與多來源角色同步

```go
package example

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func manageRolesGrantsAndOrigins(ctx context.Context) error {
	store := policy.NewMemoryGrantStore()
	tenantScope := scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// 1. 建立角色（Version 起始為 1）並以樂觀鎖更新名稱
	editor, err := store.CreateRole(ctx, policy.Role{
		Scope:       tenantScope,
		ID:          "editor",
		Name:        "Editor",
		Description: "Catalog editor",
	})
	if err != nil {
		return err
	}
	editor, err = store.UpdateRole(ctx, policy.Role{
		Scope:       tenantScope,
		ID:          editor.ID,
		Name:        "Senior Editor",
		Description: "Catalog senior editor",
	}, editor.Version)
	if err != nil {
		return err
	}

	// GetRoleByName 為不分大小寫查詢
	if _, err := store.GetRoleByName(ctx, tenantScope, "senior editor"); err != nil {
		return err
	}

	// 2. 再建立一個稽核員角色供 OIDC 同步使用
	if _, err := store.CreateRole(ctx, policy.Role{
		Scope: tenantScope,
		ID:    "auditor",
		Name:  "Auditor",
	}); err != nil {
		return err
	}

	// 3. 設定四層 Grant：
	//    - System 層開啟 books.read（Scope 必須為空 ScopeRef{}）
	//    - Role 層允許 editor 執行 books.write
	//    - User 層明確拒絕 alice 執行 books.delete（User Deny 優先於一切下層 Allow）
	for _, g := range []policy.Grant{
		{
			Scope:       scope.ScopeRef{},
			Provider:    policy.ProviderSystem,
			ProviderKey: "system",
			Permission:  "books.read",
			Decision:    policy.Allow,
		},
		{
			Scope:       tenantScope,
			Provider:    policy.ProviderRole,
			ProviderKey: editor.ID,
			Permission:  "books.write",
			Decision:    policy.Allow,
		},
		{
			Scope:       tenantScope,
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(alice),
			Permission:  "books.delete",
			Decision:    policy.Deny,
		},
	} {
		if err := store.SetGrant(ctx, g); err != nil {
			return err
		}
	}

	// 4. 手動指派 editor（Origin 自動為 "manual"）
	if err := store.AssignRole(ctx, policy.RoleAssignment{
		Scope:     tenantScope,
		Principal: alice,
		RoleID:    "editor",
	}); err != nil {
		return err
	}

	// 5. OIDC IdP 同步指派 auditor 與 editor：即使後來 OIDC 移除 editor，
	//    manual 擁有的 editor 依然保留，不會被誤刪！
	idpOrigin := "oidc:okta:sha256:issuerhash:s:alice-sub"
	if err := store.SyncOriginRoles(ctx, tenantScope, alice, idpOrigin, []string{"editor", "auditor"}); err != nil {
		return err
	}
	if err := store.SyncOriginRoles(ctx, tenantScope, alice, idpOrigin, []string{"auditor"}); err != nil {
		return err
	}

	// 6. 查詢聯集角色與各角色持有者計數（單次聚合，避免 N+1）
	roleIDs, err := store.PrincipalRoleIDs(ctx, tenantScope, alice)
	if err != nil {
		return err
	}
	counts, err := store.RoleHolderCounts(ctx, tenantScope)
	if err != nil {
		return err
	}
	fmt.Printf("roles=%v counts=%v\n", roleIDs, counts)

	// 7. 移除單一來源角色或對不再使用的角色執行級聯刪除
	if err := store.UnassignRoleByOrigin(ctx, tenantScope, alice, "auditor", idpOrigin); err != nil {
		return err
	}
	return store.DeleteRoleCascade(ctx, tenantScope, "auditor")
}
```

---

## 5. 授權模型設計邊界：實體分工、封閉四層 Grant 與憑證縮限

### 5.1 實體分層與外圍資料表邊界

panGOlin 將「靜態權限定義目錄」、「執行期授權規則實體」與「成員資格／治理結構」清楚拆開，避免互相混淆：

```text
[啟動期不可變目錄 (In-Memory)]          [執行期授權實體 (Schema: pangolin_security)]
  PermissionGroup                        ┌─ roles ◀──(同 Scope FK)── role_assignments
  PermissionDefinition                   │                              │ (origin 隔離 + 鎖表)
       │ (啟動期驗證樹狀階層 / ScopeKind) │                         role_origin_locks
       ▼                                 └─ permission_grants (user / role / tenant / system)
  *policy.Registry
       │ (多微服務可選：發布目錄快照)
       ▼
  pangolin_definitions.entries (platform/definitions)
```

- **啟動期不可變目錄（記憶體內）**：`PermissionGroup` 與 `PermissionDefinition` 經 `DefinitionBuilder.Build()` 封存為 `*policy.Registry`，不會寫入 `pangolin_security` 授權表；多微服務共用資料庫時，可另透過 `platform/definitions` 將目錄快照發布至 `pangolin_definitions.entries`。
- **執行期授權實體（Schema：`pangolin_security`）**：包含 `roles`、`role_assignments`（以 `origin` 欄位加入複合主鍵並以同 Scope 外鍵參照 `roles`）、`role_origin_locks`（供 `SyncOriginRoles` 在空集合併發同步時鎖定穩定列）與 `permission_grants`（寫入 `Abstain` 即刪除該列；`ProviderSystem` 強制使用空 `ScopeRef{}`）。所有非系統列皆以精確擁有者三元組 `ScopeRef = (tenant_id, scope_kind, scope_id)` 作為複合鍵前綴。
- **正交的外圍資料表（透過 `scope.Registry` 與 `GrantAuthorizer.Ancestry` 組合，不與 Grant 混存）**：
  - `pangolin_security.tenant_memberships`：管理租戶准入資格與 `revision`。
  - `pangolin.resource_scopes`：中立的 Scope 存在性與生命週期狀態目錄。
  - 選配的 `pangolin_organization.*` 與 `pangolin_scopes.*`：分別承載組織治理與宣告式階層節點／成員關係。
  - `platform/features` 與 `platform/settings`：完全不進入 `policy.Rules`，與 Permission 採 AND 關係，永遠不會授予權限。

### 5.2 為什麼 `ProviderKind` 是封閉四層，而非開放式 Value Provider 責任鏈？

雖然 `permission_grants` 採用 `(provider, provider_key, permission, decision)` 的多型儲存欄位，但 `ProviderKind` 在 Go（`ProviderKind.Valid()`）與 SQL（`CHECK` 約束）中都**刻意鎖定為四層**：`user`、`role`、`tenant` 與 `system`，並由純函式 `policy.Allowed(Rules)` 依固定順序求值。

這樣設計的目的是保證「預設拒絕」、「顯式 `Deny` 優先」與「Feature／Settings 絕不放行權限」這三條安全不變量，不會因為業務模組插入自訂授權 Provider 而被意外破壞。panGOlin 真正開放的 Provider 與擴充點共有三個：

1. **`policy.DefinitionProvider`**：在啟動期宣告權限碼、群組、父子階層與 `AllowedScopeKinds`。
2. **`scope.ScopeProvider`／`scope.HierarchyProvider`**：擴充新的隔離維度（如組織、專案、環境）；每個 Scope 內都重用同一套封閉四層 `Grant`，跨層則交由 `Ancestry` 規則串接。
3. **`policy.GrantStore` 與 `policy.Authorizer`**：抽換儲存／快取實作（記憶體、三庫 SQL、`CachedGrantStore`），或以外層裝飾器對授權結果施加額外縮限。
4. **動態角色與規則貢獻 SPI（`RoleResolver`、`RuleEvaluator`／`BatchRuleEvaluator`、`RoleTemplateStore`）**：在不破壞封閉四層 `ProviderKind` 的前提下，動態角色仍歸屬 `role` 層並套用 `單一實例 permission_grants > 租戶 role_template_grants > 系統 role_template_grants` 覆寫順序；`RuleEvaluator` 回傳的 `Deny` 視為顯式拒絕，其 `Allow` 絕不覆寫硬邊界與本地 `User Deny`（詳見[動態與外部權限授權](../dynamic-and-external-authorization.md)）。

### 5.3 Grant ∩ 憑證縮限：擴充點與實務對照

在 panGOlin 中，憑證（API Key、OAuth／OIDC Access Token）**只能縮小邊界，絕不能單獨授予權限**：

`有效存取 = 封閉四層 Grant ∩ 憑證層縮限（Ceiling / ScopeConstraint / Authorizer 裝飾器）`

| 需求情境 | 正確擴充點與實作方式 | 參考文件 |
|---|---|---|
| 新增隔離維度（組織／專案／環境） | 實作 `scope.ScopeProvider` 或使用 `security/scope/hierarchy` 宣告階層，並在每個 Scope 重用同一套四層 Grant | [資源 Scope](../resource-scopes.md)、[自訂權限隔離階層](../custom-scope-hierarchy.md) |
| API Key（獨立服務或建立者委派） | 使用 `modules/apikey`：`APIKey.Permissions` 作為權限上限、`ScopePolicy` 縮限目標 Scope，並透過 `Service.NewAuthorizer` 組合。`independent_service` 使用 `PrincipalRef{Kind: "service", ID: "apikey:<id>"}`（可直接掛在既有 `ProviderUser`／`ProviderRole`）；`creator_bound` 啟用 `CreatorAsPrincipal` 後會掛載 `identity.KeyDelegation`，由 `policy.Require` 強制檢查 | [API Key 認證](../auth-modules/api-keys.md) |
| OIDC 服務型 Client（`client_credentials`） | `modules/oidcserver` 的 `kind: "service"` Client 驗證後對應 `PrincipalRef{Kind: "service", ID: "<clientID>"}`，可直接透過 `ProviderUser`（`service:<clientID>`）或 `ProviderRole` 控管 | [OIDC Server](../auth-modules/oidcserver.md) |
| OIDC 互動式 Client／OAuth `scope` 縮限 | OP 端可透過 `oidcserver.OwnerPolicy` 將 Client 鎖定於單一 `ScopeRef` 與指定權限；資源端則以 `policy.Authorizer` 裝飾器讀取套件私有 `ambient.Var` 中的已驗證 Token 元資料，施加 `scope` 上限（參考 `mcp.OAuthCeilingAuthorizer`） | [MCP 工具整合](../../ai/mcp.md) |

:::note[目前的實作邊界]
`security/identity` 內建的 `KeyDelegation` 與 `KeyScopeConstraint` 目前僅開放給 `MethodAPIKey`，且核心 JWT 驗證器（`security/authn`）不會自動執行 OAuth `scope` 縮限。若一般非 MCP 的 REST API 需要依 OIDC Client 的 OAuth `scope` 進一步縮限權限，請比照 `mcp.OAuthCeilingAuthorizer` 的模式：自訂 `Verifier` 將已驗證的 `client_id`／`scopes` 存入套件私有 `ambient.Var`，再包一層只縮限、不單獨放行的 `policy.Authorizer` 裝飾器。
:::

---

## 下一步

前往 **[跨三庫持久化、RLS 與管理 HTTP API](storage-and-http.md)**，學習如何啟用 `security/policy/database`（PostgreSQL `FORCE RLS`、MySQL 8.4、SQLite）並掛載內建管理端 HTTP 路由。
