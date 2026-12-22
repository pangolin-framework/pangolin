---
title: データベースマイグレーションのデプロイ（Migrations）
sidebar_label: マイグレーション
description: 「デプロイ時 DDL マイグレーション」と「API 起動時互換性チェック」を分離する理由を理解し、Goose とグローバルロックを使ってマルチモジュール Schema を安全に管理する方法を学びます。
---

> **アーキテクチャ上の位置づけ**：`CI/CD デプロイフェーズ` **`[ 独立デプロイアカウントで runner.Apply を実行（グローバルロック付き）]`** `──▶ API 起動フェーズ` **`[ 読み取り専用チェック runner.CheckCompatibility ]`** `──▶ Module.Start`
>
> **前提知識の推奨**：PostgreSQL 接続が準備できており、アプリケーションの[起動チェック（StartupChecks）](../fundamentals/application-startup.mdx)を理解していること。

## なぜ API 起動時に「ついでに自動で Migration を流す」ことを禁止するのか？

多くの小規模フレームワークでは、API 起動時に自動で `ALTER TABLE` を実行しがちです。しかし複数レプリカ（Multiple Replicas）やマルチテナントの本番環境では、このやり方に 3 つの致命的なリスクが潜んでいます。

1. **過剰な権限付与**：API は毎日直接外部トラフィックにさらされます。その DB アカウントが `CREATE/ALTER/DROP TABLE` 権限を持っていると、ひとたび脆弱性が出たときのリスクが甚大になります。さらに PostgreSQL では table owner はデフォルトで RLS をバイパスしてしまいます！
2. **複数レプリカによる DDL の競合実行**：Kubernetes が同時に 5 つの Pod を起動すると、5 つのプロセスが同時に Migration を走らせてデッドロックやバージョン管理テーブルの破損を引き起こします。
3. **非互換なままの起動強行**：新旧バージョンのアプリが混在稼働している最中に Schema がすでに先行アップグレードされていたり未アップグレードだったりすると、バージョン範囲チェックのない API はリクエスト処理の途中で突然 SQL エラーを噴き出します。

panGOlin は責務を 2 つの独立フェーズに強制分離します。
- **デプロイプロセス（Migration Role）**：DDL 権限を持ち、`runner.Apply` を通じて PostgreSQL のグローバル Session Advisory Lock を取得したうえで、モジュール依存順に SQL Migration を直列適用します。
- **API プロセス（App Role・最小権限）**：DDL には一切触れず、起動前の `StartupChecks` で `runner.CheckCompatibility` のみを実行し、現在の DB バージョンがこの版数の API が許容する `[minimum, maximum]` 範囲内に収まっていることを確認します。収まっていなければ Ready 遷移を拒否します。

---

## 1. フレームワーク組み込み Migration ソース一覧

panGOlin の各モジュールは Go `embed` を通じてバージョン管理された SQL Migration を提供しています。大半のファイルは `migrations` サブディレクトリに配置されており（先に `fs.Sub` で取り出す必要があります）、`organization.Migrations()` のみ準備済みの `fs.FS` を直接返します。

| 有効化するフレームワーク機能 | Migration ソース | 備考 |
|---|---|---|
| ローカル Tenant 資格プロジェクション | `tenancy/postgres.Migrations` | `migrations` サブディレクトリ |
| 必須セキュリティ監査（Audit） | `platform/audit.Migrations` | `migrations` サブディレクトリ |
| 中立 Owner Catalog（`resource_scopes`） | `migration.ScopeMigrations` | ScopeAware テーブルを有効化する場合に必要 |
| 任意の組織ガバナンス（Enterprise／Organization） | `organization.Migrations()` | **Tenant-only モードではロードしないこと** |
| 高信頼イベント（Outbox／Inbox） | `events/postgres.Migrations` | `migrations` サブディレクトリ |
| イベント容量クォータ（Bounded Capacity） | `events/postgres.CapacityMigrations` | サブディレクトリは **`capacity_migrations`** |
| Command の冪等性 | `idempotency.Migrations` | `migrations` サブディレクトリ |
| 永続バックグラウンドジョブ（Jobs） | `platform/jobs/postgres.Migrations` | `migrations` サブディレクトリ |

`migration.JoinFS` を使って必要な機能すべてと自前の業務 Migration を各自のディレクトリにマウントし、`migration.ModuleMigrations{Module, Directory, DependsOn}` でモジュール間の Schema 依存順序を宣言します。

> **起動前の自動ガード**：バージョン番号はアプリケーション全体で一意でなければならず、依存先モジュールのバージョン番号は依存元より前である必要があります。依存欠如・循環・重複バージョン・順序逆転は、いかなる DDL 実行よりも前に拒否されます。

---

## 2. 完全なデプロイプログラム例：`setup/deployment.go`

以下の完全なファイルはプロジェクトの `setup/deployment.go` にそのまま配置できます。`minimum` と `maximum` はこのバージョンのアプリケーションが実際に互換性を持つ Schema バージョン範囲に合わせて記入し、他プロジェクトの数値をそのまま流用しないでください。

```go
package setup

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/persistence/migration"
	_ "github.com/jackc/pgx/v5/stdlib" // 標準 database/sql 向けに pgx を登録（Goose が使用）
)

// Deploy は CI/CD または独立デプロイコマンドから呼び出されます：グローバルロックを取得し、依存順に SQL Migration を適用し、最終互換性を検証します。
// 注意：渡す db には DDL 権限を持つデプロイ専用アカウントを使用し、コネクションプールの MaxOpenConns は最低 >= 2 にしてください。
func Deploy(
	ctx context.Context,
	db *sql.DB,
	source fs.FS,
	modules []migration.ModuleMigrations,
	minimum, maximum int64,
) error {
	// ステップ 1：統合済み fs.FS と許容バージョン範囲 [minimum, maximum] を紐づけた PostgreSQL Migration Runner を生成。
	runner, err := migration.NewPostgres(db, source, minimum, maximum)
	if err != nil {
		return err
	}
	// ステップ 2：グローバル PostgreSQL Session Advisory Lock の保護下でモジュール依存順に Goose マイグレーションを実行。
	// 2 つのデプロイプロセスが同時に起動しても、2 つ目は衝突せず安全に直列待機します。
	if err = runner.Apply(ctx, modules); err != nil {
		return err
	}
	// ステップ 3：マイグレーション完了後、即座にバージョン範囲を照合し、DB 状態がこのリリースの期待通りであることを確認。
	return runner.CheckCompatibility(ctx)
}
```

### 実行上の注意点
- `Deploy` に渡す `*sql.DB` は最低 **2 本の接続**を許可する必要があります（1 本はグローバル Advisory Lock の保持用、もう 1 本は Goose DDL 実行用）。また呼び出し元は終了時に責任を持って `Close()` を呼んでください。
- デプロイ途中でキャンセルされた場合（`ctx` キャンセル）でも、Runner は独立した有界クリーンアップコンテキストを用いてロックを解放します。解放成功を確認できない場合は、その接続を破棄することでデータベース側に Session Lock を自動解放させます。

---

## 3. API 起動時に互換性チェックを組み込む

API プロセス自体は **`Apply` を一切呼び出しません**。代わりに読み取り専用クエリ権限で Runner を構築し、`runner.CheckCompatibility` を `app.StartupChecks(...)`（または `runtime.Options.StartupChecks`）に登録します。
- チェックは **DI コンテナの Seal 後、かついずれの `Module.Start` よりも前** に実行されます。
- DB に Migration が未適用であったり、バージョンが古すぎたり新しすぎたりする場合、API は起動 0 秒目に明確なエラーを出して Ready への遷移を拒否します。

### Scope Provider の差し替えまたは組織モジュール削除時の追加チェック
プロジェクトでリソース Scope を有効にしている場合、起動チェックでは `postgres.ScopeInventory`（完全なメタデータを読み取れる信頼された接続経由で使用し、**RLS でフィルタリングされる通常の app Pool を使ってはなりません**）を用いて `registry.CheckInventory` も併せて呼び出し、中立 `resource_scopes`、業務テーブル、未完了イベント、未完了 Job の中に削除済みの Scope Kind が残留していないか確認してください。

### v0.8.2 名前空間を跨ぐバックフィルとモジュール完全性チェック

:::tip[New in v0.8.2]
フレームワークと下流プロダクトが `pangolin.goose_db_version` を共有し、プロダクト側が大きいバージョン帯（例：`9000001+`）を使用している場合でも、`v0.8.2` からは後から追加された小さい番号のフレームワーク Migration（例：`4930001`）が既定で安全に適用されます（`migration.WithAllowOutOfOrder(true)`、ADR21 参照）：
:::

- **モジュール単位の完全性検証**：起動チェックでは `runner.CheckModulesCompatibility(ctx, modules)`（または `migration.WithRequiredModules(modules)` 指定による `CheckCompatibility` 自動委譲）を使用し、登録されたモジュール DAG の全 SQL ファイルが `is_applied = true` かつ SHA-256 チェックサム一致であることを検証して、`MAX(version_id)` のみによる見落としを防ぎます。
- **厳密単調増加または独立台帳オプション**：単一ソースで厳密な単調増加を強制したい場合は `migration.WithAllowOutOfOrder(false)` を指定でき、台帳を分離したい場合は `migration.WithTableNames(versionTable, checksumTable)` と `migration.WithLockKey(key)` を指定できます。

---

## 4. Tenant-only から ScopeAware（組織分離）へアップグレードする安全な手順

**MySQL 8.4 への後付け**　バックアップを取り、関連する書き込みを停止します。Runner とモジュールを一緒に更新し、既定の順序外適用を使用します。`3100000` と `4000000` がそれぞれ Organization と Jobs を既存の `utf8mb4_bin` の親テーブルに合わせます。`3100002` で 3780 が出た場合は再実行できます。親行が一致しない場合は `tenant_id` と `enterprise_id` の大文字と小文字を確認し、テーブルと台帳を維持してください。`4800017` はトリガーを作成します。`log_bin=ON` かつ `log_bin_trust_function_creators=0` では 1419 を避けるために DBA に権限の確認を依頼してください。

既存の本番データベースにすでに業務データが入っており、デフォルトの Tenant-only から Enterprise／Organization 対応の ScopeAware Schema へアップグレードする必要がある場合は、必ず以下の順序を厳守してください。

1. **バックアップとリストア実地検証**：まず[バックアップ・リストア・アップグレード検査](../platform/backup-restore.md)に従い完全バックアップを取得し、隔離された空 DB でリストアをリハーサルします。
2. **書き込み停止と Drain**：API 受付と Worker のクレームを停止し、Drain と突合を完了させます。
3. **明示的なバックフィルと RLS のアトミック置換**：
   - 既存の業務データを明示的に `(TenantID, "tenant", TenantID)` へバックフィルします。
   - 完全な owner を含み、中立 `resource_scopes` カタログを参照する複合一意キーおよび複合外部キーを作成します。
   - **同一トランザクション内で古い permissive RLS Policy を削除し、新しい厳密 owner Policy をインストールします**（古い Policy を残すと、PostgreSQL が複数の permissive policy を `OR` で結合してしまい、意図せず権限が緩みます！）。
4. **アプリケーションの更新**：Bookstore はオプションの `infrastructure.ScopeUpgrade` サンプルを提供しており、`ScopedRepository` と組み合わせるために `books` を `scope_books` へアップグレードします。古い tenant-only API の互換性チェックは新しい Schema を自動拒否し、混在稼働を防止します。

---

## マイグレーションの黄金律

- **常にフォワードフィックス（Forward-only）**：一度本番へ適用した Migration ファイルは事後に書き換えてはなりません。修正が必要な場合は必ず次のバージョン番号の Migration を新規追加してください。
- **名前空間バックフィルとブランチ競合を区別する**：`v0.8.2` はチェックサム検証付きの `WithAllowOutOfOrder(true)` を既定で有効化し、`CheckModulesCompatibility` と組み合わせてフレームワーク＋プロダクト間の安全な補完適用を実現します。単一リポジトリで厳密な単調順序を強制したい場合は `migration.WithAllowOutOfOrder(false)` を明示してください。

## 次のステップ

データ層のコアはこれで一通り貫通しました！次はセキュリティとマルチテナント防御線へ進みます。**[拡張可能なログインと認証](../security/authentication.md)** から始めて、Tenant、認可、リソース Scope、高信頼イベントまで一気に繋げましょう。
