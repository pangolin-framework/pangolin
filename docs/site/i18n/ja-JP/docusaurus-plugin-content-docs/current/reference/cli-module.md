---
title: "モジュール追加：pangolin module add"
sidebar_label: module add（モジュール追加）
description: pangolin module add で最小スケルトンまたは --preset service の垂直スライスを追加し、--depends の型変換、UserRoot 集約、コンストラクタ注入ルールを理解します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

`pangolin module add` は生成済みの panGOlin プロジェクトに新しい業務モジュールを追加し、アトミックなステージング方式で `modules/registry.go`（`UserRoot` 集約）と `pangolin.json` を同期更新します。

> **作業ディレクトリの注意**: 本ページのコマンドはすべて**生成プロジェクトのルートディレクトリ**で実行してください。

---

## 1. 構文とフラグ一覧

```text
pangolin module add NAME [--depends persistence,authorization] [--preset service|crud|scope] [--kind SCOPE_KIND] [--parent PARENT_KIND] [--authority local|external]
```

| 引数／フラグ | 必須 | デフォルト値 | 説明 |
|---|---|---|---|
| `NAME` | はい（flags より前に指定） | なし | モジュールのパッケージ名。`^[a-z][a-z0-9_]{0,47}$` に一致し、Go 予約語・`main`・既存モジュール名と重複しないこと |
| `--depends` | いいえ | 空 | カンマ区切りの依存モジュール一覧（例：`persistence,authorization`、`organization`、`realtime`、または登録済みの他ユーザーモジュール） |
| `--preset` | いいえ | 空（最小スケルトン） | `service` でサービス垂直スライス、`crud` で完全準拠 CRUD 垂直スライス、`scope` で宣言的カスタム Scope 階層モジュール（`security/scope/hierarchy` および任意の `persistence/scopecatalog`、`modules/organization` と共存可能）を生成します。未知の preset は拒否されます |
| `--kind` | いいえ | `NAME` から導出 | `--preset scope` 専用：宣言的または外部権威の `ScopeKind` 名（例：`git.repo`） |
| `--parent` | いいえ | `tenant` | `--preset scope` 専用：親 Scope 種別（例：`tenant`） |
| `--authority` | いいえ | `local` | `--preset scope` 専用：`local`（ローカルカタログ）または `external`（Mode C 外部権威 `security/scope/external`）を選択 |

---

## 2. 最小スケルトン vs `--preset service` 垂直スライス

| 比較項目 | `--preset` 省略（デフォルト最小スケルトン） | `--preset service`（推奨の垂直スライス） |
|---|---|---|
| **生成ファイル** | `modules/<name>/module.go`<br/>`modules/<name>/README.md` | `modules/<name>/module.go`<br/>`modules/<name>/application/contracts.go`<br/>`modules/<name>/application/service.go`<br/>`modules/<name>/application/service_test.go`<br/>`modules/<name>/README.md` |
| **DI と依存宣言** | `Module`、`PreConfigure`、`Configure` の空スタブを生成（`--depends` 指定時は対応する `DependsOn()` を追加） | 自動的に `foundation.Module` に依存し、`Configure` で `module.AddSingleton(b.Services(), application.NewService)` を登録、`Start` で `module.Resolve[*application.Service]` により配線を検証 |
| **コンストラクタ注入とポリシー** | 独自に実装 | 公開インターフェース `application.Contract` と `application.Service` を生成し、`uow.UnitOfWorkManager` と `foundation.ScopeAccess` を型付きコンストラクタで注入、`frameworkapplication.QueryResult` による読み取り専用ポリシーと `ErrUnavailable` 処理を例示 |
| **初期テスト** | プロジェクトがコンパイル可能 | `TestServiceStatus`（正常系・context キャンセル・未初期化依存の 3 ケース）を同梱し、`go test ./...` が即座にパス |

### `--preset crud`（`v0.10.0` から対応）

`--preset crud --depends persistence,authorization` を指定すると、`isAdmin` バイパスや固定 `CHECK(scope_kind='tenant')` を含まない完全準拠 CRUD 垂直スライスを生成します（詳細は下部を参照）。未知の preset（例：`--preset unknown`）はファイルを変更せず即座に拒否されます。

### `--preset scope`（`v0.11.0` から対応）

`--preset scope --depends persistence,authorization` を指定すると、`security/scope/hierarchy`（および任意の PostgreSQL `persistence/scopecatalog`）を用いた宣言的カスタム `ScopeKind` モジュール雛形を生成し、`modules/organization` と安全に共存できます。詳細は [リソース Scope 階層](../security/resource-scopes.md) を参照してください。

---

## 3. `--depends` の有効候補と型依存への変換

`--depends` は現在のプロジェクトプロファイルで**有効かつ存在する**依存候補のみを受け付け、CLI がコンパイル時の `module.Ref` 型依存へ自動変換します。

| `--depends` 候補名 | 利用条件 | 変換後の Go `DependsOn()` 型依存 |
|---|---|---|
| `persistence` | 全プロファイル | `module.Of[foundation.Module]()` |
| `authorization` | 全プロファイル | `module.Of[foundation.Module]()` |
| `organization` | `--with organization` プロジェクトのみ | `module.Of[foundation.Module]()` |
| `realtime` | `--realtime` プロジェクトのみ | `module.Of[realtime.Module]()`（コンストラクタへ `realtime.Publisher` を注入可能） |
| 他のユーザーモジュール（例：`catalog`） | `module add` で登録済みかつ循環しないこと | `module.Of[m_catalog.Module]()` |

### なぜ `--depends bookstore` は拒否されるのか？

`bookstore` は生成プロジェクトに同梱されたサンプル業務モジュールであり、プラットフォーム基盤層ではありません。新規モジュールが `bookstore` に依存してしまうと、後からサンプルコードを削除・置換した際にアプリケーション全体の結合が壊れます。そのため CLI は `--depends bookstore` を能動的にブロックし、現在のプロファイルで利用可能な全候補を一覧表示します。

---

## 4. `UserRoot` 集約とコンストラクタ注入

生成プロジェクトの起動配線は 3 層に分かれています。

```text
internal/app（rootApplication ルートモジュール）  <-- HTTP ルート、Drain Participant、起動時互換性チェックを担当
   ├─ foundation.Module / foundation.Profile      <-- プラットフォーム層：DB/UOW/Scope/Outbox を所有し契約を Export
   └─ modules/registry.go (UserRoot)              <-- pangolin module add で追加した全業務モジュールを集約
```

`pangolin module add` が成功するたびに CLI は `modules/registry.go` を再生成し、新しいモジュール型を `UserRoot.DependsOn()` に追加します。そのため、`internal/app` を手動編集することなくモジュールを起動計画グラフへ組み込めます。

業務モジュール側（`--preset service` で生成される `modules/catalog/application/service.go` を例に）では、**標準的な Go コンストラクタ**に必要なプラットフォーム契約を宣言するだけです。

```go
type Service struct {
	units  uow.UnitOfWorkManager
	scopes foundation.ScopeAccess
}

func NewService(units uow.UnitOfWorkManager, scopes foundation.ScopeAccess) *Service {
	return &Service{units: units, scopes: scopes}
}
```

そして `modules/catalog/module.go` の `Configure` で登録します。

```go
func (m *Module) Configure(b module.RootBuilder) error {
	return module.AddSingleton(b.Services(), application.NewService)
}
```

> **重要な注意**: `modules/registry.go` は CLI が自動管理します。`modules/registry.go` を手動編集した場合、以降の `pangolin module add` 実行時に CLI は手動変更を保護して上書きを拒否します（`module registry was edited; existing files preserved`）。

---

## 5. デュアル環境での実行例と期待出力

生成プロジェクトのルートディレクトリで実行します。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 1. 完全な垂直スライスとテスト付きの catalog モジュールを追加
pangolin module add catalog --depends persistence,authorization --preset service

# 2. catalog に依存する pricing 最小スケルトンモジュールを追加
pangolin module add pricing --depends catalog

# 3. コンパイルと全単体テストの成功を確認
go test ./...
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. 完全な垂直スライスとテスト付きの catalog モジュールを追加
pangolin module add catalog --depends persistence,authorization --preset service

# 2. catalog に依存する pricing 最小スケルトンモジュールを追加
pangolin module add pricing --depends catalog

# 3. コンパイルと全単体テストの成功を確認
go test ./...
```

</TabItem>
</Tabs>

### 期待される出力

```text
Generated catalog preset service
Generated pricing preset skeleton
```

続いて `go test ./...` を実行するとすべて PASS になります。

---

## 6. よくあるエラーと安全保護

| エラーメッセージ | 原因 | 対処法 |
|---|---|---|
| `module already registered` / `module directory already exists` | `pangolin.json` に既に登録済み、または `modules/<name>` が既に存在する | 別のモジュール名を使用してください。CLI は既存モジュールを一切上書きしません |
| `dependency path <name> -> bookstore: ...` | サンプルモジュール `bookstore` への依存を指定した | `persistence`、`authorization`、`organization`、`realtime`、または他の自作業務モジュールへ依存先を変更してください |
| `dependency path <name> -> <dep>: missing module; valid candidates: ...` | 指定した依存モジュールが未登録、または現在のプロファイルで未有効（例：`tenant-only` で `organization` を指定） | エラーメッセージ内の `valid candidates` に従って `--depends` を修正してください |
| `module registry was edited; existing files preserved` | `modules/registry.go` と `pangolin.json` から算出される内容が一致しない（手動編集された） | `modules/registry.go` を CLI 生成形式に戻すか、手動でのモジュール配線管理を選択してください |
| `module generation already in progress; project files preserved` | プロジェクトルートに `.pangolin-module.lock` ロックファイルが存在する | 他の CLI コマンドの完了を待ってください。前回プロセスが異常終了したことが確実な場合は確認後に残存ロックファイルを削除してください |
| `unsupported preset "<name>": only "service", "crud", or "scope" is supported; no files changed` | 未知の非対応 preset 値が指定された | `--preset service`、`--preset crud`、`--preset scope` を使用するか、`--preset` を省略してください |

---

## `v0.10.0`: `--preset crud` フル垂直スライス

`v0.10.0` から `pangolin module add <name> --preset crud --depends persistence,authorization` が実装されました：

- `module.go`（`contracts.Service` のみ Export）・`permissions.go`（`read`/`create`/`update`/`update.any`/`delete`/`delete.any` を自動登録）・`contracts/contracts.go`・`domain/<name>.go`（`Audited` + `Versioned`）を生成。
- 方言中立 `infrastructure/repository.go`（`EntityMeta` Keyset `ListPage`・`MaxLimit: 101`）・`application/service.go`（二重権限 `ResourcePolicy`・`paging.Config`／`MapPage`、`isAdmin` なし）・`http/routes.go`（`TypedQueryEndpoint` による `GET /<name>`、`WithPermission` および書込 `Idempotency-Key`）を生成。
- `CHECK(scope_kind='tenant')` なしのマイグレーションと、`pangolintest` + 実 `idempotency.Store` による `module_test.go`（Offset/Keyset Cursor、`NamePrefix` フィルタ、クロステナント Cursor リプレイ拒否を検証）を生成。

---

## `--preset scope --authority external`（Mode C 外部権威）

Git Forge・Kubernetes・IAM などの外部権威から権限を取得する場合は `--authority external` を指定します：

```bash
pangolin module add gitrepo --preset scope --kind git.repo --parent tenant --authority external
```

両プロファイルでレジストリの確定前に `git.repo`、親との関係、専用の権限 `git.repo.read`、`git.repo.write`、`git.repo.manage` を登録します。`authority.go` の `FetchAuthority` を実装し、テナントごとに `DefaultRoleTemplates(tenantID)` と権限付与を登録してください。自動で権限は付与されません。未実装の場合は `scope.ErrAuthorityUnavailable` を返します。既存プロジェクトには foundation の `RegisterModuleScopes` とレジストリ構築処理の更新が必要です。

## 次のステップ

- 新しく作成したモジュールのマイグレーション作成と適用：**[データベースマイグレーション：`pangolin migrate`](cli-migrate-doctor.md)**。
- オフラインおよび実機環境診断：**[環境診断：`pangolin doctor`](cli-doctor.md)**。
