---
title: テナント別独立 DB とハイブリッドルーティング（persistence/tenantdb）
sidebar_label: テナント別 DB
description: エンベロープ暗号化 DSN カタログ、有界 PoolCache、重複排除マイグレーション＆シード、厳格専用モード対応のハイブリッドルーティング。
---

> **ページ分割のご案内**：従来このページに含まれていた他の 3 トピックは独立ページへ分離されました——[サービス間 Context 伝播（`transport/http/propagation`）](../security/http-propagation.md)、[動的定義ストア（`platform/definitions`）](dynamic-definitions.md)、[拡張プロパティ（`domain.ExtraProperties`）](../domain/extra-properties.md)。

:::tip[New in v0.5.0 · Updated in v0.5.1 · v0.8.0]
`v0.5.0` では `persistence/tenantdb`（マイグレーション `4800008_tenant_databases.sql`）を追加し、モジュラーモノリスからテナント別 DB 構成への段階的移行を支援します。`v0.5.1` ではパッチマイグレーション `4800014_tenantdb_v051.sql`（MySQL 大文字小文字区別照合順序）を追加し、`NewRoutingManager` の入れ子 `Required` と `leasedTx` デッドロック／フック転送を修正しました。`v0.8.0` 以降では `RequireDedicated: true` による厳格専用モードにも対応しています。
:::

## ハイブリッド Per-Tenant データベースルーティング（`persistence/tenantdb`）

一般テナントは共有 DB を使いつつ重要顧客には専用 DB を割り当てるハイブリッド SaaS 構成向けに、`persistence/uow` へ後方互換の `ResourceResolver` と `NewRoutingManager` を追加し、`persistence/tenantdb` を提供します：

- **エンベロープ暗号化 DSN カタログ**：テナント専用 DSN は `security/keyring` で暗号化して `4800008_tenant_databases.sql`／`4800014_tenantdb_v051.sql` に保存し、ログや API へ平文を露出しません。
- **有界コネクションプールキャッシュ（`PoolCache`）**：LRU 上限と `IdleTTL` 回収を備え、実行中トランザクションを抱えるプールの誤クローズを防ぎます。
- **重複排除マイグレーション＆シードと厳格専用モード**：`MigrateAll` と `SeedAll` が DSN 単位で重複排除し、共有 DB と全専用テナント DB を一括更新します。`v0.8.0` 以降は `RouterConfig.RequireDedicated: true` を設定することで、専用 DB 未登録のテナントを共有プールへフォールバックせず fail-closed で拒否できます。

```go
package example

import (
	"time"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/tenantdb"
	tdbstore "github.com/pangolin-framework/pangolin/persistence/tenantdb/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func wireTenantRouter(
	store *tdbstore.Store,
	shared dbport.Resource,
	enc keyring.EnvelopeEncryptor,
	cache *tenantdb.PoolCache,
) (uow.UnitOfWorkManager, error) {
	router, err := tenantdb.NewTenantResourceRouter(tenantdb.RouterConfig{
		DefaultResource: shared,
		DefaultDriver:   dbport.EnginePostgres,
		Store:           store,
		Encryptor:       enc,
		Cache:           cache,
	})
	if err != nil {
		return nil, err
	}
	return uow.NewRoutingManager(router, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 4,
	})
}
```
