---
title: "マイグレーションと診断：pangolin migrate と pangolin doctor"
description: pangolin migrate create、migrate status、デプロイ用の go run ./cmd/migrate、およびオフライン診断 pangolin doctor と実機診断 pangolin doctor --live の詳細と結果の読み方を解説します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

本ページでは、CLI 生成プロジェクトの 2 つの運用コマンド群を説明します。
1. **データベースマイグレーションワークフロー**: `pangolin migrate create`、`go run ./cmd/migrate`、`pangolin migrate status`
2. **階層別ヘルスチェック**: `pangolin doctor`（オフライン静的検査）と `pangolin doctor --live`（実機環境検査）

> **作業ディレクトリの注意**: 本ページのコマンドはすべて**生成プロジェクトのルートディレクトリ**で実行してください。

---

## 1. マイグレーションファイルの作成：`pangolin migrate create`

```text
pangolin migrate create NAME --module MODULE
```

| 引数／フラグ | 必須 | 説明 |
|---|---|---|
| `NAME` | はい（flags より前に指定） | マイグレーションの説明名。`^[a-z][a-z0-9_]{0,47}$` に一致必須（Go 予約語・`main` 不可） |
| `--module` | はい | `pangolin.json` に登録済みの有効なモジュール名 |

### 動作の詳細

- CLI は `modules/` 配下の既存 `.sql` ファイルのプレフィックス番号を走査し、プロジェクト基準値 **`5000000`** より大きいグローバル一意・単調増加の連番を割り当てます（最初のユーザーマイグレーションは `5000001_<name>.sql` になります）。
- ファイルは `modules/<module>/migrations/<seq>_<name>.sql` に作成され、初期内容はフォワードオンリー安全な Goose テンプレートになります。
  ```sql
  -- +goose Up
  -- Add forward-only SQL, owner constraints, grants and FORCE RLS here.

  -- +goose Down
  SELECT 1;
  ```
- 同一モジュール内に `_<name>.sql` で終わるファイルが既に存在する場合、CLI はコマンドを拒否します（`migration already exists`）。

---

## 2. デプロイ時のマイグレーション適用：`go run ./cmd/migrate`

> **重要なセキュリティ境界**: `pangolin` CLI 自体はデータベースに対して DDL を**一切実行しません**。また、生成プロジェクトの API も起動時に**読み取り専用の互換性チェック（`CheckCompatibility`）を行うだけ**で、自動マイグレーションは絶対に実行しません。スキーマ変更の適用は、生成プロジェクト組み込みのデプロイ用エントリポイント `cmd/migrate` から行ってください。

`go run ./cmd/migrate` は環境変数 `PANGOLIN_MIGRATION_DSN` を読み込み、PostgreSQL のグローバル Session Advisory Lock の下でモジュール依存順に以下を実行します。
1. 組み込みプラットフォームマイグレーション：`tenant`、`audit`、`scope`、`events`、`capacity`、`idempotency`、`bookstore`、および現在のプロファイル用マイグレーション（`organization` を含む）。
2. `modules/<name>/migrations/*.sql` 配下のすべてのユーザー追加マイグレーション（`pangolin.json` のモジュール依存順に従って実行）。
3. 有界イベントキュー配額の冪等なプロビジョニング（`ProvisionQueues`）。
4. `--seed` フラグが指定された場合、**ローカルの使い捨てデモ専用**のサンプルメンバーシップ（`alice`）および scope シードデータを投入します（**本番環境では `--seed` を絶対に指定しないでください**）。

---

## 3. マイグレーション状態の確認：`pangolin migrate status`

```text
pangolin migrate status
```

- `PANGOLIN_MIGRATION_DSN` を用いて `pangolin.goose_db_version` テーブルを読み取り専用で照会し、適用済みバージョンを `id` 順に出力します。
  ```text
  1000001 applied=true
  ...
  5000000 applied=true
  5000001 applied=true
  ```
- デプロイマイグレーションが一度も適用されていない場合は、`migration status unavailable; apply deployment migrations first` を返します。

### デュアル環境でのマイグレーション実行例

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. catalog モジュール用の新しいマイグレーション雛形を作成
pangolin migrate create add_catalog --module catalog

# （modules/catalog/migrations/5000001_add_catalog.sql を編集し、テーブル・権限・FORCE RLS を追加）

# 2. DDL 権限を持つデプロイ用接続でマイグレーションを適用（ローカルデモでは --seed 追加可）
$env:PANGOLIN_MIGRATION_DSN = 'postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
go run ./cmd/migrate

# 3. Goose 台帳を読み取り専用で照会し、全バージョンが applied=true であることを確認
pangolin migrate status
Remove-Item Env:PANGOLIN_MIGRATION_DSN
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. catalog モジュール用の新しいマイグレーション雛形を作成
pangolin migrate create add_catalog --module catalog

# （modules/catalog/migrations/5000001_add_catalog.sql を編集し、テーブル・権限・FORCE RLS を追加）

# 2. DDL 権限を持つデプロイ用接続でマイグレーションを適用（ローカルデモでは --seed 追加可）
export PANGOLIN_MIGRATION_DSN='postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
go run ./cmd/migrate

# 3. Goose 台帳を読み取り専用で照会し、全バージョンが applied=true であることを確認
pangolin migrate status
unset PANGOLIN_MIGRATION_DSN
```

</TabItem>
</Tabs>

---

## 4. オフラインおよび実機診断：`pangolin doctor` と `pangolin doctor --live`

```text
pangolin doctor [--live]
```

`doctor` は「オフライン静的検査」と「実機環境検査」を厳格に分離しており、いずれも**読み取り専用の検証のみを行い、Docker Compose を自動起動したり、DSN の機密情報を画面に出力したりすることは一切ありません**。

### オフライン診断（デフォルト：`pangolin doctor`）

以下の項目を順番に検査します（タイムアウト上限 2 分）。

| 出力項目 | 検査内容 | 失敗時の主な原因 |
|---|---|---|
| `[PASS] project files` | `pangolin.json` が有効で CLI と互換バージョンであり、`go.mod` と `modules/registry.go` が通常ファイルであること | プロジェクトルートにいない、または主要ファイルが欠落・シンボリックリンク化している |
| `[PASS] runtime manifest` | `framework/go.mod` が存在し、`runtime-manifest.json` 内の全管理対象ファイルの SHA-256 がローカルの `framework/` と一致すること | `framework/` 配下のファイルを手動変更した、または `runtime-manifest.json` が破損している |
| `[PASS] go build ./...` | `go build -mod=readonly ./...` でプロジェクト全体をコンパイルし、ビルド前後で `go.mod` と `go.sum` が 1 バイトも変化していないことを検証 | コンパイルエラー、または `go.mod` / `go.sum` が tidy されていない |
| `[SKIP] database, requires --live` | オフラインモードのためデータベース接続検査をスキップしたことを明示 | — |
| `[SKIP] migrations, requires --live` | オフラインモードのためマイグレーション台帳検査をスキップしたことを明示 | — |

### 実機診断（`pangolin doctor --live`）

まず上記のオフライン静的検査をすべて通過したうえで、以下の 5 つの実機検査を順次実行します（各検査に 3〜5 秒の有界タイムアウトを設定し、全項目の結果を個別に出力します）。

| 出力項目 | 実際の検査内容 | 必要な環境変数／前提条件 |
|---|---|---|
| `[PASS] compose state` | `docker compose ps --format json` を実行し、プロジェクト内の `api` サービスが `running` 状態であることを確認 | `docker compose up -d` で Compose サービスが起動済みであること |
| `[PASS] database connection` | `pgx` で接続しデータベースへ `Ping` を実行（タイムアウト 5 秒） | `PANGOLIN_DSN`（最小権限アプリロール） |
| `[PASS] migration ledger` | `pangolin.goose_db_version` を照会し、少なくとも 1 件の `is_applied = true` が存在することを確認 | `PANGOLIN_MIGRATION_DSN` |
| `[PASS] API /livez` | `GET <API_URL>/livez` が HTTP `2xx` を返すこと（タイムアウト 3 秒） | `PANGOLIN_API_URL`（未設定時は `http://127.0.0.1:${PANGOLIN_API_PORT:-18281}`） |
| `[PASS] API /readyz` | `GET <API_URL>/readyz` が HTTP `2xx` を返すこと（タイムアウト 3 秒） | 同上 |

全項目が成功すると末尾に `[PASS] doctor --live` を出力します。1 つでも失敗した場合は該当する `[FAIL]` 行を出力し、`doctor --live completed with failures`（非ゼロ終了コード）で終了します。

### デュアル環境での診断実行例

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. オフライン静的診断（Docker や DSN 設定不要）
pangolin doctor

# 2. サービス起動後の実機診断
$env:PANGOLIN_DSN = 'postgres://pangolin_app:local-app-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
$env:PANGOLIN_MIGRATION_DSN = 'postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable'
$env:PANGOLIN_API_URL = 'http://127.0.0.1:18281'
pangolin doctor --live

# 現在のシェルからデモ用環境変数を削除
Remove-Item Env:PANGOLIN_DSN, Env:PANGOLIN_MIGRATION_DSN, Env:PANGOLIN_API_URL
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. オフライン静的診断（Docker や DSN 設定不要）
pangolin doctor

# 2. サービス起動後の実機診断
PANGOLIN_DSN='postgres://pangolin_app:local-app-only@127.0.0.1:15642/pangolin_m0?sslmode=disable' \
PANGOLIN_MIGRATION_DSN='postgres://pangolin_bootstrap:local-bootstrap-only@127.0.0.1:15642/pangolin_m0?sslmode=disable' \
PANGOLIN_API_URL='http://127.0.0.1:18281' \
  pangolin doctor --live
```

</TabItem>
</Tabs>

### 期待される出力（`doctor --live` 全項目成功）

```text
[PASS] project files
[PASS] runtime manifest
[PASS] go build ./...
[PASS] compose state
[PASS] database connection
[PASS] migration ledger
[PASS] API /livez
[PASS] API /readyz
[PASS] doctor --live
```

---

## 5. データシードの実行：`pangolin seed`

:::tip[New in v0.2.0]
このセクションは **v0.2.0** で追加された新機能です（`v0.1.0` には含まれません）。
:::

```text
pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]
```

- `--dry-run`: `pangolin.json` からモジュール DAG のトポロジカル順序を計算し、実行予定のモジュールとテナント一覧を出力します（データは変更しません）。
- `--tenant`: 単一またはカンマ区切りの複数テナント ID を指定します（省略時は `host`）。
- `--module`: 指定した特定モジュールのシードのみを実行します。
- `--dry-run` なしの場合は、プロジェクト内の `go run ./cmd/seed` に引数を渡して実行します（詳細は **[データシーディング（Data Seeding）](../../data/seeding/)** を参照）。

---

## 6. よくあるエラーと対処法

| エラーメッセージ | 原因 | 対処法 |
|---|---|---|
| `registered --module required` | `--module` が未指定、または該当モジュールが `pangolin.json` に未登録 | 先に `pangolin module add` でモジュールを登録するか、モジュール名の綴りを確認してください |
| `PANGOLIN_MIGRATION_DSN required` | `PANGOLIN_MIGRATION_DSN` を設定せずに `migrate status` を実行した | 現在のターミナルに `PANGOLIN_MIGRATION_DSN` を設定して再実行してください |
| `[FAIL] runtime manifest: bundled runtime checksum mismatch` | `framework/` 配下のファイルが手動で変更されている | `framework/` への変更を元に戻してください。管理対象ランタイムは直接編集せず、更新には必ず `pangolin upgrade` を使用してください |
| `[FAIL] compose state: Docker Compose is unavailable or no running project service returned` | Compose が未起動、または `api` コンテナが終了している | `docker compose ps` および `docker compose logs api migrate` で状態を確認してください |
| `[FAIL] API /readyz: HTTP 503` | API は起動しているが DB 接続または起動時互換性チェックの準備ができていない | PostgreSQL の健全性と `go run ./cmd/migrate` の完了を確認してください |

## 次のステップ

OpenAPI 仕様の出力方法と同梱ランタイムの安全なアップグレード方法を学びます：**[仕様とアップグレード：`pangolin generate openapi` と `pangolin upgrade`](cli-openapi-upgrade.md)** へ進んでください。
