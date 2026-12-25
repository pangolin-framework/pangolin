---
title: "仕様出力：pangolin generate openapi"
sidebar_label: generate openapi
description: pangolin generate openapi で現在のプロファイルに対応する OpenAPI 3.1 JSON 仕様を出力し、冪等な再実行と手動変更保護を活用します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

本ページでは `pangolin generate openapi` コマンドを説明します。現在のプロファイルに対応する OpenAPI 3.1 JSON 仕様を、手動変更を保護しながら出力します。

> **関連コマンド**: 生成プロジェクト同梱の `framework/` ランタイムを安全にアップグレードする手順は **[安全アップグレード：`pangolin upgrade`](cli-upgrade.md)** へ移動しました。
>
> **作業ディレクトリの注意**: 本ページのコマンドは**生成プロジェクトのルートディレクトリ**で実行してください。

---

## 構文

```text
pangolin generate openapi
```

## 動作と再入保護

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

## 次のステップ

- 同梱の `framework/` ランタイムを安全にアップグレードする：**[安全アップグレード：`pangolin upgrade`](cli-upgrade.md)**。
