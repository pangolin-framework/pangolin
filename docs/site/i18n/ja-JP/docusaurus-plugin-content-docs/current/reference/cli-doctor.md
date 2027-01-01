---
title: "環境診断：pangolin doctor"
sidebar_label: doctor（環境診断）
description: オフライン静的検査 pangolin doctor と実機環境検査 pangolin doctor --live の検査項目・期待される出力・エラー対処法を解説します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

```text
pangolin doctor [--live]
```

`doctor` は「オフライン静的検査」と「実機環境検査」を厳格に分離しており、いずれも**読み取り専用の検証のみを行い、Docker Compose を自動起動したり、DSN の機密情報を画面に出力したりすることは一切ありません**。

> **関連コマンド**: データベースマイグレーションについては **[データベースマイグレーション：`pangolin migrate`](cli-migrate-doctor.md)**、データシードについては **[データシード：`pangolin seed`](cli-seed.md)** を参照してください。
>
> **作業ディレクトリの注意**: 本ページのコマンドはすべて**生成プロジェクトのルートディレクトリ**で実行してください。

---

## 1. オフライン診断（デフォルト：`pangolin doctor`）

以下の項目を順番に検査します（タイムアウト上限 2 分）。

| 出力項目 | 検査内容 | 失敗時の主な原因 |
|---|---|---|
| `[PASS] project files` | `pangolin.json` が有効で CLI と互換バージョンであり、`go.mod` と `modules/registry.go` が通常ファイルであること | プロジェクトルートにいない、または主要ファイルが欠落・シンボリックリンク化している |
| `[PASS] runtime manifest` | `framework/go.mod` が存在し、`runtime-manifest.json` 内の全管理対象ファイルの SHA-256 がローカルの `framework/` と一致すること | `framework/` 配下のファイルを手動変更した、または `runtime-manifest.json` が破損している |
| `[PASS] go build ./...` | `go build -mod=readonly ./...` でプロジェクト全体をコンパイルし、ビルド前後で `go.mod` と `go.sum` が 1 バイトも変化していないことを検証 | コンパイルエラー、または `go.mod` / `go.sum` が tidy されていない |
| `[PASS] archguard check` / `[PASS] archguard` | `pangolin check` を実行（`archguard` AI 鉄籠・`archguard_test.go` 改ざん検知・非ブロッキング `CheckAuthzDesign` `[ADVISORY]` 警告；`"strictAuthzDesign": true` 時はエラー終了） | 規約違反、未承認のエスケープ指示子、または `archguard_test.go` の改変 |
| `[SKIP] database, requires --live` | オフラインモードのためデータベース接続検査をスキップしたことを明示 | — |
| `[SKIP] migrations, requires --live` | オフラインモードのためマイグレーション台帳検査をスキップしたことを明示 | — |

---

## 2. 実機診断（`pangolin doctor --live`）

まず上記のオフライン静的検査をすべて通過したうえで、以下の 5 つの実機検査を順次実行します（各検査に 3〜5 秒の有界タイムアウトを設定し、全項目の結果を個別に出力します）。

| 出力項目 | 実際の検査内容 | 必要な環境変数／前提条件 |
|---|---|---|
| `[PASS] compose state` | `docker compose ps --format json` を実行し、プロジェクト内の `api` サービスが `running` 状態であることを確認 | `docker compose up -d` で Compose サービスが起動済みであること |
| `[PASS] database connection` | `pgx` で接続しデータベースへ `Ping` を実行（タイムアウト 5 秒） | `PANGOLIN_DSN`（最小権限アプリロール） |
| `[PASS] migration ledger` | `pangolin.goose_db_version` を照会し、少なくとも 1 件の `is_applied = true` が存在することを確認 | `PANGOLIN_MIGRATION_DSN` |
| `[PASS] API /livez` | `GET <API_URL>/livez` が HTTP `2xx` を返すこと（タイムアウト 3 秒） | `PANGOLIN_API_URL`（未設定時は `http://127.0.0.1:${PANGOLIN_API_PORT:-18281}`） |
| `[PASS] API /readyz` | `GET <API_URL>/readyz` が HTTP `2xx` を返すこと（タイムアウト 3 秒） | 同上 |

全項目が成功すると末尾に `[PASS] doctor --live` を出力します。1 つでも失敗した場合は該当する `[FAIL]` 行を出力し、`doctor --live completed with failures`（非ゼロ終了コード）で終了します。

---

## 3. デュアル環境での診断実行例と期待される出力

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
[PASS] archguard check
[PASS] archguard
[PASS] compose state
[PASS] database connection
[PASS] migration ledger
[PASS] API /livez
[PASS] API /readyz
[PASS] doctor --live
```

---

## 4. よくあるエラーと対処法

| エラーメッセージ | 原因 | 対処法 |
|---|---|---|
| `[FAIL] runtime manifest: bundled runtime checksum mismatch` | `framework/` 配下のファイルが手動で変更されている | `framework/` への変更を元に戻してください。管理対象ランタイムは直接編集せず、更新には必ず `pangolin upgrade` を使用してください |
| `[FAIL] compose state: Docker Compose is unavailable or no running project service returned` | Compose が未起動、または `api` コンテナが終了している | `docker compose ps` および `docker compose logs api migrate` で状態を確認してください |
| `[FAIL] API /readyz: HTTP 503` | API は起動しているが DB 接続または起動時互換性チェックの準備ができていない | PostgreSQL の健全性と `go run ./cmd/migrate` の完了を確認してください |

## 次のステップ

- 冪等データシードを実行する：**[データシード：`pangolin seed`](cli-seed.md)**。
- OpenAPI 仕様を出力する：**[仕様出力：`pangolin generate openapi`](cli-openapi-upgrade.md)**。
