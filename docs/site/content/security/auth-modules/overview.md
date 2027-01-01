---
title: 內建認證模組總覽
sidebar_label: 內建認證模組
description: 從呼叫端主體類型出發，快速選出適合你的 panGOlin 七個現役內建認證與目錄佈建模組（帳號與登入、WebAuthn / Passkeys、OIDC Client、API Key、公鑰挑戰—回應、OIDC Server、SCIM 2.0），並看懂它們如何與 security/identity.Pipeline 及 modules/identity 協作。
---

> **你在架構中的位置**：`HTTP / CLI / S2S / RP / IdP 入口 →` **`[ modules/identity (+ webauthn) | modules/identity/oidc | modules/apikey | modules/pubkeyauth | modules/oidcserver | modules/scim ]`** `→ security/identity.Pipeline → Resolve Tenant / Scope`
>
> **前置建議**：先閱讀[可擴充登入與身分驗證](../authentication.md)與[持久化金鑰庫（KeyRing）](../keyring.md)。

:::tip[New in v0.3.0 – v0.12.0]
panGOlin 提供七個可選組裝的現役認證與目錄佈建模組，涵蓋「人、無密碼 Passkeys、外部 SSO、系統、裝置、跨應用 OP、企業目錄同步」情境（`v0.3.0` 起陸續加入，`v0.6.0` 以 `modules/pubkeyauth` 取代已作廢的 `modules/deviceauth`，`v0.9.0` 新增獨立子模組 `modules/oidcserver`，`v0.12.0` 新增純標準庫 `modules/identity/webauthn` 與 `modules/scim`）。
:::

## 1. 先按「呼叫主體」挑選要啟用的模組

剛導入 panGOlin 時，**不需要**把七個現役模組一次全裝起來。請先看你的系統會有哪些呼叫端，按需選擇對應章節閱讀與組裝：

| 呼叫主體是誰？ | 對應模組 | 核發主體／憑證類型 | 資料庫遷移檔 | 完整接入教學 |
|---|---|---|---|---|
| **一般人類使用者（密碼 / 瀏覽器 / App）** | `modules/identity` + `security/authn.KeyRingJWT` | `PrincipalUser` | `4400001_identity.sql`–`4970006` | [帳號與登入（Identity）](accounts.md) |
| **防釣魚無密碼 Passkeys / AAL3 MFA** | `modules/identity/webauthn`（`v0.12.0`） | `PrincipalUser`（搭配 `SessionAuthenticationStore`） | `4970004_identity_webauthn.sql` + `4970006` | [WebAuthn / Passkeys](webauthn.md) |
| **用 Google / 企業 SSO 登入的使用者** | `modules/identity/oidc`（獨立 Go 子模組） | `PrincipalUser`（透過 `modules/identity` 核發） | `4400002_identity_oidc.sql` | [外部登入（OIDC Client）](oidc.md) |
| **外部系統 / CI / 背景排程（S2S）** | `modules/apikey` | `PrincipalService` | `4500001_apikey.sql` | [API Key 認證](api-keys.md) |
| **開發者 CLI / Daemon / 桌面端（公鑰挑戰—回應）** | `modules/pubkeyauth`（v0.6.0 新增，取代已作廢的 `modules/deviceauth`） | `PrincipalUser`（經 `Config.Accounts` 驗證帳號活性） | `4900001_pubkeyauth.sql` | [公鑰帶外註冊與挑戰—回應認證](pubkey-auth.md) |
| **跨應用單一登入（由 panGOlin 擔任 OP）** | `modules/oidcserver`（獨立 Go 子模組，`v0.9.0`） | ID Token 與 Access Token（由 `modules/identity` 驗證帳號） | `4940001_oidc_records.sql` | [OIDC Server（登入與授權）](oidcserver.md) |
| **企業 IdP 入站帳號佈建與離職即時斷流** | `modules/scim`（`v0.12.0`） | SCIM 2.0 佈建端點（`/scim/v2/*`） | `4970005_scim.sql` | [SCIM 2.0 目錄同步](scim.md) |

> **相關輔助模組提醒**：離線批次匯入既有帳號請見 **[帳號與登入（`modules/accountimport`）](accounts.md)**；對接外部控制面的出站 OAuth2 S256 PKCE／機器憑證請見 **[動態與外部權限授權（`modules/externalcred`）](../dynamic-and-external-authorization.md)**。
>
> **已作廢模組提醒**：`modules/deviceauth` 已於 **v0.6.0** 宣告作廢，僅保留舊版相容（詳見[裝置金鑰登入（已作廢）](device-login.md)），新專案請改用 `modules/pubkeyauth`。

---

## 2. 它們為什麼能無縫共用同一條 HTTP Pipeline？

初學者常擔心：「如果我的服務同時要支援瀏覽器登入、手機 App Bearer JWT、合作夥伴 API Key，還有 CLI 裝置認證，是不是每個 Handler 都要寫四套 `if/else`？」

在 panGOlin 裡完全不需要。所有 API 端點驗證器都實作同一個標準介面 **`security/identity.Verifier`**，並在 Composition Root 一次掛進 **`security/identity.Pipeline`**（`modules/identity/oidc` 與 `modules/oidcserver` 則皆建立在 `modules/identity` 之上，前者換回 `modules/identity` 憑證，後者對外部 RP 簽發 ID／Access Token）：

```text
HTTP 請求進來
  │
  ▼  transport.OneCredential(...)（嚴格「最多一組憑證」，不可混帶多個來源）
  ├─ Authorization: Bearer <jwt>         ──► idSvc.AccessTokenVerifier()  (BearerKind)
  ├─ Cookie: pangolin_sid=<session>      ──► idSvc.SessionVerifier()      (SessionKind)
  ├─ X-API-Key: pgak_...                 ──► apiKeySvc                    (APIKeyKind)
  └─ 公鑰挑戰憑證: <kid>.<ch>.<sig>      ──► pubKeySvc                    (PublicKeyKind)
  │
  ▼  security/identity.Pipeline.AuthenticateCredential(...)
  └─ 安裝不可變的 Principal 到 context.Context
     ➜ 下游 Tenant Resolver、Scope Registry、Permission 與 UOW 完全不須區分登入來源！
```

### 一次看懂：把多個模組接上同一條 `Pipeline` 與 `transport.Endpoints`

```go title="在 Composition Root 組合多個認證模組進同一條 Pipeline ✅"
package main

import (
	"net/http"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildUnifiedAuthPipeline(
	idSvc *modid.Service,
	apiKeySvc *apikey.Service,
	pubKeySvc *pubkeyauth.Service,
	baseAuthz policy.Authorizer,
	mgr uow.UnitOfWorkManager,
) (*secid.Pipeline, policy.Authorizer, transport.CredentialExtractor, error) {
	// 1. 把四個 Verifier 全部註冊到同一條 Pipeline（每個 Verifier 對應唯一 Kind）。
	pipe, err := secid.NewPipeline(
		idSvc.AccessTokenVerifier(), // Kind: BearerKind
		idSvc.SessionVerifier(),     // Kind: SessionKind
		apiKeySvc,                   // Kind: APIKeyKind（*apikey.Service 直接實作 Verifier）
		pubKeySvc,                   // Kind: PublicKeyKind（*pubkeyauth.Service 直接實作 Verifier）
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. 用 apiKeySvc.NewAuthorizer 顯式組合基礎授權器與可選縮限檢查器：
	//    - 若請求來自 API Key（PrincipalService），依其 AuthorityMode 與權限上限評估；
	//    - 其餘人類使用者（PrincipalUser）照常交給 baseAuthz 評估。
	unifiedAuthz, err := apiKeySvc.NewAuthorizer(apikey.AuthorizerConfig{Base: baseAuthz})
	if err != nil {
		return nil, nil, nil, err
	}

	// 3. 組合憑證擷取器：OneCredential 確保單一請求「最多只帶一種憑證」，混帶會直接拒絕（fail-closed）。
	extractAPIKey := func(r *http.Request) (secid.Credential, bool, error) {
		v := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if v == "" {
			return secid.Credential{}, false, nil
		}
		return secid.Credential{Kind: secid.APIKeyKind, Value: v}, true, nil
	}
	credentials := transport.OneCredential(
		transport.BearerCredentials(),
		transport.CookieCredentials("pangolin_sid"),
		extractAPIKey,
	)

	// 接著把 pipe.AuthenticateCredential 與 credentials 傳進 transport.EndpointConfig 即可！
	_ = mgr
	_ = time.Second
	return pipe, unifiedAuthz, credentials, nil
}
```

---

## 3. 各模組專屬教學導覽

請直接點選你要實作的模組，每頁皆包含從**資料庫遷移、Store 組裝、Service 設定、HTTP 掛載到實際呼叫範例**的完整程式碼：

1. **[帳號與登入（`modules/identity`）](accounts.md)** — 註冊審核佇列、Argon2id 密碼、短效 JWT + 有狀態 Session、Refresh 防重放、TOTP 2FA、管理員代入與開箱即用 HTTP 端點。
2. **[外部登入（`modules/identity/oidc`）](oidc.md)** — 獨立 Go 子模組安裝、Auth-Code + PKCE、動態加密 Provider、未綁定 `create`/`bind` HTTP 實作與群組角色同步。
3. **[API Key 認證（`modules/apikey`）](api-keys.md)** — 建立者權限天花板、零停機輪換寬限期、`OnRevoked` 鉤子、到期提醒排程與完整 `Pipeline`／`Authorizer` 串接。
4. **[公鑰帶外註冊與挑戰—回應認證（`modules/pubkeyauth`，v0.6.0 新增）](pubkey-auth.md)** — 本機 Ed25519 金鑰對、帶外註冊、RFC 10027 Section 6.1.16 反向確認碼、手動匯入公鑰、三標頭 NUL 分隔 Audience 綁定單次挑戰驗證與雙重證明金鑰輪換（取代已作廢的 [`modules/deviceauth`](device-login.md)）。
5. **[OIDC Server（`modules/oidcserver`，`v0.9.0`）](oidcserver.md)** — 以既有 `modules/identity` 帳號擔任 OpenID Provider（OP），提供授權碼 + PKCE、Client 註冊、ID／Access Token 簽發、MFA 串接與管理 API（獨立 Go 子模組，可透過 `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.11.1` 安裝）。
6. **[WebAuthn / Passkeys（`modules/identity/webauthn`，`v0.12.0`）](webauthn.md)** — 100% 純標準庫 CBOR／COSE、同步型 Passkey 複製偵測、防誤鎖、`SessionAuthenticationStore` 原子證據與 AAL3 `ACRProvider`。
7. **[SCIM 2.0 目錄同步（`modules/scim`，`v0.12.0`）](scim.md)** — 純標準庫 RFC 7643／7644 入站佈建、Entra ID／Okta PATCH 相容、`If-Match` 樂觀鎖、來源隔離角色同步與單一 UOW 離職即時斷流。
