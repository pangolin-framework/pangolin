---
title: MySQL Adapter の組み立て
sidebar_label: MySQL
description: コンポジション層で go-sql-driver/mysql と中立 database.Resource を接続し、MySQL の機能境界とエンジン RLS がない環境での分離責務を理解します。
---

> **アーキテクチャ上の位置づけ**：`Composition Root (composition/mysql.go)` **`[ mysql.Open → database.Resource ]`** `→ uow.NewManager へ渡す`
>
> **前提知識の推奨**：先に[中立データアクセスとデータベース選択](database.md)を読み、`books/repository.go` と `NewDatabaseService` を準備しておいてください。

プロジェクトで既存の MySQL データベースを利用する必要がある場合、`persistence/mysql`（内部で `go-sql-driver/mysql` を使用）が PostgreSQL と同一の `database.Resource` 契約を提供するため、Application および中立 Repository のコードを一切書き換える必要はありません。

---

## 1. コンポジション端で MySQL Resource を構築する

以下の完全なファイルはアプリケーションの `composition/mysql.go` に配置できます（`dsn` は信頼できる起動設定またはシークレットサービスから取得する必要があります）。

```go
package composition

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/mysql"
)

// OpenMySQLResource は MySQL コネクションプールを生成し、中立な database.Resource とクリーンアップ関数を返します。
func OpenMySQLResource(ctx context.Context, dsn string) (database.Resource, func() error, error) {
	// ステップ 1：MySQL Adapter を開く（RequiresNew のネストトランザクションを支えるため、MaxOpen は最低 >= 2 が必要）。
	resource, err := mysql.Open(mysql.Config{DSN: dsn, MaxOpen: 4})
	if err != nil {
		return nil, nil, err
	}
	// ステップ 2：起動前に接続到達性を検証。失敗時は即座にプールをクローズし、両方のエラー原因を保持。
	if err = resource.Pool().PingContext(ctx); err != nil {
		return nil, nil, errors.Join(err, resource.Pool().Close())
	}
	return resource, resource.Pool().Close, nil
}
```

> **すでに既存の `*sql.DB` がある場合**：既存プロジェクトですでに `*sql.DB` を生成している場合は、そのまま `mysql.Wrap(db)` で `database.Resource` にラップできます。コネクションプールのクローズ責務は元の生成者に残るため、アプリの Drain と UOW クリーンアップ完了後に必ずクローズしてください。

---

## 2. MySQL の機能と安全分離の責務

### サポートされる項目
- 分離レベル：`uow.ReadCommitted`、`uow.RepeatableRead`、`uow.Serializable`。
- エンジン級読み取り専用トランザクション（`ReadOnly`）および独立コネクションによる `RequiresNew`。
- `Dialect.Placeholder(n)` が自動で `?` を生成するため、Repository 側でのエンジン分岐は不要。

### 注意すべき境界（PostgreSQL との中核的な違い）

1. **エンジン級 RLS がない**：MySQL には PostgreSQL の Row-Level Security がありません。そのためデータ分離は**完全に以下に依存します**：
   - すべての Repository SQL で `database.CurrentOwner(ctx)` を使い、完全な `tenant_id`、`owner_scope_kind`、`owner_scope_id` 条件を付与すること。
   - テーブル Schema に完全な owner を含む複合一意キーと複合外部キーを確実に定義すること。
   - アプリが起動時に `database.Admit` でエンジン RLS を明示要求した場合、MySQL は対応しているふりをせず正直に起動を拒否します。
2. **高度プラットフォーム Adapter は未移植**：フレームワーク同梱の完全版 Bookstore、組織ガバナンス、Audit、Outbox／Inbox、永続 Jobs は現時点で PostgreSQL 専用の SQL／マイグレーションです。**DSN を差し替えただけで対応済みと見なしてはなりません**。詳細は[機能互換性](../reference/compatibility.md)を参照してください。

---

## 3. 実行時の一般的な注意点

- PostgreSQL と同様に、1 つの UOW は単一コネクションに紐づくため、**同一 UOW 内で** SQL を並行実行してはなりません（マルチスレッドで並行操作する場合は、各 goroutine で `RequiresNew` または `uow.Detach` により独立した UOW を開いてください）。`QueryRow` は必ず `Scan` し、複数行の `Rows` は必ず `Close()` して `rows.Err()` を検査してください。
- `uow.ErrCommitUnknown` を受け取った場合は、無条件に書き込みを再実行せず、操作識別子または[冪等性メカニズム](idempotency.md)を通じて突合を行ってください。

## 次のステップ

- DB サーバ不要な軽量構成を見たいですか？ **[SQLite Adapter の組み立て](sqlite.md)** をご覧ください。
- 各機能とデータベースのサポートマトリクスを確認したいですか？ **[機能互換性](../reference/compatibility.md)** をご覧ください。
