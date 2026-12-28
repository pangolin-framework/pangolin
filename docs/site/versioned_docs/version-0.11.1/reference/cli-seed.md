---
title: 資料種子：pangolin seed
sidebar_label: seed（資料種子）
description: 說明 pangolin seed CLI 指令旗標、--dry-run 拓撲順序預覽與轉交 go run ./cmd/seed 執行冪等資料種子的用法。
---

:::tip[New in v0.2.0]
本頁介紹 **v0.2.0** 新增功能（不包含於 `v0.1.0`）。
:::

> **相關指令**：資料庫結構遷移請見 **[資料庫遷移：`pangolin migrate`](cli-migrate-doctor.md)**；離線與實機環境檢查請見 **[環境健檢：`pangolin doctor`](cli-doctor.md)**。
>
> **工作目錄提醒**：本頁所有指令一律在**生成專案根目錄**執行。

---

## 指令語法與旗標

```text
pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]
```

| 旗標 | 說明 |
|---|---|
| `--dry-run` | 依 `pangolin.json` 計算 Module DAG 拓撲順序並印出預計執行的模組與租戶清單，不修改資料 |
| `--tenant` | 指定單一或逗號分隔的多個租戶 ID（省略為 `host`） |
| `--module` | 只執行特定模組的種子 |

## 運作方式

- 非 `--dry-run` 模式會將參數轉交給專案內 `go run ./cmd/seed` 執行。
- Seed Contributor、多租戶隔離與 `seed.EnsureEntities` 冪等寫入細節，請詳見 **[資料種子（Data Seeding）](../data/seeding.md)**。

## 下一步

- 輸出 OpenAPI 3.1 規格：前往 **[規格輸出：`pangolin generate openapi`](cli-openapi-upgrade.md)**。
- 安全升級內附 `framework/` Runtime：前往 **[安全升級：`pangolin upgrade`](cli-upgrade.md)**。
