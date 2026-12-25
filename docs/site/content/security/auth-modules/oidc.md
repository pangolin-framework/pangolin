---
title: 外部登入（modules/identity/oidc）
sidebar_label: 外部登入（OIDC Client）
description: 完整教學如何安裝獨立子模組 modules/identity/oidc、執行 4400002 資料庫遷移、以 KeyRing 加密管理動態 Provider、實作 Auth-Code + PKCE 登入與未綁定 create/bind HTTP 流程，並自動同步 IdP 群組角色。
---

> **你在架構中的位置**：`使用者點擊 Google / 企業 SSO →` **`[ modules/identity/oidc（Auth-Code + PKCE + 動態 Provider + 群組同步）]`** `→ modules/identity 核發標準 Tokens`
>
> **前置建議**：先完成[持久化金鑰庫（KeyRing）](../keyring.md)與[帳號與登入（Identity）](accounts.md)。

:::tip[New in v0.3.0]
`modules/identity/oidc` 是 **v0.3.0** 新增的**獨立 Go 子模組**，專門將 `golang.org/x/oauth2` 與 `github.com/coreos/go-oidc/v3` 隔離在根 `go.mod` 之外，讓不需要外部 SSO 的專案維持最精簡相依。
:::

## 為什麼不能在 OIDC 回呼時「看到相同 Email 就自動合併帳號」？

許多後端教學在 OIDC 回呼時只憑 `id_token.email == local_user.email` 就直接把外部帳號合併進既有本地帳號。這在真實環境非常危險：只要任何一個外部 IdP 沒有嚴格驗證電子郵件所有權，攻擊者就能用受害者的 Email 在該 IdP 註冊並直接接管本地帳號！

`modules/identity/oidc` 採用明確且安全的 **Unbound `create`／`bind` 兩段式流程**：

```text
1. GET /auth/oidc/{provider}/start
      └─► oidcSvc.BeginAuth(ctx, tenantID, providerID)
          產生一次性 state + nonce + PKCE code_verifier (S256)，重導到 Google / 企業 IdP

2. GET /auth/oidc/{provider}/callback?state=...&code=...
      └─► oidcSvc.HandleCallback(ctx, tenantID, providerID, state, code, ip, ua)
          ├─ 驗證 state / nonce、用 PKCE verifier 換取並驗簽 ID Token
          ├─ [已綁定 (tenant, provider, sub)]
          │     ➜ 自動同步 IdP Group 對應的 panGOlin 角色
          │     ➜ 回傳 CallbackAuthenticated + 標準 AuthTokens（直接登入完成！）
          └─ [尚未綁定]
                ➜ 核發短效一次性 LinkTicket（Status == CallbackUnbound）
                ├─ 使用者選「建立全新帳號」➜ POST /auth/oidc/complete-create（CompleteUnboundCreate）
                └─ 使用者選「綁定既有帳號」➜ 先確認既有帳號登入 ➜ POST /auth/oidc/complete-bind（CompleteUnboundBind）
```

---

## 步驟 1：安裝獨立子模組並執行遷移（`4400002_identity_oidc.sql`）

因為 `modules/identity/oidc` 擁有自己的 `go.mod`，請先把它加入你的專案相依：

```bash
go get github.com/pangolin-framework/pangolin/modules/identity/oidc@v0.10.0
```

接著把 `oidc.MigrationsFor(dialect.Engine)` 加入你的資料庫遷移清單（注意必須先跑過 `4400001_identity.sql`）：

```go title="將 OIDC 遷移加入跨三資料庫遷移清單 ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	iddb "github.com/pangolin-framework/pangolin/modules/identity/database"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
)

func migrateIdentityWithOIDC(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"identity":      iddb.MigrationsFor(dialect.Engine),
		"identity_oidc": oidc.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4400001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "identity", Directory: "identity"},
		{Module: "identity_oidc", Directory: "identity_oidc"},
	})
}
```

---

## 步驟 2：組裝 `oidc.Service` 並以動態設定註冊 Provider

在組裝期把 `oidc.NewDBStore`、`modid.Service`、`KeyRing` 加密器（用來加密資料庫中的 `client_secret`）與 `policy.GrantStore`（選填，用於群組角色同步）接在一起：

```go title="組裝 OIDC Service 並為租戶動態註冊 Google / 企業 IdP ✅"
package main

import (
	"context"
	"database/sql"

	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupOIDC(
	ctx context.Context,
	db *sql.DB,
	dialect dbport.Dialect,
	idSvc *modid.Service,
	enc keyring.EnvelopeEncryptor,
	roleStore policy.GrantStore, // 傳 nil 表示不做群組角色同步
) (*oidc.Service, error) {
	// 1. 建立跨 PostgreSQL / MySQL / SQLite 的 OIDC Store
	store, err := oidc.NewDBStore(db, dialect)
	if err != nil {
		return nil, err
	}

	// 2. 建立 OIDC Service
	svc, err := oidc.NewService(oidc.Config{
		Store:     store,
		Identity:  idSvc,
		Encryptor: enc,       // 自動使用 keyring.PurposeOIDCSecret 加密 client_secret
		RoleStore: roleStore, // 每次 OIDC 登入自動依 GroupRoleMap 增減角色
	})
	if err != nil {
		return nil, err
	}

	// 3. 範例：為租戶 "acme" 動態設定一個企業 OIDC Provider（實際上可由後台設定頁呼叫）
	_, err = svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID:     "acme",
		ID:           "google",
		Name:         "Google Workspace",
		IssuerURL:    "https://accounts.google.com",
		ClientID:     "123456.apps.googleusercontent.com",
		ClientSecret: "GOCSPX-your-secret-from-env", // 寫入時自動加密，JSON 回應永遠不輸出！
		RedirectURL:  "https://app.example.com/auth/oidc/google/callback",
		Scopes:       []string{"openid", "email", "profile"},
		GroupClaim:   "groups",
		GroupRoleMap: map[string]string{
			"eng-admins": "role-admin", // IdP 群組 "eng-admins" 同步成 panGOlin 角色 "role-admin"
		},
		Enabled: true,
	})
	return svc, err
}
```

---

## 步驟 3：撰寫完整 HTTP Handler 接入登入、回呼與未綁定 `create`/`bind`

以下示範實際把 `oidc.Service` 掛到 `http.ServeMux` 的四支端點程式碼：

```go title="掛載 OIDC 啟動、回呼、建立新帳號與綁定既有帳號四支 HTTP 端點 ✅"
package main

import (
	"encoding/json"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func mountOIDCRoutes(mux *http.ServeMux, oidcSvc *oidc.Service) {
	// 1. 啟動外部登入：導向 IdP 授權頁
	mux.HandleFunc("GET /auth/oidc/{provider}/start", func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.URL.Query().Get("tenant_id")
		res, err := oidcSvc.BeginAuth(r.Context(), tenantID, r.PathValue("provider"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, res.AuthURL, http.StatusFound)
	})

	// 2. 接收 IdP 回呼：已綁定直接回傳 Tokens；未綁定回傳 link_ticket 供前端引導 create/bind
	mux.HandleFunc("GET /auth/oidc/{provider}/callback", func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.URL.Query().Get("tenant_id")
		state := r.URL.Query().Get("state")
		code := r.URL.Query().Get("code")
		clientIP := r.RemoteAddr
		if ci, ok := transport.ClientFromContext(r.Context()); ok && ci.IP.IsValid() {
			clientIP = ci.IP.String()
		}

		res, err := oidcSvc.HandleCallback(r.Context(), tenantID, r.PathValue("provider"), state, code, clientIP, r.UserAgent())
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(res)
	})

	// 3. 未綁定選項 A：用 LinkTicket 建立全新帳號並完成登入
	mux.HandleFunc("POST /auth/oidc/complete-create", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID   string `json:"tenant_id"`
			LinkTicket string `json:"link_ticket"`
			Username   string `json:"username"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		created, err := oidcSvc.CompleteUnboundCreate(r.Context(), req.TenantID, req.LinkTicket, req.Username, r.RemoteAddr, r.UserAgent())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(created)
	})

	// 4. 未綁定選項 B：綁定到「已通過認證的目前登入帳號」（絕不信任 body 隨便填的 account_id！）
	mux.HandleFunc("POST /auth/oidc/complete-bind", func(w http.ResponseWriter, r *http.Request) {
		b, ok := scope.Current(r.Context())
		if !ok {
			http.Error(w, "login required before binding", http.StatusUnauthorized)
			return
		}
		var req struct {
			LinkTicket string `json:"link_ticket"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		tokens, err := oidcSvc.CompleteUnboundBind(r.Context(), b.Ref.TenantID, req.LinkTicket, b.Principal.ID, r.RemoteAddr, r.UserAgent())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(tokens)
	})
}
```

---

## v0.7.0 強化：企業私網／自簽 CA、群組白名單、外接 `StateStore` 與帳號綁定體驗

:::tip[New in v0.7.0]
`v0.7.0` 透過附加跨三庫遷移 **`4910002_oidc_enterprise.sql`** 強化企業內網 IdP 與多節點部署，並修復 `RequireApproval` 情境下 `CompleteUnboundCreate` 必須先落地 `ExternalLink`（核准後重登直接命中並同步群組角色）以及 `DBStore` 全方法 UOW 交易整合：
:::

- **內網 IdP 與自簽 CA TLS**：`Config.AllowPrivateNetworks`（允許 RFC1918／ULA／CGNAT HTTPS，持續封鎖 loopback 與 `169.254.169.254`／`fe80::/10` 雲端 Metadata SSRF）、`Config.AllowLoopback`（僅限測試 HTTPS loopback）、`ProviderConfig.CAPEM`、`ProviderConfig.InsecureSkipVerify` 與 `Config.HTTPClientForProvider`。
- **企業授權閘門與註冊政策**：`ProviderConfig.AllowedGroups`（未命中即回 `ErrGroupNotAllowed`）與 `ProviderConfig.RegistrationMode`（`""` 預設／`"auto"`／`"approval"`／`"disabled"` 回 `ErrRegistrationDisabled`）。
- **可替換 `Config.StateStore`**：將短效 `AuthState` 與 `LinkTicket` 抽象為 `StateStore` 介面（預設維持有界記憶體實作），方便多副本部署改掛 Redis／DB 共享狀態。
- **綁定預覽與已綁定清單管理**：新增 `PeekLinkTicket`（唯讀非機密預覽）、`CompleteUnboundBindForAccount(ctx, BindRequest)`（拒絕代入，預設強制驗證 Email 匹配）、`ListAccountLinks` 與 `UnbindAccountLink`（驗證擁有者防跨帳號解綁）。

## v0.8.0 加固：信任世代、設定 Revision／Incarnation、實例級 `LinkID` 圍欄與 UOW 原子提交

:::tip[New in v0.8.0]
`v0.8.0` 透過跨三庫附加遷移 **`4920004_oidc_issuer_generation.sql`**、**`4920008_oidc_provider_revision.sql`** 與 **`4920009_oidc_link_id.sql`**（搭配 `security/policy` 的 `4920005`–`4920006` 角色來源所有權）全面消除 Provider 變更、核准帳號提交與解綁／重綁 ABA 競態（詳見 ADR17、ADR18、ADR20）：
:::

- **核准帳號原子提交**：`CompleteUnboundCreate` 回傳 `(CreateResult, error)`（`CreateAuthenticated`／`CreatePendingApproval`），待審核帳號回傳 `err == nil` 讓外層 `uow.Within` 原子提交 `Account`＋`ExternalLink`，且於政策驗證失敗前不預燒 `LinkTicket`。
- **信任世代、設定 Revision 與不重用 Incarnation**：`ProviderConfig` 新增 `Generation`、`Revision`（整份設定樂觀並行 token）與 128-bit `Incarnation`（寫入 `AuthState` 與 `LinkTicket`）；有既有連結時禁止刪除 Provider 或就地修改 `IssuerURL`/`ClientID`（須改用 `RotateProviderTrust`），所有 Provider 更新經由 `Store.CompareAndSwapProvider(ctx, p, expectedRevision)` 線性化。
- **實例級 `LinkID` 圍欄與共用交易 `Config.LinkTx`**：每筆 `ExternalLink` 攜帶不可變 `LinkID` 與實例專屬 `RoleOrigin()`；設定 `Config.LinkTx` 可讓回呼、建立／綁定與解綁在單一資料庫交易中共用 `Store` 與 `RoleStore`；不論是否掛載 `RoleStore`，登入回呼（`UpdateLinkSyncedRoles`／`VerifyLink`）與解綁（`DeleteLink`）皆以完整 `(tenant_id, provider_id, provider_generation, external_subject, link_id, account_id)` 執行實例圍欄，阻擋跨帳號與同帳號 ABA 競態。
- **精確 `IssuerURL` 尾端斜線保留（`v0.8.1`）**：`ProviderConfig.IssuerURL` 僅修剪前後空白並**原樣保留尾端 `/`**，且於回呼與 `LinkTicket` 驗證時逐字精確比對，完整相容依 OpenID Connect Discovery 1.0 §4.3 宣告尾端斜線 `issuer` 的 IdP（如 Auth0、Entra ID、Keycloak）。

## v0.8.2 加固：嚴格 OIDC `sub` 驗證（禁止靜默 `TrimSpace`）

:::tip[New in v0.8.2]
`v0.8.2` 新增 `oidc.ValidateSubject` 與 `oidc.MaxSubjectLength`（`255` bytes，依據 OpenID Connect Core 1.0 §2），並全面移除先前解綁與 `DBStore` 對 `external_subject` 的靜默 `strings.TrimSpace`（見 ADR21）：
:::

- **逐字精確比對、非法格式直接拒絕**：所有回呼、票券兌換、`UnbindAccountLink`／`UnbindAccountLinkForGeneration` 及 `DBStore`（`GetLink`、`CreateLink`、`VerifyLink`、`UpdateLinkSyncedRoles`、`DeleteLink`）統一呼叫 `oidc.ValidateSubject`，對空字串、超過 `255` bytes、非法 UTF-8、含前後空白或任何控制字元（`unicode.IsControl`）的 `sub` 直接回傳 `ErrInvalid`（容許中間一般空白與可列印 UTF-8），杜絕將外部識別值靜默改寫成其他連結的碰撞風險。

---

## 常見誤區

- **❌ 誤區：在 `POST /auth/oidc/complete-bind` 直接從 Request Body 讀取 `account_id`**
  如果允許未驗證請求自己填 `account_id`，任何人都能把自己的 Google 帳號綁定到管理員身上！請永遠像上面範例那樣，要求使用者先登入既有帳號，並只從已驗證的 `scope.Current(r.Context()).Principal.ID` 取帳號 ID。
- **❌ 誤區：多節點部署仍使用預設單機記憶體 `StateStore`**
  `BeginAuth` 的短效 `state` 與 `LinkTicket` 預設存於單機記憶體；自 `v0.7.0` 起已支援可替換的 **`Config.StateStore`** 介面，無 sticky-session 的多副本部署請改掛 Redis／DB 共享實作（若沿用預設記憶體實作，則須在反向代理對 `/auth/oidc/` 啟用短暫 session affinity）。
- **❌ 誤區：更新 Provider 的其他欄位時把 `ClientSecret` 傳空字串擔心被清掉**
  不用擔心：`UpsertProvider` 在 `ClientSecret == ""` 且該 Provider 已存在時，會自動沿用資料庫裡原本加密好的 `ClientSecretEnc`，不會清空既有密鑰。更新既有 Provider 時，請把讀到的 `Revision` 與 `Incarnation` 原樣帶回；期間有其他管理者修改過（或 Provider 已刪除重建）會回傳 `ErrConflict`，請重新讀取後再決定是否套用。

## 下一步

- 需要讓外部系統、Webhook 或 CI/CD 透過金鑰呼叫 API？接著閱讀 **[API Key 認證](api-keys.md)**。
