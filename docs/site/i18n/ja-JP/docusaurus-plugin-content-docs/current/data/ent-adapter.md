---
title: オプションの persistence/ent アダプタ
sidebar_label: Ent アダプタ
description: 独立 Go サブモジュールとして Ent SQL クライアントを panGOlin の UOW と database.Dialect に接続し、トランザクション境界と読み書き振り分けを維持します。
---

:::tip[New in v0.9.0]
本ページでは **v0.9.0** で追加された独立 Go サブモジュール **`github.com/pangolin-framework/pangolin/persistence/ent`** を解説します（既定の `pangolin new` コア依存には含まれません。テストは Ent `v0.14.6` を使用）。
:::

## 独立サブモジュールのインストール

`persistence/ent` は独自の `go.mod` を持ち、`entgo.io/ent` をコアモジュール `github.com/pangolin-framework/pangolin` から隔離しています。Ent を採用する場合のみ導入してください（以下は最新の公開済み正式リリースタグです）：

```bash
go get github.com/pangolin-framework/pangolin/persistence/ent@v0.11.1
```

## コア契約と UOW 境界

- **ステートレスな共有ドライバ**：`adapter.NewDriver(resource.Dialect())` で `*adapter.Driver` を生成します（アプリが生成した `ent` クライアントと衝突しないよう `adapter` 別名を推奨）。**PostgreSQL・MySQL・SQLite** に対応し、`NewDriver` は接続を開かず、`Close()` もプールを閉じません。
- **UOW 境界の強制**：クエリ・書き込み・`client.Tx(ctx)` には必ず `Within` コールバックの `context.Context` を渡してください。UOW 外の呼び出しは `UOW_REQUIRED` を返します。
- **`Required` トランザクション意味論**：`client.Tx(ctx)` は現在のトランザクション UOW に参加します。内側の `Commit()` はルートをコミットせず、内側の `Rollback()` はルートを rollback-only に設定します。セーブポイントは非対応で、異なる UOW や goroutine 間で同一トランザクションを再利用しないでください。
- **読み書き意図の自動振り分け**：標準の単一 Ent `SELECT` は `Executor.Query` に、それ以外（`RETURNING`・CTE・ロック読み取り `FOR UPDATE` / `FOR SHARE` / `FOR NO KEY UPDATE` / `FOR KEY SHARE` / `LOCK IN SHARE MODE` および未知形式）は保守的に `Executor.QueryWrite`（書込可能 UOW が必須）に振り分けられます。MySQL の自動採番 ID は `Exec` 結果から取得されます。
- **列メタデータとカーソル**：内蔵カーソルは `database.ColumnRows.Columns()` を実装します。`database.ColumnTypeRows` は任意能力です（ネイティブ `pgx` は `database/sql` の列型を提供しないため `ErrMetadata` を返します）。読み終えた rows は必ず閉じてエラーを確認してください。

> **適用境界**：`readQuery` は信頼できる Ent 生成 SQL を対象としており SQL サンドボックスではありません。複雑な手書き SQL は `database.Current(ctx)` で読み書き意図を明示してください。SQLite で同一接続プールの祖先 UOW が既に書き込んでいる場合、書込可能な `RequiresNew` は `UOW_SQLITE_WRITER_CONFLICT` を返します。共通ロールバックが必要な場合は `Required` を使用してください。マイグレーションはデプロイ時に別途実行します。

## 使い方

以下は `label` フィールドを持つ `Item` エンティティの `ent` クライアントが生成済みである前提の例です：

```go
// docs:no-compile
package main

import (
	"context"

	adapter "github.com/pangolin-framework/pangolin/persistence/ent"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	// "example.com/myapp/ent" // アプリで生成した Ent クライアント
)

func runWithEnt(ctx context.Context, bound context.Context, resource database.Resource, manager uow.UnitOfWorkManager) error {
	drv, err := adapter.NewDriver(resource.Dialect())
	if err != nil {
		return err
	}
	client := ent.NewClient(ent.Driver(drv))
	defer client.Close()

	return manager.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		item, err := client.Item.Create().SetLabel("book").Save(txCtx)
		if err != nil {
			return err
		}
		_, err = client.Item.Get(txCtx, item.ID)
		return err
	})
}
```

## 次のステップ

- 中立データアクセスと他アダプタを比較する：**[中立データアクセスと DB 選択](database.md)**・**[Bob アダプタ](bob-adapter.md)**。
- トランザクション伝播（`Required` / `RequiresNew`）と完了フックを確認する：**[トランザクションと Unit of Work](unit-of-work.md)**。
