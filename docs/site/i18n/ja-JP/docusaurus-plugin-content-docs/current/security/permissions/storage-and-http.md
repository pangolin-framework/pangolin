---
title: 3DB 永続化・FORCE RLS・管理 HTTP API
sidebar_label: 永続化と管理 API
description: security/policy/database で PostgreSQL・MySQL 8.4・SQLite にロールと Grant を永続化し、UOW 内外の FORCE RLS 短トランザクションと security/policy/http 管理エンドポイントを構成します。
---

> **アーキテクチャ上の位置づけ**：`Persistence & Admin Transport →` **`[ security/policy/database（3DB + FORCE RLS）+ policy.Manager + security/policy/http ]`**
>
> **前提のおすすめ**：先に[権限定義・ロール・4 層 Grant・多由来同期](definitions-and-grants.md)と[デプロイマイグレーション](../../data/migrations.md)をお読みください。

---

## 1. 3 データベース対応の永続化（`security/policy/database`）

`security/policy/database`（よく `policydb` とエイリアスされます）は `persistence/database.Dialect` を用いた方言中立な `policy.GrantStore` 実装であり、**PostgreSQL 18.7・MySQL 8.4・SQLite** のすべてで同一の契約を提供します。

### 組み込みマイグレーションとテーブル一覧

対象エンジンの SQL マイグレーションは `policydb.MigrationsFor(engine)` で取得します（[デプロイマイグレーション](../../data/migrations.md) 参照）：

| マイグレーション | 対象テーブル／ポリシー（`pangolin_security`） | 内容とアップグレード時の注意 |
|---|---|---|
| `4300001_permissions.sql` | `roles`・`role_assignments`・`permission_grants` | 主キー、大文字小文字不区別の一意インデックス `name_norm`、検索インデックス、`pangolin_app` / `pangolin_worker` への権限付与 |
| `4800025_permissions_v051.sql` | PostgreSQL RLS ポリシー | 3 テーブルすべてに `FORCE ROW LEVEL SECURITY` を有効化。テナント分離に加え、`system` Grant 読み取り用の `permission_grants_system_read` と deployment / `pangolin_host` ポリシーを設定 |
| `4920005_policy_role_assignment_origin.sql` | `role_assignments.origin` と複合主キー | `v0.8.0` で `origin` 列（既定 `'manual'`）を追加。アップグレード時は `legacy_role_origins` / `origin_upgrade_guard` により既存割当の由来分類を強制確認 |
| `4920006_policy_origin_lock.sql` | `role_origin_locks`（`FORCE RLS` 付き） | 該当 Origin の割当がまだ 0 件の状態でも `SyncOriginRoles` の並列実行を安全に直列化するロックテーブル |

### UOW 内と UOW 外の実行制御（`withExec` + PostgreSQL `FORCE RLS`）

`policydb.Store` の全メソッドは `withExec` を経由し、呼び出し元の UOW 状態に応じて自動で切り替わります：

1. **アクティブな UOW 内から呼ばれる場合**（例：`application.Runner` の `AuthzTimingInUOW` や `Within` コールバック内）：
   `database.Current(ctx)` を取得して既存の UOW トランザクションと RLS 設定を共有します。読み取り専用 UOW 内で書き込みメソッドを呼ぶと即座に fail-closed で拒否され、`SyncOriginRoles` が失敗すると現在の UOW を rollback-only にマークします。
2. **UOW 外から呼ばれる場合**（例：HTTP 入口での事前認可読み取り、または単独マウントされた `policy.Manager` / `policy/http`）：
   - **PostgreSQL かつ有効な `scope.Current(ctx)` がある場合**：ストア所有の短時間トランザクション（読み取りは `ReadOnly: true`、書き込みは読み書き）を開き、信頼済み binding に基づいて transaction-local の `app.tenant_id`・`app.scope_kind`・`app.scope_id` を `set_config` するため、`FORCE RLS` 下でも該当テナントとシステム Grant を正確に参照できます。
   - **PostgreSQL で `scope.Current(ctx)` が未設定の場合**：RLS 変数を設定しないため、`pangolin_app` / `pangolin_worker` ロールではテナント行を一切読み書きできません（fail-closed）。
   - **3 エンジン共通の単一トランザクション書き込み**：UOW 外での書き込みは PostgreSQL・MySQL・SQLite いずれでもストア管理下の 1 トランザクションで原子コミットされ、Pool 自動コミットにはフォールバックしません。

---

## 2. `policy.Manager` の構成とガードレール

`policy.Manager` は現在の `scope.Current(ctx)` 配下でカスタムロール・割当・Grant を管理する認可済み Application Port です：

```go
mgr, err := policy.NewManager(
	store,
	reg,
	scopeRegistry, // nil を渡すと既定の &policy.GrantAuthorizer{Store: store, Registry: reg} を使用
	policy.WithPermissionCodes("app.acl.read", "app.acl.manage"), // 任意：permissions.read / permissions.manage を上書き
)
```

構成時の注意点：
1. **第 3 引数は `authorizer policy.Authorizer`**：組織ガバナンス制約を有効にしている場合は `scope.Registry` を渡し、`EffectivePermissions` と管理検査に反映させます。
2. **`SetGrant` は `ProviderSystem` を拒否（`scope.ErrDenied`）**：システム全体の Grant は Host 制御面の管轄であり、テナント管理 API からは変更できません。
3. **自動正規化と検証**：`ProviderTenant` の `providerKey` は現在の `b.Ref.TenantID` へ強制正規化され、`ProviderRole` は当該 Scope 内のロール存在を確認し、すべての権限コードは `reg.ValidateForScope(permission, b.Ref.Kind)` で検証されます。

---

## 3. 管理 HTTP API のマウント（`security/policy/http`）

`security/policy/http` は `transport.AdminSecurityHeadersConfig()`（`Cache-Control: no-store`・厳格 CSP・`nosniff`）を自動適用し、`DisallowUnknownFields`、後続トークン拒否、ボディ上限（既定 64 KiB）、`scope.Current(ctx)` 欠落時の fail-closed（403）を備えた HTTP ハンドラーを提供します。

### エンドポイント一覧（全 10 ルート）

| メソッド・パス | 必須権限 | リクエスト Body / クエリ | レスポンス |
|---|---|---|---|
| `GET /permissions/definitions` | `permissions.read`（Manager 設定に従う） | — | `200` `{"groups": [...], "definitions": [...]}` |
| `GET /permissions/effective` | 現在の Scope 内で権限ごとに評価・抽出 | — | `200` `{"permissions": ["..."]}` |
| `GET /permissions/grants` | `permissions.read`（Manager 設定に従う） | Query：`?provider=&provider_key=` | `200` `{"grants": [...]}` |
| `PUT /permissions/grants` | `permissions.manage` | `{"provider":"role","provider_key":"editor","permission":"books.write","decision":"allow"}` | `200` `{"status":"ok"}` |
| `GET /roles` | `permissions.read`（Manager 設定に従う） | — | `200` `{"roles": [...]}` |
| `POST /roles` | `permissions.manage` | `{"id":"editor","name":"Editor","description":"..."}` | `201` 作成された `policy.Role` |
| `PUT /roles/{id}` | `permissions.manage` | `{"name":"...","description":"...","expected_version":1}` | `200` 更新後の `policy.Role` |
| `DELETE /roles/{id}` | Manager 設定の `managePerm` | — | `200` `{"status":"deleted"}` |
| `POST /roles/{id}/assignments` | `permissions.manage` | `{"principal":{"id":"alice","kind":"user"}}` | `200` `{"status":"assigned"}` |
| `DELETE /roles/{id}/assignments` | `permissions.manage` | `{"principal":{"id":"alice","kind":"user"}}` | `200` `{"status":"unassigned"}` |

> **管理権限コードのカスタマイズに関する注意**：`policy.WithPermissionCodes` で管理コードを変更した場合でも、`policyhttp.NewHandler` 内の更新系事前チェックは既定の `policy.PermissionPermissionsManage` を検査します（`DELETE /roles/{id}` は `Manager.DeleteRole` へ直接委譲）。標準ルートをそのまま使う場合は既定コードを維持するか、必要に応じて独自のルートラッパーで認可してください。

### エラーセンチネルと HTTP ステータスの対応

| エラーセンチネル | HTTP ステータス | JSON `code` | 主な原因 |
|---|---|---|---|
| `identity.ErrUnauthenticated` / `ErrChallengeRequired` / `ErrPending` | `401` | 各センチネルのコード文字列 | 未認証または認証ステップ未完了 |
| `scope.ErrDenied` | `403` | `"PERMISSION_DENIED"` | `ScopeBinding` 未設定、権限不足、または `ProviderSystem` 変更試行 |
| `scope.ErrAuthorityUnavailable` | `503` | `"SCOPE_AUTHORITY_UNAVAILABLE"` | 資格権威ソースの一時障害 |
| `transport.ErrBodyTooLarge` | `413` | `"HTTP_BODY_TOO_LARGE"` | リクエストボディが `MaxBodyBytes`（既定 64 KiB）を超過 |
| `policy.ErrInvalid` / `policy.ErrUndefinedPermission` | `400` | `"POLICY_INVALID"` / `"POLICY_UNDEFINED_PERMISSION"` | 不正 JSON、未知フィールド、不正な Provider/Decision、未登録権限コード |
| `policy.ErrNotFound` | `404` | `"POLICY_NOT_FOUND"` | 対象ロールが現在の Scope に存在しない |
| `policy.ErrConflict` / `ErrRoleInUse` / `ErrStaticRole` | `409` | `"POLICY_CONFLICT"` / `"POLICY_ROLE_IN_USE"` / `"POLICY_STATIC_ROLE"` | 名前または ID 重複、楽観ロック競合、割当中ロール削除、静的ロール変更・削除 |

### 完全な組み立てサンプル：永続 Store・Manager・管理 HTTP ハンドラー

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
	// 1. 権限定義レジストリを宣言（組み込み permissions.read / permissions.manage を含む）
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{Name: "books", DisplayName: "書籍管理"}).
				Add(policy.PermissionDefinition{
					Code:              "books.read",
					Group:             "books",
					DisplayName:       "書籍を閲覧",
					AllowedScopeKinds: []string{"tenant", "org.organization"},
				}).
				Add(policy.PermissionDefinition{
					Code:              "books.write",
					Group:             "books",
					Parent:            "books.read",
					DisplayName:       "書籍を編集",
					AllowedScopeKinds: []string{"org.organization"},
				})
			return nil
		}),
	)
	if err != nil {
		return nil, nil, nil, err
	}

	// 2. DB エンジンに対応する埋め込みマイグレーション FS を取得（起動時マイグレーションへ渡す）
	_ = policydb.MigrationsFor(dialect.Effective().Engine)

	// 3. PostgreSQL / MySQL 8.4 / SQLite 対応の永続 GrantStore を構築
	store, err := policydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, err
	}

	// 4. Manager を作成（組織ガバナンスがある場合は scopeAuthorizer に *scope.Registry を渡す）
	mgr, err := policy.NewManager(store, reg, scopeAuthorizer)
	if err != nil {
		return nil, nil, nil, err
	}

	// 5. 管理 HTTP ハンドラーをマウント（単独マウント時は ResolveContext で ScopeBinding を注入）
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

> **ライフサイクルの所有権**：`*sql.DB` のオープンとクローズは Composition Root が所有します。`policydb.Store`、`policy.Manager`、`policyhttp.Handler` 自体はバックグラウンド goroutine を起動しません。

---

## 次のステップ

- **[HTTP リクエストパイプラインと Endpoints](../http-and-audit.md)** および **[監査ログとハッシュチェーン](../../platform/audit-logging.md)** へ進み、認証・認可・トランザクション・セキュリティ拒否ログを業務 API へ接続しましょう。
- **[リバースプロキシ信頼解決とセキュリティヘッダー](../http-hardening.md)** でセキュリティヘッダー・CORS・Cookie CSRF 保護を構成できます。
