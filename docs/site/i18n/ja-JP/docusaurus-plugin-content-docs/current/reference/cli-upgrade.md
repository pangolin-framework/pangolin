---
title: "安全アップグレード：pangolin upgrade"
sidebar_label: upgrade（安全アップグレード）
description: upgrade plan / --dry-run / runtime / verify による生成プロジェクト同梱 framework/ ランタイムの安全なアップグレード、自動リカバリ・手動ロールバック・主なブロック条件を解説します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

`pangolin new` で作成したプロジェクトには `framework/` と `runtime-manifest.json` が同梱されています。新しいバージョンの `pangolin` CLI を導入した際は、必ず**生成プロジェクトのルートディレクトリ**で以下の 4 ステップ（3-way 差分比較）を順番に実行してください。

> **役割分担のご案内**: 本ページでは CLI コマンドの引数・出力・バックアップおよびロールバック手順に焦点を当てています。バージョン管理方針、依存関係の固定戦略、および 7 種類の 3-way 差分分類の定義については **[バージョン選定と安全なアップグレードガイド](upgrading.md)** をあわせてご覧ください。OpenAPI 仕様出力については **[仕様出力：`pangolin generate openapi`](cli-openapi-upgrade.md)** を参照してください。

---

## 1. 4 ステップのアップグレードコマンド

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

未変更の組織プロジェクトを v0.8.3 から更新した例です。Go ファイルが 2 件変わります。公開 API のシグネチャは変わらず、マイグレーションは不要です。

- **`upgrade plan` / `--dry-run`**:
  ```text
  current version: 0.8.3
  target version: 0.10.0
  framework/security/policy/grants.go update
  ...
  api inventory: 2 public Go file(s) changed
  migrations: 0 file(s) changed
  settings/config: 0 file(s) changed
  ```
- **`upgrade runtime`**（末尾に作成されたバックアップパスとロールバック案内が出力されます）:
  ```text
  upgraded runtime to 0.10.0
  backup: .pangolin-backup/20261215T112629Z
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

## 2. 自動リカバリと手動ロールバック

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

## 3. 主なブロック条件とエラーメッセージ

| エラーメッセージ | 原因 | 対処法 |
|---|---|---|
| `upgrade plan blocked: conflict or missing files` / `upgrade runtime refused: conflict or missing files` | ローカルで `framework/` 内の管理対象ファイルが手動変更または削除された | 出力された `conflict`（`base`/`local`/`target` SHA-256 を含む）や `missing` パスを確認し、復元または差分解消後に `upgrade plan` を再実行してください |
| `upgrade refused: profile switch is not an in-place upgrade` | `pangolin.json` の `profile` が変更され、`runtime-manifest.json` のベースラインと一致しない | `tenant-only` と `organization-enabled` の切り替えはインプレースアップグレード不可のため、[デプロイ用データベースマイグレーション](../data/migrations.md) に従いフォワードマイグレーションを行ってください |
| `upgrade refused: realtime capability switch is not an in-place upgrade` | `pangolin.json` の `realtime` フラグが変更され、ベースラインと一致しない | 設定書き換えだけではリアルタイム機能の切り替えはできません。[バージョン選定と安全なアップグレードガイド](upgrading.md) に沿って別途計画してください |
| `upgrade runtime refused: project changed while planning; rerun upgrade plan` | プラン作成から適用までの間に他のプロセスがプロジェクトファイルを変更した | 他に編集やスクリプトが動いていないことを確認し、`upgrade plan` を再実行してください |
| `upgrade verify: stale pangolin.json version ...` | `upgrade runtime` が未実行、またはバージョンが一致していない | `upgrade runtime` の完了を確認し、同じバージョンの CLI で `verify` を実行してください |
