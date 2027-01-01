---
title: 可選 persistence/ent 業務層 Adapter
sidebar_label: Ent Adapter
description: 透過獨立 Go 子模組將 Ent SQL client 橋接至 panGOlin 的 UOW 與 database.Dialect，維持交易邊界與讀寫意圖分流。
---

:::tip[New in v0.9.0]
本頁介紹 **v0.9.0** 新增的獨立 Go 子模組 **`github.com/pangolin-framework/pangolin/persistence/ent`**，不屬於預設 `pangolin new` 核心依賴，測試搭配 Ent `v0.14.6`。
:::

## 安裝獨立 Sub-Module

`persistence/ent` 擁有獨立的 `go.mod`，將 `entgo.io/ent` 隔離於核心 `github.com/pangolin-framework/pangolin` 之外。僅在專案採用 Ent 時另行安裝（以下為最新已發布正式版 tag）：

```bash
go get github.com/pangolin-framework/pangolin/persistence/ent@v0.11.1
```

## 核心契約與 UOW 邊界

- **無狀態共用 Driver**：透過 `adapter.NewDriver(resource.Dialect())` 建立 `*adapter.Driver`（`adapter` 為 `persistence/ent` 的 import 別名，避免與應用產生的 `ent` client 套件撞名）。支援 **PostgreSQL、MySQL 與 SQLite**；`NewDriver` 不會開啟任何資料庫連線，且 `Close()` 不會關閉連線池。
- **強制 UOW 邊界**：所有查詢、寫入與 `client.Tx(ctx)` 都必須傳入 `Within` callback 的 `context.Context`；在 UOW 外呼叫會回傳 `UOW_REQUIRED`。
- **`Required` 交易語意**：`client.Tx(ctx)` 加入目前的可交易 UOW；內層 `Commit()` 不會提交根交易，內層 `Rollback()` 會將根交易標記為 rollback-only。不提供 Savepoint，也不可跨 UOW 或跨 goroutine 共用同一筆交易。
- **讀寫意圖自動分流**：單一標準 Ent `SELECT` 走 `Executor.Query`；`RETURNING`、CTE、鎖定讀取（`FOR UPDATE`、`FOR SHARE`、`FOR NO KEY UPDATE`、`FOR KEY SHARE`、`LOCK IN SHARE MODE`）及未知形式皆保守走 `Executor.QueryWrite`（要求可寫 UOW）。MySQL 的自增 ID 由 `Exec` 結果提供。
- **欄位中繼資料與游標**：內建 cursor 實作 `database.ColumnRows.Columns()`；`database.ColumnTypeRows` 為選配能力（原生 `pgx` 不提供 `database/sql` 欄位型別，會回傳 `ErrMetadata`）。讀取完 rows 後必須關閉並檢查錯誤。

> **適用範圍提醒**：`readQuery` 僅針對可信任的 Ent SQL 產物，並非 SQL 沙盒。複雜原生查詢請改以 `database.Current(ctx)` 明示讀寫意圖；SQLite 同一連線池的祖先已執行寫入時，可寫 `RequiresNew` 會回傳 `UOW_SQLITE_WRITER_CONFLICT`，需要共同回滾請改用 `Required`。資料庫遷移仍在部署階段另行執行。

## 使用方式

以下範例假設應用已透過 Ent 生成包含 `Item` 實體與 `label` 欄位的 `ent` client：

```go
// docs:no-compile
package main

import (
	"context"

	adapter "github.com/pangolin-framework/pangolin/persistence/ent"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	// "example.com/myapp/ent" // 應用生成的 Ent client 套件
)

func runWithEnt(ctx context.Context, bound context.Context, resource database.Resource, manager uow.UnitOfWorkManager) error {
	drv, err := adapter.NewDriver(resource.Dialect())
	if err != nil {
		return err
	}
	client := ent.NewClient(ent.Driver(drv))
	defer client.Close()

	return manager.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		item, err := client.Item.Create().SetLabel("book").Save(txCtx)
		if err != nil {
			return err
		}
		_, err = client.Item.Get(txCtx, item.ID)
		return err
	})
}
```

## 下一步

- 比較中立資料存取與其他資料庫 Adapter：前往 **[中立資料存取與資料庫選擇](database.md)** 與 **[Bob Adapter](bob-adapter.md)**。
- 回顧交易傳播、`Required`／`RequiresNew` 與完成生命週期：前往 **[使用交易與工作單元](unit-of-work.md)**。
