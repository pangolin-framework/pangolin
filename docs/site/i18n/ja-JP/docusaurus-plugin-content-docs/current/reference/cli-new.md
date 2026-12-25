---
title: "プロジェクト作成：pangolin new"
sidebar_label: new（プロジェクト作成）
description: pangolin new を用いて tenant-only、organization-enabled、または SignalR リアルタイム対応の独立した Go プロジェクトを作成し、ディレクトリ構成と起動確認手順を確認します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

`pangolin new` は**現在の作業ディレクトリ配下**に、単独でビルド・テスト可能な Go モジュラーモノリスプロジェクトを新規作成し、CLI と同一バージョン（`0.10.0`）の `framework/` ランタイムと `runtime-manifest.json` ハッシュマニフェストを同梱します。

> **作業ディレクトリの注意**: `pangolin new` を実行する前に、作成先プロジェクトの**親ディレクトリ**へ移動してください。

---

## 1. 構文とフラグ一覧

```text
pangolin new NAME --template modular-monolith [--with organization] [--realtime]
```

| 引数／フラグ | 必須 | デフォルト値 | 有効値と説明 |
|---|---|---|---|
| `NAME` | はい（位置引数、flags より前に指定） | なし | プロジェクトフォルダ名および Go module 末尾（`example.com/<NAME>`）。`^[a-z][a-z0-9_-]{0,47}$` に一致必須 |
| `--template` | いいえ | `modular-monolith` | プロジェクトテンプレート。現在は `modular-monolith` のみ対応 |
| `--with` | いいえ | 空（`tenant-only`） | `organization` を指定すると `organization-enabled` プロファイルに切り替わります |
| `--realtime` | いいえ | `false` | オプションの SignalR リアルタイム通信モジュール（`/hub`、`/hub/negotiate`、`REALTIME.md`）を追加します。デフォルトまたは `--with organization` と併用可能 |

---

## 2. 3 種類のプロファイル／機能組み合わせ対照表

| 組み合わせ | 実行コマンド | `pangolin.json` の記録 | 実際に含まれる機能と違い |
|---|---|---|---|
| **Tenant-only（デフォルト）** | `pangolin new bookstore --template modular-monolith` | `"profile": "tenant-only"` | `persistence`、`authorization`、`bookstore` のみを含みます。**組織パッケージ・スキーマ・ガバナンスルートは一切含まれず**、データは厳密に `tenant/<TenantID>` に帰属します。 |
| **Organization-enabled** | `pangolin new bookstore-org --template modular-monolith --with organization` | `"profile": "organization-enabled"` | 完全な `modules/organization` モジュール、Enterprise／Organization ガバナンス HTTP ルート、ScopeAware スキーママイグレーション、および対応する OpenAPI 仕様を追加します。 |
| **SignalR リアルタイム有効化** | 上記いずれかのコマンドに `--realtime` を追加 | `"realtime": true`、モジュール一覧に `realtime` を追加 | `modules/realtime`（`/hub`、`/hub/negotiate`）、JetStream レシーバー配線、`REALTIME.md` 設定ガイドを組み込みます（注意：API には Outbox Worker が含まれないため、`REALTIME.md` に従って別途ディスパッチプロセスを起動してください）。 |

> **`pangolin.json` の書き換えだけでプロファイルを切り替えることはできません**: `tenant-only` と `organization-enabled` は異なる依存グラフとデータベーススキーマを持ち、API 起動時に DB 側の `bookstore.profile` と照合されます。既存プロジェクトへの組織機能追加は [デプロイ用データベースマイグレーション](../data/migrations.md) に従ってフォワードマイグレーションを実施してください。

---

## 3. 生成プロジェクトのディレクトリ構成

`pangolin new bookstore --template modular-monolith` を例にすると、生成されるディレクトリ構成は以下のとおりです。

```text
bookstore/
├── pangolin.json               # プロジェクトメタデータ（name、version、profile、realtime、modules）
├── runtime-manifest.json       # framework/ 配下の全管理対象ファイルの SHA-256 ハッシュ一覧
├── go.mod / go.sum             # 同一バージョンの panGOlin 依存関係を固定し ./framework を参照
├── compose.yaml                # ローカル Docker Compose（postgres、idp、migrate、api）
├── Dockerfile / .dockerignore  # マルチバイナリビルド（api、migrate、devidp）
├── README.md / PROFILE.md      # プロジェクトおよび現在のプロファイル説明（--realtime 時は REALTIME.md も生成）
├── cmd/
│   ├── api/main.go             # API エントリポイント（起動前にスキーマとプロファイル互換性を検証）
│   ├── migrate/main.go         # デプロイ専用 DB マイグレーションエントリポイント（--seed 対応）
│   └── devidp/main.go          # ローカル開発用の無認証 RS256 IdP（本番環境では使用厳禁）
├── deploy/init/001-roles.sql   # ローカル DB 最小権限ロール初期化（app / worker / owner）
├── foundation/                 # プラットフォーム基盤モジュール：DB/UOW/Scope/Outbox を所有し公開契約を Export
├── internal/
│   ├── app/                    # アプリケーションルートモジュール（HTTP ルート、Drain Participant、Migration 配線）
│   ├── domain/                 # 純粋な Go ドメインモデルと単体テスト
│   ├── application/            # ユースケース（application.Runner と明示的トランザクションポリシーを使用）
│   └── infrastructure/         # リポジトリと SQL クエリ
├── modules/
│   └── registry.go             # CLI 管理の UserRoot 集約ファイル（pangolin module add で更新）
├── contracts/runtime_test.go   # 生成プロジェクトの契約テスト
└── framework/                  # CLI と同バージョンの同梱ランタイムソース（pangolin upgrade で管理）
```

---

## 4. 作成から起動検証までの完全フロー

CLI のインストール、プロジェクト作成、単体テスト実行、Docker Compose 起動、および `/readyz` 確認までの手順は以下のとおりです。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. pangolin CLI をインストール（既にインストール済みの場合はスキップ）
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.10.0

# 2. 作成先の親ディレクトリでプロジェクトを作成（必要に応じて --with organization や --realtime を追加）
pangolin new bookstore --template modular-monolith
cd bookstore

# 3. コンパイルと単体テストを検証
go test ./...

# 4. Docker Compose で起動（PostgreSQL -> IdP -> migrate --seed -> API）
docker compose up -d --build --wait
(Invoke-WebRequest http://localhost:18281/readyz).StatusCode
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. pangolin CLI をインストール（既にインストール済みの場合はスキップ）
go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.10.0

# 2. 作成先の親ディレクトリでプロジェクトを作成（必要に応じて --with organization や --realtime を追加）
pangolin new bookstore --template modular-monolith
cd bookstore

# 3. コンパイルと単体テストを検証
go test ./...

# 4. Docker Compose で起動（PostgreSQL -> IdP -> migrate --seed -> API）
docker compose up -d --build --wait
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:18281/readyz
```

</TabItem>
</Tabs>

### 期待される出力

- `pangolin new` が成功すると次のように出力されます。
  ```text
  Created bookstore profile tenant-only runtime 0.10.0
  ```
  （`--with organization` を付けた場合は `Created bookstore-org profile organization-enabled runtime 0.10.0`）
- `/readyz` ヘルスチェックは HTTP **`204`** を返します。

### 複数の生成プロジェクトを同時に起動する（カスタムポート）

デフォルトの Compose はローカルポート `15642`（PostgreSQL）、`18280`（IdP）、`18281`（API）を使用します。2 つ目のプロジェクト（例：`bookstore-org`）を同時に起動したい場合は、3 つのポート環境変数を上書きしてください。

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

---

## 5. よくあるエラーと対処法

| エラーメッセージ | 原因 | 対処法 |
|---|---|---|
| `project name must start with a lowercase letter and contain lowercase letters, digits, underscore or hyphen` | 大文字、不正な記号、数字始まり、または 48 文字超過の名前が指定された | 有効な小文字名に変更してください（例：`my-store` や `bookstore_org`） |
| `unsupported template or module option` | `--template` が `modular-monolith` でない、`--with` が `organization` でない、または余分な引数が含まれている | フラグの綴りを確認し、`NAME` をすべての flags より前に配置してください |
| `target already exists; no files changed` | 対象フォルダ（または同名ファイル）が既に存在する | 別の名前を指定するか既存ディレクトリを移動してください。CLI は既存パスを上書きしません |

## 次のステップ

プロジェクトの作成と起動確認ができたら、次は **[モジュール追加：`pangolin module add`](cli-module.md)** で最初の独自業務モジュールを追加しましょう。


---

## `v0.10.0` 追加オプションと出力

- **`--postgres-rls=enforced|app_only`**：`pangolin.json` と `foundation` の既定 PostgreSQL RLS モードを指定します（`PANGOLIN_POSTGRES_RLS_MODE` で上書き可）。
- **標準 `modules/books/` サンプル**：`internal/` から移行し、`CHECK(scope_kind='tenant')` を撤去しました。
- **4 種類の AI ルールファイルとフック**：`AGENTS.md`・`CLAUDE.md`・`.github/copilot-instructions.md`・`.cursor/rules/pangolin.mdc`・`.githooks/pre-commit` を生成し、`pangolin upgrade runtime` 時に同期更新します。
