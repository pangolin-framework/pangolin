---
title: API Key 認証（modules/apikey）
sidebar_label: API Key 認証
description: panGOlin の modules/apikey を完全解説：3DB マイグレーション、identity.Pipeline と X-API-Key 抽出器の接続、Authorizer による作成者権限上限の適用、ゼロダウンタイム輪換、即時失効フック、期限通知ジョブ。
---

> **アーキテクチャ上の位置づけ**：`外部システム / CI / Webhook（X-API-Key: pgak_...）→` **`[ modules/apikey（Verifier + 権限シーリング Authorizer）]`** `→ PrincipalService として業務 Endpoints へ`
>
> **前提のおすすめ**：先に[組み込み認証モジュール概要](overview.md)と[認可とリソースポリシー](../authorization.mdx)をお読みください。

:::tip[New in v0.3.0]
`modules/apikey` と `modules/apikey/database` は **v0.3.0** で追加されたシステム間（S2S）認証モジュールです。100% Go 標準ライブラリ実装で **PostgreSQL・MySQL 8.4・SQLite** に対応しています。
:::

## なぜ外部システムに人間アカウントのパスワードや長命 JWT を使わせてはいけないのか？

1. **権限範囲が広すぎる**：人間アカウントの資格情報が漏えいすると、その担当者が持つすべての権限が乗っ取られます。
2. **監査と独立失効が容易**：外部システムには独立した `PrincipalService`（ID 形式 `apikey:<id>`）が割り当てられ、他の人間ユーザーに影響せず単独で輪換・失効できます。
3. **権限昇格（Privilege Escalation）の防止**：`modules/apikey` は発行時に作成者自身が要求権限をすべて保持しているかを検査し、未保有権限の付与を `ErrPermissionEscalation` で即拒否します。

---

## ステップ 1：マイグレーション（`4500001_apikey.sql`）と権限定義の登録

```go title="API Key マイグレーション適用と apikeys.read / apikeys.manage 登録 ✅"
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

## ステップ 2：`apikey.Service` を `identity.Pipeline` と `Authorizer` へ接続する

`*apikey.Service` は **`security/identity.Verifier`** を直接実装しており、権限上限を強制する **`Authorizer(base)`** ラッパーも提供します：

```go title="完全接続：Store → Service → Pipeline → X-API-Key 抽出器 → 権限シーリング Authorizer ✅"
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
) (*apikey.Service, *secid.Pipeline, policy.Authorizer, transport.CredentialExtractor, error) {
	// 1. 3DB 対応 Store を作成
	store, err := apikeydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 2. 失効・期限通知フック付きで API Key Service を作成
	svc, err := apikey.NewService(apikey.Config{
		Store: store,
		OnRevoked: func(ctx context.Context, target scope.ScopeRef, keyID string) {
			// 例：modules/realtime のアクティブ接続を即座に切断
			slog.Info("api key revoked", "tenant", target.TenantID, "key_id", keyID)
		},
		OnExpiring: func(ctx context.Context, k apikey.APIKey) error {
			// 例：管理者へメール／Webhook 通知
			slog.Info("api key expiring soon", "key_id", k.ID, "name", k.Name, "expires_at", k.ExpiresAt)
			return nil
		},
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 3. JWT Verifier と並べて svc を直接 identity.Pipeline へ登録
	pipe, err := secid.NewPipeline(jwtVerifier, svc)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 4. X-API-Key 抽出器を定義し、OneCredential で 1 リクエスト最大 1 資格情報を強制
	apiKeyExtractor := func(r *http.Request) (secid.Credential, bool, error) {
		raw := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if raw == "" {
			return secid.Credential{}, false, nil
		}
		return secid.Credential{Kind: secid.APIKeyKind, Value: raw}, true, nil
	}
	creds := transport.OneCredential(transport.BearerCredentials(), apiKeyExtractor)

	// 5. 最重要：既存の Authorizer を svc.Authorizer でラップ！
	//    - API Key（PrincipalService, "apikey:<id>"）はその鍵に付与された権限内のみ許可；
	//    - 人間ユーザーはそのまま baseAuthz へ委譲。
	wrappedAuthz := svc.Authorizer(baseAuthz)

	return svc, pipe, wrappedAuthz, creds, nil
}
```

---

## ステップ 3：API Key の発行（作成者権限上限チェック）

```go title="作成者の権限上限を超えない API Key を発行 ✅"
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
	// 注意：issued.Secret（pgak_<8hex>_<random>）はこの 1 回だけ返却され、DB には SHA-256 ハッシュのみ保存！
	return issued, err
}
```

---

## ステップ 4：輪換・失効・期限通知ジョブ

```go title="ゼロダウンタイム輪換・即時失効・期限リマインダージョブ ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// 1. ゼロダウンタイム輪換：新しい秘密を発行しつつ、旧秘密を 2 時間の猶予期間だけ有効維持
func rotateAPIKey(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, keyID string) (apikey.IssuedKey, error) {
	return svc.Rotate(ctx, authz, keyID, 2*time.Hour)
}

// 2. 漏えい疑い・廃止時に即時失効（OnRevoked フックを同時発火）
func revokeAPIKey(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, keyID string) error {
	return svc.Revoke(ctx, authz, keyID)
}

// 3. 7 日以内に期限切れとなる鍵を定期スキャン（expiry_notified_at で重複通知を防止）
func notifyExpiringKeysJob(ctx context.Context, svc *apikey.Service, target scope.ScopeRef) error {
	_, err := svc.NotifyExpiring(ctx, target, 7*24*time.Hour)
	return err
}
```

---

## よくある落とし穴

- **❌ 落とし穴：`apiKeySvc` を `identity.Pipeline` に入れたのに `apiKeySvc.Authorizer(baseAuthz)` でラップし忘れる**
  ラップし忘れると、API Key は認証を通過しても `baseAuthz` が鍵固有の `Permissions` を参照できず正しく認可されません。必ず `svc.Authorizer(baseAuthz)` を通してください。
- **❌ 落とし穴：同一リクエストに `Authorization: Bearer ...` と `X-API-Key: ...` を両方送る**
  `transport.OneCredential` は fail-closed 設計のため `ErrAmbiguousCredential`（401）で即拒否します。
- **❌ 落とし穴：平文シークレットをログに出したり、一覧 API で再表示しようとする**
  `APIKey.SecretHash` と `PrevSecretHash` は `json:"-"` が付いており、一覧では識別用の `Prefix`（例：`pgak_a1b2c3d4`）のみ表示します。

## 次のステップ

- CLI ツールやデスクトップ向けにパスワードレスの Ed25519 公開鍵認証を組みたい場合は **[公開鍵アウトオブバンド認証（`modules/pubkeyauth`）](pubkey-auth.md)** へ進みましょう。
