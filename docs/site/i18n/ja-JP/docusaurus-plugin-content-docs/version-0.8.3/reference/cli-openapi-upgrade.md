---
title: "仕様とアップグレード：pangolin generate openapi と pangolin upgrade"
description: pangolin generate openapi による OpenAPI 3.1 仕様出力と、upgrade plan / --dry-run / runtime / verify による生成プロジェクト同梱 framework/ ランタイムの安全なアップグレード手順を解説します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

本ページでは、2 つのプロジェクトメンテナンスコマンドを扱います。
1. **`pangolin generate openapi`**: 現在のプロファイルに対応する OpenAPI 3.1 JSON 仕様を、手動変更を保護しながら出力します。
2. **`pangolin upgrade`**: 4 ステップの 3-way 差分比較を通じて、生成プロジェクトに同梱された `framework/` ランタイムを安全にアップグレードします。

> **役割分担のご案内**: 本ページでは CLI コマンドの引数・出力・バックアップおよびロールバック手順に焦点を当てています。バージョン管理方針、依存関係の固定戦略、および 7 種類の 3-way 差分分類の定義については **[バージョン選定と安全なアップグレードガイド](upgrading.md)** をあわせてご覧ください。

---

## 1. OpenAPI 3.1 仕様の出力：`pangolin generate openapi`

```text
pangolin generate openapi
```

### 動作と再入保護

- 生成プロジェクトのルートにある `pangolin.json` の `profile`（`tenant-only` または `organization-enabled`）を読み取り、対応する OpenAPI 3.1 JSON ファイルをプロジェクトルートの **`openapi.json`** として出力します。
  - `tenant-only` には基本の Bookstore API（`POST /books`、`GET /books/{id}`、ヘルスチェック）が含まれます。
  - `organization-enabled` にはさらに完全な Enterprise／Organization ガバナンスエンドポイントと Scope ヘッダー定義が含まれます。
- **冪等な再実行**: `openapi.json` が既に存在し、テンプレートと完全に一致している場合、コマンドはファイルを変更せず正常終了（exit code 0）します。
- **手動変更の保護**: 既存の `openapi.json` を手動で変更していた場合、CLI は元ファイルを保持したままエラーを返します。
  ```text
  openapi.json differs; existing file preserved
  ```

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# 生成プロジェクトのルートに openapi.json を生成
pangolin generate openapi
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 生成プロジェクトのルートに openapi.json を生成
pangolin generate openapi
```

</TabItem>
</Tabs>

---

## 2. 同梱ランタイムの安全なアップグレード：`pangolin upgrade`

`pangolin new` で作成したプロジェクトには `framework/` と `runtime-manifest.json` が同梱されています。新しいバージョンの `pangolin` CLI を導入した際は、必ず**生成プロジェクトのルートディレクトリ**で以下の 4 つのサブコマンドを順番に実行してください。

| ステップ | コマンド | ディスク書き込み | 役割とブロック条件 |
|---|---|---|---|
| **1. 差分のプレビュー** | `pangolin upgrade plan` | いいえ（読み取り専用） | 現在のバージョン、ターゲットバージョン、ビルド revision、各管理対象ファイルの 3-way 差分分類、および `api inventory`／`migrations`／`settings/config` の変更件数を表示します。`conflict` または `missing` がある場合は非ゼロ終了コードを返します。 |
| **2. ドライラン確認** | `pangolin upgrade --dry-run` | いいえ（読み取り専用） | `plan` と同様に完全な 3-way 差分比較とベースライン機能検証を行いますが、ファイルは変更しません。CI やデプロイ前検証スクリプトに最適です。 |
| **3. アップグレード適用** | `pangolin upgrade runtime` | はい（先にバックアップしアトミック置換） | プロジェクトロックを取得し、競合ゼロを再検証したうえで `.pangolin-backup/<UTC>/` へ完全バックアップを作成し、一時領域で全 SHA-256 を検証後に `framework/`、`runtime-manifest.json`、`pangolin.json` をアトミックに切り替えます。 |
| **4. 整合性検証** | `pangolin upgrade verify` | いいえ（読み取り専用） | `pangolin.json` のバージョン、`runtime-manifest.json`、およびローカルの `framework/` 配下の全 SHA-256 を照合し、`-mod=readonly` で `go build ./...`、`go test ./...`、`go vet ./...` を順に実行します。 |

### デュアル環境での 4 ステップ実行例

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# ステップ 1：バージョンとファイル差分の読み取り専用プレビュー
pangolin upgrade plan

# ステップ 2：競合や欠損ファイルがないことをドライランで確認
pangolin upgrade --dry-run

# ステップ 3：バックアップを作成して新版 framework/ ランタイムを適用
pangolin upgrade runtime

# ステップ 4：全チェックサムを検証し -mod=readonly で build / test / vet を実行
pangolin upgrade verify
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# ステップ 1：バージョンとファイル差分の読み取り専用プレビュー
pangolin upgrade plan

# ステップ 2：競合や欠損ファイルがないことをドライランで確認
pangolin upgrade --dry-run

# ステップ 3：バックアップを作成して新版 framework/ ランタイムを適用
pangolin upgrade runtime

# ステップ 4：全チェックサムを検証し -mod=readonly で build / test / vet を実行
pangolin upgrade verify
```

</TabItem>
</Tabs>

### 期待される出力サマリー

以下は未変更の組織プロジェクトを v0.8.2 から更新した例です。`migrations` の件数にはマイグレーションパッケージの Go ファイルと説明文書が含まれ、追加された SQL ファイルは 3 件です。

- **`upgrade plan` / `--dry-run`**:
  ```text
  current version: 0.8.2
  target version: 0.8.3
  framework/modules/organization/migrations/3100005_authority_reads.sql add
  ...
  api inventory: 2 public Go file(s) changed
  migrations: 5 file(s) changed
  settings/config: 0 file(s) changed
  ```
- **`upgrade runtime`**（末尾に作成されたバックアップパスとロールバック案内が出力されます）:
  ```text
  upgraded runtime to 0.8.3
  backup: .pangolin-backup/20261215T075601Z
  rollback: ...
  ```
- **`upgrade verify`**:
  ```text
  [PASS] project files
  [PASS] runtime manifest
  [PASS] go build ./...
  [PASS] go test ./...
  [PASS] go vet ./...
  [PASS] upgrade verify
  ```

---

## 3. 自動リカバリと手動ロールバック

- **適用途中の自動リカバリ**: `upgrade runtime` の切り替え中または配置直後のハッシュ検証が失敗した場合（あるいは `Ctrl+C` で中断された場合）、CLI は `.pangolin-backup/<UTC>/` と一時領域から `framework/`、`runtime-manifest.json`、`pangolin.json` の自動復元を試みます。
- **アップグレード後の手動ロールバック**: アップグレード後に業務層の挙動が期待と異なる場合は、以下の `<UTC>` を `upgrade runtime` が出力したバックアップディレクトリ名に置き換えて完全に元へ戻せます。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$backup = '.pangolin-backup/<UTC>'
Remove-Item -Recurse -Force .\framework
Copy-Item -Recurse "$backup\framework" .\framework
Copy-Item "$backup\runtime-manifest.json" .\runtime-manifest.json
Copy-Item "$backup\pangolin.json" .\pangolin.json
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
BACKUP='.pangolin-backup/<UTC>'
rm -rf ./framework
cp -R "$BACKUP/framework" ./framework
cp "$BACKUP/runtime-manifest.json" ./runtime-manifest.json
cp "$BACKUP/pangolin.json" ./pangolin.json
```

</TabItem>
</Tabs>

今回のアップグレードに新しい SQL マイグレーションが含まれる場合は、検証通過後に `go run ./cmd/migrate` を実行してから API を再起動してください（データベースを戻す必要がある場合は Down マイグレーションではなく [バックアップ・復元とアップグレード検査](../platform/backup-restore.md) に従って対処してください）。

---

## 4. 主なブロック条件とエラーメッセージ

| エラーメッセージ | 原因 | 対処法 |
|---|---|---|
| `upgrade plan blocked: conflict or missing files` / `upgrade runtime refused: conflict or missing files` | ローカルで `framework/` 内の管理対象ファイルが手動変更または削除された | 出力された `conflict`（`base`/`local`/`target` SHA-256 を含む）や `missing` パスを確認し、復元または差分解消後に `upgrade plan` を再実行してください |
| `upgrade refused: profile switch is not an in-place upgrade` | `pangolin.json` の `profile` が変更され、`runtime-manifest.json` のベースラインと一致しない | `tenant-only` と `organization-enabled` の切り替えはインプレースアップグレード不可のため、[デプロイ用データベースマイグレーション](../data/migrations.md) に従いフォワードマイグレーションを行ってください |
| `upgrade refused: realtime capability switch is not an in-place upgrade` | `pangolin.json` の `realtime` フラグが変更され、ベースラインと一致しない | 設定書き換えだけではリアルタイム機能の切り替えはできません。[バージョン選定と安全なアップグレードガイド](upgrading.md) に沿って別途計画してください |
| `upgrade runtime refused: project changed while planning; rerun upgrade plan` | プラン作成から適用までの間に他のプロセスがプロジェクトファイルを変更した | 他に編集やスクリプトが動いていないことを確認し、`upgrade plan` を再実行してください |
| `upgrade verify: stale pangolin.json version ...` | `upgrade runtime` が未実行、またはバージョンが一致していない | `upgrade runtime` の完了を確認し、同じバージョンの CLI で `verify` を実行してください |
