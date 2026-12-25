---
title: エンティティ拡張プロパティ（domain.ExtraProperties）
sidebar_label: 拡張プロパティ
description: 外部依存ゼロの ExtraProperties・HasExtraProperties・ExtensionManager を使い、組み込みモジュールを改変せずカスタム項目と検証を宣言的に拡張します。
---

> **関連トピック**：マルチサービスガイドから分離されました。テナント別 DB ルーティングについては [テナント別独立 DB とハイブリッドルーティング](../platform/multi-service-and-tenant-db.md) を参照してください。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `domain.ExtraProperties`／`ExtensionManager` を追加しました。`v0.5.1` では `ExtraProperties` の数値／`NaN` 検証を修正しました。
:::

## エンティティ拡張プロパティ（`domain.ExtraProperties`）

外部依存ゼロの `domain` パッケージに `ExtraProperties`・`HasExtraProperties`・`ExtensionManager` を追加しました。組み込みモジュールのソースコードを改変することなく、ホストアプリ側から宣言的にカスタム項目とバリデーションを拡張できます。

```go
package example

import "github.com/pangolin-framework/pangolin/domain"

func registerCustomerFields(mgr *domain.ExtensionManager) error {
	return mgr.Register("customer", domain.PropertyDefinition{
		Name:        "tax_id",
		Type:        domain.PropString,
		Required:    true,
		ExposeInAPI: true,
	})
}
```
