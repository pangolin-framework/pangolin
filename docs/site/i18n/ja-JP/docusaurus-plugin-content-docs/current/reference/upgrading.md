---
title: バージョン選定と安全なアップグレードガイド
description: panGOlin 依存バージョンの固定方法、アップグレード前の標準チェック項目、および pangolin upgrade による生成プロジェクトの安全なアップグレード手順を解説します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **アーキテクチャ上の現在地**: `バージョンガバナンスとメンテナンス` **`[ 正式リリース Tag の固定 -> アップグレード影響プレビュー (upgrade plan) -> バックアップと移行 -> 検証とロールバック計画 ]`**

本ドキュメントは **panGOlin v0.2.0** に対応しています。ヘッダーのバージョンメニューから該当バージョンのマニュアルへ切り替えられます。今後の新バージョン公開後も、過去のドキュメントおよびサンプルコードは凍結・保存されます。

---

## 1. 依存関係を安定して固定する方法

- **標準 Go プロジェクト**: `go get github.com/pangolin-framework/pangolin@v0.2.0` で `go.mod` に具体的なリリースタグを固定し、`go.mod` と `go.sum` の両方をバージョン管理に含めることで、チーム全体と CI で完全に同一の依存バージョンを再現できます。
- **CLI 生成プロジェクト**: インストール済みの `pangolin` CLI（`go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.2.0`）、同梱 `framework/`、および `runtime-manifest.json` を同じバージョンに保ち、アップグレード時は必ずターゲットバージョンの `pangolin upgrade` を使用して 3-way 差分比較とハッシュ検証を実行してください。

---

## 2. アプリケーションをアップグレードする前の 4 つの標準チェック

1. ターゲットバージョンのドキュメントおよび API／必須設定の変更点を確認します（**イベントの `SchemaVersion` はフレームワークバージョンと独立**しており、フレームワーク更新時に既存イベント形式をインプレースで書き換えてはいけません）。
2. 先に隔離されたテスト環境で依存関係を更新し、全テストスイートを実行します。
3. データベーススキーマの互換性を確認します。構造変更を伴う場合は、必ず [バックアップ・復元とアップグレード検査](../platform/backup-restore.md) に従ってバックアップを取得・検証してください。
4. ロールバック手順を確認したうえで、先にデプロイマイグレーションを実行し、その後 API と Worker をローリングアップデートします。

---

## 3. CLI 生成プロジェクトの安全なアップグレードワークフロー（`pangolin upgrade`）

`pangolin new` で作成したプロジェクト向けに、フレームワークは「**事前プレビュー・暗黙の上書きゼロ・自動バックアップ・検証可能なロールバック**」を軸とした 4 ステップのアップグレード手順を提供しています（ターゲットバージョンの同一系 CLI を用いて生成プロジェクトのルートで実行します。全引数、期待出力、ロールバックコマンドは [仕様とアップグレード CLI マニュアル](cli-openapi-upgrade.md) を参照してください）。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# ステップ 1：バージョン差分とファイル別変更分類の読み取り専用プレビュー（書き込みゼロ）
pangolin upgrade plan

# ステップ 2：競合と欠損の読み取り専用ドライラン検査；競合時は非ゼロ終了コード（書き込みゼロ）
pangolin upgrade --dry-run

# ステップ 3：競合ゼロ時に新版 framework/ と manifest を安全適用（.pangolin-backup/<UTC>/ へ自動バックアップ）
pangolin upgrade runtime

# ステップ 4：バージョンと全チェックサムを読み取り専用検証し -mod=readonly で build / test / vet を実行
pangolin upgrade verify
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# ステップ 1：バージョン差分とファイル別変更分類の読み取り専用プレビュー（書き込みゼロ）
pangolin upgrade plan

# ステップ 2：競合と欠損の読み取り専用ドライラン検査；競合時は非ゼロ終了コード（書き込みゼロ）
pangolin upgrade --dry-run

# ステップ 3：競合ゼロ時に新版 framework/ と manifest を安全適用（.pangolin-backup/<UTC>/ へ自動バックアップ）
pangolin upgrade runtime

# ステップ 4：バージョンと全チェックサムを読み取り専用検証し -mod=readonly で build / test / vet を実行
pangolin upgrade verify
```

</TabItem>
</Tabs>

### `plan` の 7 種類の 3-way 差分分類を理解する

| 分類 | 状態（Base / Local / Target） | `upgrade runtime` の挙動 |
|---|---|---|
| `unchanged` | 3 者すべて完全一致 | 変更なし |
| `update` | ローカル未変更、ターゲット版で更新あり | ターゲット版へ安全に更新 |
| `keep` | ローカル内容が既にターゲット版と一致 | ローカルファイルを保持 |
| `add` | ターゲット版で新規追加された管理対象ファイル | 自動的に追加 |
| `remove` | 基準版にあり、ローカル未変更、ターゲット版で削除 | 安全に削除 |
| `conflict` | ローカルとターゲット版の双方で変更、または差分のある管理対象ファイルをローカルで削除 | **適用を拒否**。パスと SHA-256 のみ出力（ファイル内容は漏洩しない）、暗黙の上書きは絶対に行わない |
| `missing` | 基準版とターゲット版は同一だが、ローカルで管理対象ファイルを削除 | **適用を拒否**。復元または対処を促す |

- `runtime` に新しい SQL マイグレーションが含まれる場合は、アップグレードと検証完了後に `go run ./cmd/migrate` を実行してから API を起動してください。
- 適用途中でエラーが発生した場合、CLI は自動的に `.pangolin-backup/<UTC>/` からの復元を試み、明示的なロールバックコマンドを出力します（Windows PowerShell および Bash での手動復元手順は [仕様とアップグレード CLI マニュアル](cli-openapi-upgrade.md#3-自動リカバリと手動ロールバック) を参照してください）。
- **人手によるレビューが引き続き必要な項目**: `plan` サマリー内の API／Migration／設定の件数変化は分類の参考値にすぎません。DB マイグレーション、イベントスキーマ互換性、プロファイル切り替え、サードパーティ互換性については必ずエンジニアがレビューしてください。

### 設定ファイルの編集による組織プロファイル切り替えは不可
`tenant-only` と `organization` は異なる依存グラフとデータベーススキーマを持つため、`pangolin.json` を書き換えるだけでは切り替えられません。既存プロジェクトで組織機能を有効化する場合は [フォワードマイグレーションと Inventory 検査](../data/migrations.md) を実施してください。データベース側のプロファイルと一致しない場合、API 起動時に Ready が拒否されます。
