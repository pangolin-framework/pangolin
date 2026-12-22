---
title: Bookstore 設定リファレンス
sidebar_label: Bookstore 設定リファレンス
description: フレームワーク組み込みの Bookstore サンプル API およびバックグラウンドワーカーの環境変数、コマンドラインフラグ、Jobs と可観測性の推奨初期チューニング値をまとめます。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **適用範囲のご注意**: 本ページの設定は、フレームワークソースコードに組み込まれた `examples/bookstore` 専用です（[Bookstore チュートリアル](../tutorials/bookstore.md) 参照）。**CLI で生成した独立プロジェクト**（`PANGOLIN_MIGRATION_DSN`、`PANGOLIN_API_PORT` など）をお使いの場合は、**[pangolin CLI リファレンス](cli.md)** を参照してください。

API と Worker は 2 つの独立したプロセスであるため、それぞれ実行するターミナルまたはコンテナ環境に対応する環境変数を設定してください。

---

## 1. 環境変数一覧

| 環境変数 | 対象プロセス | 必須 | 用途とチュートリアルでの設定例 |
|---|---|---|---|
| `PANGOLIN_DSN` | API、Worker | はい | 各プロセスの最小権限ロール用 PostgreSQL 接続文字列（API は `pangolin_app`、Worker は `pangolin_worker`） |
| `PANGOLIN_ISSUER` | API | はい | 信頼する JWT issuer（チュートリアル：`http://127.0.0.1:18180`） |
| `PANGOLIN_JWKS_URL` | API | いいえ | JWKS 公開鍵エンドポイントの上書き指定。省略時は `${PANGOLIN_ISSUER}/jwks.json` |
| `PANGOLIN_NATS_URL` | Worker | はい | NATS サーバー接続 URL（チュートリアル：`nats://127.0.0.1:14322`） |
| `PANGOLIN_NATS_STREAM` | Worker | はい | JetStream ストリーム名（チュートリアル：`BOOKSTORE_DEMO`） |
| `PANGOLIN_NATS_SUBJECT` | Worker | はい | サブスクリプション Subject（チュートリアル：`bookstore.demo.book_created`） |
| `PANGOLIN_WORKER_TENANTS` | Worker | はい | 処理対象のテナント一覧（カンマ区切り、チュートリアル：`tenant-a,tenant-b`） |

> **セキュリティ上の注意**: Bookstore サンプルの JWT audience は `pangolin-bookstore` に固定されています。データベースパスワードやシークレットは必ず信頼された環境変数やシークレット管理サービスから注入し、コマンドライン引数やログには絶対に含めないでください。

---

## 2. コマンドラインフラグ（Flags）

| Flag | デフォルト値 | 用途 |
|---|---|---|
| `-listen` | `127.0.0.1:18081` | API の HTTP リッスンアドレス（チュートリアルでは競合回避のため `127.0.0.1:18181` を指定） |
| `-run-for` | `0`（継続稼働） | 自動グレースフルシャットダウンまでの稼働時間（例：`-run-for 10s`、自動検証時に便利） |

実行例（API 用環境変数を設定したうえで `pangolin` リポジトリのルートから実行）:

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
go run ./examples/bookstore/cmd/api -listen 127.0.0.1:18181 -run-for 10s
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
go run ./examples/bookstore/cmd/api -listen 127.0.0.1:18181 -run-for 10s
```

</TabItem>
</Tabs>

---

## 3. 独自アプリケーションでの設定設計とデフォルト上限

ご自身のプロジェクトで Bookstore の環境変数名をそのまま踏襲する**必要はありません**。[アプリケーション設定](../fundamentals/configuration.mdx) に従って `config.Source` で自由にマッピングし、バリデーションルールを追加してください。

プロジェクトで永続的 Jobs と OpenTelemetry オブザーバビリティを有効化する場合は、以下の実測済み**推奨初期ベースライン**から始め、実際のトラフィックに応じて調整することをお勧めします。
- **Jobs Policy 初期値**（詳細は [永続的バックグラウンドジョブ](../platform/jobs.md) を参照）: `Lease=30s`、`ExecutionTimeout=20s`、`CleanupTimeout=5s`、`PollInterval=100ms`、`Concurrency=4`、`BatchSize=32`、`MaxAttempts=8`、`Retry=250ms–30s`、`Jitter=0.2`、`MaxPending=100000`、`Retention=720h`。
- **オブザーバビリティとヘルスチェック初期値**（詳細は [可観測性とヘルスチェック](../platform/observability.mdx) を参照）: アプリケーション側から OpenTelemetry の Provider と Exporter を明示的に注入し、サンプリング率と保持期間を明示します。Health チェックのタイムアウトは `2s` 程度から始め、Queue Stats と接続プール使用率を定期的にレポートします。
