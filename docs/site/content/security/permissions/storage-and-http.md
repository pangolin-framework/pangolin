---
title: 跨三庫持久化、RLS 與管理 HTTP API
sidebar_label: 持久化與管理 API
description: 使用 security/policy/database 在 PostgreSQL、MySQL 8.4 與 SQLite 持久化角色與授權規則，掌握 UOW 內外 FORCE RLS 短交易機制，並掛載 security/policy/http 管理端點。
---

> **你在架構中的位置**：`Persistence & Admin Transport →` **`[ security/policy/database（三庫 + FORCE RLS）+ policy.Manager + security/policy/http ]`**
>
> **前置建議**：先閱讀[權限定義、角色、四層授權與多來源同步](definitions-and-grants.md)與[部署資料庫遷移](../../data/migrations.md)。

---

## 1. 跨三庫持久化（`security/policy/database`）

`security/policy/database`（常別名為 `policydb`）提供方言中立的 `policy.GrantStore` 實作，透過 `persistence/database.Dialect` 在 **PostgreSQL 18.7、MySQL 8.4 與 SQLite** 上呈現一致行為。

### 資料庫遷移與資料表總覽

透過 `policydb.MigrationsFor(engine)` 取得對應引擎的內嵌 SQL 遷移檔（詳見[部署資料庫遷移](../../data/migrations.md)）：

| 遷移版本 | 新增／變更資料表（Schema：`pangolin_security`） | 關鍵機制與升級注意事項 |
|---|---|---|
| `4300001_permissions.sql` | `roles`、`role_assignments`、`permission_grants` | 建立主鍵、不分大小寫角色唯一索引 `name_norm` 與授權查詢索引，並授權 `pangolin_app`／`pangolin_worker` |
| `4800025_permissions_v051.sql` | PostgreSQL RLS 策略 | 為三張表開啟 `ENABLE` + `FORCE ROW LEVEL SECURITY`：`tenant_id` 隔離各租戶資料，並建立 `permission_grants_system_read` 允許讀取系統層 Grant，同時配置 deployment / `pangolin_host` 原則 |
| `4920005_policy_role_assignment_origin.sql` | `role_assignments.origin` 與複合主鍵 | `v0.8.0` 新增 `origin` 欄位（預設 `'manual'`）；若既有多來源指派尚待分類，升級護欄表 `legacy_role_origins` / `origin_upgrade_guard` 會強制先完成顯式分類才允許放行 |
| `4920006_policy_origin_lock.sql` | `role_origin_locks`（含 `FORCE RLS`） | 為 `SyncOriginRoles` 在「該來源原本 0 筆指派」時提供穩定列鎖，避免併發 OIDC 同步發生競爭或死結 |

### UOW 內與 UOW 外執行（`withExec` + PostgreSQL `FORCE RLS`）

`policydb.Store` 的所有方法統一經由 `withExec` 解析執行器，根據呼叫端是否已在 UOW 內自動切換模式：

1. **呼叫端已開啟 UOW（例如 `application.Runner` 的 `AuthzTimingInUOW` 或業務交易內）**：
   直接取得 `database.Current(ctx)` 並共用該筆 UOW 的交易與 RLS 設定。若處於唯讀交易呼叫寫入方法（例如 `DeleteRole`），會立即 fail-closed 拒絕寫入；`SyncOriginRoles` 失敗時也會把目前 UOW 標記為 rollback-only。
2. **在 UOW 之外呼叫（例如 HTTP 入口 `Entry` 預檢讀取，或獨立掛載的 `policy.Manager`／`policy/http`）**：
   - **PostgreSQL 搭配有效 `scope.Current(ctx)`**：`Store` 會自動開啟一筆短交易（讀取為 `ReadOnly: true`，寫入為可寫交易），並在交易內以 `set_config(..., true)` 設定 transaction-local 的 `app.tenant_id`、`app.scope_kind` 與 `app.scope_id`（跟隨可信 binding，絕不跟隨 DTO 參數），確保在 `FORCE RLS` 下只看見該租戶資料與系統 Grant。
   - **PostgreSQL 未綁定 `scope.Current(ctx)`**：不注入任何 RLS 變數——一般 `pangolin_app`／`pangolin_worker` 帳號在 `FORCE RLS` 下無法讀寫任何租戶列（fail-closed），確保無未授權跨租戶洩漏；具專屬策略的部署／Host 角色仍維持其明確政策。
   - **三庫單一原子寫入交易**：所有獨立寫入方法在 PostgreSQL、MySQL 與 SQLite 上皆於 `Store` 擁有的單一交易內完成並提交，絕不退回 Pool 自動提交。

---

## 2. `policy.Manager` 設定與安全邊界

`policy.Manager` 是管理自訂角色、指派與 Grant 的授權 Application Port，在呼叫底層 `GrantStore` 之前會一律先執行 `policy.Require(ctx, authorizer, readPerm/managePerm, nil)`，並讀取可信 `scope.Current(ctx)` 作為唯一目標 Scope：

```go
mgr, err := policy.NewManager(
	store,
	reg,
	scopeRegistry, // 傳入 nil 時自動使用預設 &policy.GrantAuthorizer{Store: store, Registry: reg}
	policy.WithPermissionCodes("app.acl.read", "app.acl.manage"), // 選填：覆寫預設 permissions.read / permissions.manage
)
```

使用 `policy.Manager` 時請留意三個內建護欄：
1. **第三參數是 `authorizer policy.Authorizer`**：用於評估管理操作權限與 `EffectivePermissions`（若使用 `scope.Registry` 套用組織治理限制，請傳入同一個 `scope.Registry`）。
2. **`SetGrant` 禁止租戶端寫入 `ProviderSystem`**：系統層級的 Grant 屬於平台 Host 控制面責任，呼叫 `mgr.SetGrant(ctx, policy.ProviderSystem, ...)` 會直接回傳 `scope.ErrDenied`。
3. **Scope 正規化與角色存在驗證**：`SetGrant` 對 `ProviderTenant` 會強制將 `providerKey` 覆寫為目前可信的 `b.Ref.TenantID`；對 `ProviderRole` 會先驗證該角色確實存在於目前 Scope；所有權限碼皆會呼叫 `reg.ValidateForScope(permission, b.Ref.Kind)` 檢查。

---

## 3. 掛載管理端 HTTP API（`security/policy/http`）

`security/policy/http` 提供開箱即用的 `http.Handler`，自動套用 `transport.AdminSecurityHeadersConfig()`（含 `Cache-Control: no-store`、嚴格 CSP、`X-Content-Type-Options: nosniff`），並啟用 `json.Decoder.DisallowUnknownFields()`、禁止 trailing tokens、限制 Body 大小（`MaxBodyBytes` 預設 64 KiB）且無 `scope.Current(ctx)` 一律 fail-closed 回傳 403。

### 路由與權限對照表（共 10 條路由）

| HTTP 方法與路徑 | 前置權限 | Request Body／Query | 成功回應 |
|---|---|---|---|
| `GET /permissions/definitions` | `permissions.read`（依 Manager 設定） | — | `200` `{"groups": [...], "definitions": [...]}` |
| `GET /permissions/effective` | 依當前 Scope 逐項過濾 | — | `200` `{"permissions": ["..."]}` |
| `GET /permissions/grants` | `permissions.read`（依 Manager 設定） | Query：`?provider=&provider_key=` | `200` `{"grants": [...]}` |
| `PUT /permissions/grants` | `permissions.manage` | `{"provider":"role","provider_key":"editor","permission":"books.write","decision":"allow"}` | `200` `{"status":"ok"}` |
| `GET /roles` | `permissions.read`（依 Manager 設定） | — | `200` `{"roles": [...]}` |
| `POST /roles` | `permissions.manage` | `{"id":"editor","name":"Editor","description":"..."}` | `201` 回傳新建的 `policy.Role` |
| `PUT /roles/{id}` | `permissions.manage` | `{"name":"...","description":"...","expected_version":1}` | `200` 回傳更新後的 `policy.Role` |
| `DELETE /roles/{id}` | 依 Manager 設定之 `managePerm` | — | `200` `{"status":"deleted"}` |
| `POST /roles/{id}/assignments` | `permissions.manage` | `{"principal":{"id":"alice","kind":"user"}}` | `200` `{"status":"assigned"}` |
| `DELETE /roles/{id}/assignments` | `permissions.manage` | `{"principal":{"id":"alice","kind":"user"}}` | `200` `{"status":"unassigned"}` |

> **自訂管理權限碼提醒**：若你透過 `policy.WithPermissionCodes` 將管理權限改為自訂碼，請留意 `policyhttp.NewHandler` 內的寫入中介檢查預設仍核對 `policy.PermissionPermissionsManage`（`DELETE /roles/{id}` 除外，直接委派給 `Manager.DeleteRole`）。若要完全改用自訂管理權限碼對外提供管理路由，建議保留預設碼或自行在外層套用自訂路由授權。

### 錯誤碼與 HTTP 狀態對照

| 回傳錯誤 Sentinel | HTTP 狀態碼 | JSON `code` 欄位 | 常見觸發原因 |
|---|---|---|---|
| `identity.ErrUnauthenticated`／`ErrChallengeRequired`／`ErrPending` | `401` | 對應錯誤碼字串 | 未登入或認證尚未完成 |
| `scope.ErrDenied` | `403` | `"PERMISSION_DENIED"` | 未綁定 `ScopeBinding`、缺少權限、嘗試設定 `ProviderSystem` |
| `scope.ErrAuthorityUnavailable` | `503` | `"SCOPE_AUTHORITY_UNAVAILABLE"` | 資格權威來源暫時不可用 |
| `transport.ErrBodyTooLarge` | `413` | `"HTTP_BODY_TOO_LARGE"` | 請求 Body 超過 `MaxBodyBytes`（預設 64 KiB） |
| `policy.ErrInvalid`／`policy.ErrUndefinedPermission` | `400` | `"POLICY_INVALID"`／`"POLICY_UNDEFINED_PERMISSION"` | JSON 格式錯誤、未知欄位、無效 `Provider`/`Decision` 或未註冊權限碼 |
| `policy.ErrNotFound` | `404` | `"POLICY_NOT_FOUND"` | 目標角色不存在於目前 Scope |
| `policy.ErrConflict`／`ErrRoleInUse`／`ErrStaticRole` | `409` | `"POLICY_CONFLICT"`／`"POLICY_ROLE_IN_USE"`／`"POLICY_STATIC_ROLE"` | 名稱或 ID 重複、樂觀鎖版本衝突、刪除尚有人指派的角色或修改靜態角色 |

### 完整組裝範例：接上三庫 Store、`Manager` 與管理 HTTP API

```go
package example

import (
	"context"
	"database/sql"
	"net/http"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	policydb "github.com/pangolin-framework/pangolin/security/policy/database"
	policyhttp "github.com/pangolin-framework/pangolin/security/policy/http"
)

func setupPersistentPermissionsHTTP(
	db *sql.DB,
	dialect dbport.Dialect,
	scopeAuthorizer policy.Authorizer,
	resolveRequest func(*http.Request) (context.Context, error),
) (*policy.Registry, *policy.Manager, http.Handler, error) {
	// 1. 宣告權限定義註冊表（含內建 permissions.read / permissions.manage）
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "books", DisplayName: "書籍管理"}).
				Add(policy.PermissionDefinition{
					Code:              "books.read",
					Group:             "books",
					DisplayName:       "瀏覽書籍",
					AllowedScopeKinds: []string{"tenant", "org.organization"},
				}).
				Add(policy.PermissionDefinition{
					Code:              "books.write",
					Group:             "books",
					Parent:            "books.read",
					DisplayName:       "編輯書籍",
					AllowedScopeKinds: []string{"org.organization"},
				})
			return nil
		}),
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. 取得對應資料庫引擎的 SQL 遷移 FS（由部署端交給 persistence/migration 執行）
	_ = policydb.MigrationsFor(dialect.Effective().Engine)

	// 3. 建立跨 PostgreSQL / MySQL 8.4 / SQLite 的持久化 GrantStore
	store, err := policydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. 建立授權管理服務（scopeAuthorizer 可傳入 *scope.Registry 或 nil）
	mgr, err := policy.NewManager(store, reg, scopeAuthorizer)
	if err != nil {
		return nil, nil, nil, err
	}

	// 5. 掛載管理端 HTTP API（Standalone 掛載時可傳 ResolveContext 注入可信 ScopeBinding）
	handler, err := policyhttp.NewHandler(policyhttp.Options{
		Manager:        mgr,
		MaxBodyBytes:   64 << 10,
		ResolveContext: resolveRequest,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	return reg, mgr, handler, nil
}
```

> **生命週期提醒**：`*sql.DB` 的建立與關閉由啟動組裝端（Composition Root）負責擁有與釋放；`policydb.Store`、`policy.Manager` 與 `policyhttp.Handler` 不啟動背景 goroutine。

---

## 下一步

- 前往 **[HTTP 請求管線與 Endpoints](../http-and-audit.md)** 與 **[稽核紀錄與雜湊鏈](../../platform/audit-logging.md)**，將認證 Pipeline、權限授權、交易與安全拒絕日誌接進每支業務 API。
- 前往 **[反向代理信任與安全標頭](../http-hardening.md)**，設定管理端與公開端點的安全標頭、CORS 與 Cookie CSRF 保護。
