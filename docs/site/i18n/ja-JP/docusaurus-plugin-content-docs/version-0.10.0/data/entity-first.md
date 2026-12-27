---
title: Entity-First と設定駆動の DB 可搬性
sidebar_label: Entity-First 設計
description: panGOlin v0.10.0 の中核データ設計原則：依存ゼロの domain 能力インターフェース、EntityMeta[T]、DialectFromConfig により、1 つのコードベースで PostgreSQL / MySQL / SQLite へ展開します。
---

:::tip[New in v0.2.0]
このページは **v0.2.0** で確立された中核設計原則と新機能を解説します（`v0.1.0` には含まれません）。
:::

エンタープライズ向け Go アプリケーションでよくある保守上の課題は、データベース固有の方言（PostgreSQL の `$1`・`ON CONFLICT`、MySQL の `` `...` ``・`INSERT IGNORE`、SQLite の `INSERT OR IGNORE`）が業務サービスやリポジトリ、Seed SQL に散在してしまうことです。顧客ごとに異なるデータベースエンジンを求められた途端、広範囲な書き換えが必要になり、論理削除や楽観ロックの抜け漏れを招きやすくなります。

`v0.2.0` では中立データアクセス層の上に **Entity-First・設定駆動のデータベース可搬性（Configuration-Driven Database Portability）** 原則を確立しました：

> **業務コード・リポジトリ・Seeder は常に強く型付けされた Domain Entity と能力インターフェースに対して記述し、DB 固有の方言 SQL を一切ハードコードしません。コードを 1 行も変更せず、起動時設定（例：`database.driver = postgres | mysql | sqlite`）の切り替えだけで複数エンジンへ柔軟にデプロイできます。**

---

## 1. レイヤー構成と連携モデル

```text
Domain 層（外部依存ゼロ）
  └─ 構造体に domain.Audited / domain.SoftDeletable / domain.Versioned を埋め込み
     ＋ 任意で domain.Validatable を実装
         │  AuditedEntity / SoftDeleteEntity / VersionedEntity を自動実装
         ▼
Metadata ブリッジ層（起動時に 1 回のみ型検査・行ごとのリフレクションなし）
  └─ database.MustEntityMeta[*Book](...)
     ＋ database.DialectFromConfig(cfg, "database.driver")
         │  プレースホルダ・識別子クォート・INSERT IGNORE・論理削除／バージョン保護を決定
         ▼
下流モジュールの自動連携（重複コード不要）
  ├─ persistence/datafilter  → ジェネリック型キー（SoftDeleteEntity / カスタムインターフェース）
  ├─ persistence/database    → Select / BuildCount / BuildInsert / BuildOptimisticUpdate / BuildSoftDelete
  ├─ persistence/seed        → seed.EnsureEntities[T, K]（不変条件検証・論理削除込み存在確認）
  ├─ persistence/bob         → 任意の QueryMod ブリッジ（ContextualSoftDeleteMod 等）
  └─ tools/archguard         → 静的ガードレール（SEED_NO_DIALECT_SQL / DATAFILTER_SOFT_DELETE_ESCAPE）
```

---

## 2. 依存ゼロの `domain` Mixin と Entity 能力インターフェース

`domain` パッケージは Go 標準ライブラリのみに依存します。標準 Mixin を埋め込むだけで対応する **Entity 能力インターフェース** を自動的に満たし、`datafilter`・`EntityMeta[T]`・`seed`・`bob` が型レベルで連携します：

| 埋め込み Mixin | 自動実装されるインターフェース | 組み込み不変条件 | 下流での自動連携 |
|---|---|---|---|
| `domain.Audited` | `domain.AuditedEntity` | `CreatedAt` / `CreatedBy` / `UpdatedAt` / `UpdatedBy`（UTC 正規化・ゼロ時刻拒否） | `domain.StampCreated` / `StampUpdated` |
| `domain.SoftDeletable` | `domain.SoftDeleteEntity` | `DeletedAt` / `DeletedBy`（`IsDeleted` / `StampDeleted` / `StampRestored`） | `EntityMeta[T]` が自動で `deleted_at IS NULL` を付与；`datafilter.Disable[domain.SoftDeleteEntity]` で制御可能；`seed.EnsureEntities` は重複確認時に自動で論理削除フィルタを無効化し誤復活を防止 |
| `domain.Versioned` | `domain.VersionedEntity` | `Version int64` は `InitialVersion = 1` 開始、`expected <= 0` を拒否（`ErrInvalidVersion`） | `EntityMeta[T].BuildOptimisticUpdate` がバージョン検証・インクリメントを強制；`seed.EnsureEntities` が未初期化の `Version <= 0` を拒否 |
| *（任意メソッド）* | `domain.Validatable` | `Validate() error` を実装 | 永続化前および `seed.EnsureEntities` 書き込み前に業務不変条件を自動検証 |

```go
package catalog

import (
	"errors"

	"github.com/pangolin-framework/pangolin/domain"
)

type Book struct {
	ID     string
	Title  string
	Status string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

func (b *Book) Validate() error {
	if b.Title == "" {
		return errors.New("catalog: book title is required")
	}
	return nil
}
```

---

## 3. `database.EntityMeta[T]` を一度だけ宣言する

リポジトリパッケージのトップレベルで不変な `EntityMeta[T]` を 1 回だけ宣言します：

- 初期化時に `reflect.TypeFor[T]()` で `domain.SoftDeleteEntity` / `domain.VersionedEntity` の実装有無を 1 回だけ判定します。
- **実行時の行ごとのリフレクションはゼロ**：キャッシュ済みフラグと明示的なカラム引数から SQL を組み立てるため、Go らしい高速性と型安全性を維持します。

```go
package catalog

import "github.com/pangolin-framework/pangolin/persistence/database"

var bookMeta = database.MustEntityMeta[*Book](database.EntityConfig{
	Table:        "books",
	Alias:        "b",
	AllowedSorts: map[string]string{"title": "title", "created_at": "created_at"},
})
```

---

## 4. 設定駆動による 3 大 SQL エンジンの切り替え

業務ロジックとリポジトリは中立の `database.Dialect` インターフェースのみを受け取り、Composition Root で `database.DialectFromConfig(cfg, "database.driver")` から方言を解決します：

| 設定値（`database.driver`） | エンジン | プレースホルダ | 識別子クォート | 冪等挿入（`BuildInsertIgnore`） | 一意制約違反の統一検知 |
|---|---|---|---|---|---|
| `postgres` / `postgresql` / `pgx` | PostgreSQL | `$1, $2` | `"col"` | `INSERT INTO ... ON CONFLICT DO NOTHING` | `database.IsUniqueViolation(err)`（SQLSTATE `23505`） |
| `mysql` / `mariadb` | MySQL | `?, ?` | `` `col` `` | `INSERT IGNORE INTO ...` | `database.IsUniqueViolation(err)`（Error `1062`） |
| `sqlite` / `sqlite3` | SQLite | `?, ?` | `` `col` `` | `INSERT OR IGNORE INTO ...` | `database.IsUniqueViolation(err)`（SQLite `2067` / `1555`） |

```go
package app

import (
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

func resolveDialect(cfg config.Reader) (database.Dialect, error) {
	// 設定ファイルや環境変数（例：APP_DATABASE__DRIVER=mysql）を変更するだけで、
	// 再コンパイルや業務コード修正なしに DB エンジンを切り替えられます。
	return database.DialectFromConfig(cfg, "database.driver")
}
```

> **実データベース結合テストの規律**：panGOlin フレームワーク自体では、DB 可搬性に関わる変更を SQL 文字列の単体テストのみで完了とはせず、実際の **PostgreSQL・MySQL・SQLite** に対する結合テストで検証します（`tests/portability/platform_integration_test.go` の `TestRealThreeDatabasesFullPlatformPortability` および `persistence/seed/portability_integration_test.go` の `TestRealThreeDatabasesConfigDrivenPortability` を参照）。

---

## 5. 全プラットフォーム基盤の 3 エンジン中立化マトリクス

業務層の `EntityMeta[T]`・`persistence/datafilter`・`persistence/seed` に加え、`v0.2.0` では panGOlin の全プラットフォーム基盤モジュールを `database.Dialect`・`Dialect.Table(schema, table)`・各パッケージの `MigrationsFor(engine)` で **PostgreSQL・MySQL・SQLite** に完全中立化しました（全モジュールとも実機 3 DB 結合テスト検証済み）：

| プラットフォームモジュール | 3 エンジン中立エントリポイント | マルチエンジンマイグレーション | PostgreSQL 専用版（後方互換維持） |
|---|---|---|---|
| **マイグレーション** | `migration.New(db, dialect, ...)` | `migration.ScopeMigrationsFor(engine)` | `migration.NewPostgres` |
| **テナント資格 Authority** | `tenancy/database.Authority` | `tenancy/database.MigrationsFor(engine)` | `tenancy/postgres.Authority` |
| **必須監査ログ** | `audit.NewRecorder(dialect)` | `audit.MigrationsFor(engine)` | `audit.Recorder{}`（既定 PG） |
| **コマンド冪等性** | `idempotency.New(Config{Dialect: dialect}, ...)` | `idempotency.MigrationsFor(engine)` | `Config{}`（既定 PG） |
| **Outbox / Inbox イベント** | `events/database.NewStore` + `events/database.Resource` | `events/database.MigrationsFor(engine)` | `events/postgres.NewBoundedStore`（PG GUC 許可スロット付） |
| **永続バックグラウンドジョブ** | `platform/jobs/database.NewStore` | `platform/jobs/database.MigrationsFor(engine)` | `platform/jobs/postgres.NewStore`（PG GUC 許可スロット付） |
| **組織ガバナンス（任意）** | `organization.StoreOptions{AuthorityDB, Dialect}` | `organization.MigrationsFor(engine)` | `StoreOptions{AuthorityPool}`（PG FORCE RLS・Trigger 付） |

> **スキーマ命名と誠実な能力申告**：
> - PostgreSQL は従来のマルチスキーマ命名（例：`"pangolin_events"."outbox"`）と `FORCE RLS` を維持し、MySQL / SQLite では `Dialect.Table` により単一 DB のフラットテーブル名（例：`` `pangolin_events_outbox` ``）へ自動マッピングされるため、追加の `CREATE DATABASE` や `ATTACH` 権限は不要です。
> - エンジン固有の保証差（MySQL / SQLite にネイティブ `FORCE RLS` が無い点や SQLite のトランザクション単位 ReadOnly 非対応など）は常に `database.Admit` で起動時に明示検査し、暗黙的なダウングレードは行いません。

---

## 6. 各下流ガイドへの導線

Entity-First の土台を押さえたうえで、各専用ページでは固有の API と運用手順を掘り下げます：

- **[型安全な DataFilter とクエリ構築](data-filtering-and-queries.md)**：ジェネリック `persistence/datafilter`（カスタムフィルタとセキュリティ境界保護）および `EntityMeta[T]` のクエリ／楽観更新／論理削除 API。
- **[データシーディングと `pangolin seed`](seeding.md)**：`seed.EnsureEntities[T, K]` と `seed.Runner` による Module DAG 順・マルチテナント対応の冪等シード実行。
- **[任意 `persistence/bob` アダプタ](bob-adapter.md)**：単一 DB プロジェクトで `stephenafamo/bob` の `QueryMod` を使う際に、`ContextualMods` で同一の Owner・フィルタ保護を保つ方法。
- **[アーキテクチャガードレール（`archguard`）とアンチパターン](../reference/archguard-and-anti-patterns.md)**：`SEED_NO_DIALECT_SQL`・`DATAFILTER_SOFT_DELETE_ESCAPE` により `go test` で方言 SQL 漏れや論理削除漏れを自動防止。

:::tip[New in v0.9.0]

イベント用の投影では ID、バージョン、テナント、Scope、業務項目を個別に確認します。新規作成用のコンストラクターはバージョンを初期化する場合があります。[価格の保存例](value-objects.md)を参照してください。 ロールバックとメモリ上の状態の関係は [Bookstore の例](../domain/snapshots.md)で確認できます。

:::
