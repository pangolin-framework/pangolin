---
title: 拡張可能なログインと認証（Authentication）
sidebar_label: 認証アーキテクチャ
description: panGOlin が「資格情報の抽出」「ログイン検証」「信頼済み ID のインストール」をどのように分離し、JWT・セッション・カスタム認証モジュールをシームレスにサポートするか解説します。
---

> **アーキテクチャ上の位置づけ**：`HTTP エントリー → Trace/Timeout →` **`[ Authenticate（資格情報の抽出 → Verifier による検証 → Pipeline による信頼済み ID のインストール）]`** `→ Resolve Tenant → Resolve Scope → Permission`
>
> **事前準備**：リクエストパイプラインの全体像を把握するため、先に[アーキテクチャ概要](../concepts/architecture.md)をお読みください。

## なぜ panGOlin は認証を JWT に固定しないのか？

多くのフレームワークは「すべての API が Bearer JWT のみを使う」という前提で作られています。そのため、後からチームが以下のような方式に対応しようとすると、HTTP ミドルウェアと下流のサービス全体を大きく書き直す羽目になります。
- ブラウザ管理画面向けの **Cookie Session**
- 外部システム連携向けの **API Key**
- 将来的に導入する **MFA、OIDC、Device Login**

panGOlin は認証を **「プラガブルな `Verifier` + 統一された信頼済み `Pipeline`」** に分離しています：

```text
HTTP リクエスト
  │
  ▼  1. transport/http.CredentialExtractor
  │     明示的な場所から資格情報を抽出（Authorization: Bearer ... や Cookie など）
  │     （注意：同一リクエストに 2 つの資格情報が含まれる場合は即座に拒否され、失敗時に別の方式へフォールバックすることもありません！）
  ▼  2. identity.Verifier（差し替え可能：JWT Adapter / Session / API Key / カスタム）
  │     署名・有効期限・セッション状態を検証し、identity.Result を返却
  ▼  3. identity.Pipeline
  │     結果ステータスの検証 → キャンセル確認 → 「非公開の context key」で改ざん不可能な信頼済み ID をインストール
  ▼  4. 下流の Tenant / Scope Resolver および Permission
        identity.Identity(ctx) のみを参照し、ユーザーが JWT と Session のどちらでログインしたかを意識する必要はありません！
```

> **コアセキュリティ原則**：**認証（Authentication）は「あなたが誰か」に答えるだけ**です。認証に成功しても、どのテナントや業務データへのアクセスも**自動的には許可されません**。続いて[マルチテナンシー資格チェック](multi-tenancy.md)と[認可チェック](authorization.mdx)を通過する必要があります。

---

## 1. 5 つのコア契約の役割分担

| フェーズ | 責務 | フレームワーク公開契約 |
|---|---|---|
| **HTTP 資格情報の抽出** | Header、Cookie、その他の明示的な位置から資格情報を取得（Request Body は絶対に読まない） | `transport/http.CredentialExtractor` |
| **資格情報の検証ロジック** | RSA 署名の検証、Session Store の照会、またはログインプロトコルの実行 | `identity.Verifier` |
| **検証結果のステータス** | 認証済み、追加検証が必要（Challenge）、または承認待ち（Pending）を表現 | `identity.Result` |
| **信頼済み ID のインストール** | 結果とキャンセル状態を統一チェックし、非公開キーで context に書き込み（生の資格情報は保存しない） | `identity.Pipeline` |
| **後続のアクセス資格** | 現在のテナント資格の確認、Scope のバインド、Permission のチェック | `tenancy.Resolver` / `scope.Registry` / `policy` |

---

## 2. 実践例：独自の Session モジュールを組み込む（`authentication/session.go`）

以下の完全なファイルは、`identity.Pipeline` に差し込める Session Verifier の実装例です。`SessionStore` は独自のログインモジュール側で実装し、永続ストレージに対してセッションの有効期限・失効状態・対象ユーザーを実際に照会してください（本番用の Session Store として簡易なインメモリマップを使用しないでください）：

```go
package authentication

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

// SessionStore は独自のログインモジュールのインターフェースであり、永続ストレージに対してセッションが有効かつ未失効かを検証します。
type SessionStore interface {
	Resolve(ctx context.Context, sessionID string) (principal scope.PrincipalRef, tenant string, err error)
}

// Sessions はフレームワークの identity.Verifier インターフェースを実装し、Session ログインを共通 Pipeline にシームレスに統合します。
type Sessions struct {
	Store SessionStore
}

// Kind は、この Verifier が Session 資格情報タイプを専門に扱うことを宣言します。
func (Sessions) Kind() string { return identity.SessionKind }

// Verify は渡された資格情報を検証し、標準の identity.Result を返します。
func (s Sessions) Verify(ctx context.Context, credential identity.Credential) (identity.Result, error) {
	// ステップ 1：Store と資格情報種別の防御的チェック。
	if s.Store == nil || credential.Kind != identity.SessionKind {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	// ステップ 2：権威ある SessionStore に現在有効なユーザーとテナントヒント（Tenant hint）を照会。
	principal, tenant, err := s.Store.Resolve(ctx, credential.Value)
	if err != nil {
		return identity.Result{}, err
	}
	// ステップ 3：明示的なユーザープリンシパル（PrincipalUser）のみを許可し、サービスアカウントをユーザーセッションとして誤認するのを防ぐ。
	if principal.Kind != identity.PrincipalUser {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	return identity.Result{
		Status:    identity.StatusAuthenticated,
		Principal: principal,
		Tenant:    tenant,
		Method:    "session",
	}, nil
}

// NewSessionAuthentication は HTTP エントリー向けに共通 identity.Pipeline と Cookie 資格情報エクストラクターを組み立てます。
func NewSessionAuthentication(store SessionStore) (*identity.Pipeline, transport.CredentialExtractor, error) {
	if store == nil {
		return nil, nil, identity.ErrUnauthenticated
	}
	pipeline, err := identity.NewPipeline(Sessions{Store: store})
	if err != nil {
		return nil, nil, err
	}
	return pipeline, transport.CookieCredentials("pangolin_session"), nil
}
```

### HTTP パイプラインへの接続方法

HTTP の組み立て側で次のように設定します：
- 返された `pipeline.AuthenticateCredential` を `transport.EndpointConfig.AuthenticateCredential`（または `transport.PipelineOptions.AuthenticateCredential`）に渡します。
- 返された `extractor` を `EndpointConfig.Credentials`（または `PipelineOptions.Credentials`、Bookstore ハンドラーでは対応するフィールドが `CredentialAuth` と `Credentials`）に渡します。
- エンドポイントが単純な Bearer Token 検証のみを必要とする場合は、簡易な `Authenticate` フィールドも使用できます（`AuthenticateCredential` との**どちらか一方のみ**を設定してください）。

> **Cookie CSRF セキュリティ保護**：組み込みの `transport.CookieCredentials(...)` は**安全なメソッド（`GET` / `HEAD` / `OPTIONS`）のみを許可**します。Cookie を伴う `POST`/`PUT`/`DELETE` リクエストが検出されると即座に拒否され、`COOKIE_UNSAFE_METHOD` を返します。Cookie 認証での書き込みをサポートする必要がある場合は、Session モジュール側で CSRF 検証を完了するカスタム `CredentialExtractor` を提供し、Cookie の `HttpOnly`、`Secure`、`SameSite`、有効期限、および失効ポリシーを適切に設定してください——**メソッドチェックを直接バイパスしないでください**。

---

## 3. JWT（RS256）と Session の同時サポート

組み込みの RS256 JWT Adapter 自体も `identity.Verifier` を実装しています：

```go title="JWT と Session Verifier の同時マウント ✅"
jwtVerifier, err := authn.NewValidator(issuer, audience, jwksURL, httpClient)
// 複数の Verifier を同一の identity.Pipeline に登録
pipeline, err := identity.NewPipeline(jwtVerifier, Sessions{Store: sessionStore})
// HTTP エントリーでは OneCredential を使用：1 つのリクエストに持てる資格情報は 1 種類のみ
extractor := transport.OneCredential(
	transport.BearerCredentials(),
	transport.CookieCredentials("pangolin_session"),
)
```

### JWT と複数資格情報の絶対ルール

1. **複数資格情報の混載と失敗時フォールバックの禁止**：`OneCredential` は同一リクエストに Bearer Header と Session Cookie の両方が含まれている場合、即座に拒否します。また、一方の資格情報が不正な形式または署名検証に失敗しても、**決して**もう一方の資格情報へ自動的にフォールバックしません。
2. **信頼できる構成ソース**：`issuer`、`audience`、`jwksURL` は起動時構成から取得する必要があり、**リクエストヘッダーや Token 内の未検証フィールドから動的に鍵をダウンロードしてはいけません**。本番環境では必ず HTTPS とタイムアウト上限付きの `http.Client` を使用してください。
3. **検証内容**：RS256 Adapter は RSA 署名、`iss`、`aud`、有効期限、`sub`、`tenant_id` を完全に検証します（[Bookstore チュートリアル](../tutorials/bookstore.md)で実機テストが可能です）。

---

## 4. MFA・OIDC・Device Login 拡張時の状態境界

panGOlin はマルチステップログインプロトコル向けの状態契約を基盤層で提供しており、すぐ使える[組み込み認証モジュール](auth-modules/overview.md)（`modules/identity` TOTP・`modules/identity/oidc`・`modules/apikey`、`v0.6.0` で新設された `modules/pubkeyauth` 公開鍵アウトオブバンド認証、および `v0.6.0` で非推奨化された旧 `modules/deviceauth`）も同梱しています。独自プロトコルを拡張する際は次の状態ルールに従います：
- 二段階認証（OTP など）が必要な場合は `identity.StatusChallenge` を返却 → Pipeline は `ChallengeError` を返します。
- 外部承認待ち（Device Login のポーリングなど）の場合は `identity.StatusPending` を返却 → Pipeline は `PendingError` を返します。
- **どちらの状態でも認可可能な ID はインストールされません**。プロトコル全体が完了し `StatusAuthenticated` が返された時点で初めて信頼済み ID がインストールされます。

認証成功後、下流からは `identity.Identity(ctx)` で ID を、`identity.Method(ctx)` でログイン方式と assurance を取得できます。**生の Token や Session 文字列が context に保存されることは決してありません。**

> **実行時テナントポリシー（`platform/settings`）**：`modules/identity` は 7 つのテナント調整可能ポリシー（`identity.access_ttl`・`identity.refresh_ttl`・`identity.session_ttl`・`identity.idle_timeout`・`identity.session_touch_interval`・`identity.impersonation_ttl`・`identity.require_approval`、すべて `DisallowUserLayer: true`）の `SettingDefinitions`／`SettingConverters` を、`modules/apikey` は `apikeys.last_used_touch_interval` を提供します。いずれも `settings.Service.ResolveTenant` 経由で動的に反映されます（`identity` の優先順位は `Config < Settings < TTLResolver`、設定ストア障害や破損 JSON 時は発行／検証／登録／なりすましでフェイルクローズ）。

## 次のステップ

「あなたが誰か」を確認したら、次は **[マルチテナンシーとデータ分離](multi-tenancy.md)** へ進み、現在のテナント資格を検証して改ざん不可能な `ScopeRef` をインストールする方法を学びましょう。
