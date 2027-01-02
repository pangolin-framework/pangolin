---
title: パッケージサンプル一覧
sidebar_label: サンプル一覧
description: 学習段階ごとに panGOlin のサンプルのバージョン、実行ディレクトリ、コマンド、出力例を確認できます。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

このページでは、すぐに実行できる panGOlin の全サンプルプログラムをまとめています。まずは**外部サービスの起動が不要**な基礎サンプルから動かし、期待どおりの挙動を確認してから自分のプロジェクトへパターンを取り入れてみてください。

**サンプルのバージョンを選ぶ**　以下のほとんどのサンプルは公開済みの **v0.11.1** タグに含まれています（`external-authz`、`scoped-policy`、`outbox-inbox`、`startup-checks`、`commit-unknown`、`paging-dto` は **`v0.12.0-dev`** 開発ソースにあります）。手元にリポジトリがある場合は直下で `cd examples/basics` を実行します。

リリース済みの **v0.11.1** の基本サンプルを試す場合は `git clone --branch v0.11.1 https://github.com/pangolin-framework/pangolin.git` を実行し、複製先の親ディレクトリから次のように移動します。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
cd pangolin/examples/basics
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
cd pangolin/examples/basics
```

</TabItem>
</Tabs>

---

## ステージ 1：外部サービス不要のサンプル（Go のみで実行）

以下のサンプルは Docker、データベース、その他いかなる外部サービスも不要で、数秒で明確な結果を確認できます：

| 学習テーマ | 実行コマンド | 期待される出力概要 | 対応ガイド |
|---|---|---|---|
| 最初の Root 組み立てアプリとグレースフルシャットダウン | `go run ./hello` | `Hello, panGOlin!` | [最初のアプリケーション](../getting-started/quickstart.mdx) |
| DI サービス登録、既定設定、環境変数による上書き | `go run ./root-greeting` | `Hello, World!`（`APP_NAME=Reader` 設定時は `Hello, Reader!`） | [挨拶サービスのチュートリアル](../tutorials/greeting-application.mdx) |
| 設定読込、優先順位による上書き、必須バリデーション | `go run ./configuration` | `Application: My App` | [アプリケーション設定](../fundamentals/configuration.mdx) |
| マルチモジュールの型ベース依存順起動と逆順停止 | `go run ./root-lifecycle` | `storage` → `books` の順に起動し、`books` → `storage` の順に停止 | [アプリの起動と停止](../fundamentals/application-startup.mdx) |
| モジュール一覧の明示と手動起動 | `go run ./greeting-app` | `Hello, World!` | [挨拶サービス](../tutorials/greeting-application.mdx) |
| ホストの準備状態を確認 | `go run ./lifecycle` | 両モジュールの起動後に `ready: true`、その後は逆順に停止 | [起動と停止](../fundamentals/application-startup.mdx) |
| 独立した低レベル DI コンテナ（`di.NewRegistry` / `Seal`） | `go run ./dependency-injection` | `Hello, Alice!` | [依存性注入 (DI)](../fundamentals/dependency-injection.mdx) |
| 権限判定、User 明示 Deny、Feature による非認可 | `go run ./authorization` | `read allowed`、`write denied`、`feature enabled: write denied` | [認可とリソースポリシー](../security/authorization.mdx) |
| 多層 Scope 階層と二重権限 `ResourcePolicy`（`v0.12.0-dev`） | `go run ./scoped-policy` | 6 行の `true`（Enterprise 分離、兄弟組織分離、二重権限、User Deny） | [認可とリソースポリシー](../security/authorization.mdx) |
| Mode C 外部権威・`RoleTemplateStore`・`GrantAuthorizer`（`v0.12.0-dev`） | `go run ./external-authz` | `external authorization allowed` | [動的・外部認可](../security/dynamic-and-external-authorization.md) |
| 現代 Outbox／Inbox 配信・重複排除・内容衝突・同一 tx 投影（`v0.12.0-dev`） | `go run ./outbox-inbox` | `outbox_dispatched=true`、`inbox_duplicate_deduped=true`、`inbox_content_conflict=true`、`inbox_projected=true views=1` | [信頼イベント配信](../events/reliable-delivery.md) |
| 起動時 `app.StartupChecks` とスキーマ互換性チェック（`v0.12.0-dev`） | `go run ./startup-checks` | `incompatible_rejected=true started_before_migration=false`、`compatible_started=true started_after_migration=true` | [起動とグレースフル停止](../fundamentals/application-startup.mdx) |
| `UOW_COMMIT_UNKNOWN` HTTP 503 マッピングと冪等突合（`v0.12.0-dev`） | `go run ./commit-unknown` | `scenario_a_err_commit_unknown=true ... reconciled_state=succeeded`、`scenario_b_err_commit_unknown=true reconciled_state=unknown` | [Command べき等性](../data/idempotency.md) |
| 統一ページング・Keyset SQL・`DecodeQuery`・OpenAPI 3.1（`v0.12.0-dev`） | `go run ./paging-dto` | `page1=2 has_more=true page2=1 replay_rejected=true`、`keyset_sql_ok=true`、`decoded_org=acme decoded_limit=2 openapi_params_ok=true` | [ページングと Query DTO](../data/paging-and-dto.md) |
| 設定の階層、クォータ、テナントキャッシュ | `go run ./platform-services` | `Setting layers: [user tenant global config default]`、`Effective quota: 10` など 8 行 | [設定と機能](../platform/settings.mdx) |
| バージョン付き Event Envelope の生成とデシリアライズ | `go run ./event-envelope` | イベント ID、型、スキーマバージョン、書籍 JSON | [イベント形式と設計](../events/integration-events.mdx) |
| OpenTelemetry Trace、JSON Log、`/livez` / `/readyz` | `go run ./observability` | `Trace correlated: true`、`/livez: 204`、`/readyz: 204` | [可観測性と Health](../platform/observability.mdx) |

> **メモ**：ターミナルで環境変数 `APP_NAME` を設定したままにしていると、設定サンプルと挨拶サンプルはその値を出力します。環境変数を削除すれば表の既定出力に戻ります。

---

## ドメインモデルの実践

:::tip[New in v0.9.0]

[書店の会計](../domain/checkout.mdx)では HTTP API で 6 つのドメイン概念をつなぎます。**v0.11.1** の `examples/basics` で `go run ./checkout` を実行して会計とロールバックを確認します。curl で操作するには `go run ./checkout -serve`、各層のテストには `go test ./checkout/...` を使います。

`bootstrap/checkout.go` で会計モジュールが `Confirmation` と `Inquiry` を公開する箇所を確認し、`bootstrap/server.go` の HTTP モジュールで DI がリクエストごとにハンドラーを生成する流れを追います。

:::

---

## ステージ 2：マルチモジュールインターフェース契約デモ（独立 Go Module、外部サービス不要）

`examples/moduleapp` は、実際のプロジェクトを `store`、`catalog`、`pricing`、`app` の 4 モジュールに分割し、契約所有者側が公開インターフェースを `catalog/contracts` パッケージに切り出して `Export` しつつ、非公開サービスへのモジュール横断アクセスを遮断する実例を示しています。

リポジトリ内の **`pangolin/examples/moduleapp`** ディレクトリで実行します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 非対話環境では 2 秒での自動終了設定を推奨
$env:MODULEAPP_DEADLINE = '2s'
go run .
Remove-Item Env:MODULEAPP_DEADLINE
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 非対話環境では 2 秒での自動終了設定を推奨
MODULEAPP_DEADLINE=2s go run .
```

</TabItem>
</Tabs>

完全なソース解説とモジュール間可視性ルールの詳細は **[依存性注入：モジュール間インターフェース契約](../fundamentals/dependency-injection.mdx)** を参照してください。

---

## ステージ 3：実データベースと完全システムのサンプル（要 Docker）

以下の三つのガイドでは書店システム全体、そのデータベースを使うトランザクション演習、CLI で独立したプロジェクトを生成する方法を扱います。

1. **[Bookstore フル API とイベント Worker](../tutorials/bookstore.md)**
   - 隔離された PostgreSQL、NATS、ローカルデモ IdP を起動します。
   - トークン取得、書籍作成（HTTP 201）、クロステナント拒否（HTTP 403）、バックグラウンド Outbox / Inbox 投影を実測します。
   - **現代構成の注意**：`examples/bookstore` は M1 の E2E 薄片（旧式 `[]module.Module` と手書き `Pool.Begin` の `Replicator`）を保持しています。新規プロジェクトや AI エージェントは `pangolin new`、`checkout`、`moduleapp`、`go run ./outbox-inbox` を参照してください。
   - 各コアパッケージの対応ガイド：
     - `persistence/uow` → [トランザクションと Unit of Work](../data/unit-of-work.md)
     - `persistence/postgres` → [PostgreSQL アダプタ](../data/postgresql.md)
     - `security/authn` / `security/identity` → [拡張可能なログインと認証](../security/authentication.md)
     - `security/scope` / `tenancy` → [マルチテナントとデータ分離](../security/multi-tenancy.md)
     - `events/outbox` / `events/inbox` / `events/nats` → [信頼性の高いイベント配信の組み立て](../events/reliable-delivery.md)
2. **[トランザクション伝播の実践（`go run ./transactions`）](../tutorials/transactions.mdx)**
   - Bookstore のデモ PostgreSQL をそのまま使い、`PANGOLIN_DSN` を設定して `examples/basics` から `go run ./transactions` を実行します。
   - 5 行の `true` が出力され、`Required` のルート共有、`RequiresNew` の独立コミット、親ロールバック時の分離、古い Scope の無効化を検証できます。
3. **[CLI で独立プロジェクトを生成する](../tutorials/generated-bookstore.md)**
   - `pangolin new` を使って自分のプロジェクト雛形を生成する方法を学びます。

> **外部サービスが必要なその他のサンプル**：`examples/basics/jetstream` は Bookstore チュートリアル用の NATS JetStream ストリーム初期化ツール、`examples/realtime` は SignalR リアルタイム Hub のデモです（詳細は [SignalR リアルタイム通知](../platform/realtime.md) を参照）。
