---
title: アカウントとログイン（modules/identity）
sidebar_label: アカウントとログイン
description: panGOlin の modules/identity モジュールを順を追って組み立てます：DB マイグレーション、Argon2id パスワード、短命 KeyRing JWT + ステートフル Session、Refresh ファミリー再送検知、RFC 6238 TOTP 2FA、監査付き管理者代理操作、組み込み HTTP エンドポイント接続。
---

> **アーキテクチャ上の位置づけ**：`HTTP /auth/*, /me/*, /admin/accounts/* →` **`[ modules/identity（アカウント・Session・Refresh・TOTP・代理操作）]`** `→ security/identity.Pipeline → 業務 Endpoints`
>
> **前提のおすすめ**：先に[永続キーリング（KeyRing）](../keyring.md)（JWT 署名鍵と TOTP 暗号化器を提供）と[認可とリソースポリシー](../authorization.mdx)を完了してください。

:::tip[New in v0.3.0]
`modules/identity`・`modules/identity/database`・`modules/identity/http` は **v0.3.0** で追加され、**PostgreSQL・MySQL 8.4・SQLite** に対応しています。
:::

## なぜ「短命 JWT + ステートフル Session + Refresh 再送検知」を組み合わせるのか？

完全ステートレスな JWT には **アカウント停止が JWT 失効まで反映されない**・**盗まれた Refresh Token で無限に新トークンを発行できる** という弱点があります。`modules/identity` は次の構成で両方を解決します：

```text
ユーザーログイン（Email/Username + Argon2id パスワード [+ TOTP]）
   │
   ├─► 短命 Access JWT を発行（KeyRingJWT：account_revision + session_id を内包）
   │      └─► 検証のたびに AccountChecker がアカウント状態／Revision／Session を照合
   │          ➜ 停止・Session 削除・パスワード変更の「次の瞬間」に旧 JWT を即拒否！
   │
   ├─► ステートフル Session を保存（DB には SHA-256 ハッシュのみ）
   │      └─► 端末一覧・個別キック・パスワード変更時の他端末一括失効が可能
   │
   └─► Opaque Refresh Token を発行（同一 FamilyID に帰属）
          └─► 更新のたびに旧トークンを原子的に used 化して新トークン発行；
              使用済みトークン再送を検知 ➜ 「Family 全体と Session を即時失効」し SecurityEvent を記録！
```

---

## ステップ 1：3DB 対応マイグレーション（`4400001…4930002`）と権限定義の登録

```go title="modules/identity のマイグレーション適用と権限定義登録 ✅"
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
	// 1. 4400001…4930002 を適用（dialect.Engine に応じて PostgreSQL / MySQL / SQLite DDL を選択）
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

	// 2. modules/identity の管理権限をグローバル権限レジストリへ登録
	return policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(modid.RegisterPermissions),
	)
}
```

---

## ステップ 2：`Store`・`Service`・`identity.Pipeline`・HTTP エンドポイントの組み立て

```go title="modules/identity を identity.Pipeline と HTTP エンドポイントへ接続 ✅"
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
	// 1. PostgreSQL / MySQL / SQLite 対応の Identity Store を作成
	store, err := iddb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. Identity Service を作成（パスワードハッシュは OWASP Argon2id 標準値）
	svc, err := modid.NewService(modid.Config{
		Store:           store,
		KeyRing:         kr,
		Encryptor:       enc, // 各ユーザーの TOTP シークレットを AES-256-GCM で暗号化保存
		Issuer:          "https://auth.example.com",
		Audience:        "my-api",
		Uniqueness:      modid.UniquenessPerTenant, // シングルテナント全站一意なら UniquenessGlobal
		RequireApproval: true,                      // 新規登録を pending 承認キューへ投入
		AccessTTL:       15 * time.Minute,
		RefreshTTL:      30 * 24 * time.Hour,
		SessionTTL:      7 * 24 * time.Hour,
		ImpersonationAudit: func(ctx context.Context, actor, target scope.PrincipalRef, tenantID, reason string) error {
			// ここで platform/audit 必須監査ログを書き込む；エラーを返すと代理操作を中止！
			return nil
		},
		OnSessionRevoked: func(ctx context.Context, tenantID, accountID, sessionID string) {
			// 任意：modules/realtime のアクティブ接続を即時切断
		},
	})
	if err != nil {
		return nil, nil, nil, err
	}

	// 3. Access JWT と Session Verifier を共通 Pipeline へ登録
	pipe, err := secid.NewPipeline(
		svc.AccessTokenVerifier(), // BearerKind（即時停止・Revision チェック付き）
		svc.SessionVerifier(),     // SessionKind（ステートフル Session）
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. すぐ使える HTTP エンドポイントをマウント（AdminSecurityHeadersConfig: Cache-Control: no-store 自動適用）
	handler, err := idhttp.NewHandler(idhttp.Options{
		Service:        svc,
		Authorizer:     authz,
		TOTPIssuer:     "MyApp",
		ResolveContext: resolveTrustedScope,
	})
	if err != nil {
		return nil, nil, nil, err
	}

	_ = transport.BearerCredentials()
	return svc, pipe, handler, nil
}
```

---

## ログイン時の認証情報の保存

:::tip[New in v0.9.0]
パスワード認証と外部認証では、JWT に署名してからセッションと最初のリフレッシュトークンをまとめて保存します。トークンの保存に失敗すると、そのログインのセッションも残りません。書き込み可能な UOW 内では、最外層のコミットが成功してから認証情報を返してください。UOW の外では SQL Store が短いトランザクションを開始します。

独自の `identity.Store` では `CreateSessionWithRefreshToken` を実装し、両方のレコードをまとめてコミットまたはロールバックしてください。デコレーターもこのメソッドに対応させます。スキーマの変更は不要です。
:::

## ユーザー名の大文字と小文字を区別する

:::tip[New in v0.9.0]
既定では `Alice` と `alice` は同じアカウントを指します。`CaseSensitiveUsername` を有効にすると別々に登録できます。`Alice` だけを登録した場合、`alice` ではログインできません。メールアドレスの大文字と小文字は引き続き区別しません。
:::

バックアップを取り、API、ワーカーなどアカウントを読み書きするすべてのプロセスを停止します。ステップ 1 のデプロイ用接続で `4930002_identity_username_policy.sql` を含むすべてのマイグレーションを適用します。新規・既存とも初期値は false です。既定のままならステップ 2 のコンストラクターを利用できます。

アプリの Go モジュールで、最初の関数をデプロイツール、次の関数を起動処理に追加します。停止中に全アカウントを扱える接続で `switchOffline(ctx, adminDB, dialect, modid.UniquenessPerTenant, true)` を実行します。全体で一意性を管理している場合は `modid.UniquenessGlobal` を指定します。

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

切り替えに成功すると世代が 1 増え、`Updated` に更新件数が入ります。同じモードなら世代は変わりません。照合後に全インスタンスでステップ 2 の設定に `CaseSensitiveUsername: true` を追加し、`openIdentity` を呼び出します。設定が一致しないと起動できません。メモリ上のテストには `modid.NewMemoryStoreWithUsernameCase(true)` を使います。

false に戻す前に `InspectUsernameCase` を実行し、一意性の範囲ごとに名前の衝突を解消します。`Unknown` が true の場合やコミット後にエラーが出た場合は、停止したまま正本の世代と全キーを照合し、すぐには再試行しないでください。`Issues` の閲覧は運用担当者に限定します。

---

## ステップ 3：`idhttp.NewHandler` が提供するエンドポイント一覧

| グループ | HTTP ルート | 内容と必要権限 |
|---|---|---|
| **公開認証** | `POST /auth/register` | アカウント作成（`RequireApproval` に応じて `active` または `pending`） |
| **公開認証** | `POST /auth/login` | Email／Username + パスワード（+ 任意 `totp_code`／`recovery_code`）でトークン一式を取得 |
| **公開認証** | `POST /auth/refresh` | Refresh Token を原子的に輪換；再送検知時は Family 全体と Session を即時失効 |
| **セルフサービス** | `POST /auth/logout`、`GET /me`、`POST /me/password` | ログアウト、プロフィール照会、パスワード変更（`keep_session_id` で現端末のみ残して他端末キック可能） |
| **セルフサービス** | `GET /me/sessions`、`DELETE /me/sessions/{id}` | ログイン中端末の一覧表示と個別失効 |
| **TOTP 2FA** | `POST /me/totp/enroll`、`POST /me/totp/confirm`、`DELETE /me/totp` | `otpauth://` QR URI 発行 → 6 桁コードで確認し **8 個のリカバリコード** 受領 → パスワード確認で無効化 |
| **管理画面** | `GET /admin/accounts`、`GET /admin/accounts/pending` | アカウント一覧と承認待ちキュー（`identity.accounts.read`） |
| **管理画面** | `POST /admin/accounts/{id}/{approve,reject,suspend,activate}` | 承認・却下・即時停止・再開（`identity.accounts.manage`） |
| **代理操作** | `POST /admin/accounts/{id}/impersonate` | 必須 `reason` 付きで短命代理 JWT を発行（`identity.impersonate`） |
| **セキュリティログ** | `GET /admin/security-events` | ログイン失敗・Refresh 再送・停止・代理操作の履歴照会（`identity.accounts.read`） |

---

## ステップ 4：TOTP 2FA と代理操作（Subject vs Actor）のコード実装

### A. TOTP 二要素認証の登録と確認

段階的なログインには `NewHandlerWithMFA` にチャレンジストアを注入します。`POST /auth/login` が 202 を返したら、`challenge` と `code` または `recoveryCode` を `POST /auth/login/mfa` に送信します。登録はログイン後に `/me/totp/enroll` と `/me/totp/confirm` で行います。

```go title="RFC 6238 TOTP の登録開始と 6 桁コード確認 ✅"
func totpWorkflow(ctx context.Context, svc *modid.Service, tenantID, accountID, totpCodeFromApp string) ([]string, error) {
	// 1. 一時シークレットと otpauth:// URI を発行（QR コード表示用；この時点では未有効化）
	enrollment, err := svc.EnrollTOTP(ctx, tenantID, accountID, "MyApp")
	if err != nil {
		return nil, err
	}
	_ = enrollment.URI // otpauth://totp/MyApp:alice@example.com?secret=...

	// 2. Authenticator アプリの 6 桁コードで確認して有効化し、使い捨てリカバリコード 8 個を受け取る
	recoveryCodes, err := svc.ConfirmTOTP(ctx, tenantID, accountID, totpCodeFromApp)
	if err != nil {
		return nil, err
	}
	// リカバリコードはこの 1 回だけユーザーへ表示（DB には SHA-256 ハッシュのみ保存）
	return recoveryCodes, nil
}
```

### B. 下流ハンドラーで `Subject` と実際の操作者 `Actor` を区別する

```go title="業務ハンドラー内で代理操作リクエストを判別 ✅"
func auditAwareHandler(ctx context.Context) (subjectID string, realActorID string, isImpersonated bool) {
	subject, ok := secid.Identity(ctx)
	if !ok {
		return "", "", false
	}
	// 管理者代理操作中は Actor(ctx) が実操作者を返し、通常ログイン時は Identity(ctx) と同一になります。
	actor, _ := secid.Actor(ctx)
	return subject.ID, actor.ID, actor.ID != "" && actor.ID != subject.ID
}
```

> **安全上の制約**：自己代理と連鎖代理はフレームワーク側で厳格に拒否され、`ImpersonationAudit` がエラーを返すとトークン発行は中止されます。

---

## v0.7.0 強化：アカウントライフサイクル、任意 Email、動的 TTL／アイドルタイムアウトと UOW 統合

:::tip[New in v0.7.0]
`v0.7.0` では 3DB 追加マイグレーション **`4910001_identity_optional_email.sql`** と `modules/identity/database` の `persistence/uow` 完全対応を追加しました（SQLite `MaxOpen(1)` でも他モジュールと同一 UOW で原子的コミット／ロールバック可能）：
:::

- **任意 Email（`Config.AllowOptionalEmail`）**：`username` のみのローカルアカウントを許可します。空 Email 時は `email_norm = NULL` として同一テナント内で複数共存でき、`EnrollTOTP` のラベルも自動で `Username` にフォールバックします。
- **アカウントライフサイクル管理**：
  - `UpdateProfile`／`AdminUpdateAccount`：楽観ロックで `DisplayName` と `Email` を更新しつつ **`Revision` を加算しない**ため、既存セッションを強制切断しません。
  - `DeleteAccount`（`Config.OnAccountDeleted` コールバック付き）：代理操作を拒否し、セッション・Refresh Token・リカバリコードを連鎖削除します。
  - `ResetPassword`（管理者向け・代理拒否）、`ResetPasswordSystem`（CLI／ブートストラップ向け）、`RegisterRequest.InitialState` および `CreateExternalAccountWithOptions`。
- **動的 TTL・スライディングアイドルタイムアウト・スロットル更新**：`Config.TTLResolver`、`Config.IdleTimeout`（排他的締切：`now >= LastSeenAt + IdleTimeout` で失効と判定し、絶対期限 `ExpiresAt` と統一）、`Config.SessionTouchInterval`（既定 `30s`、組み込み検証チェックがすべて通過した後にのみ更新され、読み取り専用 UOW では安全にスキップ。呼び出し側で `VerifySession` 後に追加の拒否チェックを行う場合は、`ReadWrite` UOW 内で実行し拒否時にロールバックするか、`ReadOnly` UOW で検証してください）。
- **カスタム権限コード（`Config.Permissions`）**：既定の `identity.accounts.*`／`identity.impersonate` を製品独自の権限コードへ上書きできます。

---

## よくある落とし穴

- **❌ 落とし穴：`Config.Encryptor` を設定せずに TOTP を有効化しようとする**
  `EnrollTOTP` はユーザーごとの TOTP シークレットを `(tenantID, accountID)` 束縛の AES-256-GCM で暗号化するため、`Encryptor` 未設定時は fail-closed でエラーになります。
- **❌ 落とし穴：`idhttp.Options` に `ResolveContext`（または認証ミドルウェア）を繋ぎ忘れる**
  `/me/*` と `/admin/*` は `scope.Current(r.Context())` を必須とするため、未認証のまま到達すると 403 `SCOPE_DENIED` になります。
- **❌ 落とし穴：生 SQL でパスワードを書き換えて `Revision` を更新しない**
  必ず `svc.ChangePassword` または `svc.SuspendAccount` を経由し、`Revision` の原子的加算と既存 Session／Refresh Token の失効を同時に実行してください。

## 既存アカウントをオフラインで取り込む

:::tip[New in v0.9.0]
`modules/accountimport.RegisterPermissions` で `identity.accounts.import` を登録します。信頼できるテナント管理者が UOW 外で `svc.Run(ctx, batch, true)` を呼び、事前確認します。`false` で ID、Argon2id PHC、ロール、権限、SHA-256 のキーハッシュと Ed25519 公開鍵を取り込みます。アカウントと認証情報はまとめてコミットし、競合時はその組をスキップします。各結果を確認し、`commit_unknown` は再実行前に照合します。
:::

## 次のステップ

- Google・Microsoft Entra ID・Okta 連携を導入したい場合は **[OIDC 外部ログイン](oidc.md)** へ進みましょう。
- フィッシング耐性 Passkeys／AAL3（マイグレーション `4970006` と `SessionAuthenticationStore`）が必要なら **[WebAuthn / Passkeys](webauthn.md)** をご覧ください。
- 企業ディレクトリ同期と即時一括失効（厳格な `ActivateAccountSystem` 状態遷移を含む）が必要なら **[SCIM 2.0 プロビジョニング](scim.md)** をご覧ください。
- バッチ処理や外部システム連携向けの認証が必要なら **[API Key 認証](api-keys.md)** をご覧ください。
- アカウント一覧のカーソル／オフセットページング（`AccountPageStore`／`ListAccountsPage`）については **[統一ページング・Keyset SQL・型付き Query DTO](../../data/paging-and-dto.md)** を参照してください。
