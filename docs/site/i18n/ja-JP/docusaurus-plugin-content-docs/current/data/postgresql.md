---
title: PostgreSQL Adapter の組み立て
sidebar_label: PostgreSQL
description: コンポジション層で pgxpool と PostgreSQL Adapter を接続し、RLS、最小権限 DB ロール、およびネイティブ pgx 拡張の境界を理解します。
---

> **アーキテクチャ上の位置づけ**：`Composition Root (composition/database.go)` **`[ pgxpool を生成 → &postgres.Resource{} でラップ ]`** `→ uow.NewManager へ渡す`
>
> **前提知識の推奨**：先に[中立データアクセスとデータベース選択](database.md)の `books/repository.go` と `NewDatabaseService` を完了しておいてください。

PostgreSQL は panGOlin で最も機能が充実した推奨データベースです（エンジン級 RLS、読み取り専用トランザクション、さらにフレームワーク組み込みの組織ガバナンス、Audit、Outbox／Inbox、Jobs Adapter に完全対応）。本ページでは、`pgx` 型を Application に漏洩させることなくコンポジション層へ PostgreSQL をクリーンに接続する方法を説明します。

---

## 1. コンポジション端で `database.Resource` を構築する

以下の完全なファイルはアプリケーションの `composition/database.go` に配置できます。コネクションプールの作成者が責任を持って、アプリ終了時（受付停止、Drain、および UOW クリーンアップ完了後）に返却された `cleanup` 関数を呼び出します。

```go
package composition

import (
	"context"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OpenPostgresResource は起動コンポジション層で pgx コネクションプールを生成し、中立な database.Resource を返します。
// dsn は信頼できる起動設定またはシークレットサービスから提供されるべきであり、外部リクエストによる動的指定は決して受け付けません。
func OpenPostgresResource(ctx context.Context, dsn string) (database.Resource, func(), error) {
	// ステップ 1：起動設定に基づき pgxpool を生成（接続数やタイムアウトは DSN または pgxpool.ParseConfig で調整可能）。
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	// ステップ 2：起動段階で即座に Ping して DB 到達性を確認。失敗時はリークを防ぐため即座にプールをクローズ。
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, nil, err
	}
	// ステップ 3：database.Resource を実装する postgres.Resource とクローズ用クリーンアップ関数を返却。
	return &postgres.Resource{Pool: pool}, pool.Close, nil
}
```

返却された `database.Resource` を前章の `books.NewDatabaseService(resource)` に直接渡すことで、呼び出しチェーン全体が接続されます。

---

## 2. マルチテナントと PostgreSQL RLS による二重防御

panGOlin は PostgreSQL に対して「**アプリケーション SQL 条件 + データベース RLS**」の二重分離を採用し、単一のミスによるテナント間のデータ漏洩を防ぎます。

```text
UOW がトランザクションを開始時 ──▶ transaction-local な SET LOCAL を自動実行（現在の Tenant / ScopeRef を書き込み）
                                    │
                                    ├── 防御線 1：Repository SQL に完全な owner WHERE 条件を付与
                                    └── 防御線 2：PostgreSQL FORCE RLS Policy が同一の session 変数を照合
```

### 本番デプロイで必ず守るべき 3 つの DB 権限鉄則

1. **アプリケーション接続アカウント（`app_role`）は絶対に `SUPERUSER`、テーブル所有者（table owner）、`BYPASSRLS` 権限保有者、またはそれらの権限を持つロールのメンバー（`NOINHERIT` / `SET ROLE` を含む）であってはならない**：さもなければ PostgreSQL が RLS Policy をそのままスキップし、第 2 の防御線が無意味になります！起動時に `res.ValidateAppRole(ctx)`（または `postgres.ValidateAppRole(ctx, pool)`、必要に応じて `postgres.WithOwnedSchemas(...)`・`postgres.WithForceRLSTables(...)` を併用）を呼び出し、fail-closed 検証で違反時に `postgres.ErrUnsafeRole` を返して起動を遮断してください。
2. **すべてのテナント業務テーブルで `ENABLE ROW LEVEL SECURITY` と `FORCE ROW LEVEL SECURITY` を有効化する**。
3. **実環境テストで分離を検証する**：`resource.Capabilities()` は「PostgreSQL が RLS 機構をサポートしている」ことを表すだけで、テーブルに適切な Policy が設定済みであることまでは保証しません。[マイグレーション](migrations.md)のデプロイ後、必ず実際の `app_role` でテナント越境の読み書きが遮断されることを検証してください。

> ロール分離とクロステナント設計の詳細は、[マルチテナントとデータ分離](../security/multi-tenancy.md)および[リソース Scope と組織拡張](../security/resource-scopes.md)を参照してください。

---

## 3. ネイティブ `postgres.Current` と簡潔なエラーマッピングが必要な場面

- **一般的な業務 Repository**：統一して中立な `database.Current(ctx)` または `database.CurrentWithScope(ctx)` を使用します。
- **PostgreSQL／pgx 固有の機能（例：`pgx.Batch`、配列型、専用コマンド）を必要とする Infrastructure Adapter**：`postgres.CurrentWithScope(ctx, write)` を呼ぶことでネイティブ Executor と信頼できる `scope.ScopeRef` を 1 ステップで取得でき（`write=true` は今回の書き込み意図を示し、読み取り専用 UOW なら即座に拒否されます）、さらに `postgres.MapError(err)` により `pgx.ErrNoRows` や一意制約違反（SQLSTATE `23505`、`postgres.IsUniqueViolation(err)` でも検査可能）を元のドライバ cause を保持したまま中立な `database.ErrNoRows`／`database.ErrConflict` へ変換できます。
- **同一 UOW セッションの共有**：ネイティブ `postgres.Current` と中立 `database.Current` の背後で操作しているのは同一トランザクションかつ同一コネクションです。したがって**同一 UOW 内で SQL を並行実行してはなりません**（2 つの入り口から同時にクエリを投げないでください）。goroutine 間で並行 DB 操作が必要な場合は、各 goroutine で `RequiresNew` または `uow.Detach` により独立した UOW とコネクションを開いてください。

---

## 4. よくある落とし穴

- **❌ 複数行クエリ後に `rows.Close()` や `rows.Err()` の確認を忘れる**：UOW がコネクションを依然として占有中（`ErrBusy`）と判断し、Commit できなくなります。また `Rows` カーソルを `Within` コールバックの外へ持ち出しては絶対になりません。
- **❌ Repository 内で独自に `pool.Begin()` を呼ぶ**：UOW をバイパスすると transaction-local RLS が設定されず、`Required` ロールバックにも参加できず、Outbox／Local Events も発火しません。

## 次のステップ

- 他のデータベースへの同時対応が必要ですか？ **[MySQL Adapter](mysql.md)** と **[SQLite Adapter](sqlite.md)** をご覧ください。
- テーブル構造の管理に進みますか？ **[データベースマイグレーションのデプロイ](migrations.md)** へ進みましょう。


---

## PostgreSQL RLS 二態モード（`enforced | app_only`）

`v0.10.0` では、`CREATEROLE` を持たないマネージド PostgreSQL 単一アカウントや既存システムとの共存移行向けに `database.postgres.rls_mode`（既定 `enforced`）を追加しました：

- **`enforced`（既定）**：分離ロール（`pangolin_app` / `pangolin_worker`）・`FORCE ROW LEVEL SECURITY`・`set_config` を維持し、`Capabilities().RowLevelSecurity` は `true` を返します。
- **`app_only`（明示選択）**：非 Superuser の単一オーナーアカウントで移行・稼働でき、`set_config` をスキップし、`Capabilities().RowLevelSecurity` は正直に `false` を返します（アプリ層 `uow` / `datafilter` / `archguard` で隔離を維持）。
- **履歴 `.sql` 不変**：`persistence/migration.WithPostgresRLS(false)` は Goose statement 単位で RLS/Policy/ロール権限文を除外しつつ、正規 SHA-256 は元の `.sql` で計算し `rls_posture` に記録します。
- **双方向切替**：`migration.ReconcilePostgresRLS` または `pangolin migrate reconcile-rls --mode=enforced|app_only [--dsn DSN]` を使用します。
