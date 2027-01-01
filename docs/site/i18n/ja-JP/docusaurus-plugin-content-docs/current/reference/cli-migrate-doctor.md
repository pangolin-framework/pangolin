---
title: "データベースマイグレーション：pangolin migrate"
sidebar_label: migrate（マイグレーション）
description: pangolin migrate create、デプロイ用の go run ./cmd/migrate、pangolin migrate status のワークフロー・引数・よくあるエラーの対処法を解説します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

本ページでは、CLI 生成プロジェクトのデータベースマイグレーションワークフロー（`pangolin migrate create`、`go run ./cmd/migrate`、`pangolin migrate status`）を説明します。

> **関連コマンド**: オフラインおよび実機ヘルスチェックは **[環境診断：`pangolin doctor`](cli-doctor.md)** へ、データシードコマンドは **[データシード：`pangolin seed`](cli-seed.md)** へ移動しました。
>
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

## 4. `pangolin migrate reconcile-rls` と `pangolin check`

- **`pangolin migrate reconcile-rls --mode=enforced|app_only [--dsn DSN]`**：デプロイロック下で既存 PostgreSQL の RLS 状態を双方向に切り替え、データと正規 SHA-256 checksum を保持します。
- **`pangolin check [--json]`**：外部 CLI から `EnforceAppArchitecture`・`EnforceModuleContracts`・`EnforceClockDiscipline`・`EnforceZeroEscapeBudget`・非ブロッキング `CheckAuthzDesign`（`"strictAuthzDesign": true` で厳格化）・`archguard_test.go` 改ざん検知を実行します（`pangolin doctor` にも統合済み）。

---

## 5. よくあるエラーと対処法

| エラーメッセージ | 原因 | 対処法 |
|---|---|---|
| `registered --module required` | `--module` が未指定、または該当モジュールが `pangolin.json` に未登録 | 先に `pangolin module add` でモジュールを登録するか、モジュール名の綴りを確認してください |
| `PANGOLIN_MIGRATION_DSN required` | `PANGOLIN_MIGRATION_DSN` を設定せずに `migrate status` を実行した | 現在のターミナルに `PANGOLIN_MIGRATION_DSN` を設定して再実行してください |

## 次のステップ

- マイグレーション適用後にプロジェクトと実機環境を確認する：**[環境診断：`pangolin doctor`](cli-doctor.md)**。
- モジュール DAG 順で冪等データシードを実行する：**[データシード：`pangolin seed`](cli-seed.md)**。
- OpenAPI 仕様を出力する：**[仕様出力：`pangolin generate openapi`](cli-openapi-upgrade.md)**。
