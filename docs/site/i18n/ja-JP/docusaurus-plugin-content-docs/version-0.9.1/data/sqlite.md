---
title: SQLite Adapter の組み立て
sidebar_label: SQLite
description: コンポジション層で pure Go の SQLite（ファイルまたはメモリモード）を接続し、Serializable の必須要件と単一 writer 制約を理解します。
---

> **アーキテクチャ上の位置づけ**：`Composition Root (composition/sqlite.go)` **`[ sqlite.Open → database.Resource ]`** `→ uow.NewManager へ渡す（Serializable を明示）`
>
> **前提知識の推奨**：先に[中立データアクセスとデータベース選択](database.md)を読み、`books/repository.go` と `NewDatabaseService` を準備しておいてください。

`persistence/sqlite` は内部で pure Go の `modernc.org/sqlite` ドライバを使用しており、**DB サーバのインストールも CGO も不要**です。スタンドアロンツール、エッジノードサービス、あるいは高速なローカル統合テストに最適でありながら、panGOlin の完全な UOW と中立 Repository の書き方をそのまま維持できます。

---

## 1. コンポジション端で SQLite Resource を構築する

以下の完全なファイルはアプリケーションの `composition/sqlite.go` に配置できます（DB ファイルパスは信頼できる起動設定から取得し、外部リクエストパラメータを直接使わないでください）。

```go
package composition

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
)

// OpenSQLiteResource はファイルベースの SQLite データベースを開き、中立な database.Resource とクリーンアップ関数を返します。
// path の例："./data/app.db"。テスト用のインメモリデータベースを使う場合は Config で Memory: true を設定してください。
func OpenSQLiteResource(ctx context.Context, path string) (database.Resource, func() error, error) {
	// ステップ 1：SQLite Adapter を開く。フレームワークは各コネクションで自動的に外部キーチェック（PRAGMA foreign_keys = ON）を有効化します。
	resource, err := sqlite.Open(sqlite.Config{Path: path, MaxOpen: 4})
	if err != nil {
		return nil, nil, err
	}
	// ステップ 2：起動前にファイルが読み書き可能であり、クエリに正常応答することを確認します。
	if err = resource.Pool().PingContext(ctx); err != nil {
		return nil, nil, errors.Join(err, resource.Pool().Close())
	}
	return resource, resource.Pool().Close, nil
}
```

> **メモリモードの注意**：`sqlite.Config{Memory: true}` を設定すると純粋なインメモリ SQLite を作成できますが、データの寿命はコネクションプールのライフサイクルに依存するため、**短命なテスト専用とし、プロセス間共有や永続ストレージとしては使用しないでください**。

---

## 2. SQLite 利用時に必ず知っておくべき 3 つの重要特性

1. **`DefaultIsolation: uow.Serializable` の明示が必須**
   - SQLite のトランザクション分離レベルは本質的に `Serializable` です。panGOlin は分離レベルの暗黙変換を行いません。`uow.DefaultOptions` に `uow.Serializable` を明示しない場合（または個別の `Within` で `ReadCommitted`／`RepeatableRead` を指定した場合）、`Begin` 段階で即座にエラーを返して拒否します。
   - 前章[中立データアクセス](database.md)の `NewDatabaseService` に正しい設定例があります。
2. **`RequiresNew` と単一 Writer ロック制約**
   - `Required` は通常どおり同一ルートトランザクションを共有します。`RequiresNew` は 2 本目のコネクションと独立トランザクションを開きます（先にコミットした子トランザクションは親がロールバックしても取り消されません）。
   - ただし SQLite は同時に 1 つの writer しか許可しないため、**親トランザクションがすでに書き込みロックを保持している状態で内側の `RequiresNew` が書き込みを試みると、ロック競合により失敗します**。panGOlin は密かに Savepoint へ差し替えたり暗黙リトライしたりせず、忠実にエラーを返します。
3. **エンジン級 RLS およびエンジン読み取り専用トランザクションがない**
   - SQLite における読み取り専用保護は、UOW 層が宣言された書き込み操作を遮断することで実現されます。データ分離は Repository が付与する `database.CurrentOwner(ctx)` 条件と、テーブル自体の複合一意キーおよび外部キー制約（Adapter が全接続で自動有効化）に依存します。
   - 同様に、フレームワーク同梱の完全版 Bookstore、組織ガバナンス、Audit、Outbox／Inbox、Jobs は引き続き PostgreSQL 専用 Adapter です。詳細は[機能互換性](../reference/compatibility.md)をご覧ください。

---

## 3. 実行時の一般的な注意点

- 他エンジンと同様：`QueryRow` は必ず `Scan` し、複数行の `Rows` は必ず `Close()` して `rows.Err()` を検査してください。同一 UOW（単一接続）内で SQL を並行実行してはなりません（並行読み取りは各 goroutine で独立した `RequiresNew` または `uow.Detach` UOW を開き同一のステートレス Repository を共有することで実現でき、並行書き込みは引き続き SQLite の単一 writer 制約を受けます）。
- マルチテナント資格検証および Permission チェックは引き続きエントリポイントとアプリケーションポリシーが担うため、SQLite に切り替えても緩和されることはありません。

## 次のステップ

- 二重課金の防止や `UOW_COMMIT_UNKNOWN` への対処方法を学びますか？ **[Command の冪等性と結果突合](idempotency.md)** へ進みましょう。
