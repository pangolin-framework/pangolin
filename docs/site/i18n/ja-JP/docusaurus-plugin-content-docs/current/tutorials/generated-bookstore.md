---
title: CLI で自分の Bookstore を作る
sidebar_label: CLI で Bookstore 構築
description: pangolin CLI を使って独立した Go プロジェクト（tenant-only と organization の 2 種類のプロファイルに対応）を一発生成し、テスト可能な業務モジュールの追加、OpenAPI 生成、doctor 診断の実行方法を学びます。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **アーキテクチャ上の現在地**：**`[ プロジェクト導入の出発点：pangolin CLI による独立プロジェクト生成 → Docker 起動検証 → module add による業務拡張 → doctor 診断 ]`**
>
> **おすすめの導入ポイント**：panGOlin を新規プロジェクトへ本格導入する際は、このページから始めるのが最もおすすめです。ここでは **CLI が生成する独立プロジェクト**（作成・取得ともに **HTTP 200**、フィールドは `id`/`title`）を扱います。リポジトリ同梱の `examples/bookstore`（201 + `version`）とは仕様が異なります。

## 事前準備

- **Go 1.27.4**、**Docker Linux Engine / Compose**。
- **ターミナル環境**：Windows では **PowerShell**、Linux / macOS では **Bash** と `curl`。
- ローカルの loopback ポート **`15642`・`18280`・`18281`** が他プロセスに使われていないこと。
- `go install` で `pangolin` CLI を導入するだけで利用でき、Node.js や Python は不要です。

---

## 1. CLI をインストールして独立プロジェクトを生成する（Tenant-only デフォルトプロファイル）

対象の作業ディレクトリで以下を実行します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# ステップ 1：pangolin v0.11.1 CLI をインストール（導入済みなら省略可）
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1

# ステップ 2：独立プロジェクト bookstore を生成
pangolin new bookstore --template modular-monolith
cd bookstore

# ステップ 3：即座にユニットテストを実行し、クリーンにビルド・テストできることを確認
go test ./...
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# ステップ 1：pangolin v0.11.1 CLI をインストール（導入済みなら省略可）
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1

# ステップ 2：独立プロジェクト bookstore を生成
pangolin new bookstore --template modular-monolith
cd bookstore

# ステップ 3：即座にユニットテストを実行し、クリーンにビルド・テストできることを確認
go test ./...
```

</TabItem>
</Tabs>

`Created bookstore profile tenant-only runtime 0.11.1` とテスト成功の出力が表示されるはずです。以降のコマンドはすべて自分の **`bookstore`** ディレクトリ内で実行します。

> **マネージド Runtime Bundle について**：`pangolin new` が生成するプロジェクトには、CLI と同バージョン（`0.11.1`）の `framework/` バンドルと `runtime-manifest.json` ハッシュマニフェストが同梱され、再現可能なオフラインビルドと整合性検証を保証します。将来のアップグレードには必ず [安全なアップグレードワークフロー](../reference/upgrading.md)（`pangolin upgrade`）を使用し、一部ファイルだけを手動で差し替えないでください。

---

## 2. Docker Compose でサービスを一括起動する

**`bookstore`** ルートディレクトリで次を実行します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
docker compose up -d --build --wait
(Invoke-WebRequest http://localhost:18281/readyz).StatusCode
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
docker compose up -d --build --wait
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:18281/readyz
```

</TabItem>
</Tabs>

期待される出力は **`204`** です。Compose は自動的に PostgreSQL → ローカルデモ IdP → ワンショットのデプロイ Migration ジョブ（独立 migrator ロール）→ API（RLS 保護下の app ロール）を順に起動します。まだ準備完了にならない場合は `docker compose logs api migrate` でマイグレーションの完了状況を確認してください。

---

## 3. ログイン・書籍作成・冪等性保護（二重送信防止）を実測する

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. alice@tenant-a の JWT を取得（有効期限 5 分）
$login = Invoke-RestMethod -Method Post http://localhost:18280/token `
  -ContentType application/json -Body '{"subject":"alice","tenant_id":"tenant-a"}'

# 2. Authorization と Idempotency-Key を付けて書籍を作成
$headers = @{
  Authorization     = "Bearer $($login.access_token)"
  'Idempotency-Key' = 'first-book'
}
$body = '{"id":"book-1","title":"My first generated app"}'
Invoke-RestMethod -Method Post http://localhost:18281/books `
  -Headers $headers -ContentType application/json -Body $body

# 3. 作成したばかりの書籍を読み戻す
Invoke-RestMethod http://localhost:18281/books/book-1 -Headers $headers
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. alice@tenant-a の JWT を取得（有効期限 5 分）
TOKEN=$(curl -fsS -X POST http://localhost:18280/token \
  -H 'Content-Type: application/json' \
  -d '{"subject":"alice","tenant_id":"tenant-a"}' \
  | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')

# 2. Authorization と Idempotency-Key を付けて書籍を作成
curl -fsS -X POST http://localhost:18281/books \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Idempotency-Key: first-book' \
  -H 'Content-Type: application/json' \
  -d '{"id":"book-1","title":"My first generated app"}'
echo

# 3. 作成したばかりの書籍を読み戻す
curl -fsS http://localhost:18281/books/book-1 \
  -H "Authorization: Bearer $TOKEN"
echo
```

</TabItem>
</Tabs>

### 冪等性保護を検証する（再送してみよう！）
- **まったく同じ `POST` を再実行する**：`Idempotency-Key` と `body` が完全一致するため、サーバは二重書き込みを行わず、元の結果（HTTP 200）を安全にリプレイします。
- **`'first-book'` のまま `title` だけを変えて送る**：古いキーを別データに誤用するのを防ぐため、即座に **`409 Conflict`**（`IDEMPOTENCY_CONFLICT`）が返ります！

> **裏側で行われていること**：API は単一トランザクション内で書籍・必須 Audit・冪等性成功結果・Outbox イベントをアトミックに保存しました。Outbox を NATS へ配信したい場合は [信頼性の高いイベント配信](../events/reliable-delivery.md) に従って独立 Worker を接続できます。

---

## 4. 複数チーム・組織の分離が必要？ `--with organization` プロファイルを生成する

親ディレクトリに戻り、組織機能を有効化した別のプロジェクトを生成します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
cd ..
pangolin new bookstore-org --template modular-monolith --with organization
cd bookstore-org
go test ./...
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
cd ..
pangolin new bookstore-org --template modular-monolith --with organization
cd bookstore-org
go test ./...
```

</TabItem>
</Tabs>

`--with organization` を指定すると、完全な Enterprise / Organization ガバナンスモジュール、管理 API、ScopeAware マイグレーション、および対応する Bookstore 実装が一括生成されます（既定の `tenant-only` には組織コードや組織テーブルが一切含まれません）。

前のプロジェクトが稼働中の場合は、別ポートを指定して起動すれば衝突を避けられます：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$env:PANGOLIN_PG_PORT = '15643'
$env:PANGOLIN_IDP_PORT = '18290'
$env:PANGOLIN_API_PORT = '18291'
docker compose up -d --build --wait
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
PANGOLIN_PG_PORT=15643 PANGOLIN_IDP_PORT=18290 PANGOLIN_API_PORT=18291 \
  docker compose up -d --build --wait
```

</TabItem>
</Tabs>

`http://localhost:18290/token` から `alice`/`tenant-a` トークンを取得したら、以下のヘッダを付けて `18291` を呼び出します：
- **Org A**：`X-Scope-Kind: org.organization`、`X-Scope-ID: 00000000-0000-4000-8000-000000000002`
- **Org B**：`X-Scope-ID` の末尾を `003` に変更

2 つの組織は同じ `id` の書籍をそれぞれ作成でき、データは完全に分離されます。ガバナンス API の詳細は [組織ガバナンスガイド](../security/organizations.md) を参照してください。

> **設定ファイルだけの変更でプロファイルを切り替えないでください**：既存プロジェクトを `tenant-only` から `organization` へ移行するには [前方データベースマイグレーション](../data/migrations.md) の実行が必須です。API は起動時に DB プロファイルを検証し、不一致の場合は Ready になることを拒否します。

---

## 5. 生成プロジェクトに最初の業務モジュールを追加する（実践の核心！）

生成されたプロジェクト内では、わずか数個のコマンドで新しい業務モジュールを追加できます：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. 完全な契約・サービス実装・コンストラクタ注入・ユニットテストを備えた垂直スライスモジュールを追加
pangolin module add catalog --depends persistence,authorization --preset service

# 2. プロジェクト全体で一意な連番の Goose SQL マイグレーション雛形を生成
pangolin migrate create add_catalog --module catalog

# 3. 現在のプロファイルに対応する OpenAPI 3.1 仕様を出力
pangolin generate openapi

# 4. プロジェクトとビルドの静的ヘルスチェックを実行
pangolin doctor

# 5. 直ちにテストを実行し、新モジュールがコンパイルでき全テスト通過することを確認！
go test ./...
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. 完全な契約・サービス実装・コンストラクタ注入・ユニットテストを備えた垂直スライスモジュールを追加
pangolin module add catalog --depends persistence,authorization --preset service

# 2. プロジェクト全体で一意な連番の Goose SQL マイグレーション雛形を生成
pangolin migrate create add_catalog --module catalog

# 3. 現在のプロファイルに対応する OpenAPI 3.1 仕様を出力
pangolin generate openapi

# 4. プロジェクトとビルドの静的ヘルスチェックを実行
pangolin doctor

# 5. 直ちにテストを実行し、新モジュールがコンパイルでき全テスト通過することを確認！
go test ./...
```

</TabItem>
</Tabs>

### 生成プロジェクトの Root 組み立て構造を理解する（なぜ拡張しやすいのか？）
- **`foundation` プラットフォームモジュール**：DB、UOW、Scope、Outbox、Idempotency などの基盤を一元所有し、公開契約を Export します。
- **`--depends persistence,authorization`**：CLI がコンパイル時の型付き依存 `module.Of[foundation.Module]()` へ自動変換するため、サービスのコンストラクタ引数に `uow.UnitOfWorkManager` や `foundation.ScopeAccess` を書くだけで自動注入されます！
- **`--preset service` / `--preset crud`**：`--preset service` は `go test ./...` に通る `application` 契約／実装とユニットテストを生成します。`v0.10.0` からは `--preset crud` で完全準拠の垂直スライス（二重権限 `ResourcePolicy`・マイグレーション・実 SQLite `pangolintest` テスト）も生成でき、`--preset` 省略時は最小雛形になります。
- **`pangolin doctor` と `pangolin doctor --live`**：既定の `doctor` はオフライン静的検査（ファイル・manifest・`go build ./...`）のみを行い、DB / Migration / API は `SKIP` と表示します。環境を起動した後に **`pangolin doctor --live`** を実行すれば、Compose・DB 接続・Migration Ledger・`/livez` / `/readyz` を段階的に検証できます（DSN の機密情報は決して出力しません）。

---

## 6. デモ環境の停止とクリーンアップ

生成プロジェクトのディレクトリ内で以下を実行すると、そのプロジェクト専用のコンテナとローカルボリュームを安全に削除できます：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
docker compose down --volumes --rmi local
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
docker compose down --volumes --rmi local
```

</TabItem>
</Tabs>

## 次のステップ

- CLI の全サブコマンド・引数・環境変数一覧：[pangolin CLI リファレンス](../reference/cli.md)（[プロジェクト作成](../reference/cli-new.md)、[モジュール追加](../reference/cli-module.md)、[マイグレーション](../reference/cli-migrate-doctor.md)、[環境診断](../reference/cli-doctor.md)、[データシード](../reference/cli-seed.md)、[開発シークレット](../reference/cli-secrets.md)、[OpenAPI 出力](../reference/cli-openapi-upgrade.md)、[安全アップグレード](../reference/cli-upgrade.md) を含む）。
- 新規モジュールにマルチテナント動的設定やキャッシュを追加する：[階層化設定と Features](../platform/settings.mdx)。
- 生成プロジェクトの Framework Runtime を安全にアップグレードする方法：[バージョン選択とアップグレード](../reference/upgrading.md)。
