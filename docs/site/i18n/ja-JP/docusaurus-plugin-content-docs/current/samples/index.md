---
title: パッケージサンプル一覧
description: 学習段階別に整理された実行可能な panGOlin サンプルプログラム集。各サンプルの解説、実行コマンド、期待される出力を確認できます。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

このページでは、すぐに実行できる panGOlin の全サンプルプログラムをまとめています。まずは**外部サービスの起動が不要**な基礎サンプルから動かし、期待どおりの挙動を確認してから自分のプロジェクトへパターンを取り入れてみてください。

> **サンプルリポジトリの取得**：まだソースコードを取得していない場合は、`git clone --branch v0.5.1 https://github.com/pangolin-framework/pangolin.git` を実行してください。特記がない限り、ステージ 1 のサンプルは `pangolin/examples/basics` ディレクトリから実行します：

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
| 独立した低レベル DI コンテナ（`di.NewRegistry` / `Seal`） | `go run ./dependency-injection` | `Hello, Alice!` | [依存性注入 (DI)](../fundamentals/dependency-injection.mdx) |
| 権限判定、User 明示 Deny、Feature による非認可 | `go run ./authorization` | `read allowed`、`write denied`、`feature enabled: write denied` | [認可とリソースポリシー](../security/authorization.mdx) |
| 階層化 Settings（5〜7 層）、クォータ、Scoped Cache | `go run ./platform-services` | 8 行の検証出力（テナントキャッシュ分離やバージョン収束を含む） | [階層化設定と Features](../platform/settings.mdx) |
| バージョン付き Event Envelope の生成とデシリアライズ | `go run ./event-envelope` | イベント ID、型、スキーマバージョン、書籍 JSON | [イベント形式と設計](../events/integration-events.mdx) |
| OpenTelemetry Trace、JSON Log、`/livez` / `/readyz` | `go run ./observability` | `Trace correlated: true`、`/livez: 204`、`/readyz: 204` | [可観測性と Health](../platform/observability.mdx) |

> **メモ**：ターミナルで環境変数 `APP_NAME` を設定したままにしていると、設定サンプルと挨拶サンプルはその値を出力します。環境変数を削除すれば表の既定出力に戻ります。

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

実際の PostgreSQL トランザクション、JWT ログイン、RLS マルチテナント分離、NATS バックグラウンドイベントを体験する準備ができたら、次の順に進めてください：

1. **[Bookstore フル API とイベント Worker](../tutorials/bookstore.md)**
   - 隔離された PostgreSQL、NATS、ローカルデモ IdP を起動します。
   - トークン取得、書籍作成（HTTP 201）、クロステナント拒否（HTTP 403）、バックグラウンド Outbox / Inbox 投影を実測します。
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
