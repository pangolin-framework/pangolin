---
title: トランザクションとユニットオブワーク（Unit of Work）の利用
sidebar_label: Unit of Work
description: panGOlin がユニットオブワークを通じてデータベーストランザクション境界、ネストしたサービス呼び出し、コミット結果をどのように管理し、*sql.Tx の手動引き回しによる保守リスクを回避するかを理解します。
---

> **アーキテクチャ上の位置づけ**：`HTTP / Worker エントリ → 認証・テナント Scope →` **`[ Application サービス：UOW トランザクション境界を開始 ]`** `→ Repository が SQL 実行 → Outbox イベント → Commit → 成功を返却`
>
> **前提知識の推奨**：レイヤごとの責務を理解するため、先に[アプリケーションの構成](../concepts/architecture.md)を読むことをお勧めします。実際のデータベース動作を先に体験したい場合は、[Bookstore チュートリアル](../tutorials/bookstore.md)から始めることもできます。

## なぜユニットオブワーク（UOW）が必要なのか？

一般的な Go プロジェクトでは、テーブルが 1〜2 個しかない初期段階において、Service 内で直接 `tx, err := db.BeginTx(...)` を書き、`*sql.Tx` や `pgx.Tx` を各 Repository へ引数として引き回す実装がよく見られます。しかしプロジェクトが成長すると、このやり方はすぐに次の 4 つの典型的な課題に直面します。

1. **レイヤ汚染**：Application 層が具体的なデータベースドライバ（`pgx.Tx` や `*sql.Tx`）に依存せざるを得なくなり、単体テストでの差し替えが困難になり、将来データベースを変更する際にも大規模なシグネチャ変更が必要になります。
2. **サービスを跨いだトランザクション共有の難しさ**：`OrderService` が `InventoryService` を呼び出す場合、両方がトランザクションを開くべきか、同一のトランザクションを共有すべきかという問題が生じます。もし `InventoryService` が独自に `Begin` と `Commit` を行ってしまうと、後から `OrderService` が失敗した際に在庫だけが引き落とされたままとなり、データが不整合な状態になります。
3. **テナント分離の設定漏れや Auto-commit の誤用**：トランザクションの開始忘れ、Pool を使った直接書き込み、あるいはトランザクション内での PostgreSQL RLS 変数の設定漏れにより、データ不整合やテナント間のデータ漏洩が発生しやすくなります。
4. **業務データの書き込み・イベント送信・エラー収束の乖離**：DB の Commit 直後に通信が切断されたり、DB がロールバックされたのにイベントだけが先行送信されたり、内側のエラーが外側の `if err != nil` で握り潰されたままコミットが通ってしまうといった問題が起こります。

panGOlin の **ユニットオブワーク（Unit of Work、略称 UOW）** は、制御されたコールバック関数 `Within` によってこれらの課題を解決します。

- **Application 層は「これは書き込み操作か読み取り専用操作か」を宣言するだけ**で、具体的なコネクションや `Tx` 型には一切触れません。
- **トランザクションとリソースは Manager が排他的に管理**：コールバックに入る前にトランザクションを開始してテナント RLS を設定し、コールバックが正常終了した後にローカルイベント・Outbox・`Commit` をまとめて処理します。いかなる失敗（panic を含む）でも、フレームワークが有界時間内に自動で `Rollback` とリソース解放を行います。
- **トランザクションは [`kernel/ambient`](../fundamentals/ambient-scope.md) のイミュータブルな `context.Context` ネストチェーンを通じて伝播**：Repository は渡された `work` コンテキストから現在の Executor を取得するだけでよく、全メソッドのシグネチャに `tx` 引数を追加する必要がありません。同時に goroutine 間での Copy-on-Write 分離も維持されます。

---

## コアメンタルモデル：書き込み UOW 1 回の完全なライフサイクル

Application サービスで `application.CommandResult`（内部で `manager.Within` を呼び出し）を実行すると、フレームワークは厳密に以下の順序で処理を進めます。

```text
呼び出し元が Tenant/Scope バインド済みの ctx を渡す
  │
  ▼
[1. 受け入れ検査 Admission]
  ├─ ctx 内に有効な Tenant / Scope Binding があるか検証
  ├─ 権威ソースに対して現在の資格 revision を再確認（権限剥奪済みアクターによる書き込みを防止）
  └─ オプションの妥当性検証と有効な Deadline の算出
  │
  ▼
[2. リソース取得とトランザクション開始]
  ├─ コネクションプールから接続を取得しトランザクションを Begin（RLS 有効時は読み取り専用でも読み取り専用 TX を開始）
  └─ transaction-local な Tenant / Owner Scope RLS 設定を書き込み
  │
  ▼
[3. ビジネスコールバック callback(work) の実行]
  ├─ Repository 呼び出し（database.Current(work) を通じて同一トランザクションを共有）
  ├─ 他サービス呼び出し（Required の場合、同一のルートトランザクションへ自動参加）
  └─ Local Events のキュー投入や Outbox 書き込み（同一トランザクション内で永続化）
  │
  ├── コールバックが error / panic を返す、またはいずれかの子スコープが失敗？ ──▶ [自動 Rollback + リソース解放] ──▶ OnFailed / OnDisposed 発火
  │
  ▼ コールバックが nil を返却（「完了を要求」の意味であり、まだ Commit されていない！）
[4. 完了フェーズ Completion]
  ├─ 未反映データを Flush → FIFO 順で Local Events を反復ドレイン
  ├─ 未クローズの Rows / Batch、キャンセル、rollback-only フラグがないか確認
  └─ 唯一の Commit を実行
       ├─ Commit 成功確定 ──▶ Outcome=Committed を記録 ──▶ コネクション解放 ──▶ OnCompleted / OnDisposed 発火 ──▶ nil を返却
       ├─ Commit 失敗確定 ──▶ Outcome=RolledBack を記録 ──▶ コネクション解放 ──▶ OnFailed / OnDisposed 発火 ──▶ error を返却
       └─ Commit 中の切断／タイムアウトで成否不明 ──▶ Outcome=Unknown を記録 ──▶ コネクション解放 ──▶ UOW_COMMIT_UNKNOWN を返却
```

> **重要な考え方**：コールバック関数が `nil` を返すことは「ビジネスロジックがコミットを希望している」ことを示すだけであり、**データがディスクに永続化されたことを意味しません**。`CommandResult`／`Within` 自体が `nil` を返して初めて、DB の Commit 成功が確定します。

---

## 日常的な書き方：推奨される高水準ファサードと完全なサンプル

日常的な Application Service を実装する際、panGOlin は以下のエントリ API 群を提供しています。

| エントリ API | 適用シーン | 推奨理由 |
|---|---|---|
| `application.Command` / `CommandResult[T]` | **日常的な書き込みユースケースの 90%**（作成・更新・削除） | 統一された `ReadWrite + Transactional` ポリシーと `use_case` Tracing Span を自動適用し、`CommandResult` は **Commit 成功が確定した後にのみ** 結果 `T` を返します（失敗時はゼロ値を返し、未コミットデータの返却を防止）。 |
| `application.Query` / `QueryResult[T]` | **日常的な参照ユースケースの 90%** | `ReadOnly` ポリシーを明示し（RLS Adapter 併用時は自動で読み取り専用トランザクションを開始）、Tracing を統一適用して参照結果 `T` を直接返します。 |
| `application.AuthorizedCommandResult[T]` / `AuthorizedQueryResult[T]` | **組み込みの認可ガードが必要な機密ユースケース** | トランザクション前にエントリ権限を検査し、トランザクション内で `ResourcePolicy` を検証するため、非 HTTP エントリから直接呼ばれても同様に保護されます。 |
| `application.Runner`（`RunCommand[T]` / `RunQuery[T]`） | **単一の DI 注入ポイントで UOW + 認可 + 任意の冪等性を統合** | `Manager`、`Authorizer`、中立な `IdempotencyExecutor` を一度に注入し、`CommandSpec`／`QuerySpec` で権限・UOW オプション・冪等キーを宣言します。必要な依存が欠けている場合はすべて fail-closed で拒否します。 |
| `uow.UnitOfWorkManager.Within` | **高度な制御が必要なシーン** | `Propagation: uow.RequiresNew` の明示的な上書き、`Isolation`（`uow.Serializable` など）の指定、単一操作の `Timeout` 短縮が必要な場合に使用します。 |

### 完全なサンプル：`books/service.go`

以下はそのままプロジェクトに組み込める `books/service.go` です（次章[中立データアクセス](database.md)の `books/repository.go` と組み合わせてそのままコンパイルできます）。各所のコメントにもご注目ください。

```go
package books

import (
	"context"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// BookStore は Application 層自身が定義する出力インターフェース（Port）です。
// 注意：ここには pgx、database/sql、その他の具体的な DB 型が一切登場しません。
// これによりビジネスサービスを純粋に保ち、単体テストでも Fake/Stub 実装を容易に注入できます。
type BookStore interface {
	Insert(ctx context.Context, title string) error
	GetTitle(ctx context.Context, id string) (string, error)
}

// Service は「書籍」機能の Application Service（ユースケースのオーケストレーションとトランザクション境界を担当）です。
type Service struct {
	transactions uow.UnitOfWorkManager // フレームワークの UOW インターフェースのみに依存し、コネクションプールを直接持たない
	books        BookStore             // 自身で定義した小さなインターフェースに依存し、コンポジションルートから実装を注入
}

// NewService はコンストラクタを通じてすべての依存を明示的に注入します（panGOlin はグローバル変数や暗黙コンテナを使用しません）。
func NewService(transactions uow.UnitOfWorkManager, books BookStore) *Service {
	return &Service{transactions: transactions, books: books}
}

// Create は典型的な書き込み型ユースケース（Command）です。
// ステップ 1：DB コネクションを無駄に占有しないよう、純粋なメモリ上の入力検証をトランザクション外で先に済ませます。
// ステップ 2：application.Command を呼び出して書き込み可能トランザクションを開始し、すべてのデータ変更を work コンテキスト内で行います。
func (s *Service) Create(ctx context.Context, title string) error {
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		return fmt.Errorf("book title is required")
	}

	// application.Command は ReadWrite + Transactional で UOW を開始し、Tracing を自動付与します。
	// 重要：コールバック内のすべてのデータアクセスは必ず引数の work を使用し、外側の ctx を絶対に使わないでください！
	return application.Command(ctx, s.transactions, func(work context.Context) error {
		// 後続で別テーブルへの書き込みや Outbox イベント送信を追加しても、すべて同一トランザクションを自動共有します。
		// いずれかのステップが error を返せば、フレームワークがトランザクション全体を Rollback します。
		return s.books.Insert(work, cleanTitle)
	})
}

// GetTitle は典型的な参照型ユースケース（Query）です。
// ジェネリック関数 application.QueryResult[string] を使うことで、外側に var title string を宣言して
// クロージャ経由で代入することなく、参照結果を直接返却できます。
func (s *Service) GetTitle(ctx context.Context, id string) (string, error) {
	if strings.TrimSpace(id) == "" {
		return "", fmt.Errorf("book id is required")
	}

	// QueryResult は ReadOnly で UOW を開始します：
	// - PostgreSQL RLS Adapter を使用している場合、フレームワークが自動で読み取り専用トランザクションを開きテナント RLS を適用します。
	// - コールバック内で誤って書き込みを試みた場合、UOW によって即座に ErrReadOnly で拒否されます。
	return application.QueryResult(ctx, s.transactions, func(work context.Context) (string, error) {
		return s.books.GetTitle(work, id)
	})
}

// CreateIsolatedAudit は「いつ manager.Within を直接使うべきか」を示します。
// 外側のトランザクションとは独立してコミットしなければならないサブ操作（例：外側の業務処理が最終的に
// ロールバックされても必ず残すべき独立した監査／ログ記録）がある場合のみ、Propagation: uow.RequiresNew を明示します。
func (s *Service) CreateIsolatedAudit(ctx context.Context, title string) error {
	return s.transactions.Within(ctx, uow.Options{
		Mode:        uow.ReadWrite,
		Propagation: uow.RequiresNew, // 独立したルート UOW、新規コネクションとトランザクションを開き即座に独立コミット（親ビューは変更しない）
	}, func(work context.Context) error {
		return s.books.Insert(work, "[audit] "+strings.TrimSpace(title))
	})
}
```

### セクション別ガイド：なぜこのように書くのか？

1. **なぜフレームワークの汎用 CRUD を使わず、`books` パッケージ内で `BookStore` インターフェースを宣言するのか？**
   panGOlin は業務要件に応じた小さく的確なインターフェース（Port）を定義することを推奨しています（例：`Insert`、`GetTitle`）。これにより Application 層を PostgreSQL／MySQL／SQLite から完全に疎結合にできます。コンポジションルートでこのインターフェースを実装する方法は、次章[中立データアクセスとデータベース選択](database.md)をご覧ください。
2. **なぜ入力検証を `application.Command` の前に置くのか？**
   UOW を開始すると DB コネクションプールから接続を借りてトランザクションを開始（および権威資格チェックを実行）します。DB に触れない形式検証を外に出すことで、ロック保持時間と接続占有時間を短縮し、不正なリクエストによるスループット低下を防げます。
3. **なぜコールバック内で外側の `ctx` ではなく `work` を渡さなければならないのか？**
   外側の `ctx` には認証情報とテナント Scope しか入っておらず、**まだ UOW トランザクションビューが紐づいていません**。Repository が `database.Current(work)` を呼ぶと `work` から制御されたトランザクション Executor を取り出します。誤って外側の `ctx` を渡すと、有効な UOW が見つからないため即座にエラーで拒否されます（プールへの Auto-commit へ密かにフォールバックすることはありません）。
4. **なぜ参照（Query）も `QueryResult` で包む必要があるのか？Pool から直接 `SELECT` してはいけないのか？**
   いけません。マルチテナントおよび RLS アーキテクチャでは、「読み取り」であってもトランザクション内で transaction-local なテナント／Owner 変数を設定しなければ、DB 層でテナント越境読み取りを強制遮断できません。そのため panGOlin では、有効な UOW Scope がない場合、業務 Repository は読み取りすら拒否する仕様になっています。
5. **このコードはどうやって実際のデータベースに接続するのか？**
   コンポジションルートで `database.Resource` と `uow.NewManager` を生成して `NewService` に渡します。`Create`／`GetTitle` を呼び出す前に、HTTP や Worker エントリが[検証済みのテナントコンテキスト](../security/multi-tenancy.md)を構築します。リポジトリ内の `examples/bookstore/application/books.go` も同様に、`application.CommandResult` を使って「書籍の書き込み」と「Outbox イベントの書き込み」を同一トランザクションにまとめています。

---

## トランザクションの伝播を選ぶ

実際のプロジェクトでは、Service A が Service B を呼び出し、双方がそれぞれ UOW でラップされていることがよくあります。このとき両者のトランザクション関係を決定する必要があります。

### 1. `uow.Required`（デフォルト）：一蓮托生、同一のルートトランザクションを共有

```text
Service A: Command (ReadWrite) ─────────[ ルート TX #1 開始 ]─────────┐
   │                                                                  │
   ├─ 注文を書き込み (SQL 1)                                          │
   ├─ Service B を呼び出し: Command (Required) ──▶ ルート TX #1 に参加│
   │     ├─ 在庫を引き当て (SQL 2)                                    │
   │     └─ ここで error を返すと ──▶ ルート TX #1 が rollback-only に！│
   │        （Service A が error を握り潰しても最終的に全体が Rollback）│
   └─ Service A コールバック終了 ─────────────────────────▶ 一括 Commit / Rollback
```

- **子スコープ終了時にはコミットしない**：最も外側のルートスコープが終了したときのみ、唯一の Commit が実行されます。
- `Required` の業務エラーは最も近い `Nested` を、なければルートをマークします。オプションの競合は全体をロールバック対象にします。エラーを捕捉しても解除できません。
- **読み取り専用子ビューの権限制限**：書き込み可能なルートトランザクション内で `Query`（読み取り専用 `Required`）を呼ぶことは許可されますが、その読み取り専用子ビュー内での**書き込みは禁止**され、子コールバック終了直後に子 `work` コンテキストは無効化されます（親 `work` は引き続き使用可能）。
- **書き込み可能への昇格は不可**：外側が `ReadOnly` の状態で内側が `ReadWrite` + `Required` を要求すると、オプション競合により即座に失敗（`ErrOptionsConflict`）します。

### 2. `uow.RequiresNew`：独立したトランザクションとコネクションを開く（並行マルチスレッド対応）

```text
Service A: Command (ReadWrite) ──[ ルート TX #1 (接続 #1) ]───────────────────────▶ 親失敗時：Rollback #1
                                          │
                                          ├── goroutine 1: RequiresNew ──[ 独立 TX #2 (接続 #2) ]──▶ 独立 Commit #2
                                          └── goroutine 2: RequiresNew ──[ 独立 TX #3 (接続 #3) ]──▶ 独立 Commit #3
```

- 「**メインフローが最終的に失敗してもこの記録だけは残す**」シーン（例：独立したセキュリティイベント、引き落とし失敗ログ、外部 Webhook 受信ログ）や、「**認可済みの親操作内で複数の goroutine により独立した DB 処理を安全に並行実行する**」シーンに適しています。
- **イミュータブル Ambient UOW モデル**：`RequiresNew` は [`kernel/ambient`](../fundamentals/ambient-scope.md) の Copy-on-Write チェーンを通じて全く新しい独立したルート UOW と独立コネクションを作成し、**親ノードの状態を書き換えたり一時停止したりしません**。そのため複数の goroutine が同じ有効な親 `work` コンテキストに対して **同時に `Within(..., RequiresNew)` を並行呼び出し** し、同一のステートレス Repository インスタンスを共有しながら、それぞれ独立したトランザクションとコネクションをデッドロックや相互汚染なしに保持できます。
- **必ず覚えておくべき 3 つの制約**：
  1. **Savepoint ではない**：子トランザクションがすでに Commit したデータは、後から親トランザクションがロールバックしても取り消されません。また子トランザクションは親トランザクションの未コミットデータを**参照できません**。
  2. **追加のコネクションが必要でありロック競合に注意**：同時実行される `RequiresNew` ごとにプールから独立した接続を借ります。並列度に見合うプール容量を確保してください。また親トランザクションがロックしている同じ行を子トランザクションが更新しようとした場合（あるいは SQLite の単一 writer ロック）、親トランザクションの共有へフォールバックせず `Timeout` により失敗します。
  3. **これを利用した権限のすり抜けや期限延長は不可**：`RequiresNew` は親操作の Tenant、Principal、Scope Binding、および残存 Deadline を引き継ぎ、ネスト深度は `MaxRequiresNewDepth` で制限されます。さらに親 UOW がすでに完了フェーズに入っているかクローズ済みの場合、fail-closed で拒否されます（`ErrBusy`／`ErrClosed`）。親 UOW 内で並行 `RequiresNew` goroutine を起動する場合は、親コールバックが戻る前に必ず `sync.WaitGroup` で完了を待機してください。

### 3. `uow.Detach(ctx)`：現在の UOW から切り離し、独立したトップレベル操作を開始

並行 goroutine 内で**完全に独立したトップレベル UOW**（親 UOW のライフサイクルや `MaxRequiresNewDepth` の制限を受けず、突入前に `scope.Admit` を再実行して最新の権威 revision を照合するもの）を起動したい場合は、`uow.Detach(ctx)` を呼び出します。

```go
// Detach は ambient.Var.Clear を通じて現在の UOW ビュー、完了フラグ、およびマウント済みの全リソーススロット
// （database／postgres Executor や Local／Outbox キューを含む）をクリアし、親トランザクション接続の漏洩を防ぎます。
// 同時に、検証済みの Identity、Tenant、ScopeBinding、Telemetry、Deadline は完全に保持します。
detached := uow.Detach(work)

// detached を並行 goroutine に安全に渡し、それぞれ独立したトップレベル UOW を開始できます（各自 scope.Admit を再実行）。
err := application.Query(detached, s.transactions, func(topWork context.Context) error {
	return s.books.CheckSomething(topWork)
})
```

> **ハンズオン検証**：「親がロールバックし、子がコミットし、古い Scope が拒否される」挙動を実際の PostgreSQL で確認したい場合は、[トランザクション伝播チュートリアル](../tutorials/transactions.mdx)を実行してください。

---

## よくある落とし穴とアンチパターン（必読）

従来の Go プロジェクトから panGOlin に移行する際、最も踏みがちな 5 つの地雷です。

### 地雷 1：「同じ UOW」内で直接 SQL を並行実行する、または終了済み `work` をバックグラウンド goroutine に使わせ続ける

```go title="アンチパターン：新しい UOW を開かずに同一コネクションで DB を並行クエリしてはならない ❌"
application.Command(ctx, s.transactions, func(work context.Context) error {
	// ❌ 誤り 1：1 つの UOW は単一の DB コネクションに紐づく（下層の単一接続では同時に 1 つの SQL しか実行できない）ため、
	//    同じ work 上で goroutine を立てて Repository を並行呼び出しすると ErrBusy が発生しトランザクションがロールバックされます！
	// ❌ 誤り 2：goroutine の完了を待たずにコールバックを返すと、接続クローズ後にバックグラウンド goroutine が ErrClosed を受け取ります！
	go func() {
		_ = s.books.Insert(work, "async-book")
	}()
	return s.books.Insert(work, "sync-book")
})
```

**✅ 正しいアプローチ（要件に応じて二択）**：
1. **並行 DB 操作が必要（同一リクエスト内での並列クエリ／独立書き込み）**：同一のステートレス Repository を共有しつつ、各 goroutine 内で **`Propagation: uow.RequiresNew`**（親コールバック終了前に `wg.Wait()` で待機が必要）または **`uow.Detach(work)` + 新規トップレベル `Within`** を通じて各自独立した UOW と DB コネクションを取得してください。
2. **リクエストのライフサイクルを超えた信頼性の高いバックグラウンド処理が必要**：同一トランザクション内で [Outbox](../events/reliable-delivery.md) または [永続バックグラウンドジョブ](../platform/jobs.md) に書き込み、独立した Worker に新しい UOW を開かせて実行してください。

### 地雷 2：内側の失敗エラーを握り潰し、外側がまだコミットできると思い込む

```go title="アンチパターン：Required 子トランザクションのエラーを握り潰す ❌"
application.Command(ctx, s.transactions, func(work context.Context) error {
	if err := s.inventory.Reserve(work, itemID); err != nil {
		// ❌ ここで err を return しなくても、Reserve 内の Required 子トランザクション失敗がすでにルートを rollback-only にしています！
		// このコールバックが最後に nil を返しても、Commit は失敗して ErrRollbackOnly を返します。
		log.Printf("reserve failed, ignore: %v", err)
	}
	return s.orders.Save(work, order)
})
```

注文と同時に確定する任意の処理には [Nested のセーブポイント](nested-uow.md) を使います。独立して確定する場合に `RequiresNew` を選びます。

### 地雷 3：`OnCompleted` コールバック内で DB 操作や欠損不可能な副作用を行う

```go title="アンチパターン：完了フック内で DB 書き込みや重要な通知送信を行う ❌"
scope, _ := s.transactions.Current(work)
_ = scope.OnCompleted(func(hookCtx context.Context, c uow.Completion) error {
	// ❌ OnCompleted 実行時には元のトランザクションと接続はすでに解放されており、hookCtx から旧 UOW Executor は取得できません！
	// ❌ さらに、ここでメール送信が失敗したりプロセスがクラッシュすると、トランザクションはすでに Commit 済みのためメールは永久に失われます。
	return s.mailer.SendReceipt(hookCtx, orderID)
})
```

**✅ 正しいアプローチ**：`OnCompleted`／`OnFailed`／`OnDisposed` は「欠損が許容されるローカル観測」（例：メトリクスのインクリメント、ローカルキャッシュ無効化ヒントの通知）にのみ適しています。**必ず確実に実行しなければならない**後続処理（メール送信、他モジュール同期、外部決済 API 呼び出し）は、必ずトランザクション内で [Outbox](../events/reliable-delivery.md) に書き込んでください。

### 地雷 4：`UOW_COMMIT_UNKNOWN` を無視し、エラーが出たら無条件で書き込みをリトライする

ネットワークの瞬断や Commit 応答直前の DB 再起動が起きた場合、トランザクションは**すでに永続化されている可能性も、されていない可能性もあります**。このとき panGOlin は何もなかったかのように振る舞わず、明確に `uow.ErrCommitUnknown`（`Outcome() == uow.Unknown`）を返します。

```go title="良い例：UOW_COMMIT_UNKNOWN を識別して突合フローへ進める ✅"
err := s.books.Create(ctx, title)
if err != nil {
	if errors.Is(err, uow.ErrCommitUnknown) {
		// ✅ Create を自動再実行しては絶対になりません！
		// uow.Error から OperationID を取得し、冪等キー検索またはクライアントから元の Idempotency Key で突合してください。
		var uowErr uow.Error
		if errors.As(err, &uowErr) {
			log.Printf("commit outcome unknown: op=%s scope=%s", uowErr.OperationID(), uowErr.ScopeID())
		}
		return err
	}
	return err
}
```

> 重複送信の防止と突合パターンの詳細は、[Command の冪等性と結果突合](idempotency.md)をご覧ください。

### 地雷 5：`SaveChanges` を `Commit` と混同する

`scope.SaveChanges(work)` はバッファ内の変更を現在のトランザクションへ flush するだけです（pgx の SQL は通常すでに即時トランザクションへ送信されています）。**トランザクションをコミットせず、Local Events も配送せず、完了フックも発火しません**。その後にコールバックが失敗すれば、先に flush したデータもすべて一括でロールバックされます。

---

## 高度なオプション、期限、およびサポート境界

### 1. `uow.Options` よく使うオプション早見表

| オプション | 選択可能な値とデフォルト | 実務上の説明と制約 |
|---|---|---|
| `Mode` | デフォルト `AccessDefault`（`ReadOnly` と等価）、`ReadOnly`、`ReadWrite` | 未指定時のデフォルトは読み取り専用であり、宣言忘れによる誤書き込みを防ぎます。 |
| `Transaction` | デフォルト `TransactionAuto`、`Transactional`、`NonTransactional` | `ReadWrite` はトランザクションを強制開始します。transaction-local RLS を持つ Adapter は読み取り専用でも自動でトランザクションを開始します。`NonTransactional` は RLS に依存しない読み取り専用リソースにのみ適用され、**非トランザクション書き込みは非対応**です。 |
| `Propagation` | `Required` / `Nested` / `RequiresNew` | 既定は `Required`。すべて Tenant、Principal、ScopeRef を保持します。 |
| `Isolation` | デフォルト `IsolationDefault`、`ReadCommitted`、`RepeatableRead`、`Serializable` | `Required` 子スコープがレベルを明示する場合は親トランザクションと一致している必要があります。SQLite 使用時は Manager で `DefaultIsolation: uow.Serializable` の明示が必須です。 |
| `Timeout` | ゼロ値（デフォルトまたは親の残存期限を継承）または正の値 | 子スコープで正の値を設定すると期限を**短縮することのみ可能**で、親操作の期限を延長することはできません。接続取得、Begin、SQL、完了フェーズ、Commit のすべてが有効な Deadline の制御下にあります。 |

### 2. Manager 起動設定（`uow.DefaultOptions`）

コンポジションルートが `uow.NewManager(resource, opts)` を呼び出す際、以下の 4 項目はすべて正の値でなければなりません（そうでなければ起動時に即拒否されます）。

- `DefaultTimeout`：トップレベル操作のデフォルト全体期限。
- `CleanupTimeout`：トランザクション失敗またはタイムアウト後に、Rollback とリソース解放を実行するための独立した有界期限（メインコンテキストがすでにキャンセルされて Rollback が実行できなくなるのを防ぐ）。
- `HookTimeout`：`OnCompleted`／`OnFailed`／`OnDisposed` 各オブザーバの独立タイムアウト上限。オブザーバのエラーや panic はログ出力されるのみで、すでに Commit 確定済みのトランザクションを失敗に書き換えることは決してありません。
- `MaxRequiresNewDepth`：`RequiresNew` に許可される最大ネスト深度。無限再帰によるコネクションプール枯渇を防ぎます。
- `MaxNestedDepth` の既定は 8、`MaxNestedCount` はルートごとに 128 です。

### 3. リトライ原則とストリーミングの境界

- **Manager はコールバックを自動再実行しない**：上位層が「ロールバック確定（`Unknown` ではない）」「ユースケースがリトライ可能」「有界バックオフあり」と明示的に判定した場合のみ、外側から新しいルート UOW を開いてユースケース全体を再試行します。
- **HTTP とストリーミング**：HTTP 書き込みエンドポイントでは共有の `transport/http.Command` を組み合わせることで「Commit 成功後にのみ 2xx を返す」ことを保証できます（既存の外側 UOW への参加は拒否します）。SSE／WebSocket などのロングコネクションではインタラクションごとに `StreamOperation` を呼んで短い UOW を開いてください。**ストリーミング接続全体を 1 本の長いトランザクションで包んではなりません**。
- **明示的に提供されない機能**：非トランザクション業務書き込み、Suppress（トランザクションを一時停止して非トランザクション実行）、複数 DB 間の分散アトミックコミット、暗黙の自動リトライ。完全な境界は[機能互換性](../reference/compatibility.md)を参照してください。

---

## Ent をトランザクションに参加させる

:::tip[New in v0.9.0]
`persistence/ent.NewDriver(resource.Dialect())` で driver を作成し、読み書きに Within の context を渡します。UOW 外では `UOW_REQUIRED` を返します。`client.Tx` は現在のトランザクションに参加し、内側のロールバックでルートのコミットも禁止されます。SQLite の同じプールで親が書き込んだ後の書き込み用 `RequiresNew` は `UOW_SQLITE_WRITER_CONFLICT` を返します。一緒に取り消す場合は `Required` を使います。導入と詳細は **[Ent アダプタ](ent-adapter.md)** を参照してください。
:::

## 任意の処理が失敗しても注文を続ける

:::tip[New in v0.9.0]

書き込み可能な Command 内でクーポン適用を Nested に分けます。アプリで定義した ErrCouponExpired が原因で、この分岐だけの取り消しを確認できた場合に注文を続けます。例では context、errors、persistence/uow を使います。

:::

[注文処理とエラーの判別](nested-uow.md)、[注文価格の保存](value-objects.md)も参照してください。

## 導入チェックリストと次のステップ

最初の業務モジュールへ UOW を導入する前に、以下をすばやく確認してください。

- [ ] Application Service は `uow.UnitOfWorkManager` と自身の Repository インターフェースのみに依存し、`pgx` や `database/sql` を import していない。
- [ ] 日常的な書き込みは `application.Command`／`CommandResult`、参照は `application.Query`／`QueryResult` で統一している。
- [ ] コールバック内ではすべて引数の `work` コンテキストを使用し、外側の `ctx` を混用していない。goroutine での並行 DB 操作が必要な場合は、各 goroutine で独立した `RequiresNew` または `uow.Detach` のトップレベル UOW を開いている（同一 UOW 内で単一接続を共有して SQL を並行実行していない）。
- [ ] `OnCompleted` 内で信頼性保証が必要な書き込みや外部通知を行っていない。
- [ ] 決済や注文作成などの重要書き込みに対して、[Command の冪等性](idempotency.md) と `UOW_COMMIT_UNKNOWN` の突合処理を計画している。

**おすすめの読み進め方**：
1. [中立データアクセスとデータベース選択](database.md)：上記の `BookStore` に対応する `books/repository.go` を実装し、PostgreSQL／MySQL／SQLite 間でコードを中立に保つ方法を学びます。
2. [トランザクション伝播チュートリアル](../tutorials/transactions.mdx)：実際の PostgreSQL を使って `Required` と `RequiresNew` を自分の手で検証します。
3. [高信頼イベント配送の組み立て](../events/reliable-delivery.md)：Local Event と Outbox を UOW の完了フェーズへ組み込む方法を学びます。
