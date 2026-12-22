---
title: 採番シーケンスとオドメーター発番（Sequence & SerialNumber）
sidebar_label: 採番とシーケンス
description: 3 データベース対応のアトミック採番カウンタ、コード定義の静的フォーマッタ、および OverflowTiers と無停止拡張を備えたテナント設定可能な混合基数オドメーター発番モジュール。
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `platform/sequence`（マイグレーション `4800002_sequence.sql`）、`modules/serialnumber`、および管理 API `modules/serialnumber/http` を新規サードパーティ依存ゼロで追加し、PostgreSQL・MySQL 8.4・SQLite に対応します。`v0.5.1` ではパッチマイグレーション `4800009_sequence_v051.sql`（PostgreSQL Host 層 RLS および MySQL 大文字小文字区別照合順序）を追加し、可変幅カスタム文字盤の静的単射性証明、バックトラック `Start` 解析、長さプレフィックス付き `CounterKey`、96-bit `StructureHash`、3 DB `int64` オーバーフロー保護、MySQL 単一文デッドロック回避、`PermissionManageGlobal` 権限およびページネーション境界チェックを強化しました。
:::

## レイヤ 1：3 DB アトミックカウンタと静的コード生成（`platform/sequence`）

`platform/sequence` は呼び出し元の UOW トランザクションと一体でコミット／ロールバックされる単調増加カウンタを提供します：

- **3 DB でのアトミック採番とオーバーフロー保護**：PostgreSQL と SQLite は単一 SQL `INSERT ... ON CONFLICT DO UPDATE ... WHERE value <= ? RETURNING`（SQLite はさらに `typeof(value) = 'integer'` を検証し浮動小数点昇格を防止）を実行し、MySQL 8.4 は単一 SQL `INSERT ... ON DUPLICATE KEY UPDATE value = IF(value <= ?, LAST_INSERT_ID(value + ?), ...)` に続けて同一 UOW トランザクション接続上で `SELECT CAST(LAST_INSERT_ID() AS SIGNED)` を読み取り InnoDB 1213 デッドロックを回避しつつロールバック時に番号を回収し、`int64` 上限到達時は一貫して `sequence.ErrOverflow` を返します。
- **単発およびバッチ採番**：`Next`、`NextBatch`（テナント分離）、`NextBatchHost`（Host レベルのバッチ）をサポートします。
- **コード定義フォーマッタ（`CodeGenerator`）**：`Define` で `M-{yyyy}-{seq:4}` のようなテンプレートを登録し、最も細かい日付トークン（`{yyyy}`／`{MM}`／`{dd}`）からリセット期間を自動推導します。`platform/i18n.Manager.ResolveTenantTimezone` に基づきテナントのタイムゾーンで期間を切り替え、桁あふれ時は `OverflowWiden` または `OverflowReject` を選択可能です。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/sequence"
)

func nextMemberCode(ctx context.Context, store *sequence.Store) (string, error) {
	gen, err := sequence.NewCodeGenerator(store)
	if err != nil {
		return "", err
	}
	if err := gen.Define(
		"member-code",
		"M-{yyyy}-{seq:4}",
		sequence.WithOverflow(sequence.OverflowReject),
	); err != nil {
		return "", err
	}
	return gen.Next(ctx, "member-code")
}
```

## レイヤ 2：テナント設定可能なオドメーター発番（`modules/serialnumber`）

`modules/serialnumber` によりテナントは帳票番号ルールを自由に組み立てられ、定義は `platform/settings` にフラット保存されます（Host G 層／Tenant T 層でツリー丸ごと上書き、新規テーブル不要）：

- **構造化セグメント（`Segment`）**：`literal`、`date`、`field`（`CodeSet` 列挙と `ContextValue` コンテキスト値）、`disk`（`digit` 数字・`alpha` 英字・`custom` カスタム文字盤）に対応し、キー順不同・大文字小文字非依存の camelCase JSON デシリアライズをサポートします。
- **混合基数オドメーターエンジン**：区切り文字を挟む複数の文字盤を単一の `int64` カウンタへ一対一対応させ、コンパイル時に層内文字盤の単射性検証（可変幅カスタム記号の連結衝突を防止）、動的計画法による `Start` 開始値解析、および D7 日付階層ガードを実行します。
- **多層 `OverflowTiers` と静的排他証明**：主空間が枯渇すると次のオーバーフロー層（同幅・異幅対応）へ自動移行します。構築時に全層の出力集合が互いに素であることを静的証明し、24 文字（96-bit）`StructureHash` + `TierEpoch` と長さプレフィックス付き `CounterKey` により、稼働中の末尾オーバーフロー層追加でもカウンタリセット不要です（既存 `OverflowTiers` の変更／縮小時は `TierEpoch` が増加して新規カウンタ空間になるため、期間切替時に実施し業務テーブルの `UNIQUE` 制約と併用してください）。
- **一意性範囲と `v0.5.0` からの移行**：発番の一意性は各 `(tenant, dispenser, period, counter-key)` 空間内で保証されます。異なる `ContextValue.Key` 間で表示文字列の一意性が必要な場合は `Key ↔ Text` の 1 対 1 対応と業務テーブルの `UNIQUE` 制約を設けてください。`v0.5.0` から直接アップグレードする既存 DB は書き込み停止ウィンドウ内で `serialnumber.DetectLegacyV050Counters` と `serialnumber.MigrateV050CountersStrict`（`v0.8.0` 追加、`V050MigrationOptions{DryRun: true, Strict: true}` と PostgreSQL `BYPASSRLS` 事前検証付き。従来の `MigrateV050Counters` も維持）を実行して旧 8-hex 高水位を移行してください。
- **容量警告と管理 HTTP API**：使用率が閾値を超えると同一トランザクションで `CapacityWarningEvent` を発行し、`modules/serialnumber/http` が `/serial-numbers/catalog`、`/serial-numbers/sources/{source}/values`、`/serial-numbers/validate`、`/serial-numbers/dispensers[/{name}]` を提供します。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func dispenseOrderNumber(ctx context.Context, svc *serialnumber.Service, inputs map[string]string) (string, error) {
	return svc.Next(ctx, "sales-order", inputs)
}

func mountSerialNumberRoutes(svc *serialnumber.Service, auth policy.Authorizer) (*snhttp.Handler, error) {
	return snhttp.NewHandler(svc, auth)
}
```
