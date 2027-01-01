---
title: 組み込み認証モジュール概要
sidebar_label: 組み込み認証モジュール
description: 呼び出し主体の種類に応じて panGOlin の 7 つの現役認証・プロビジョニングモジュール（アカウント・WebAuthn / Passkeys・OIDC Client・API Key・公開鍵認証・OIDC サーバー・SCIM 2.0）を選び、security/identity.Pipeline と modules/identity との連携を理解します。
---

> **アーキテクチャ上の位置づけ**：`HTTP / CLI / S2S / RP / IdP 入口 →` **`[ modules/identity (+ webauthn) | modules/identity/oidc | modules/apikey | modules/pubkeyauth | modules/oidcserver | modules/scim ]`** `→ security/identity.Pipeline → Resolve Tenant / Scope`
>
> **前提のおすすめ**：先に[拡張可能なログインと本人確認](../authentication.md)と[永続キーリング（KeyRing）](../keyring.md)をお読みください。

:::tip[New in v0.3.0 – v0.12.0]
panGOlin は「人・パスワードレス Passkeys・外部 SSO・システム・デバイス・アプリ間 OP・企業ディレクトリ同期」に対応する 7 つの選択式・現役認証／プロビジョニングモジュールを提供します（`v0.3.0` から順次追加し、`v0.6.0` で非推奨化された `modules/deviceauth` を `modules/pubkeyauth` に置き換え、`v0.9.0` で独立サブモジュール `modules/oidcserver`、`v0.12.0` で純標準ライブラリ `modules/identity/webauthn` と `modules/scim` を追加しました）。
:::

## 1. 呼び出し主体から導入するモジュールを選ぶ

7 つの現役モジュールをすべて一度に導入する必要はありません。API の呼び出し元に合わせて必要なモジュールだけを選んでください：

| 呼び出し主体は誰か？ | 対応モジュール | 発行される主体／トークン種別 | マイグレーション | 導入ガイド |
|---|---|---|---|---|
| **一般ユーザー（パスワード／ブラウザ／アプリ）** | `modules/identity` + `security/authn.KeyRingJWT` | `PrincipalUser` | `4400001_identity.sql`–`4970006` | [アカウントとログイン](accounts.md) |
| **フィッシング耐性 Passkeys / AAL3 MFA** | `modules/identity/webauthn`（`v0.12.0`） | `PrincipalUser`（`SessionAuthenticationStore` 併用） | `4970004_identity_webauthn.sql` + `4970006` | [WebAuthn / Passkeys](webauthn.md) |
| **Google／企業 SSO でログインするユーザー** | `modules/identity/oidc`（独立 Go サブモジュール） | `PrincipalUser`（`modules/identity` 経由で発行） | `4400002_identity_oidc.sql` | [外部ログイン（OIDC Client）](oidc.md) |
| **外部システム／CI／定期バッチ（S2S）** | `modules/apikey` | `PrincipalService` | `4500001_apikey.sql` | [API Key 認証](api-keys.md) |
| **開発者 CLI／Daemon／デスクトップ（公開鍵チャレンジ・レスポンス）** | `modules/pubkeyauth`（v0.6.0 新設、非推奨化された `modules/deviceauth` の後継） | `PrincipalUser`（`Config.Accounts` で稼働状態を再検証） | `4900001_pubkeyauth.sql` | [公開鍵アウトオブバンド認証](pubkey-auth.md) |
| **他アプリからのシングルサインオン（panGOlin が OP を担当）** | `modules/oidcserver`（独立 Go サブモジュール・`v0.9.0`） | ID Token・Access Token（`modules/identity` で認証） | `4940001_oidc_records.sql` | [OIDC サーバー](oidcserver.md) |
| **企業 IdP からのアカウント同期と即時失効** | `modules/scim`（`v0.12.0`） | SCIM 2.0 プロビジョニング（`/scim/v2/*`） | `4970005_scim.sql` | [SCIM 2.0 プロビジョニング](scim.md) |

> **関連モジュールについて**：既存アカウントのオフライン一括取込は **[アカウントとログイン（`modules/accountimport`）](accounts.md)** を、外部制御プレーン向け OAuth2 S256 PKCE／マシントークン管理は **[動的・外部認可（`modules/externalcred`）](../dynamic-and-external-authorization.md)** を参照してください。
>
> **非推奨モジュールについて**：`modules/deviceauth` は **v0.6.0** で非推奨となり、後方互換性のためにのみ保持されています（[デバイス鍵ログイン（非推奨）](device-login.md)を参照）。新規プロジェクトでは `modules/pubkeyauth` を使用してください。

---

## 2. 資格情報 Verifier が 1 本の HTTP Pipeline を共有する仕組み

API の資格情報 Verifier は共通インターフェース **`security/identity.Verifier`** を実装しており、Composition Root で 1 本の **`security/identity.Pipeline`** へまとめて登録できます（`modules/identity/oidc` と `modules/oidcserver` はいずれも `modules/identity` 上に構築され、前者は `modules/identity` のトークンを発行し、後者は外部 RP 向けに ID／Access Token を発行する OP として動作します）：

```text
着信 HTTP リクエスト
  │
  ▼  transport.OneCredential(...)（1 リクエスト最大 1 種類の資格情報のみ許可）
  ├─ Authorization: Bearer <jwt>         ──► idSvc.AccessTokenVerifier()  (BearerKind)
  ├─ Cookie: pangolin_sid=<session>      ──► idSvc.SessionVerifier()      (SessionKind)
  ├─ X-API-Key: pgak_...                 ──► apiKeySvc                    (APIKeyKind)
  └─ 公開鍵チャレンジ: <kid>.<ch>.<sig>  ──► pubKeySvc                    (PublicKeyKind)
  │
  ▼  security/identity.Pipeline.AuthenticateCredential(...)
  └─ 不変の Principal を context.Context へ装着
     ➜ 下流の Tenant Resolver・Scope Registry・Permission・UOW は認証方式を意識不要！
```

### 複数モジュールを 1 本の `Pipeline` へ統合するコード例

```go title="Composition Root で複数の認証モジュールを 1 本の Pipeline へ統合 ✅"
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
	// 1. 4 つの Verifier を 1 本の Pipeline へ登録（それぞれ固有の Kind を担当）
	pipe, err := secid.NewPipeline(
		idSvc.AccessTokenVerifier(), // Kind: BearerKind
		idSvc.SessionVerifier(),     // Kind: SessionKind
		apiKeySvc,                   // Kind: APIKeyKind（*apikey.Service が Verifier を直接実装）
		pubKeySvc,                   // Kind: PublicKeyKind（*pubkeyauth.Service が Verifier を直接実装）
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. apiKeySvc.NewAuthorizer で基本認可器を明示的に合成：
	//    - API Key（PrincipalService）は永続化された AuthorityMode と権限上限に従って評価；
	//    - 一般ユーザー（PrincipalUser）は通常どおり baseAuthz へ委譲。
	unifiedAuthz, err := apiKeySvc.NewAuthorizer(apikey.AuthorizerConfig{Base: baseAuthz})
	if err != nil {
		return nil, nil, nil, err
	}

	// 3. 資格情報抽出器を合成：OneCredential により複数資格情報の混在は即座に拒否（fail-closed）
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

	_ = mgr
	_ = time.Second
	return pipe, unifiedAuthz, credentials, nil
}
```

---

## 3. モジュール別の詳細実装ガイド

必要なモジュールを選んでください。各ページに**マイグレーション・Store 構築・Service 設定・HTTP 接続・呼び出しコード**一式を掲載しています：

1. **[アカウントとログイン（`modules/identity`）](accounts.md)** — 登録承認キュー、Argon2id パスワード、短命 JWT + ステートフル Session、Refresh 再送検知、TOTP 2FA、監査付き代理操作、組み込み HTTP エンドポイント。
2. **[OIDC 外部ログイン（`modules/identity/oidc`）](oidc.md)** — 独立サブモジュール導入、Auth-Code + PKCE、動的暗号化 Provider、未紐付け `create`/`bind` HTTP 実装、グループロール同期。
3. **[API Key 認証（`modules/apikey`）](api-keys.md)** — 作成者権限上限、ゼロダウンタイム輪換、`OnRevoked` フック、期限通知ジョブ、`Pipeline`／`Authorizer` 接続。
4. **[公開鍵アウトオブバンド登録とチャレンジ・レスポンス認証（`modules/pubkeyauth`・v0.6.0 新設）](pubkey-auth.md)** — ローカル Ed25519 鍵ペア、アウトオブバンド登録、RFC 10027 Section 6.1.16 確認コード、手動公開鍵インポート、3 ヘッダー NUL 区切り Audience 結合チャレンジ検証、二重証明鍵輪換（非推奨となった [`modules/deviceauth`](device-login.md) の後継）。
5. **[OIDC サーバー（`modules/oidcserver`・`v0.9.0`）](oidcserver.md)** — 既存の `modules/identity` アカウントを OpenID Provider（OP）として公開し、認可コード + PKCE、クライアント登録、ID／Access Token 発行、MFA 連携、管理 API を提供します（独立サブモジュール、`go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.11.1`）。
6. **[WebAuthn / Passkeys（`modules/identity/webauthn`・`v0.12.0`）](webauthn.md)** — 100% 純標準ライブラリ CBOR／COSE、同期 Passkey 互換クローン検知、最終要素保護、`SessionAuthenticationStore` 原子証跡、AAL3 `ACRProvider`。
7. **[SCIM 2.0 プロビジョニング（`modules/scim`・`v0.12.0`）](scim.md)** — 純標準ライブラリ RFC 7643／7644、Entra ID／Okta PATCH 互換、`If-Match` 楽観ロック、Origin 別ロール同期、単一 UOW 即時一括失効。
