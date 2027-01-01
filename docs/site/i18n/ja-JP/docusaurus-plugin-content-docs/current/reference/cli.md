---
title: pangolin CLI リファレンス
description: pangolin CLI のインストール方法、作業ディレクトリ規則、サブコマンド一覧、グローバル命名・安全保護ルール、環境変数リファレンス、および examples/bookstore との差異まとめ。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **前提手順**: CLI を初めて利用する場合は、先に [CLI で独自の Bookstore を構築する](../tutorials/generated-bookstore.md) を進めることを推奨します。開発ブランチの CLI および生成ランタイムは **`0.12.0-dev`** です（最新公開安定版は **`v0.11.1`**）。

---

## 1. `pangolin` CLI のインストールと確認

標準の `go install` を使用して最新公開安定版 **`v0.11.1`** の `pangolin` CLI をインストールし（`v0.12.0` タグは未公開）、出力バージョンを確認します。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# v0.11.1 CLI をインストール（"$(go env GOPATH)\bin" が PATH に含まれていることを確認してください）
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1

# バージョンとヘルプを確認
pangolin --version
pangolin --help
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# v0.11.1 CLI をインストール（"$(go env GOPATH)/bin" が PATH に含まれていることを確認してください）
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1

# バージョンとヘルプを確認
pangolin --version
pangolin --help
```

</TabItem>
</Tabs>

また、[GitHub Releases](https://github.com/pangolin-framework/pangolin/releases/tag/v0.11.1) からお使いの OS 向けビルド済みバイナリをダウンロードして `PATH` に配置することもできます。ソースからビルドする場合は、`pangolin` リポジトリのルートディレクトリで `go install ./cmd/pangolin` を実行してください。以降の各サブページでは `pangolin` コマンドを直接使用する前提で説明します。

---

## 2. 作業ディレクトリ規則

コマンドを実行する場所には、明確な原則が 1 つあります。

- **`pangolin new`**: 作成先プロジェクトディレクトリの**親ディレクトリ**で実行する必要があります（現在のディレクトリ配下に `<name>/` を新規作成します）。
- **`pangolin secrets`**: 親ディレクトリ方向へ `pangolin.json` または `go.mod` を探索して `--service` を自動解決します。`--service NAME` を明示指定すれば任意のディレクトリで実行できます。
- **その他のプロジェクト内サブコマンド**（`module add`、`migrate`、`doctor`、`seed`、`generate openapi`、`upgrade`）: 必ず**生成プロジェクトのルートディレクトリ**（通常ファイル `pangolin.json` が存在するディレクトリ）で実行してください。

プロジェクトルート以外（または `pangolin.json` が通常ファイルでない場合、あるいは CLI とバージョンが一致しない場合）でプロジェクト内コマンドを実行すると、CLI は即座に中断し、非ゼロの終了コードを返します。

---

## 3. サブコマンド クイックナビゲーション

すべてのコマンドは `--help`（例: `pangolin new --help`、`pangolin module add --help`、`pangolin upgrade --help`）に対応しており、失敗時は常に非ゼロの終了コードを返します。

| サブコマンド分類 | 主要コマンド | 詳細ガイド |
|---|---|---|
| **プロジェクト作成** | `pangolin new NAME --template modular-monolith [--with organization] [--realtime] [--postgres-rls=enforced\|app_only]` | [プロジェクト作成：`pangolin new`](cli-new.md) |
| **業務モジュール追加** | `pangolin module add NAME [--depends ...] [--preset service\|crud\|scope] [--kind SCOPE_KIND] [--parent PARENT_KIND] [--authority local\|external]` | [モジュール追加：`pangolin module add`](cli-module.md) |
| **データベースマイグレーション** | `pangolin migrate create`、`pangolin migrate status`、`pangolin migrate reconcile-rls --mode=enforced\|app_only`、`go run ./cmd/migrate` | [データベースマイグレーション：`pangolin migrate`](cli-migrate-doctor.md) |
| **アーキテクチャ鉄籠検査** | `pangolin check [--json]` | [アーキテクチャガードレールとアンチパターン](archguard-and-anti-patterns.md) |
| **環境診断** | `pangolin doctor [--live]` | [環境診断：`pangolin doctor`](cli-doctor.md) |
| **データシード** | `pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]` | [データシード：`pangolin seed`](cli-seed.md) |
| **仕様出力** | `pangolin generate openapi` | [仕様出力：`pangolin generate openapi`](cli-openapi-upgrade.md) |
| **ランタイム安全アップグレード** | `pangolin upgrade plan \| --dry-run \| runtime \| verify` | [安全アップグレード：`pangolin upgrade`](cli-upgrade.md) |
| **Middleware 順序検査** | `pangolin middleware-check -dir .` | [HTTP ミドルウェアと DI バインディング](../security/http-middleware.md) |
| **Value Object コーデック生成** | `pangolin vo -dir <pkg> -versions <N> [-check]` | [Value Objects（`tools/vogen`）](../data/value-objects.md) |
| **ローカル開発シークレット** | `pangolin secrets set\|get\|remove\|list\|clear [--store user-secrets\|oskeyring] [--service NAME]` | [ローカル開発シークレット：`pangolin secrets`](cli-secrets.md) |
| **バージョンとヘルプ** | `pangolin --version`、`pangolin --help` | 本ページ |

---

## 4. グローバル命名・フラグ・安全保護ルール

### 命名および引数順序ルール

- **引数の位置**: 位置引数である `NAME` は、必ずすべての flags より**前**に指定してください。後続の flags は任意の順序で指定できます。
- **プロジェクト名**（`new NAME`）: 正規表現 `^[a-z][a-z0-9_-]{0,47}$` に一致する必要があります（英小文字で始まり、最大 48 文字、使用可能文字は英小文字・数字・`_`・`-` のみ）。
- **モジュール名とマイグレーション名**（`module add NAME`、`migrate create NAME`）: 正規表現 `^[a-z][a-z0-9_]{0,47}$` に一致する必要があります（英小文字で始まり、最大 48 文字、英小文字・数字・`_` のみ。Go の予約語および `main` は拒否されます）。
- **厳格な引数検証**: 未知の flag、余分な位置引数、または未対応の preset は即座に拒否され、中途半端なファイルは一切生成されません（`--preset` は `service`・`crud`・`scope` をサポート）。

### アトミック書き込みとファイル保護

- **アトミックなステージング**: `new` と `module add` は、まず一時ディレクトリ内で全ファイルを完全に生成・検証したうえで、1 回の rename で確定配置します。途中で失敗した場合は一時ディレクトリを自動削除してロールバックし、不完全なディレクトリを残しません。
- **同時実行ロック保護**: `module add` と `upgrade runtime` は `.pangolin-module.lock` を作成し、同一ディレクトリへの同時変更を防止します。
- **ユーザー変更の上書き防止**:
  - `new` は既存の出力先ディレクトリを拒否します（`target already exists; no files changed`）。
  - `module add` は重複モジュール名、既存ディレクトリ、および手動編集された `modules/registry.go` を拒否します（`module registry was edited; existing files preserved`）。
  - `migrate create` は同一モジュール内で同じサフィックスを持つマイグレーションファイルの重複作成を拒否します。
  - `generate openapi` はテンプレートと内容が一致している場合は安全に再実行でき、差分がある場合は既存ファイルを保持してエラーを返します。
- **パスおよびシンボリックリンク保護**: プロジェクトルート外へのパストラバーサル（`..`）や、シンボリックリンク経由での管理対象ファイルへの書き込みを拒否します。

---

## 5. 環境変数一覧

CLI が生成するプロジェクトおよび開発コマンドで使用される環境変数は以下のとおりです。**機密性の高い接続文字列（DSN）や認証シークレットは必ず環境変数から注入し、CLI 引数やログには絶対に含めないでください。**

| 環境変数 | 対象 | デフォルト値／形式 | 説明 |
|---|---|---|---|
| `PANGOLIN_MIGRATION_DSN` | `cmd/migrate`、`migrate status`、`doctor --live` | なし（必須） | DDL および Goose バージョン管理テーブルへの権限を持つデプロイ用データベース接続文字列 |
| `PANGOLIN_DSN` | 生成された API、`doctor --live` | なし（必須） | RLS が有効な最小権限アプリケーションロール（`pangolin_app`）の接続文字列 |
| `PANGOLIN_AUTHORITY_DSN` | 生成された API | なし（必須） | Tenant 資格、イベント、利用状況の確認に使う Worker 接続。 |
| `PANGOLIN_SCOPE_AUTHORITY_DSN` | 生成された API | 任意 | `pangolin_scope_authority` を持つ組織メタデータの読み取り接続。省略時は `PANGOLIN_AUTHORITY_DSN` を使用します。 |
| `PANGOLIN_POSTGRES_RLS_MODE` | 生成された API、`cmd/migrate` | 任意（既定 `enforced`） | PostgreSQL RLS モードを上書き：`enforced`（`FORCE RLS` + 3 ロール分離）または `app_only`（アプリ層強制のみ、`CREATEROLE` 不要）。 |
| `PANGOLIN_ISSUER` | 生成された API、`devidp` | Compose デフォルト `http://localhost:${PANGOLIN_IDP_PORT:-18280}` | 信頼する JWT issuer |
| `PANGOLIN_JWKS_URL` | 生成された API | Compose デフォルト `http://idp:8080/jwks.json` | RS256 JWT 署名検証に使用する公開鍵 JWKS エンドポイント URL |
| `PANGOLIN_LISTEN` | 生成された API（ネイティブ実行） | `127.0.0.1:18081`（Compose コンテナ内は `0.0.0.0:8080`） | HTTP サーバーのリッスンアドレス |
| `PANGOLIN_API_URL` | `doctor --live` | 未設定時は `http://127.0.0.1:${PANGOLIN_API_PORT:-18281}` | `/livez` と `/readyz` ヘルスチェックの宛先ベース URL |
| `PANGOLIN_PG_PORT` | 生成された `compose.yaml` | `15642` | PostgreSQL のローカル loopback ポート |
| `PANGOLIN_IDP_PORT` | 生成された `compose.yaml` | `18280` | ローカル開発用 IdP の loopback ポート |
| `PANGOLIN_API_PORT` | 生成された `compose.yaml`、`doctor --live` | `18281` | 生成 API のローカル loopback ポート |
| `PANGOLIN_REALTIME_NATS_URL` | `--realtime` API | なし（リアルタイム有効時は必須） | NATS JetStream 接続 URL |
| `PANGOLIN_REALTIME_STREAM` | `--realtime` API | なし（リアルタイム有効時は必須） | JetStream limits-retention file stream 名 |
| `PANGOLIN_REALTIME_SUBJECT` | `--realtime` API | なし（リアルタイム有効時は必須） | 専用の literal subject |
| `PANGOLIN_REALTIME_INTROSPECTION_URL` | `--realtime` API | なし（リアルタイム有効時は必須） | HTTPS トークン introspection エンドポイント |
| `PANGOLIN_REALTIME_INTROSPECTION_ID` / `PANGOLIN_REALTIME_INTROSPECTION_SECRET` | `--realtime` API | なし（リアルタイム有効時は必須） | Introspection クライアント資格情報 |
| `PANGOLIN_REALTIME_ORIGINS` | `--realtime` API | 空（同一オリジン） | クロスオリジンブラウザ配信の許可リスト（カンマ区切り） |

---

## 6. フレームワーク組み込みの `examples/bookstore` との違い

「CLI で生成した独立プロジェクト」と「フレームワークリポジトリ内の `examples/bookstore` サンプル」を混同しないようご注意ください。

| 比較項目 | CLI 生成プロジェクト（`pangolin new`） | フレームワーク組み込みサンプル（[Bookstore API リファレンス](bookstore-api.md)） |
|---|---|---|
| `POST /books` 成功ステータス | **HTTP 200**（`Idempotency-Key` ヘッダー必須） | **HTTP 201** |
| 書籍レスポンスフィールド | `id`、`title` | `id`、`title`、`version` |
| 組み込みサービス構成 | `postgres`、`idp`、`migrate`、`api` を含む単一 Compose（Outbox Worker は必要に応じて別途起動） | 独立した `examples/bookstore/cmd/api` と `cmd/worker` の 2 プロセス構成 + NATS |
| 組織ガバナンス対応 | `--with organization` で完全なガバナンスコントロールプレーンと OpenAPI を組み込み | デフォルトでは `tenant-only` デモ |
| リアルタイム通信対応 | `--realtime` で `/hub` および `/hub/negotiate` SignalR エンドポイントを組み込み | `examples/realtime` にて別途デモ |
