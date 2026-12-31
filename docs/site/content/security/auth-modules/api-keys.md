---
title: API Key 認證（modules/apikey）
sidebar_label: API Key 認證
description: 完整教學如何組裝 panGOlin 的 modules/apikey 模組：跨三庫遷移、接進 identity.Pipeline 與 X-API-Key 憑證擷取器、用 Authorizer 套用建立者權限天花板、零停機輪換、即時撤銷鉤子與到期提醒排程。
---

> **你在架構中的位置**：`外部系統 / CI / Webhook（X-API-Key: pgak_...）→` **`[ modules/apikey（Verifier + 權限天花板 Authorizer）]`** `→ PrincipalService 進入業務 Endpoints`
>
> **前置建議**：先閱讀[內建認證模組總覽](overview.md)與[權限與資源政策](../authorization.mdx)。

:::tip[New in v0.3.0]
`modules/apikey` 與 `modules/apikey/database` 是 **v0.3.0** 新增的系統對系統（S2S）認證模組，100% 純 Go 標準庫實作，支援 **PostgreSQL、MySQL 8.4 與 SQLite**。
:::

## 為什麼不能讓外部系統拿人類帳號密碼或長效 JWT？

1. **人類帳號通常權限過大**：一旦排程腳本或第三方合作夥伴洩漏憑證，攻擊者就能用那位工程師的全部權限操作系統。
2. **審計與即時撤銷困難**：外部系統應該有獨立識別（`PrincipalService`，ID 為 `apikey:<id>`），隨時可單獨輪換或撤銷，不影響任何人類員工。
3. **防止權限偷渡（Privilege Escalation）**：如果只能看書的員工去建立一把 API Key，絕不應該讓他偷塞入 `books.delete` 權限！`modules/apikey` 會在建立當下逐一核對建立者權限，超權立刻回傳 `ErrPermissionEscalation`。

---

## 步驟 1：套用遷移（`4500001_apikey.sql`）並註冊權限定義

先在資料庫遷移加入 `apikeydb.MigrationsFor(dialect.Engine)`，並在 `policy.NewRegistry` 加入 `apikey.RegisterPermissions`（宣告 `apikeys.read` 與 `apikeys.manage`）：

```go title="安裝 API Key 遷移與權限定義 ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func bootstrapAPIKeySchema(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) (*policy.Registry, error) {
	sources := migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4500001, 5000000)
	if err != nil {
		return nil, err
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "apikey", Directory: "apikey"},
	}); err != nil {
		return nil, err
	}
	return policy.NewRegistry(
		policy.DefinitionProviderFunc(apikey.RegisterPermissions),
	)
}
```

---

## 步驟 2：組裝 `apikey.Service` 並接上 `identity.Pipeline` 與 `NewAuthorizer`

`*apikey.Service` **直接實作了 `security/identity.Verifier`**，並以 **`NewAuthorizer(apikey.AuthorizerConfig{...})`** 明確分離基礎授權（`Base`）、可選服務政策（`ServicePolicy`）與縮限檢查（`Restrictions`），而建立者權威（`CreatorAuthority`）統一配置於 `apikey.Config`，避免任何具體型別斷言或透明 decorator 造成決策漂移：

```go title="完整接入 API Key：Store → Service → Pipeline → CredentialExtractor → NewAuthorizer ✅"
package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func wireAPIKeyModule(
	db *sql.DB,
	dialect dbport.Dialect,
	jwtVerifier secid.Verifier,
	baseAuthz policy.Authorizer,
	restrictions policy.RestrictionChecker,
) (*apikey.Service, *secid.Pipeline, policy.Authorizer, transport.CredentialExtractor, error) {
	// 1. 建立跨三資料庫 Store
	store, err := apikeydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 2. 建立 API Key Service，顯式宣告 DefaultMode 並掛上撤銷與到期通知鉤子
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		OnRevoked: func(ctx context.Context, target scope.ScopeRef, keyID string) {
			// 例如：通知 modules/realtime 立刻斷開使用該 API Key 的長連線
			slog.Info("api key revoked", "tenant", target.TenantID, "key_id", keyID)
		},
		OnExpiring: func(ctx context.Context, k apikey.APIKey) error {
			// 例如：發送 Email / Webhook 提醒建立者輪換金鑰
			slog.Info("api key expiring soon", "key_id", k.ID, "name", k.Name, "expires_at", k.ExpiresAt)
			return nil
		},
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 3. 把 svc 直接註冊進 identity.Pipeline（可與 JWT Verifier 並存）
	pipe, err := secid.NewPipeline(jwtVerifier, svc)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 4. 定義 X-API-Key 擷取器，與 BearerCredentials 組成嚴格「最多一組憑證」的 OneCredential
	apiKeyExtractor := func(r *http.Request) (secid.Credential, bool, error) {
		raw := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if raw == "" {
			return secid.Credential{}, false, nil
		}
		return secid.Credential{Kind: secid.APIKeyKind, Value: raw}, true, nil
	}
	creds := transport.OneCredential(transport.BearerCredentials(), apiKeyExtractor)

	// 5. 最關鍵的一步：以 svc.NewAuthorizer 明確組合 Base 與 Restrictions（*policy.GrantAuthorizer 直接實作兩者）！
	wrappedAuthz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{
		Base:         baseAuthz,
		Restrictions: restrictions,
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	return svc, pipe, wrappedAuthz, creds, nil
}
```

---

## 步驟 2.5：Creator-bound 即時建立者授權、領域資源政策與背景工作重驗

:::tip[New in v0.8.0]
自 **v0.8.0** 起，`modules/apikey` 透過跨三庫遷移 **`4920001_apikey_authority_mode.sql`** 明確區分 **`AuthorityModeIndependentService`**（獨立服務憑證；既有舊資料顯式回填至此模式）與 **`AuthorityModeCreatorBound`**（即時建立者授權模式）。啟用 `AuthorityModeCreatorBound` 時，每次 `Verify`、`Authorize`、`Rotate`、`CurrentKey` 與 `Revalidate` 皆強制執行 `KeyValid AND CreatorActiveAndAdmitted AND CreatorCurrentlyAuthorized(permission) AND KeyCeilingContains(permission) AND RestrictionsPermit`；移除建立者原 Allow grant 或停權帳號立刻生效，且缺少必要 provider 時啟動即 fail-closed 拒絕。
:::

```go title="組裝 Creator-bound API Key、ResourcePolicy 與 Worker 交易內重驗 ✅"
package main

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func wireCreatorBoundAPIKey(
	store apikey.Store,
	idSvc *modid.Service,
	scopeReg *scope.Registry,
	ga *policy.GrantAuthorizer,
) (*apikey.Service, policy.Authorizer, error) {
	creatorAuth, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness: apikey.PrincipalLivenessFunc(func(ctx context.Context, tenantID string, p scope.PrincipalRef) error {
			if p.Kind != secid.PrincipalUser {
				return errors.Join(scope.ErrDenied, apikey.ErrCreatorInactive)
			}
			return idSvc.CheckAccountActive(ctx, tenantID, p.ID)
		}),
		Membership:  scopeReg,
		Permissions: ga,
	})
	if err != nil {
		return nil, nil, err
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: creatorAuth,
	})
	if err != nil {
		return nil, nil, err
	}
	authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{
		Base:         ga,
		Restrictions: ga,
	})
	if err != nil {
		return nil, nil, err
	}
	return svc, authz, nil
}

// 在領域 Use Case 使用 policy.Require + svc.CurrentKey(ctx) 強制資源所有權（permission 不等同資源授權）。
func checkDomainResource(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, ownsResource func(userID string) bool) error {
	return policy.Require(ctx, authz, "deployments.write", func(rCtx context.Context) error {
		k, err := svc.CurrentKey(rCtx)
		if err != nil {
			return err
		}
		if !ownsResource(k.Creator.ID) {
			return scope.ErrDenied
		}
		return nil
	})
}

// 在可信背景 Worker 的最終 ReadWrite 交易內以非機密 KeyID 重驗並鎖定金鑰列（LockRow: true）。
func revalidateBeforeActivate(
	ctx context.Context,
	mgr uow.UnitOfWorkManager,
	svc *apikey.Service,
	restrictions policy.RestrictionChecker,
	target scope.ScopeRef,
	keyID string,
) error {
	return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, err := svc.Revalidate(txCtx, apikey.RevalidateRequest{
			Target:       target,
			KeyID:        keyID,
			Permission:   "deployments.write",
			LockRow:      true,
			Restrictions: restrictions,
		})
		return err
	})
}
```

---

## 步驟 3：建立 API Key（建立者權限天花板）

呼叫 `svc.Create` 時，傳入的 `ctx` 必須已綁定可信 Scope，且建立者必須同時持有 `apikeys.manage` 與每一項請求核發的權限。若建立者自己沒有 `books.delete` 卻想開給 Key，框架會立即拒絕並回傳 `ErrPermissionEscalation`：

```go title="建立受限於建立者權限天花板的 API Key ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func createAPIKey(ctx context.Context, svc *apikey.Service, creatorAuthz policy.Authorizer) (apikey.IssuedKey, error) {
	exp := time.Now().UTC().Add(30 * 24 * time.Hour)
	issued, err := svc.Create(ctx, creatorAuthz, apikey.CreateRequest{
		Name:        "nightly-erp-sync",
		Permissions: []string{"books.read"},
		ExpiresAt:   &exp,
	})
	// 注意：issued.Secret（標準格式 <prefix><random>，預設 pgak_<32 Base62>）只在此刻回傳一次，資料庫只存 SHA-256 雜湊！
	return issued, err
}
```

### Scope 範圍縮限（`ScopePolicy`）

建立 API Key 時可透過 `CreateRequest.ScopePolicy`（`identity.KeyScopePolicy`）與 `AllowedScopes` 限制該金鑰能存取的目標 Scope：

- **`exact`**（`identity.ScopePolicyExact`，預設）：嚴格限定僅能存取該金鑰綁定的單一 `ScopeRef`（`AllowedScopes` 必須留空）。
- **`subtree`**（`identity.ScopePolicySubtree`）：可存取綁定 Scope 與其即時子孫節點（需於 `apikey.Config.Ancestry` 注入階層解析器；`AllowedScopes` 必須留空）。
- **`allowlist`**（`identity.ScopePolicyAllowlist`）：僅可存取綁定 Scope 與 `AllowedScopes` 中明確列出的同租戶子孫；每次授權都會即時重驗祖先鏈，若子節點已被重新掛載（re-parent）離開原綁定 Scope 便會立即 fail-closed 拒絕。

API Key 的 `Permissions` 與 `ScopePolicy` 皆屬憑證層縮限天花板：透過 `Service.NewAuthorizer`（以及 `creator_bound` 模式的即時 `CreatorAuthority`）與四層 Grant 取交集，而不會在 `permission_grants` 新增獨立的 `ProviderKind`。完整設計邊界請見[權限定義與角色 §5](../permissions/definitions-and-grants.md)。

---

## 步驟 3.5：自訂前綴、可調長度與 `platform/settings` 多租戶連動

:::tip[New in v0.7.0]
自 **v0.7.0** 起，`modules/apikey` 採用業界標準 **`<prefix><random>`** 純 Base62（`[0-9A-Za-z]`）格式，資料庫 `APIKey.Prefix` 改存 `<prefix><random[:8]>` 作為非機密展示前綴（既有舊格式金鑰仍可正常驗證並透過 `Rotate` 零停機升級）。同時透過附加跨三庫遷移 **`4910004_apikey_revoke_reason.sql`** 與 `apikey/database` UOW 交易感知，新增 `RevokeWithReason`（保存 `APIKey.RevokeReason`）、`ListByCreator`（自助查本人或管理員按建立者查詢）、`Config.AllowEmptyName` 與 `Config.Permissions`（自訂讀寫權限碼）。
:::

- **前綴規則（`ValidatePrefix`）**：預設 `"pgak_"`，可自訂 1–32 ASCII 字元（首字為英數、其餘允許 `[A-Za-z0-9_-]`，例如 `"acme_live_"`、`"sk-acme-"`）。
- **長度規則（`ValidateSecretLength`）**：設定隨機 Base62 本體字元數，預設 `32`、上限 `128`，下限固定為 **`30`**（扣除 8 碼展示前綴後仍保有 ≥ 128-bit 未暴露熵值）。
- **多租戶 `platform/settings` 連動**：透過 `apikey.SettingDefinitions()` 註冊 `apikeys.prefix` 與 `apikeys.secret_length`，並將 `*settings.Service` 注入 `apikey.Config.Settings`：
  - 優先序：`Locked Config > Organization > Enterprise > Tenant > Global > Config > Default`（兩項設定皆啟用 `DisallowUserLayer: true`，防止一般使用者藉 `settings.write.user` 覆寫或降級租戶政策）。
  - 設定來源故障或鍵未註冊時一律 **fail-closed**，絕不靜默回退預設值。
  - 租戶變更前綴或長度後，呼叫 `Rotate` 即會以最新政策核發新密鑰，舊密鑰在 `gracePeriod` 內依然有效。

```go title="透過 platform/settings 讓各租戶自訂 API Key 前綴與長度 ✅"
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireTenantConfigurableAPIKeys(
	ctx context.Context,
	db *sql.DB,
	dialect dbport.Dialect,
	cfgReader config.Reader,
	tenantAdminAuthz policy.Authorizer,
) (*apikey.Service, *settings.Service, error) {
	// 1. 註冊 apikeys.prefix 與 apikeys.secret_length 設定定義，並掛上 Config 轉換器
	defs, err := apikey.SettingDefinitions()
	if err != nil {
		return nil, nil, err
	}
	setStore, err := settingsdb.NewStore(db, dialect, nil)
	if err != nil {
		return nil, nil, err
	}
	prov, err := settings.WithConfiguration(setStore, cfgReader, apikey.SettingConverters())
	if err != nil {
		return nil, nil, err
	}
	memCache, err := cache.NewMemory("app", "v1", 256)
	if err != nil {
		return nil, nil, err
	}
	setSvc, err := settings.NewWithOptions(prov, memCache, nil, time.Minute, settings.WithDefinitions(defs...))
	if err != nil {
		return nil, nil, err
	}

	// 2. 將 setSvc 注入 apikey.Service（若無須多租戶，也可改填 Config.DefaultPrefix / DefaultSecretLength）
	akStore, err := apikeydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, err
	}
	akSvc, err := apikey.NewService(apikey.Config{
		Store:       akStore,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Settings:    setSvc,
	})
	if err != nil {
		return nil, nil, err
	}

	// 3. 租戶管理員於執行期調整該租戶的前綴與長度（不影響其他租戶，且舊金鑰仍有效）
	if _, err := setSvc.Update(ctx, tenantAdminAuthz, apikey.SettingKeyPrefix, json.RawMessage(`"acme_live_"`)); err != nil {
		return nil, nil, err
	}
	if _, err := setSvc.Update(ctx, tenantAdminAuthz, apikey.SettingKeySecretLength, json.RawMessage(`48`)); err != nil {
		return nil, nil, err
	}
	return akSvc, setSvc, nil
}
```

---

## 步驟 4：輪換、撤銷與到期提醒排程

```go title="零停機輪換、即時撤銷與到期提醒排程 ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// 1. 零停機輪換：立即產生新密鑰，同時保留舊密鑰 2 小時寬限期讓外部系統平滑切換。
func rotateAPIKey(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, keyID string) (apikey.IssuedKey, error) {
	return svc.Rotate(ctx, authz, keyID, 2*time.Hour)
}

// 2. 疑似外洩或不再使用時立即撤銷（同步觸發 OnRevoked 鉤子）。
func revokeAPIKey(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, keyID string) error {
	return svc.Revoke(ctx, authz, keyID)
}

// 3. 背景排程定期掃描 7 天內即將到期的金鑰（每把金鑰透過 expiry_notified_at 防重複通知）。
func notifyExpiringKeysJob(ctx context.Context, svc *apikey.Service, target scope.ScopeRef) error {
	_, err := svc.NotifyExpiring(ctx, target, 7*24*time.Hour)
	return err
}
```

### v0.8.2 分頁查詢與過濾（`ListPage` / `ListByCreatorPage`）

:::tip[New in v0.8.2]
`v0.8.2` 保留既有 `List`／`ListByCreator` 相容性，並新增分頁 API **`svc.ListPage(ctx, authz, req)`** 與 **`svc.ListByCreatorPage(ctx, authz, creator, req)`**（搭配跨三庫複合索引遷移 **`4930001_apikey_list_indexes.sql`**；見 ADR21）：
:::

- **Keyset Cursor 與有界 Offset**：`apikey.ListRequest` 支援 `Limit`（預設 `50`、上限 `100`）、互斥的 `Cursor`（不透明 `(created_at DESC, id DESC)` 游標，強制綁定目標 `ScopeRef`、選用 `Creator` 與過濾條件以防跨租戶或跨條件重播）與有界 `Offset`（上限 `10000`），以及 `Status`／`Mode` 篩選；回傳的 `KeyPage.Items` 一律經雜湊脫敏，永不外洩雜湊欄位。

---

## 常見誤區

- **❌ 誤區：只把 `apiKeySvc` 接進 `identity.Pipeline`，卻忘了用 `apiKeySvc.NewAuthorizer(...)` 包住授權器**
  如果你沒有透過 `svc.NewAuthorizer(apikey.AuthorizerConfig{Base: ..., Restrictions: ...})` 組合授權器，API Key 雖然能通過認證取得 `PrincipalService`，但底層 `baseAuthz` 不會檢查金鑰的 `Permissions` 上限與模式規則。請務必同步接上 `svc.NewAuthorizer(...)`！
- **❌ 誤區：以為建立時的 permission ceiling 會自動在建立者被拔權後讓 `independent_service` 金鑰失效**
  `AuthorityModeIndependentService` 只在建立／輪替當下檢查上限，適合不依附特定人員的系統間憑證；若需要金鑰隨建立者停權、退出 Scope 或拔除 Allow grant 立即失效，請顯式選用 **`AuthorityModeCreatorBound`** 並注入 `CreatorAuthority`。
- **❌ 誤區：在同一個 HTTP 請求同時送 `Authorization: Bearer ...` 又送 `X-API-Key: ...`**
  `transport.OneCredential` 遵循 fail-closed 原則：同時帶兩組憑證會直接回 `ErrAmbiguousCredential`（401），絕不猜測呼叫端想用哪一組。
- **❌ 誤區：試圖把明文 Secret 存進日誌或後續列表 API**
  `APIKey.SecretHash` 與 `PrevSecretHash` 皆標記 `json:"-"`，列表介面只顯示前綴提示（如 `pgak_7xK9mPqR` 或 `acme_live_7xK9mPqR`）供維運辨識。

## 將動作歸屬給建立者

:::tip[New in v0.9.0]
預設使用服務主體。啟用 `Config.CreatorAsPrincipal` 後，`creator_bound` 的主體為建立者，稽核會另記 `delegated_key_id`。使用 `NewAuthorizer` 與 `policy.Require` 同時檢查即時權限、金鑰上限和原始 Scope。委派金鑰不能簽發或輪換其他金鑰。

使用 SQL 稽核時，先套用 `audit.MigrationsFor` 與 `audit.ChainMigrationsFor` 至 `4900002_audit_v060.sql`，以建立 `extra_properties` 欄位。
:::

## 下一步

- 想為 CLI 工具或本機桌面端打造免密碼的 Ed25519 公鑰帶外註冊與挑戰—回應認證？接著閱讀 **[公鑰帶外註冊與挑戰—回應認證（`modules/pubkeyauth`）](pubkey-auth.md)**。
