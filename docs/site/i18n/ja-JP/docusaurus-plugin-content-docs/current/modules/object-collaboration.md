---
title: オブジェクト協調：外部メタデータ・チェックアウトロック・共有リンク v2
sidebar_label: オブジェクト協業
description: modules/objectmetadata、modules/objectlocking、modules/sharelink v2 で多相業務オブジェクトに非侵襲の協調機能を追加します。
---

# オブジェクト協調：外部メタデータ・チェックアウトロック・共有リンク v2

v0.11.0 では、既存の集約テーブル構造や楽観ロック版数を変更せず、多相文字列 ID（`object_type` + `object_id`）に付与できる 3 つの任意モジュールを追加します。

## 1. 外部メタデータ（`modules/objectmetadata`、マイグレーション `4960004`）

- 起動時に `objectmetadata.NewRegistry()` へ名前空間と型付きキー（`KindString`・`KindInt`・`KindBool`・`KindRFC3339`・`KindEnum`）を登録し、`Seal()` で凍結します。
- 外部キーを持たず、対象集約の `version` や `updated_at` を更新しません。`BatchLookup`・`GetUsage`・`PurgeOrphans` を備えます。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/modules/objectmetadata"
)

func buildRegistry() (*objectmetadata.Registry, error) {
	reg := objectmetadata.NewRegistry()
	if err := reg.Register(objectmetadata.NamespaceDefinition{
		Namespace: "erp.doc",
		AppliesTo: []string{"invoice"},
		Keys: map[string]objectmetadata.KeyDefinition{
			"cost_center": {Kind: objectmetadata.KindString, MaxLength: 64},
		},
	}); err != nil {
		return nil, err
	}
	return reg, reg.Seal()
}
```

## 2. チェックアウトロック（`modules/objectlocking`、マイグレーション `4960005`）

- 使い切り `LockToken`（接頭辞 `lkt_`）の SHA-256 ハッシュのみを永続化します。
- `objectlocking.WithToken(ctx, token)` でリクエスト単位に伝播し、`uow.Detach(ctx)` で自動消去されます。
- `domain/lockable.go` および `modules/objectversioning/objectlocking` と連携し、監査付きの強制解除（`ForceBreak`）に対応します。

## 3. 共有リンク v2（`modules/sharelink`、マイグレーション `4960006`）

- 短縮コードハッシュ検索（`SetShortCodeHash` / `GetByShortCodeHash`）、組織連携ブリッジ（`modules/sharelink/organization`）、`transport/http/propagation` での検証済み共有クレーム伝播を追加しました。
