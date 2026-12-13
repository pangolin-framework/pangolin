---
title: 內建認證模組總覽
sidebar_label: 內建認證模組
description: 從呼叫端主體類型出發，快速選出適合你的 panGOlin 內建認證模組（帳號與登入、OIDC、API Key、裝置金鑰），並看懂四個模組如何共用同一條 security/identity.Pipeline。
---

> **你在架構中的位置**：`HTTP / CLI / S2S 入口 →` **`[ modules/identity | modules/identity/oidc | modules/apikey | modules/pubkeyauth ]`** `→ security/identity.Pipeline → Resolve Tenant / Scope`
>
> **前置建議**：先閱讀[可擴充登入與身分驗證](../authentication.md)與[持久化金鑰庫（KeyRing）](../keyring.md)。

:::tip[New in v0.3.0]
**v0.3.0** 補齊了涵蓋「人、裝置、系統」三類主體的四個開箱即用認證模組。所有模組皆為**可選組裝**，且全面通過 **PostgreSQL 18.7、MySQL 8.4 與 SQLite** 真實三資料庫整合驗證。
:::

## 1. 先按「呼叫主體」挑選要啟用的模組

剛導入 panGOlin 時，**不需要**把四個模組一次全裝起來。請先看你的系統會有哪些呼叫端，按需選擇對應章節閱讀與組裝：

| 呼叫主體是誰？ | 對應模組 | 核發主體類型 | 資料庫遷移檔 | 完整接入教學 |
|---|---|---|---|---|
| **一般人類使用者（密碼 / 瀏覽器 / App）** | `modules/identity` + `security/authn.KeyRingJWT` | `PrincipalUser` | `4400001_identity.sql` | [帳號與登入（Identity）](accounts.md) |
| **用 Google / 企業 SSO 登入的使用者** | `modules/identity/oidc`（獨立 Go 子模組） | `PrincipalUser` | `4400002_identity_oidc.sql` | [外部登入（OIDC）](oidc.md) |
| **外部系統 / CI / 背景排程（S2S）** | `modules/apikey` | `PrincipalService` | `4500001_apikey.sql` | [API Key 認證](api-keys.md) |
| **開發者 CLI / Daemon / 桌面端（公鑰挑戰—回應）** | `modules/pubkeyauth`（v0.6.0 新增，取代已作廢的 `modules/deviceauth`） | `PrincipalUser` | `4900001_pubkeyauth.sql` | [公鑰帶外註冊與挑戰—回應認證](pubkey-auth.md) |

---

## 2. 它們為什麼能無縫共用同一條 HTTP Pipeline？

初學者常擔心：「如果我的服務同時要支援瀏覽器登入、手機 App Bearer JWT、合作夥伴 API Key，還有 CLI 裝置認證，是不是每個 Handler 都要寫四套 `if/else`？」

在 panGOlin 裡完全不需要。所有認證模組都實作同一個標準介面 **`security/identity.Verifier`**，並在 Composition Root 一次掛進 **`security/identity.Pipeline`**：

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
