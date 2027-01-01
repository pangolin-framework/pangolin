---
title: 中立データアクセスとデータベース選択
sidebar_label: 中立データアクセス
description: persistence/database の中立 Executor と Dialect を通じて、同一の Application と Repository コードを PostgreSQL、MySQL、SQLite にシームレスに対応させます。
---

> **アーキテクチャ上の位置づけ**：`Application (books/service.go) →` **`[ Infrastructure Repository (persistence/database) ]`** `→ コンポジションルートで具体的な Adapter を選択 (PostgreSQL / MySQL / SQLite)`
>
> **前提知識の推奨**：先に[トランザクションとユニットオブワークの利用](unit-of-work.md)を読み、`books/service.go` で定義された `BookStore` インターフェースと `work` コンテキストを理解しておいてください。

## なぜ「中立データアクセス」層が必要なのか？

Repository が `pgx.Tx` や `*sql.DB` をハードコードしてしまうと、次のような問題が起きます。
- ローカルの単体テストや軽量ツールだけインメモリ SQLite で動かすことがほぼ不可能になる。
- すべての Repository メソッドで DB エンジンごとのプレースホルダ（PostgreSQL は `$1, $2`、MySQL／SQLite は `?, ?`）を手動で処理しなければならなくなる。
- うっかり下層の `*sql.DB` を直接使ってクエリを実行し、UOW トランザクションやテナント分離チェックをバイパスしてしまう事故が起きやすい。

panGOlin は `persistence/database` において、**極薄かつ制御された中立抽象層**を提供します。

```text
[ Application 層 ]   自身が定義した BookStore インターフェース + uow.UnitOfWorkManager のみを知る
         │
         ▼
[ Repository 層 ]    database.Current(work)、database.CurrentOwner(work)、Dialect.Placeholder(n) のみを呼び出す
         │
         ▼
[ Composition Root ] デプロイ環境に応じて具体的な database.Resource を差し込む：
                       ├─ persistence/postgres (pgxpool)
                       ├─ persistence/mysql    (go-sql-driver/mysql)
                       └─ persistence/sqlite   (modernc.org/sqlite, pure Go)
```

3 種類の Adapter はすべて同一の `uow.NewManager` に渡され、ドライバ固有の型（`pgxpool`、`*sql.DB`）は最外層のコンポジションルートに完全に隔離されます。

---

## 1. 3 種類のデータベース Adapter 早見比較

| エンジン | コンポジション側パッケージ | 接続設定方式 | SQL パラメータプレースホルダ | 詳細ガイド |
|---|---|---|---|---|
| **PostgreSQL** | `persistence/postgres` | `pgxpool.Pool` | `$1`、`$2` | [PostgreSQL Adapter](postgresql.md) |
| **MySQL** | `persistence/mysql` | MySQL DSN／`mysql.Config` | `?` | [MySQL Adapter](mysql.md) |
| **SQLite** | `persistence/sqlite` | ファイルパスまたはメモリモード | `?` | [SQLite Adapter](sqlite.md) |

---

## 2. 完全な中立 Repository サンプル：`books/repository.go`

以下の完全なファイルは前章の `books/service.go`（同一 `package books`）と直接対になり、`BookStore` インターフェースの実装方法と起動前の `database.Admit` による DB 機能チェックを示します。

> **前提条件**：`books` テーブルはアプリケーションのマイグレーションによって作成されており、`tenant_id`、`owner_scope_kind`、`owner_scope_id`、`id`、`title` カラムを持ち、一意制約に完全な owner と `id` が含まれているものとします。

```go
package books

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// Repository は BookStore インターフェースを実装するインフラストラクチャ層です。
// 注意：struct 内にはコネクションプール (*sql.DB / *pgxpool.Pool) を一切保持しません！
// トランザクション Executor は常にメソッド呼び出しのたびに、UOW が渡す ctx から動的に取得します。
type Repository struct {
	dialect database.Dialect // 対象 DB エンジンに応じた SQL パラメータプレースホルダ ($1 または ?) を生成
}

// Insert は書籍データを 1 件書き込みます。
func (r Repository) Insert(ctx context.Context, title string) error {
	// ステップ 1：現在の UOW コンテキストから制御された Executor を取得します。
	// 外側で UOW を開き忘れた、UOW が読み取り専用、またはクローズ済みの場合、ここで即座にエラーが返り拒否されます。
	executor, err := database.Current(ctx)
	if err != nil {
		return err
	}
	// ステップ 2：信頼された Scope コンテキストから完全な owner (TenantID, ScopeKind, ScopeID) を取得します。
	// 外部リクエスト DTO から tenant_id を読んで SQL に埋め込んでは絶対になりません！
	owner, err := database.CurrentOwner(ctx)
	if err != nil {
		return err
	}
	// ステップ 3：Dialect でプレースホルダを生成し、同じパラメータ化 SQL を PostgreSQL、MySQL、SQLite でそのまま動かします。
	query := fmt.Sprintf(
		"INSERT INTO books (tenant_id, owner_scope_kind, owner_scope_id, id, title) VALUES (%s,%s,%s,%s,%s)",
		r.dialect.Placeholder(1), r.dialect.Placeholder(2),
		r.dialect.Placeholder(3), r.dialect.Placeholder(4), r.dialect.Placeholder(5),
	)
	_, err = executor.Exec(ctx, query, owner.TenantID, owner.ScopeKind, owner.ScopeID, rand.Text(), title)
	return err
}

// GetTitle は完全な owner と書籍 ID によって書名を照会します。
func (r Repository) GetTitle(ctx context.Context, id string) (string, error) {
	executor, err := database.Current(ctx)
	if err != nil {
		return "", err
	}
	owner, err := database.CurrentOwner(ctx)
	if err != nil {
		return "", err
	}
	// PostgreSQL で RLS が有効な場合でも、Repository SQL に完全な owner 等値条件を明示して二重防御にします。
	// エンジン RLS のない MySQL／SQLite に切り替えた際は、この条件が中核の分離保証になります。
	query := fmt.Sprintf(
		"SELECT title FROM books WHERE tenant_id=%s AND owner_scope_kind=%s AND owner_scope_id=%s AND id=%s",
		r.dialect.Placeholder(1), r.dialect.Placeholder(2),
		r.dialect.Placeholder(3), r.dialect.Placeholder(4),
	)
	var title string
	err = executor.QueryRow(ctx, query, owner.TenantID, owner.ScopeKind, owner.ScopeID, id).Scan(&title)
	return title, err
}

// NewDatabaseService はコンポジション層向けのファクトリ関数であり、任意の database.Resource を UOW と Service に接続します。
func NewDatabaseService(resource database.Resource) (*Service, error) {
	if resource == nil {
		return nil, fmt.Errorf("database resource is required")
	}
	// ステップ 1：起動前の機能受け入れ検査（database.Admit）。
	// ここでは 3 エンジンすべてが対応する Serializable 分離レベルを明示要求しています。将来アプリでエンジン級 RLS が必須になった場合も
	// ここで宣言しておけば、未対応 DB は起動 0 秒目に即座に失敗し、密かにダウングレードされることはありません。
	if err := database.Admit(resource.Capabilities(), database.Requirements{
		Isolation: uow.Serializable,
	}); err != nil {
		return nil, err
	}
	// ステップ 2：UOW Manager を構築（SQLite を組み込む場合は DefaultIsolation: uow.Serializable の明示が必須。
	// PostgreSQL/MySQL のみを使用し DefaultIsolation を省略した場合、デフォルトは ReadCommitted になります）。
	manager, err := uow.NewManager(resource, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         time.Second,
		MaxRequiresNewDepth: 4,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		return nil, err
	}
	// ステップ 3：組み上げ済みの Application Service を返却します。
	return NewService(manager, Repository{dialect: resource.Dialect()}), nil
}
```

### セクション別ガイド：3 つの重要な設計理由

1. **なぜ `Repository` に `*sql.DB` や `*pgxpool.Pool` を保持させないのか？**
   Repository がコネクションプールに触れられると、納期に追われた開発者が `r.pool.Exec(...)` と書いて UOW とトランザクション管理を迂回してしまう恐れがあります。`database.Current(ctx)` のみから Executor を取得する構造にすることで、**有効な UOW なしには 1 行の SQL も送れない**ことを構造的に保証できます。
2. **なぜ Service から `tenantID` を文字列引数で渡さず、`database.CurrentOwner(ctx)` を呼ぶのか？**
   文字列引数は誤ったソースから渡されがちです（たとえば HTTP JSON ボディの値をそのまま渡してしまうなど）。`CurrentOwner(ctx)` は検証およびバインド済みのイミュータブルな Scope のみを認識するため、なりすましを根絶できます。
3. **なぜ `database.Admit(...)` で機能チェックを行うのか？**
   データベースごとに機能差は大きく異なります（下表参照）。panGOlin は「対応しているかのように密かにダウングレードする」設計を排しています。アプリが特定の分離レベルや RLS 機能を必須と宣言し、選択されたエンジンにその能力がなければ、起動前に即座に拒否します。

---

## 3. エンジンの差異を正直に扱う（暗黙のダウングレードなし）

| 機能項目 | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| **エンジン級 RLS（Row-Level Security）** | ✅ 対応（テーブル側で `FORCE RLS` の適切な設定が必要） | ❌ 非提供（Repository の owner 条件と Schema 制約に依存） | ❌ 非提供（Repository の owner 条件と Schema 制約に依存） |
| **エンジン級読み取り専用トランザクション** | ✅ 対応 | ✅ 対応 | ❌ 操作単位の切り替えなし（UOW 層で宣言された書き込みを遮断） |
| **`RequiresNew` 伝播** | ✅ 独立接続・独立トランザクション | ✅ 独立接続・独立トランザクション | ⚠️ 独立接続。単一 writer 制約により、親が書き込みロック保持中の子書き込みは失敗しうる |
| **対応分離レベル** | ReadCommitted / RepeatableRead / Serializable | ReadCommitted / RepeatableRead / Serializable | `Serializable` のみ（明示設定が必要） |
| **行ロック（`FOR UPDATE` / `FOR SHARE`）** | ✅ 対応（`NOWAIT` / `SKIP LOCKED` 含む） | ✅ 対応（MySQL 8.0+、`NOWAIT` / `SKIP LOCKED` 含む） | ⚠️ `Update`/`Share` は ReadWrite UOW 直列化に委譲。`NoWait`/`SkipLocked` は `ErrCapabilityRequired` で拒否 |
| **トランザクション束縛 Advisory Lock（`TransactionAdvisoryLock`）** | ✅ `postgres.AdvisoryXactLock` / `TryAdvisoryXactLock` | ❌ セッション単位の `GET_LOCK` で偽装しない | ❌ 非提供 |

:::tip[New in v0.8.2]
`v0.8.2` で第一級の行ロックおよびトランザクション Advisory Lock 契約を追加しました（ADR21 参照）。`QuerySpec.Lock` と `EntitySelect[T].ForUpdate()`／`ForShare()`／`ForUpdateNoWait()`／`ForUpdateSkipLocked()` は `Dialect.RowLockClause` を通じてロック句を生成し、自動的に `QueryWrite`／`QueryRowWrite` 経由で `ReadWrite` UOW を強制します（`persistence/bob` にも `bob.RowLockGuardMod` を追加）。起動時には `database.Requirements{RowLockWaitOptions: true, TransactionAdvisoryLock: true}` で機能検査を行えます。
:::

> **v0.2.0 3 DB サポートの補足**：`v0.2.0` より、プラットフォーム 7 大基盤モジュール（`persistence/migration`、`tenancy/database`、`platform/audit`、`persistence/idempotency`、`events/database`、`platform/jobs/database`、`modules/organization`）はすべて方言中立化され、実際の **PostgreSQL / MySQL / SQLite** で統合検証済みです。[Entity-First 設計](entity-first.md)と組み合わせることで設定のみでエンジンを切り替えられます。ただし MySQL・SQLite にはネイティブ `FORCE RLS` が無いため Repository の owner 条件に依存し、`examples/bookstore` および `pangolin new` 雛形は既定で PostgreSQL 構成です。

---

## 4. 1 行での Executor + Scope 取得とエラー分類

- **制御された Executor と信頼できる Scope を 1 行で取得**：`database.Current(ctx)` と `database.CurrentOwner(ctx)` を別々に呼ぶ代わりに、`executor, owner, err := database.CurrentWithScope(ctx)` を呼ぶことで 1 ステップで検証し `(database.Executor, scope.ScopeRef, error)` を同時取得できます。
- **データ未検出と競合の判定**：ドライバ固有のエラー型を直接比較せず、統一して `database.IsNotFound(err)`（`database.ErrNoRows`／`sql.ErrNoRows` に対応）および `database.IsConflict(err)`（`database.ErrConflict` に対応）を使用してください。下層ドライバの cause は `errors.Is`／`errors.As` で検査できるよう完全に保持されます。
- **`Rows`／`Row` は必ず確実にクローズする**：`Query` で複数行の `Rows` を取得した後は必ず `defer rows.Close()` し、ループ終了後に `rows.Err()` を検査してください。`QueryRow` を呼んだら必ず `Scan` を呼び出してください。未クローズの `Rows` は UOW にリソース占有中（`ErrBusy`）と判定され、正常なコミットを妨げます。
- **コネクションプールのライフサイクル**：コネクションプールは常にそれを作成したコンポジションルートが所有し、アプリ終了時の `Quiesce → Drain → UOW Cleanup` がすべて完了した後にのみクローズします。

## 次のステップ

プロジェクトで採用するデータベースに応じた組み立てガイドへ進んでください。
- **[PostgreSQL Adapter の組み立て](postgresql.md)**（完全な RLS とすべての高度なプラットフォーム Adapter に対応）
- **[MySQL Adapter の組み立て](mysql.md)**
- **[SQLite Adapter の組み立て](sqlite.md)**（DB サーバ不要、軽量サービスやローカル統合テストに最適）
- オプションの ORM ブリッジ：**[Bob アダプタ](bob-adapter.md)** と **[Ent アダプタ](ent-adapter.md)**
- 続けて **[Command の冪等性と結果突合](idempotency.md)** と **[データベースマイグレーションのデプロイ](migrations.md)** をご覧ください。
