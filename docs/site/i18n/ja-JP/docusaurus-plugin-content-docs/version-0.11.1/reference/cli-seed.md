---
title: "データシード：pangolin seed"
sidebar_label: seed（データ投入）
description: pangolin seed CLI のフラグ、--dry-run によるモジュール DAG 依存順プレビュー、go run ./cmd/seed への委譲実行を解説します。
---

:::tip[New in v0.2.0]
本ページは **v0.2.0** で追加された新機能です（`v0.1.0` には含まれません）。
:::

> **関連コマンド**: スキーママイグレーションについては **[データベースマイグレーション：`pangolin migrate`](cli-migrate-doctor.md)**、オフラインおよび実機環境チェックについては **[環境診断：`pangolin doctor`](cli-doctor.md)** を参照してください。
>
> **作業ディレクトリの注意**: 本ページのコマンドはすべて**生成プロジェクトのルートディレクトリ**で実行してください。

---

## 構文とフラグ

```text
pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]
```

| フラグ | 説明 |
|---|---|
| `--dry-run` | `pangolin.json` からモジュール DAG のトポロジカル順序を計算し、実行予定のモジュールとテナント一覧を出力します（データは変更しません） |
| `--tenant` | 単一またはカンマ区切りの複数テナント ID を指定します（省略時は `host`） |
| `--module` | 指定した特定モジュールのシードのみを実行します |

## 動作の仕組み

- `--dry-run` なしの場合は、プロジェクト内の `go run ./cmd/seed` に引数を渡して実行します。
- Seed Contributor、マルチテナント分離、`seed.EnsureEntities` による冪等書き込みの詳細は、**[データシーディング（Data Seeding）](../data/seeding.md)** を参照してください。

## 次のステップ

- OpenAPI 3.1 仕様を出力する：**[仕様出力：`pangolin generate openapi`](cli-openapi-upgrade.md)**。
- 同梱の `framework/` ランタイムを安全にアップグレードする：**[安全アップグレード：`pangolin upgrade`](cli-upgrade.md)**。
