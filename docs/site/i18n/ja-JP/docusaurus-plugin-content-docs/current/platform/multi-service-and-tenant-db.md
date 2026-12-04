---
title: マルチサービス展開・動的定義ストア・テナント専用 DB
description: 署名付きサービス間 Context 伝播、サービス名前空間分離の動的定義ストア、ハイブリッド Per-Tenant データベースルーティング、および非侵襲エンティティ拡張（ExtraProperties）。
---

:::tip[New in v0.5.0]
`v0.5.0` では `transport/http/propagation`、`platform/definitions`（マイグレーション `4800007_dynamic_definitions.sql`）、`persistence/tenantdb`（マイグレーション `4800008_tenant_databases.sql`）、および `domain.ExtraProperties`／`ExtensionManager` を追加し、モジュラーモノリスからマルチサービス・テナント別 DB 構成への段階的移行を支援します。
:::

## 1. 署名付きサービス間 Context 伝播（`transport/http/propagation`）

サービス分割後、上流サービスは `propagation.NewRoundTripper` で HTTP クライアントをラップし、現在の `identity`（管理者なりすまし `Actor` 含む）・`scope`・`i18n`・`observability` トレース情報を `security/keyring`（`HS256`／`EdDSA`）で署名した `X-Pangolin-Context` ヘッダとして送信します。下流サービスは `propagation.Middleware` で署名・60 秒 TTL・クロックスキュー・呼び出し元許可リストを検証したうえで信頼できるコンテキストを復元します。

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func newInternalClient(ring keyring.KeyRing) *http.Client {
	return &http.Client{
		Transport: propagation.NewRoundTripper(http.DefaultTransport, propagation.Config{
			KeyRing:    ring,
			ServiceID:  "orders-api",
			KeyPurpose: "internal-context",
		}),
	}
}
```

## 2. 動的定義ストア（`platform/definitions`）

複数サービスがプラットフォーム DB や統合管理画面を共有する際、`platform/definitions` は各サービスの権限・設定・機能フラグ・多言語定義を `ServiceName` 名前空間ごとに分離して永続化します。コンテンツハッシュ比較により変更のない再起動時の不要な書き込みを回避し、サービス間の上書き衝突を防止します。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
)

func syncDefinitions(ctx context.Context, store *defdb.Store, snap definitions.Snapshot) error {
	return definitions.NewSyncer(store).Sync(ctx, snap)
}
```

## 3. ハイブリッド Per-Tenant データベースルーティング（`persistence/tenantdb`）

一般テナントは共有 DB を使いつつ重要顧客には専用 DB を割り当てるハイブリッド SaaS 構成向けに、`persistence/uow` へ後方互換の `ResourceResolver` と `NewRoutingManager` を追加し、`persistence/tenantdb` を提供します：

- **エンベロープ暗号化 DSN カタログ**：テナント専用 DSN は `security/keyring` で暗号化して `4800008_tenant_databases.sql` に保存し、ログや API へ平文を露出しません。
- **有界コネクションプールキャッシュ（`PoolCache`）**：LRU 上限と `IdleTTL` 回収を備え、実行中トランザクションを抱えるプールの誤クローズを防ぎます。
- **重複排除マイグレーション＆シード**：`MigrateAll` と `SeedAll` が DSN 単位で重複排除し、共有 DB と全専用テナント DB を一括更新します。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func wireTenantRouter(store *tdbstore.Store, shared uow.Resource, cache *tenantdb.PoolCache) *uow.Manager {
	router := tenantdb.NewRouter(store, shared, cache)
	return uow.NewRoutingManager(router)
}
```

## 4. エンティティ拡張プロパティ（`domain.ExtraProperties`）

外部依存ゼロの `domain` パッケージに `ExtraProperties`・`HasExtraProperties`・`ExtensionManager` を追加しました。組み込みモジュールのソースコードを改変することなく、ホストアプリ側から宣言的にカスタム項目とバリデーションを拡張できます。

```go
package example

import "github.com/pangolin-framework/pangolin/domain"

func registerCustomerFields(mgr *domain.ExtensionManager) error {
	return mgr.Register("customer", domain.PropertySpec{
		Name:     "tax_id",
		Required: true,
	})
}
```
