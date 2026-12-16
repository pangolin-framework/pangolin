---
title: 權限定義、角色、四層授權與多來源同步
sidebar_label: 權限定義、角色與授權規則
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

## 下一步

前往 **[跨三庫持久化、RLS 與管理 HTTP API](storage-and-http.md)**，學習如何啟用 `security/policy/database`（PostgreSQL `FORCE RLS`、MySQL 8.4、SQLite）並掛載內建管理端 HTTP 路由。
