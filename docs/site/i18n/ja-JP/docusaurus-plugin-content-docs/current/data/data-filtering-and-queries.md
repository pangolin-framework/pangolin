---
title: 型安全な DataFilter とクエリ構築
sidebar_label: フィルタとクエリ構築
description: ジェネリック persistence/datafilter による論理削除・カスタムフィルタ制御と、EntityMeta[T] を使った方言中立クエリ・楽観更新・論理削除 SQL の構築。
---

:::tip[New in v0.2.0]
このページは **v0.2.0** で追加された新機能です（`v0.1.0` には含まれません）。
:::

> **前提ガイド**：`domain` 能力インターフェース、`database.EntityMeta[T]` の全体像、`database.DialectFromConfig` については先に [Entity-First と設定駆動の DB 可搬性](entity-first.md) を参照してください。本ページでは **DataFilter 制御** と **クエリ／書き込みビルダー API** に絞って解説します。

## 1. ジェネリック `persistence/datafilter`

`persistence/datafilter` は `kernel/ambient` の不変 Copy-on-Write チェーン上で業務フィルタを管理し、**Go のインターフェース型そのものをキーとして使用**するため、文字列名の打ち間違いや不整合をコンパイル時に排除できます：

```go
package catalog

import (
	"context"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
)

// 管理画面クエリ：狭いスコープだけ論理削除フィルタを無効化し、終了時に自動復元
func listIncludingDeleted(ctx context.Context, listFn func(context.Context) error) error {
	return datafilter.Disable[domain.SoftDeleteEntity](ctx, listFn)
}

// カスタム業務フィルタ：インターフェースを定義するだけで文字列登録は不要
type ActiveOnly interface {
	IsActive() bool
}

func includeInactive(ctx context.Context, fn func(context.Context) error) error {
	return datafilter.Disable[ActiveOnly](ctx, fn)
}

func isActiveFilterOn(ctx context.Context) bool {
	return datafilter.IsEnabled[ActiveOnly](ctx)
}
```

- **利用可能な関数**：`IsEnabled[F](ctx)`、`Disable[F](ctx, fn)`、`Enable[F](ctx, fn)`、および派生 context を返す `WithDisabled[F](ctx)`、`WithEnabled[F](ctx)`。
- **デフォルト有効**：明示的に無効化しない限り、すべての業務フィルタは有効（`IsEnabled[F](ctx) == true`）として評価されます。
- **セキュリティ境界は無効化不可**：Tenant / Scope 分離は `datafilter` に公開されません。`any` や `scope.ScopeRef`、`database.Owner` などのセキュリティ型に対して `Disable` / `WithDisabled` を呼ぶと、必ず fail-closed で `ErrProtectedFilter` を返します。

---

## 2. `EntityMeta[T]` による流暢なクエリ構築

パッケージトップレベルで宣言した `bookMeta`（[Entity-First](entity-first.md#3-databaseentitymetat-を一度だけ宣言する) 参照）に対し、`Select`、`Where`、`OrderBy`、`Page`、`Build(ctx, dialect)` を連鎖させます：

- **論理削除条件の自動付与**：`T` が `domain.SoftDeleteEntity` を実装し、`datafilter.IsEnabled[domain.SoftDeleteEntity](ctx)` が真の場合、自動で `deleted_at IS NULL` を付与します。
- **ソート許可リスト**：`OrderBy` は `AllowedSorts` に登録された論理キーのみを受け付け、SQL インジェクションを防ぎます。
- **方言中立出力**：同じビルダーコードから、渡された `dialect` に応じて PostgreSQL / MySQL / SQLite 用の SQL を生成します。

```go
package catalog

import (
	"context"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

type Book struct {
	ID     string
	Title  string
	Status string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

var bookMeta = database.MustEntityMeta[*Book](database.EntityConfig{
	Table:        "books",
	Alias:        "b",
	AllowedSorts: map[string]string{"title": "title"},
})

func buildListBooksSQL(ctx context.Context, dialect database.Dialect, status string) (string, []any, error) {
	return bookMeta.Select("id", "title", "version").
		Where(func(w *database.WhereBuilder) {
			w.Eq("status", status)
		}).
		OrderBy("title", false).
		Page(20, 0).
		Build(ctx, dialect)
}

func buildCountBooksSQL(ctx context.Context, dialect database.Dialect, status string) (string, []any, error) {
	return bookMeta.BuildCount(ctx, dialect, func(w *database.WhereBuilder) {
		w.Eq("status", status)
	})
}
```

---

## 3. 挿入・楽観ロック更新・論理削除ビルダー

`EntityMeta[T]` は方言中立の書き込み SQL ビルダーも提供します：

- **`BuildInsert(dialect, cols, vals)`** / **`BuildInsertIgnore(dialect, cols, vals)`**：通常挿入および 3 エンジン対応の冪等挿入（`ON CONFLICT DO NOTHING` / `INSERT IGNORE` / `INSERT OR IGNORE`）を生成します。
- **`BuildOptimisticUpdate(ctx, dialect, sets, whereFn, expectedVersion)`**：`domain.VersionedEntity` に対して `expectedVersion <= 0` を拒否（`domain.ErrInvalidVersion`）し、`WHERE version = ?` と `version = version + 1` を自動付与します。
- **`BuildSoftDelete(ctx, dialect, whereFn, deletedAt, deletedBy)`**：未削除の行のみを対象に UTC の `deleted_at` / `deleted_by` を書き込みます。

---

## 4. 上限付き Offset と Keyset Cursor ページング

- `QuerySpec` と `EntityMeta[T]` は既定上限 `DefaultMaxOffset = 10000`（`MaxOffset` で調整可）を強制します。深いページでは `WhereBuilder.KeysetAfter(bounds...)` または `EntitySelect.After(bounds...)` による辞書順 Keyset を利用してください。
- `KeysetAfter` は `Offset > 0` と排他で、先頭 `OrderBy` 接頭辞および `AllowedSorts` の検証を受けます。`time.Time` 値は `TimestampParam` で 3 DB 共通の順序へ自動変換されます。
- 契約全体・Cursor リプレイ防止・ゼロリフレクション DTO 変換・`TypedQueryEndpoint` の詳細は [統一ページング契約・Keyset SQL・型付き Query DTO](paging-and-dto.md) を参照してください。
