---
title: 採番シーケンスとオドメーター発番（Sequence & SerialNumber）
description: 3 データベース対応のアトミック採番カウンタ、コード定義の静的フォーマッタ、および OverflowTiers と無停止拡張を備えたテナント設定可能な混合基数オドメーター発番モジュール。
---

:::tip[New in v0.5.0]
`v0.5.0` では `platform/sequence`（マイグレーション `4800002_sequence.sql`）、`modules/serialnumber`、および管理 API `modules/serialnumber/http` を新規サードパーティ依存ゼロで追加し、PostgreSQL・MySQL 8.4・SQLite に対応します。
:::

## レイヤ 1：3 DB アトミックカウンタと静的コード生成（`platform/sequence`）

`platform/sequence` は呼び出し元の UOW トランザクションと一体でコミット／ロールバックされる単調増加カウンタを提供します：

- **3 DB でのアトミック採番**：PostgreSQL と SQLite は単一 SQL `INSERT ... ON CONFLICT DO UPDATE ... RETURNING` を実行し、MySQL 8.4 はトランザクション内行ロックの `INSERT IGNORE` + `UPDATE` + `SELECT` で重複を防止しつつロールバック時に番号を回収します。
- **単発およびバッチ採番**：`Next`、`NextBatch`（テナント分離）、`NextBatchHost`（Host レベルのバッチ）をサポートします。
- **コード定義フォーマッタ（`CodeGenerator`）**：`M-{yyyy}-{seq:4}` のようなテンプレートから最も細かい日付トークン（`{yyyy}`／`{MM}`／`{dd}`）でリセット期間を自動推導し、`platform/i18n.Manager.ResolveTenantTimezone` に基づきテナントのタイムゾーンで期間を切り替えます。桁あふれ時は `OverflowWiden` または `OverflowReject` を選択可能です。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/sequence"
)

func nextMemberCode(ctx context.Context, store *sequence.Store) (string, error) {
	gen, err := sequence.NewCodeGenerator(store, sequence.CodeSpec{
		Key:      "member.code",
		Template: "M-{yyyy}-{seq:4}",
		Overflow: sequence.OverflowReject,
	})
	if err != nil {
		return "", err
	}
	return gen.Next(ctx)
}
```

## レイヤ 2：テナント設定可能なオドメーター発番（`modules/serialnumber`）

`modules/serialnumber` によりテナントは帳票番号ルールを自由に組み立てられ、定義は `platform/settings` にフラット保存されます（Host G 層／Tenant T 層でツリー丸ごと上書き、新規テーブル不要）：

- **構造化セグメント（`Segment`）**：`const`、`date`、`source`（`CodeSet` 列挙と `ContextValue` コンテキスト値）、`wheel`（数字・英字・カスタム文字盤）に対応し、キー順不同・大文字小文字非依存の camelCase JSON デシリアライズをサポートします。
- **混合基数オドメーターエンジン**：区切り文字を挟む複数の文字盤を単一の `int64` カウンタへ一対一対応させ、D7 日付階層ガードにより不正なリセット周期の組み合わせを防止します。
- **多層 `OverflowTiers` と静的排他証明**：主空間が枯渇すると次のオーバーフロー層（同幅・異幅対応）へ自動移行します。構築時に `O(m * |Σ|)` で全層の出力集合が互いに素であることを静的証明し、層間衝突を根絶します。`StructureHash` + `TierEpoch` により、稼働中の末尾オーバーフロー層追加でもカウンタリセット不要です。
- **容量警告と管理 HTTP API**：使用率が閾値を超えると同一トランザクションで `CapacityWarningEvent` を発行し、`modules/serialnumber/http` が `/serial-numbers/catalog`、`/serial-numbers/sources/{source}/values`、`/serial-numbers/validate`、`/serial-numbers/dispensers[/{name}]` を提供します。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
)

func dispenseOrderNumber(ctx context.Context, svc *serialnumber.Service, values map[string]string) (string, error) {
	res, err := svc.Dispense(ctx, "sales.order", values)
	if err != nil {
		return "", err
	}
	return res.Code, nil
}

func mountSerialNumberRoutes(svc *serialnumber.Service) *snhttp.Handler {
	return snhttp.NewHandler(svc)
}
```
