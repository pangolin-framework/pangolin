---
title: 帳號與登入（modules/identity）
sidebar_label: 帳號與登入
description: 一步步組裝 panGOlin 的 modules/identity 模組：資料庫遷移、Argon2id 密碼雜湊、短效 KeyRing JWT + 有狀態 Session、Refresh 家族防重放、RFC 6238 TOTP 2FA、受稽核的管理員代入，以及掛載開箱即用的 HTTP 端點。
---

> **你在架構中的位置**：`HTTP /auth/*, /me/*, /admin/accounts/* →` **`[ modules/identity（帳號、Session、Refresh、TOTP、Impersonation）]`** `→ security/identity.Pipeline → 業務 Endpoints`
>
> **前置建議**：先完成[持久化金鑰庫（KeyRing）](../keyring.md)（提供 JWT 簽章金鑰與 TOTP 加密器）與[權限與資源政策](../authorization.mdx)。

:::tip[New in v0.3.0]
`modules/identity`、`modules/identity/database` 與 `modules/identity/http` 是 **v0.3.0** 新增的標準人類帳號認證模組，支援 **PostgreSQL、MySQL 8.4 與 SQLite**。
:::

## 為什麼需要「短效 JWT + 有狀態 Session + Refresh 防重放」？

純無狀態 JWT 在實務上有兩個致命痛點：**帳號被管理員停權時無法立刻失效**，以及**Refresh Token 外洩後攻擊者可默默無限換新 Token**。`modules/identity` 用以下架構一次解決這兩個問題：

```text
使用者登入（Email/Username + Argon2id 密碼 [+ TOTP]）
   │
   ├─► 簽發短效 Access JWT（KeyRingJWT，內含 account_revision + session_id）
   │      └─► 每次驗證透過 AccountChecker 核對帳號狀態／Revision／Session
   │          ➜ 停權、踢除 Session 或改密碼後，舊 JWT 「下一毫秒即刻失效」！
   │
   ├─► 建立有狀態 Session（DB 只存 SHA-256 雜湊）
   │      └─► 支援列出所有登入裝置、單獨踢除、或修改密碼時保留目前裝置並踢除其餘裝置
   │
   └─► 簽發 Opaque Refresh Token（歸屬同一 FamilyID）
          └─► 每次 Refresh 原子將舊 Token 標為 used 並發新 Token；
              若有人重放已用過的舊 Token ➜ 立刻撤銷「整個 Family 與對應 Session」並寫入 SecurityEvent！
```

---

## 步驟 1：套用跨三資料庫遷移（`4400001…4930002`）與宣告權限

在你的部署遷移清單加入 `iddb.MigrationsFor(dialect.Engine)`，並在 `policy.NewRegistry` 註冊 `modid.RegisterPermissions`（會宣告 `identity.accounts.read`、`identity.accounts.manage`、`identity.impersonate` 三個權限碼）：

```go title="安裝 modules/identity 資料庫遷移與權限定義 ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func bootstrapIdentitySchemaAndPerms(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) (*policy.Registry, error) {
	// 1. 套用 4400001…4930002（自動依 dialect.Engine 挑選 PostgreSQL / MySQL / SQLite DDL）
	sources := migration.JoinFS(map[string]fs.FS{
		"identity": iddb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4400001, 5000000)
	if err != nil {
		return nil, err
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
	}); err != nil {
		return nil, err
	}

	// 2. 將 modules/identity 的管理權限註冊進全域權限註冊表
	return policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(modid.RegisterPermissions),
	)
}
```

---

## 步驟 2：組裝 `Store`、`Service`、`identity.Pipeline` 與 HTTP 端點

這是最核心的接入程式碼：將 `iddb.Store`、KeyRing、TOTP 加密器、必要稽核回呼組合成 `modid.Service`，再把它的兩個 Verifier 接上 `secid.Pipeline`，最後掛出開箱即用的 `/auth/*`、`/me/*` 與 `/admin/accounts/*` 端點：

```go title="完整組裝 modules/identity 並掛載 HTTP 端點與 Pipeline ✅"
package main

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	idhttp "github.com/pangolin-framework/pangolin/modules/identity/http"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func wireIdentityModule(
	db *sql.DB,
	dialect dbport.Dialect,
	kr keyring.KeyRing,
	enc keyring.EnvelopeEncryptor,
	authz policy.Authorizer,
	resolveTrustedScope func(*http.Request) (context.Context, error),
) (*modid.Service, *secid.Pipeline, http.Handler, error) {
	// 1. 建立跨 PostgreSQL / MySQL / SQLite 的 Identity Store
	store, err := iddb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. 建立 Identity Service（密碼雜湊預設採 OWASP Argon2id 參數）
	svc, err := modid.NewService(modid.Config{
		Store:           store,
		KeyRing:         kr,
		Encryptor:       enc, // 用來以 AES-256-GCM 加密每個使用者的 TOTP Secret
		Issuer:          "https://auth.example.com",
		Audience:        "my-api",
		Uniqueness:      modid.UniquenessPerTenant, // 單一系統若需全站唯一 Email/Username 可改 UniquenessGlobal
		RequireApproval: true,                      // 開啟新帳號註冊後進入 pending 審核佇列
		AccessTTL:       15 * time.Minute,
		RefreshTTL:      30 * 24 * time.Hour,
		SessionTTL:      7 * 24 * time.Hour,
		ImpersonationAudit: func(ctx context.Context, actor, target scope.PrincipalRef, tenantID, reason string) error {
			// 在這裡寫入 platform/audit 必要稽核紀錄；回傳任何錯誤都會立刻阻止代入！
			return nil
		},
		OnSessionRevoked: func(ctx context.Context, tenantID, accountID, sessionID string) {
			// 選填：若啟用 modules/realtime，可在此即時斷開該 Session 的 SignalR 連線
		},
	})
	if err != nil {
		return nil, nil, nil, err
	}

	// 3. 將 Access JWT 與 Session Verifier 註冊到統一 identity.Pipeline
	//    後續把 pipe.AuthenticateCredential 交給 transport.EndpointConfig 即可保護所有業務 API！
	pipe, err := secid.NewPipeline(
		svc.AccessTokenVerifier(), // BearerKind（自動掛上即時停權／Revision 檢查）
		svc.SessionVerifier(),     // SessionKind（驗證有狀態瀏覽器 Session）
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. 建立開箱即用的 HTTP 端點（自動套用 AdminSecurityHeadersConfig: Cache-Control: no-store）
	//    ResolveContext 負責對受保護的 /me/*、/admin/* 路由執行認證與 Scope 綁定
	handler, err := idhttp.NewHandler(idhttp.Options{
		Service:        svc,
		Authorizer:     authz,
		TOTPIssuer:     "MyApp",
		ResolveContext: resolveTrustedScope,
	})
	if err != nil {
		return nil, nil, nil, err
	}

	// 搭配 transport.BearerCredentials() 或 transport.OneCredential(...) 供業務端點驗證使用
	_ = transport.BearerCredentials()
	return svc, pipe, handler, nil
}
```

---

## 登入憑證如何一起寫入

:::tip[New in v0.9.0]
密碼登入與外部登入都先完成 JWT 簽章，再一起儲存 session 和第一枚 refresh token。如果 refresh token 寫入失敗，這次登入不會留下 session。使用可寫 UOW 時，請等最外層交易提交成功後才回傳憑證。UOW 外由 SQL Store 自行開一筆短交易。

自訂 `identity.Store` 必須實作 `CreateSessionWithRefreshToken`，確保兩筆資料一起提交或回滾。若以裝飾器攔截登入寫入，請改為攔截這個方法。既有資料庫不需變更 schema。
:::

## 使用者名稱需要區分大小寫時

:::tip[New in v0.9.0]
預設 `Alice` 和 `alice` 指向同一個帳號。啟用 `CaseSensitiveUsername` 後可以分別註冊。若只註冊了 `Alice`，輸入 `alice` 就會登入失敗。Email 登入仍不分大小寫。
:::

先備份資料並停止所有 API、Worker 與其他帳號讀寫程序。用步驟 1 的部署連線套用完整遷移，包含 `4930002_identity_username_policy.sql`。新庫與升級後的舊庫皆從 false 開始。若要保留預設模式，可直接沿用步驟 2 的建構子。

在應用程式的 Go module 內，把以下兩個函式分別放在部署工具與啟動程式。離線時以具有全庫權限的連線呼叫 `switchOffline(ctx, adminDB, dialect, modid.UniquenessPerTenant, true)`。原本採全域唯一的應用請傳 `modid.UniquenessGlobal`。

```go
package main

import (
    "context"
    "database/sql"
    "fmt"

    modid "github.com/pangolin-framework/pangolin/modules/identity"
    iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
    dbport "github.com/pangolin-framework/pangolin/persistence/database"
)

func switchOffline(ctx context.Context, admin *sql.DB, d dbport.Dialect,
    scope modid.UniquenessMode, exact bool) (iddb.UsernameCaseReport, error) {
    opts := iddb.UsernameCaseOptions{Uniqueness: scope, CaseSensitiveUsername: exact}
    pre, err := iddb.InspectUsernameCase(ctx, admin, d, opts)
    if err != nil {
        return pre, err
    }
    if !pre.CanApply() {
        return pre, fmt.Errorf("invalid accounts=%d, collision groups=%d",
            pre.Invalid, pre.ConflictGroups)
    }
    return iddb.MigrateUsernameCase(ctx, admin, d, opts, pre.Source)
}

func openIdentity(ctx context.Context, pool *sql.DB, d dbport.Dialect,
    cfg modid.Config) (*modid.Service, error) {
    store, err := iddb.NewStoreWithUsernameCase(ctx, pool, d, cfg.CaseSensitiveUsername)
    if err != nil {
        return nil, err
    }
    cfg.Store = store
    return modid.NewService(cfg)
}
```

成功切換後世代增加 1，`Updated` 是變更的帳號數。若已在目標模式，世代不變。先對帳，再讓所有實例使用步驟 2 的設定，加入 `CaseSensitiveUsername: true` 並用 `openIdentity` 建立服務。設定不一致會拒絕啟動。記憶體測試請搭配 `modid.NewMemoryStoreWithUsernameCase(true)`。

切回 false 前先用 `InspectUsernameCase` 預檢，解決同一唯一範圍的大小寫撞名。若 `Unknown` 為 true 或已提交卻收到錯誤，保持停機，從權威庫重查世代與全部鍵，禁止直接重試。僅讓維運人員查看 `Issues`。

---

## 步驟 3：`idhttp.NewHandler` 開箱即用端點清單

掛載 `handler` 後，立即擁有以下三組端點（所有回應都強制加上 `Cache-Control: no-store`）：

| 群組 | HTTP 路由 | 說明與所需權限 |
|---|---|---|
| **公開認證** | `POST /auth/register` | 建立帳號（依 `RequireApproval` 決定 `active` 或 `pending`） |
| **公開認證** | `POST /auth/login` | Email／Username + 密碼（+ 選填 `totp_code` 或 `recovery_code`）換取 `access_token`、`refresh_token`、`session_token` |
| **公開認證** | `POST /auth/refresh` | 原子輪替 Refresh Token；偵測重放立即撤銷整組 Family 與 Session |
| **自助管理** | `POST /auth/logout`、`GET /me`、`POST /me/password` | 登出、查個人資料、改密碼（`keep_session_id` 可選保留目前裝置、踢除其餘裝置） |
| **自助管理** | `GET /me/sessions`、`DELETE /me/sessions/{id}` | 列出所有登入裝置並單獨踢除 |
| **TOTP 2FA** | `POST /me/totp/enroll`、`POST /me/totp/confirm`、`DELETE /me/totp` | 產生 `otpauth://` QR 碼 → 6 碼確認啟用並領取 **8 組一次性復原碼** → 輸入密碼關閉 |
| **後台管理** | `GET /admin/accounts`、`GET /admin/accounts/pending` | 查詢帳號清單與待審核佇列（需 `identity.accounts.read`） |
| **後台管理** | `POST /admin/accounts/{id}/{approve,reject,suspend,activate}` | 核准、駁回、即時停權（立即失效舊 JWT／Session）與復權（需 `identity.accounts.manage`） |
| **管理代入** | `POST /admin/accounts/{id}/impersonate` | 填寫 `reason` 核發短效代入 JWT（需 `identity.impersonate`） |
| **安全事件** | `GET /admin/security-events` | 查閱登入失敗、Refresh 重放、停權與代入紀錄（需 `identity.accounts.read`） |

---

## 步驟 4：如何在業務程式中實作 TOTP 2FA 與安全判讀代入身分？

### A. TOTP 雙因素驗證完整程式碼流程

需要分階段登入時，將 Challenge 儲存注入 `NewHandlerWithMFA`。若 `POST /auth/login` 回 202，向 `POST /auth/login/mfa` 提交 `challenge` 和 `code` 或 `recoveryCode`。綁定驗證器仍須從已登入的本人帳號呼叫 `/me/totp/enroll` 和 `/me/totp/confirm`。

```go title="在 Service 層啟用 TOTP 並用 6 碼登入 ✅"
func totpWorkflow(ctx context.Context, svc *modid.Service, tenantID, accountID, totpCodeFromApp string) ([]string, error) {
	// 1. 產生暫存 Secret 與 otpauth:// URI（此時尚未啟用 TOTP，前端可將 URI 繪成 QR Code）
	enrollment, err := svc.EnrollTOTP(ctx, tenantID, accountID, "MyApp")
	if err != nil {
		return nil, err
	}
	_ = enrollment.URI // otpauth://totp/MyApp:alice@example.com?secret=...

	// 2. 使用者輸入手機 Authenticator 顯示的 6 位數驗證碼後正式啟用，並領取 8 組一次性復原碼
	recoveryCodes, err := svc.ConfirmTOTP(ctx, tenantID, accountID, totpCodeFromApp)
	if err != nil {
		return nil, err
	}
	// 請提醒使用者只會顯示這一次，務必妥善保存（DB 僅保存 SHA-256 雜湊）
	return recoveryCodes, nil
}
```

### B. 在下游 Handler 區分「目標使用者（Subject）」與「真實操作者（Actor）」

當客服或管理員透過 `POST /admin/accounts/{id}/impersonate` 取得代入 JWT 呼叫業務 API 時：

```go title="在業務 Handler 安全辨識代入請求（Subject vs Actor） ✅"
func auditAwareHandler(ctx context.Context) (subjectID string, realActorID string, isImpersonated bool) {
	subject, ok := secid.Identity(ctx)
	if !ok {
		return "", "", false
	}
	// 若這筆請求是管理員代入，Actor(ctx) 會回傳真實管理員的 PrincipalRef；
	// 一般正常登入時，Actor(ctx) 會回傳與 Identity(ctx) 相同的主體（且 IsImpersonated 為 false）。
	actor, _ := secid.Actor(ctx)
	return subject.ID, actor.ID, actor.ID != "" && actor.ID != subject.ID
}
```

> **安全紅線**：框架內建拒絕**自我代入**與**二次鏈式代入**（已經在代入中的 Token 絕不能再代入第三人），且若 `ImpersonationAudit` 回錯會直接中止發放 Token。

---

## v0.7.0 強化：帳號生命週期、選填 Email、動態 TTL／閒置逾時與 UOW 交易整合

:::tip[New in v0.7.0]
`v0.7.0` 透過附加跨三庫遷移 **`4910001_identity_optional_email.sql`** 與介面演進，新增以下能力（同時 `modules/identity/database` 全方法自動感知 `persistence/uow` 目前交易，於 SQLite `MaxOpen(1)` 下可與其他模組同 UOW 原子提交／回滾）：
:::

- **選填 Email（`Config.AllowOptionalEmail`）**：開放純 `username` 本地帳號（如內網管理帳號）；當 `Email == ""` 時資料庫 `email_norm` 存 `NULL`，多筆空 Email 帳號可同租戶共存，且 `EnrollTOTP` 自動改以 `Username` 作為帳戶標籤。
- **完整帳號生命週期**：
  - `UpdateProfile`／`AdminUpdateAccount`：樂觀鎖更新 `DisplayName` 與 `Email` 且**不遞增 `Revision`**（避免無故踢除線上 Session）。
  - `DeleteAccount`（含 `Config.OnAccountDeleted` 回呼）：拒絕代入操作，刪除帳號並由資料庫外鍵級聯清理 Session、Refresh Token 與復原碼。
  - `ResetPassword`（管理員，拒絕代入）與 `ResetPasswordSystem`（CLI／Bootstrap 無主體重設），以及 `RegisterRequest.InitialState` 與 `CreateExternalAccountWithOptions`。
- **動態 TTL、閒置逾時與節流觸達**：支援 `Config.TTLResolver` 動態計算 Access／Refresh／Session TTL、`Config.IdleTimeout` 滑動閒置期限（採排他截止邊界 `now >= LastSeenAt + IdleTimeout` 即判定逾時，與絕對 `ExpiresAt` 一致）與 `Config.SessionTouchInterval`（預設 `30s`，僅在所有內建驗證檢查通過後才觸達，唯讀 UOW 內安全跳過寫入；若呼叫端於 `VerifySession` 後仍有自訂拒絕檢查，請於 `ReadWrite` UOW 內執行並在拒絕時回滾，或先於 `ReadOnly` UOW 驗證）。
- **可自訂權限碼（`Config.Permissions`）**：允許產品依自身命名空間覆寫預設 `identity.accounts.*`／`identity.impersonate` 權限碼。

---

## 常見誤區

- **❌ 誤區：沒有設定 `Encryptor` 就想啟用 TOTP**
  `EnrollTOTP` 需要 `Config.Encryptor` 將每個使用者的 TOTP Secret 以 AES-256-GCM 綁定 `(tenantID, accountID)` 加密後落地；若未注入 `Encryptor`，啟用 TOTP 會明確 fail-closed 回錯。
- **❌ 誤區：忘記在 `idhttp.Options` 傳入 `ResolveContext` 或認證中介層**
  `/me/*` 與 `/admin/*` 端點嚴格檢查 `scope.Current(r.Context())`，若請求未經過認證與 Scope 綁定就會回 403 `SCOPE_DENIED`。請務必在 `ResolveContext` 或外層中介層先完成 `Pipeline` 認證與 Scope 綁定。
- **❌ 誤區：自己寫 SQL 更新密碼而沒有遞增 `Revision`**
  一律透過 `svc.ChangePassword` 或 `svc.SuspendAccount` 操作，確保帳號 `Revision` 原子遞增並同步撤銷既有 Session 與 Refresh Token。

## 離線匯入既有帳號

:::tip[New in v0.9.0]
以 `modules/accountimport.RegisterPermissions` 註冊 `identity.accounts.import`，使用受信任的租戶管理員在 UOW 外呼叫 `svc.Run(ctx, batch, true)` 預檢。改用 `false` 匯入指定 ID、Argon2id PHC、角色、授權、SHA-256 金鑰雜湊與 Ed25519 公鑰。每個帳號及其憑證整組提交，衝突時跳過該組。逐筆檢查報告，遇到 `commit_unknown` 先對帳。
:::

## 下一步

- 想支援 Google、Microsoft Entra ID 或企業 Okta 單一登入？繼續閱讀 **[外部登入（OIDC）](oidc.md)**。
- 需要防釣魚無密碼 Passkeys／AAL3（遷移 `4970006` 與 `SessionAuthenticationStore`）？閱讀 **[WebAuthn / Passkeys](webauthn.md)**。
- 需要企業目錄自動佈建與離職即時斷流（含 `ActivateAccountSystem` 嚴格狀態機）？閱讀 **[SCIM 2.0 目錄同步](scim.md)**。
- 需要讓外部系統或排程程式呼叫你的 API？閱讀 **[API Key 認證](api-keys.md)**。
- 帳號清單使用 Cursor／Offset 分頁（`AccountPageStore`／`ListAccountsPage`）？閱讀 **[統一分頁契約、Keyset SQL 與強型別 Query DTO](../../data/paging-and-dto.md)**。
