---
title: 動的定義ストア（platform/definitions）
sidebar_label: 動的定義ストア
description: 複数サービスがプラットフォーム DB を共有する際、ServiceName 名前空間ごとに権限・設定・機能フラグ・多言語定義を分離して永続化します。
---

> **関連トピック**：マルチサービスガイドから分離されました。テナント別 DB ルーティングについては [テナント別独立 DB とハイブリッドルーティング](multi-service-and-tenant-db.md) を参照してください。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `platform/definitions`（マイグレーション `4800007_dynamic_definitions.sql`）を追加しました。`v0.5.1` ではパッチマイグレーション `4800013_definitions_v051.sql`（MySQL 大文字小文字区別照合順序）を追加し、ネイティブ原子的 UPSERT へ切り替えました。
:::

## 動的定義ストア（`platform/definitions`）

複数サービスがプラットフォーム DB や統合管理画面を共有する際、`platform/definitions` は各サービスの権限・設定・機能フラグ・多言語定義を `Publisher.PublishNamespace` により `ServiceName` 名前空間ごとに分離して永続化します。コンテンツハッシュ比較により変更のない再起動時の不要な書き込みを回避し、`CompositeDefinitionReader` でサービス横断の参照を集約できます。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/definitions"
	defdb "github.com/pangolin-framework/pangolin/platform/definitions/database"
)

func syncDefinitions(ctx context.Context, store *defdb.Store, bundle definitions.Bundle) (definitions.PublishResult, error) {
	pub, err := definitions.NewPublisher(store, nil)
	if err != nil {
		return definitions.PublishResult{}, err
	}
	return pub.PublishNamespace(ctx, "orders-api", bundle)
}
```
