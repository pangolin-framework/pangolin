---
title: OIDC 外部ログイン（modules/identity/oidc）
sidebar_label: 外部ログイン（OIDC Client）
description: 独立サブモジュール modules/identity/oidc の導入、4400002 マイグレーション、KeyRing 暗号化による動的 Provider 管理、Auth-Code + PKCE と未紐付け create/bind HTTP 実装、IdP グループロール同期を完全解説します。
---

> **アーキテクチャ上の位置づけ**：`ユーザーが Google / 企業 SSO をクリック →` **`[ modules/identity/oidc（Auth-Code + PKCE + 動的 Provider + グループ同期）]`** `→ modules/identity が標準トークンを発行`
>
> **前提のおすすめ**：先に[永続キーリング（KeyRing）](../keyring.md)と[アカウントとログイン](accounts.md)を完了してください。

:::tip[New in v0.3.0]
`modules/identity/oidc` は **v0.3.0** で追加された**独立 Go サブモジュール**です。外部 SSO を使わないアプリのルート `go.mod` から `golang.org/x/oauth2` と `github.com/coreos/go-oidc/v3` を隔離します。
:::

## なぜ「メールアドレスが一致したら自動統合」をしてはいけないのか？

OIDC コールバックで `id_token.email == local_user.email` だけを見て既存ローカルアカウントへ自動統合すると、メール検証が緩い IdP を悪用して他人のローカルアカウントを乗っ取られる危険があります。

`modules/identity/oidc` は安全な明示的 2 段階 **Unbound `create`／`bind` フロー** を採用しています：

```text
1. GET /auth/oidc/{provider}/start
      └─► oidcSvc.BeginAuth(ctx, tenantID, providerID)
          使い捨て state + nonce + PKCE code_verifier (S256) を生成し IdP 認可画面へリダイレクト

2. GET /auth/oidc/{provider}/callback?state=...&code=...
      └─► oidcSvc.HandleCallback(ctx, tenantID, providerID, state, code, ip, ua)
          ├─ state/nonce 検証、PKCE verifier でトークン交換、ID Token 署名検証
          ├─ [紐付け済み (tenant, provider, sub)]
          │     ➜ IdP グループを panGOlin ロールへ同期
          │     ➜ CallbackAuthenticated + 標準 AuthTokens を返却
          └─ [未紐付け]
                ➜ 短命の使い捨て LinkTicket を発行（Status == CallbackUnbound）
                ├─ 「新規アカウント作成」選択 ➜ POST /auth/oidc/complete-create（CompleteUnboundCreate）
                └─ 「既存アカウントへ紐付け」選択 ➜ 既存アカウントでログイン後 ➜ POST /auth/oidc/complete-bind（CompleteUnboundBind）
```

---

## ステップ 1：独立サブモジュールの追加とマイグレーション（`4400002_identity_oidc.sql`）

```bash
go get github.com/pangolin-framework/pangolin/modules/identity/oidc@v0.10.0
```

`4400001_identity.sql` の後に `oidc.MigrationsFor(dialect.Engine)` を適用します：

```go title="OIDC マイグレーションを 3DB マイグレーション一覧へ追加 ✅"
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

## ステップ 2：`oidc.Service` の組み立てと動的 Provider 登録

```go title="OIDC Service の構築とテナント別動的 Provider の登録 ✅"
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
	roleStore policy.GrantStore, // グループロール同期が不要なら nil
) (*oidc.Service, error) {
	// 1. 3DB 対応の OIDC Store を作成
	store, err := oidc.NewDBStore(db, dialect)
	if err != nil {
		return nil, err
	}

	// 2. OIDC Service を作成
	svc, err := oidc.NewService(oidc.Config{
		Store:     store,
		Identity:  idSvc,
		Encryptor: enc,       // keyring.PurposeOIDCSecret で client_secret を自動暗号化
		RoleStore: roleStore, // OIDC ログインごとに GroupRoleMap に従ってロールを自動同期
	})
	if err != nil {
		return nil, err
	}

	// 3. 例：テナント "acme" 向けに動的 OIDC Provider を登録（実運用では管理画面から実行）
	_, err = svc.UpsertProvider(ctx, oidc.ProviderConfig{
		TenantID:     "acme",
		ID:           "google",
		Name:         "Google Workspace",
		IssuerURL:    "https://accounts.google.com",
		ClientID:     "123456.apps.googleusercontent.com",
		ClientSecret: "GOCSPX-your-secret-from-env", // 自動暗号化保存；JSON 応答には一切出力されません
		RedirectURL:  "https://app.example.com/auth/oidc/google/callback",
		Scopes:       []string{"openid", "email", "profile"},
		GroupClaim:   "groups",
		GroupRoleMap: map[string]string{
			"eng-admins": "role-admin", // IdP グループ "eng-admins" を panGOlin ロール "role-admin" へ同期
		},
		Enabled: true,
	})
	return svc, err
}
```

---

## ステップ 3：開始・コールバック・未紐付け `create`/`bind` の HTTP ハンドラー実装

```go title="OIDC 開始・コールバック・新規作成・既存紐付けの 4 エンドポイントをマウント ✅"
package main

import (
	"encoding/json"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/identity/oidc"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func mountOIDCRoutes(mux *http.ServeMux, oidcSvc *oidc.Service) {
	// 1. 外部ログイン開始：IdP 認可画面へリダイレクト
	mux.HandleFunc("GET /auth/oidc/{provider}/start", func(w http.ResponseWriter, r *http.Request) {
		tenantID := r.URL.Query().Get("tenant_id")
		res, err := oidcSvc.BeginAuth(r.Context(), tenantID, r.PathValue("provider"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, res.AuthURL, http.StatusFound)
	})

	// 2. IdP コールバック処理：紐付け済みなら Tokens、未紐付けなら LinkTicket を返却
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

	// 3. 未紐付け選択肢 A：LinkTicket で新規アカウントを作成してログイン完了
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

	// 4. 未紐付け選択肢 B：「認証済みの現在アカウント」へ紐付け（ボディの account_id を決して信頼しない！）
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

## v0.7.0 強化：社内閉域網／自己署名 CA TLS、グループ許可リスト、差し替え可能 `StateStore` と連携 UX

:::tip[New in v0.7.0]
`v0.7.0` では 3DB 追加マイグレーション **`4910002_oidc_enterprise.sql`** と `DBStore` の `persistence/uow` 対応を追加し、`RequireApproval` 環境の `CompleteUnboundCreate` で `ErrAccountPending` を返す前に `ExternalLink` を永続化する不具合を修正しました（承認後の再ログインで即座にリンク一致＋グループロール同期が機能します）：
:::

- **社内閉域網 IdP と自己署名 CA TLS**：`Config.AllowPrivateNetworks`（RFC1918／ULA／CGNAT の HTTPS を許可しつつ loopback と `169.254.169.254`／`fe80::/10` メタデータ SSRF を遮断）、`Config.AllowLoopback`（テスト用 HTTPS loopback）、`ProviderConfig.CAPEM`、`ProviderConfig.InsecureSkipVerify`、`Config.HTTPClientForProvider`。
- **エンタープライズ認可ゲートと登録ポリシー**：`ProviderConfig.AllowedGroups`（不一致時は `ErrGroupNotAllowed`）および `ProviderConfig.RegistrationMode`（`""` 既定／`"auto"`／`"approval"`／`"disabled"` で `ErrRegistrationDisabled`）。
- **差し替え可能 `Config.StateStore`**：短命な `AuthState` と `LinkTicket` を `StateStore` インターフェースへ抽象化（既定は上限付きメモリ実装）し、マルチレプリカ環境での Redis／DB 共有に対応。
- **連携プレビューとリンク管理**：`PeekLinkTicket`（非機密の読み取り専用プレビュー）、`CompleteUnboundBindForAccount(ctx, BindRequest)`（代理拒否、既定でメール一致検証）、`ListAccountLinks`、`UnbindAccountLink`（所有者チェック強制）。

## v0.8.0 強化：信頼世代、設定 Revision／Incarnation、インスタンス単位の `LinkID` フェンスと UOW 原子コミット

:::tip[New in v0.8.0]
`v0.8.0` では 3DB 追加マイグレーション **`4920004_oidc_issuer_generation.sql`**・**`4920008_oidc_provider_revision.sql`**・**`4920009_oidc_link_id.sql`**（および `security/policy` の `4920005`–`4920006` ロール由来所有権）を導入し、Provider 更新・承認待ちコミット・解除後再連携 ABA の競合を根本解消しました（ADR17・ADR18・ADR20 参照）：
:::

- **承認待ちアカウントの原子的コミット**：`CompleteUnboundCreate` は `(CreateResult, error)`（`CreateAuthenticated`／`CreatePendingApproval`）を返し、承認待ち時も `err == nil` とすることで外層 `uow.Within` が `Account`＋`ExternalLink` を原子コミットできます（ポリシー検証前の `LinkTicket` 消費も防止）。
- **信頼世代・設定 Revision・非再利用 Incarnation**：`ProviderConfig` に `Generation`・`Revision`（設定全体の楽観的排他トークン）・128-bit `Incarnation`（`AuthState`／`LinkTicket` へ紐付け）を追加。既存リンクがある状態では Provider 削除や `IssuerURL`/`ClientID` のインプレース変更を拒否（`RotateProviderTrust` を使用）し、`Store.CompareAndSwapProvider(ctx, p, expectedRevision)` で更新を直列化します。
- **インスタンス単位 `LinkID` フェンスと共有トランザクション `Config.LinkTx`**：各 `ExternalLink` は不変 `LinkID` とインスタンス固有の `RoleOrigin()` を保持します。`Config.LinkTx` を設定するとコールバック・作成／連携・解除で `Store` と `RoleStore` が同一トランザクションを共有し、`RoleStore` の有無にかかわらず（`UpdateLinkSyncedRoles`／`VerifyLink`／`DeleteLink`）完全な `(tenant_id, provider_id, provider_generation, external_subject, link_id, account_id)` でフェンシングして別アカウントおよび同一アカウント ABA 競合を遮断します。
- **`IssuerURL` 末尾スラッシュの厳密保持（`v0.8.1`）**：`ProviderConfig.IssuerURL` は前後空白のみトリムし**末尾の `/` をそのまま保持**して保存し、コールバックおよび `LinkTicket` 検証でも厳密一致で照合するため、OpenID Connect Discovery 1.0 §4.3 に従い末尾スラッシュ付き `issuer` を返す IdP（Auth0・Entra ID・Keycloak など）と完全互換です。

## v0.8.2 強化：OIDC `sub` の厳密検証（暗黙の `TrimSpace` を廃止）

:::tip[New in v0.8.2]
`v0.8.2` では OpenID Connect Core 1.0 §2 に準拠した `oidc.ValidateSubject` と `oidc.MaxSubjectLength`（`255` バイト）を導入し、リンク解除および `DBStore` における `external_subject` への暗黙的な `strings.TrimSpace` をすべて撤廃しました（ADR21 参照）：
:::

- **完全一致と不正値の即時拒否**：コールバック検証・チケット消費・`UnbindAccountLink`／`UnbindAccountLinkForGeneration` および `DBStore` の全リンク操作（`GetLink`・`CreateLink`・`VerifyLink`・`UpdateLinkSyncedRoles`・`DeleteLink`）で `oidc.ValidateSubject` を強制し、空文字列・`255` バイト超・不正 UTF-8・前後の空白・すべての制御文字（`unicode.IsControl`）を `ErrInvalid` で即時拒否します（中間の通常スペースおよび印字可能 UTF-8 は許容）。外部識別子が暗黙のうちに別のリンクへ丸め込まれるリスクを根絶します。

---

## よくある落とし穴

- **❌ 落とし穴：`POST /auth/oidc/complete-bind` でリクエストボディから `account_id` を受け取る**
  未認証リクエストから `account_id` を指定できると、誰でも自分の Google アカウントを管理者へ紐付けられてしまいます。必ず先に既存アカウントへログインさせ、`scope.Current(r.Context()).Principal.ID` のみを使ってください。
- **❌ 落とし穴：複数レプリカ構成で既定のインメモリ `StateStore` のまま運用する**
  `BeginAuth` の短命 `state` と `LinkTicket` は既定で単一プロセスのメモリに保持されます。`v0.7.0` 以降は差し替え可能な **`Config.StateStore`** インターフェースに Redis／DB 等の共有ストアを接続してください（既定のインメモリ実装を使い続ける場合は、リバースプロキシで `/auth/oidc/` に短時間の session affinity を設定します）。
- **❌ 落とし穴：Provider の他項目を更新する際に `ClientSecret` を空にして秘密が消えるのではと心配する**
  既存 Provider に対して `ClientSecret == ""` で `UpsertProvider` を呼んだ場合、DB 内の既存 `ClientSecretEnc` が自動で保持されます。既存 Provider を更新するときは、読み取った `Revision` と `Incarnation` をそのまま返送してください。その間に他の管理者が変更した場合（または削除・再作成された場合）は `ErrConflict` が返るため、再読み込みしてから判断します。

## 次のステップ

- 外部システム・Webhook・CI/CD 向け認証には **[API Key 認証](api-keys.md)** へ進みましょう。
