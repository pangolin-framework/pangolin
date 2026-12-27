---
title: バックアップ・リストア・アップグレード検証（Disaster Recovery & Upgrade Runbook）
sidebar_label: バックアップと復元
description: PostgreSQL ネイティブツールで検証可能なバックアップを作成し、分離された空データベースへリストアして owner・RLS・未処理ジョブを照合したうえで、互換バージョンのデプロイを安全に行います。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **アーキテクチャ上の位置づけ**：`本番運用とアップグレード防衛線` **`[ 書き込み停止 Drain → pg_dump + SHA-256 → 新規空 DB へ pg_restore → 独立接続で Owner/RLS/キュー照合 → 同系統アップグレードと再開 ]`**
>
> **対象環境**：以下のコマンドは **Windows PowerShell** と **Linux / macOS (Bash)** の両方を提供しています。承認済みの運用ホストおよび保護された作業ディレクトリ上で実行してください。

## なぜ「`pg_dump` を実行したこと」は「リストア可能なバックアップ」を意味しないのか？

マルチテナントの panGOlin アプリケーションでは、データベースのリストアは行数が一致するだけでは不十分であり、ディザスタリカバリ時に最も誤りが起きやすい 3 点を確認する必要があります。
1. **グローバルロールと RLS 権限が完全か**：`pg_dump` は単一のデータベースのみをバックアップし、PostgreSQL のグローバルロール（`app`、`worker`、`migrator`）は**含まれません**！リストア時に誤って superuser や table owner をアプリ接続アカウントとして使うと、RLS 分離は即座に無効化されます。
2. **Owner と未処理ジョブが完全に保持されているか**：中立的な `resource_scopes` catalog、Organization メンバーシップ、未送信の Outbox／Inbox／Jobs レコードはすべて元の owner を保持している必要があります。
3. **Runtime・CLI・Schema Profile が同系統で互換か**：組織データを含むデータベースを `tenant-only` API に直接接続してはなりません。

---

## 事前チェックリスト

1. **バージョン基準線を記録**：アプリケーションのデプロイディレクトリで、現在の製品バージョン、Framework のソース commit、Profile（`tenant-only` または `organization`）、Migration バージョン、およびイベント Schema バージョンを確認・記録します。
2. **接続文字列を安全に注入**：バックアップ用に `SOURCE_DSN`、リストア用の管理接続に `ADMIN_DSN` を設定します（いずれも `postgres://` または `postgresql://` URI であること）。**パスワードを含む URI をコマンドライン引数、ドキュメント、シェル履歴に書き込むことは厳禁**です。本番環境では、パスワードなし URI と保護された `PGPASSFILE` またはデプロイ用シークレットファイルの併用を推奨します。
3. **クライアントツールのバージョン確認**：ローカルの `pg_dump`、`pg_restore`、`createdb` のバージョンが対象の PostgreSQL Server と互換性があることを確認し、いずれかのコマンドが失敗した場合は即座に中断します。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pg_dump --version
if ($LASTEXITCODE -ne 0) { throw 'pg_dump --version failed' }
pg_restore --version
if ($LASTEXITCODE -ne 0) { throw 'pg_restore --version failed' }
createdb --version
if ($LASTEXITCODE -ne 0) { throw 'createdb --version failed' }
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
set -euo pipefail
pg_dump --version
pg_restore --version
createdb --version
```

</TabItem>
</Tabs>

4. **先に書き込み停止と Drain を実施**：デプロイプラットフォーム経由で新規書き込みと Worker の取得を停止し、進行中の HTTP・Job・イベント処理の完了を待って書き込み停止時刻を記録します。NATS JetStream のバックアップも同時に必要な場合は、Broker のバックアップ方針に従って別途実施してください（`pg_dump` に Broker データは含まれません）。

---

## 1. カスタム形式バックアップの作成とハッシュ検証

同じターミナルセッション内で `SOURCE_DSN` を設定した後に実行します（出力ファイルは現在の作業ディレクトリに作成されます）。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# SOURCE_DSN が有効な PostgreSQL URI であることを検証
if ([string]::IsNullOrWhiteSpace($env:SOURCE_DSN)) { throw 'SOURCE_DSN is required' }
$sourceUri = $null
if (-not [System.Uri]::TryCreate($env:SOURCE_DSN, [System.UriKind]::Absolute, [ref]$sourceUri) -or
    $sourceUri.Scheme -notin @('postgres', 'postgresql')) {
    throw 'SOURCE_DSN must be an absolute postgres:// or postgresql:// URI'
}

# 1. custom format でバックアップファイルを作成
$backupFile = Join-Path $PWD ("pangolin-" + (Get-Date -Format 'yyyyMMdd-HHmmss') + '.dump')
pg_dump --format=custom "--file=$backupFile" "--dbname=$env:SOURCE_DSN"
if ($LASTEXITCODE -ne 0) { throw 'pg_dump failed' }

# 2. アーカイブの TOC 一覧が正常に読み取れることを検証（ファイル破損がないことの確認）
pg_restore --list "$backupFile" > "$backupFile.list"
if ($LASTEXITCODE -ne 0) { throw 'pg_restore could not read the archive' }

# 3. 別ホスト保管・照合用の SHA-256 ハッシュを生成
Get-FileHash -Algorithm SHA256 -LiteralPath $backupFile
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
set -euo pipefail

# SOURCE_DSN が有効な PostgreSQL URI であることを検証
: "${SOURCE_DSN:?SOURCE_DSN is required}"
case "$SOURCE_DSN" in
  postgres://* | postgresql://*) ;;
  *) echo "SOURCE_DSN must be an absolute postgres:// or postgresql:// URI" >&2; exit 1 ;;
esac

# 1. custom format でバックアップファイルを作成
BACKUP_FILE="$PWD/pangolin-$(date +%Y%m%d-%H%M%S).dump"
pg_dump --format=custom --file="$BACKUP_FILE" --dbname="$SOURCE_DSN"

# 2. アーカイブの TOC 一覧が正常に読み取れることを検証（ファイル破損がないことの確認）
pg_restore --list "$BACKUP_FILE" > "$BACKUP_FILE.list"

# 3. 別ホスト保管・照合用の SHA-256 ハッシュを生成
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$BACKUP_FILE"
else
  shasum -a 256 "$BACKUP_FILE"
fi
```

</TabItem>
</Tabs>

> **注意**：`pg_restore --list` はアーカイブ形式が読み取り可能であることを示すに過ぎません。真のリストア可能性は、下記ステップ 2 で実際に空のデータベースへリストアして検証する必要があります。リストア前に、ロール管理手順に従って元の owner・app・worker・migrator ロールと grants を準備しておいてください。

---

## 2. 分離された新しい空データベースへのリストア（既存 DB は上書きしない）

以下のスクリプトは新しいリストア用データベース名（`pangolin_restore_<32hex>`）を自動生成するため、既存のデータベースを上書きしたり削除したりすることは決してありません。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# ADMIN_DSN と前ステップで生成されたバックアップファイルの存在を検証
if ([string]::IsNullOrWhiteSpace($env:ADMIN_DSN)) { throw 'ADMIN_DSN is required' }
$adminUri = $null
if (-not [System.Uri]::TryCreate($env:ADMIN_DSN, [System.UriKind]::Absolute, [ref]$adminUri) -or
    $adminUri.Scheme -notin @('postgres', 'postgresql')) {
    throw 'ADMIN_DSN must be an absolute postgres:// or postgresql:// URI'
}
if (-not (Test-Path -LiteralPath $backupFile -PathType Leaf)) { throw 'Backup file was not found in this PowerShell session' }

# 一意かつ安全な対象データベース名と URI を自動生成
$restoreDb = "pangolin_restore_$([System.Guid]::NewGuid().ToString('N'))"
if ($restoreDb -notmatch '^pangolin_restore_[0-9a-f]{32}$') { throw 'Generated restore database name is invalid' }
$restoreUriBuilder = [System.UriBuilder]::new($adminUri)
$restoreUriBuilder.Path = "/$restoreDb"
$restoreDsn = $restoreUriBuilder.Uri.AbsoluteUri

# 新しい空 DB を作成し、--exit-on-error で厳格にリストア（エラー時は即停止）
createdb "--maintenance-db=$env:ADMIN_DSN" "$restoreDb"
if ($LASTEXITCODE -ne 0) { throw 'Could not create the new restore database' }

pg_restore --exit-on-error "--dbname=$restoreDsn" "$backupFile"
if ($LASTEXITCODE -ne 0) { throw 'pg_restore failed; keep the target isolated for investigation' }
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
set -euo pipefail

# ADMIN_DSN と前ステップで生成されたバックアップファイルの存在を検証
: "${ADMIN_DSN:?ADMIN_DSN is required}"
case "$ADMIN_DSN" in
  postgres://* | postgresql://*) ;;
  *) echo "ADMIN_DSN must be an absolute postgres:// or postgresql:// URI" >&2; exit 1 ;;
esac
test -f "${BACKUP_FILE:?BACKUP_FILE was not found in this shell session}"

# 一意かつ安全な対象データベース名を自動生成し、ADMIN_DSN のパスを新データベース名へ置換（query パラメータは保持）
RESTORE_HEX=$( (uuidgen 2>/dev/null || cat /proc/sys/kernel/random/uuid) | tr -d '-' | tr '[:upper:]' '[:lower:]')
RESTORE_DB="pangolin_restore_${RESTORE_HEX}"
case "$RESTORE_DB" in
  pangolin_restore_[0-9a-f]*) test "${#RESTORE_DB}" -eq 49 ;;
  *) echo "Generated restore database name is invalid" >&2; exit 1 ;;
esac
ADMIN_NO_QUERY="${ADMIN_DSN%%\?*}"
ADMIN_QUERY=""
if [ "$ADMIN_NO_QUERY" != "$ADMIN_DSN" ]; then
  ADMIN_QUERY="?${ADMIN_DSN#*\?}"
fi
RESTORE_DSN="${ADMIN_NO_QUERY%/*}/${RESTORE_DB}${ADMIN_QUERY}"

# 新しい空 DB を作成し、--exit-on-error で厳格にリストア（エラー時は即停止）
createdb --maintenance-db="$ADMIN_DSN" "$RESTORE_DB"
pg_restore --exit-on-error --dbname="$RESTORE_DSN" "$BACKUP_FILE"
```

</TabItem>
</Tabs>

`pg_restore` が失敗した場合は、調査のためにその分離データベースとコマンドログをそのまま保全し、次回リトライ時は同じ対象へ繰り返し上書きせず新しいデータベース名を作成してください。

---

## 3. 独立接続で 4 つの重要観点を照合（外部トラフィック開放前）

これら 4 項目がすべて合格するまで、**API や Worker をリストア先データベースへ接続しないでください**。

1. **データと Owner の完全性**：テーブルごとにレコード件数と安定したチェックサムを比較し、各業務データの `tenant_id`、`owner_scope_kind`、`owner_scope_id`、中立 `resource_scopes` catalog、Organization メンバーシップ、および未処理の Outbox／Inbox／Job がすべて欠損なく保持されていることを確認します（未知または剥奪済みの owner を tenant へ書き換えてはなりません）。
2. **RLS と最小権限ロール**：テナント業務テーブルで `RLS` と `FORCE ROW LEVEL SECURITY` が依然有効であること、Policy が正確な owner のみを許可していること、そして `app`／`worker` アカウントが `superuser`／`table owner`／`BYPASSRLS` でないことを確認します。実際に `app` アカウントでテストし、自身の owner は参照でき、他 Tenant／Scope はすべて 0 件または拒否されることを確かめます。
3. **Schema と Profile の一貫性**：Goose Migration バージョンが完全であることを照合し、対象 Runtime の互換性チェックで Profile が一致することを確認します（組織データを含む Schema を `tenant-only` プロセスに接続してはなりません）。
4. **未処理ジョブと Broker の突合**：Outbox、Inbox、Jobs の状態別件数・最古時刻・リースを照合し、Broker バックアップと重複排除ウィンドウに問題がないことを確認してから Worker を再開します。

> **RPO／RTO 実測の原則**：照合記録、バックアップハッシュ、ソース commit、マイグレーションバージョンを運用記録に保管してください。**書き込み停止訓練を本番 RPO として主張することはできません**。真の RPO は本番バックアップ周期と継続的な書き込み負荷のもとで計測する必要があり、RTO は障害発生時点からサービス復旧および突合完了までを計測します。

---

## 4. 同系統アップグレード検証フロー

アップグレード前に、アプリケーション Runtime、`pangolin` CLI、および対象リリースバージョンの整合性を確保してください（詳細なアップグレード手順は[バージョンの選択とアップグレード](../reference/upgrading.md)および[仕様・アップグレード CLI マニュアル](../reference/cli-openapi-upgrade.md)を参照してください）。CLI で生成されたプロジェクトルートで順に実行します。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
go test ./...
if ($LASTEXITCODE -ne 0) { throw 'go test failed' }
pangolin doctor
if ($LASTEXITCODE -ne 0) { throw 'pangolin doctor failed' }
go run ./cmd/migrate
if ($LASTEXITCODE -ne 0) { throw 'migration command failed' }
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
set -euo pipefail
go test ./...
pangolin doctor
go run ./cmd/migrate
```

</TabItem>
</Tabs>

- `go run ./cmd/migrate` は同エントリーポイントが組み込まれている生成プロジェクト向けです（`PANGOLIN_MIGRATION_DSN` の設定が必要）。独自構築プロジェクトでは自身のデプロイマイグレーション入口を呼び出してください（API 起動時に DDL が自動実行されることはありません）。
- `tenant-only` と `organization-enabled` の切り替えには必ず[前方マイグレーション](../data/migrations.md)の計画と実行が必要であり、設定ファイルだけを変更してはなりません。またイベントの `SchemaVersion` は Framework バージョンから独立しているため、フレームワークをアップグレードしても発行済みイベント形式は書き換わりません。

---

## 5. サービス再開と異常時の撤退原則

すべての照合が合格したことを確認したら、API と Worker をリストア先へ向け、Profile に一致する Runtime を起動し、`/readyz` が `204` を返し監視ダッシュボードでキューが健全であることを確認してから、外部からの新規書き込みを再開します。

アップグレードマイグレーションに互換性がない場合や照合に失敗した場合は、リストア先を分離状態のまま保ち、比較用に元データベースを保全したうえで、**レビュー済みの前方修復**を適用するか、検証済みバックアップから新しいターゲットを再構築してください。**Down Migration や本番データベースの上書きを通常の復旧手段として扱ってはなりません**。

## 次のステップ

- [データベースマイグレーションのデプロイ](../data/migrations.md)
- [バージョンの選択とアップグレード](../reference/upgrading.md)
- [容量・停止・復旧](operations.md)
