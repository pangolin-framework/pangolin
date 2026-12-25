---
title: 可選 persistence/bob 業務層 Adapter
sidebar_label: Bob Adapter
description: 透過獨立 Go sub-module 將 stephenafamo/bob 橋接至 panGOlin 的 UOW、database.Executor 與 persistence/datafilter。
---

:::tip[New in v0.2.0]
本頁介紹 **v0.2.0** 新增功能（不包含於 `v0.1.0`）。
:::

針對單一資料庫的業務應用專案（特別是 PostgreSQL），若團隊希望在業務查詢層獲得類似 `IQueryable` 的跨 Service `QueryMod` 組合體感，同時不繞過 panGOlin 的工作單元與濾鏡保護，可選用獨立 Go sub-module **`github.com/pangolin-framework/pangolin/persistence/bob`**。

> **依賴隔離原則**：`persistence/bob` 擁有獨立的 `go.mod`，核心 `github.com/pangolin-framework/pangolin` 與預設 `pangolin new` 專案皆不引入 `stephenafamo/bob`。

```bash
go get github.com/pangolin-framework/pangolin/persistence/bob@v0.10.0
```

## 核心能力

1. **`bob.Executor` 橋接 `database.Current(ctx)`**：
   - `pangobob.Executor{}` 不持有任何 DB 連線或交易狀態，可安全作為 Singleton 共用。
   - 所有 `ExecContext` / `QueryContext` 皆透過 `database.Current(ctx)` 執行，強制遵守 UOW 生命週期。
2. **`WriteGuardHook` 補齊 SQLite ReadOnly 寫入把關**：
   - 掛載於 `bob` Table 的 Insert / Update / Delete Hook，在送出 SQL 前呼叫 `uow.Check(ctx, true)` 並標記 `WithWriteQueryIntent(ctx)`，讓 `RETURNING` 寫入查詢也會走 `database.Executor.QueryWrite`。
3. **`ContextualMods` 防 Owner 與 DataFilter 逃逸**：
   - `ContextualOwnerMod`：自動從 `database.CurrentOwner(ctx)` 綁定可信租戶與 Scope 條件。
   - `ContextualSoftDeleteMod`：自動依 `datafilter.IsEnabled[domain.SoftDeleteEntity](ctx)` 套用 `deleted_at IS NULL`。
   - `ContextualFilterMod[F, Q]`：掛載自訂型別化業務濾鏡。

## 使用方式

```go
package catalog

import (
	"context"

	pangobob "github.com/pangolin-framework/pangolin/persistence/bob"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

func runWithBob(ctx context.Context, mgr uow.UnitOfWorkManager) error {
	exec := pangobob.Executor{}
	return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		wCtx, err := pangobob.WriteGuardHook(txCtx, exec, struct{}{})
		if err != nil {
			return err
		}
		_, err = exec.ExecContext(wCtx, "UPDATE books SET title = $1 WHERE id = $2", "Updated", "b1")
		return err
	})
}
```
