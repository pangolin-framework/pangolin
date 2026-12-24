---
title: 資料種子（Data Seeding）與 pangolin seed
sidebar_label: 資料種子
description: 使用 persistence/seed 與 seed.EnsureEntities 依 Module DAG 順序執行多租戶冪等初始資料種子，並透過 pangolin seed CLI 預覽與執行。
---

:::tip[New in v0.2.0]
本頁介紹 **v0.2.0** 新增功能（不包含於 `v0.1.0`）。
:::

> **前置閱讀**：`persistence/seed` 建構於 [Entity-First 與設定驅動跨資料庫設計](entity-first.md) 之上——Seed Contributor 直接操作強型別 Entity 與 Repository Port，不硬編碼資料庫方言 SQL（並由 `archguard` 規則 `SEED_NO_DIALECT_SQL` 把關）。

## 1. 執行生命週期與保護機制

- **Module DAG 拓撲順序**：`seed.Runner` 依據 `kernel/module.Plan` 排序各模組的 `seed.Contributor`，確保基礎模組的種子一定先於依賴模組建立。
- **多租戶隔離與受控 `ScopeRef`**：對每個目標租戶執行 `uow.Detach` 清除父操作情境，再透過受控 `ScopeBinder` 綁定該租戶的 `ScopeRef`，並在獨立 `ReadWrite` UOW 交易內完成提交。
- **`seed.EnsureEntities[T, K]` 冪等寫入**：
  1. 寫入前自動檢驗 `domain.Validatable` 與 `domain.VersionedEntity`（拒絕未初始化的 `Version <= 0`）。
  2. 若 `T` 實作 `domain.SoftDeleteEntity`，查重階段會**自動**在 `datafilter.Disable[domain.SoftDeleteEntity]` 下查詢真實存在性——避免管理員已軟刪除的預設資料在重跑 seed 時撞 Unique Key 或被意外復活（若需明確還原，可傳入 `seed.WithRestoreSoftDeleted`）。
  3. 併發寫入時透過跨三引擎統一的 `database.IsUniqueViolation(err)` 視為已存在，達成安全冪等。

## 2. 使用範例

```go
package catalog

import (
	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/seed"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

type Category struct {
	Code string
	Name string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

func registerCatalogSeed(
	runner *seed.Runner,
	repo seed.EntityStore[*Category, string],
) error {
	return runner.Register(seed.Contributor{
		Name:   "catalog.default-categories",
		Module: "catalog",
		Seed: func(sctx seed.Context) error {
			general := &Category{Code: "general", Name: "General"}
			domain.StampNewVersion(&general.Versioned)
			if err := domain.StampCreated(&general.Audited, sctx.Now(), "system"); err != nil {
				return err
			}
			_, err := seed.EnsureEntities(
				sctx.Context(),
				repo,
				[]*Category{general},
				func(c *Category) string { return c.Code },
			)
			return err
		},
	})
}

func newSeedRunner(plan module.Plan, binder seed.ScopeBinder, mgr uow.UnitOfWorkManager, dialect database.Dialect) *seed.Runner {
	return seed.NewRunner(seed.Options{
		Plan:    &plan,
		Binder:  binder,
		UOW:     mgr,
		Dialect: dialect,
	})
}
```

## 3. CLI 指令：`pangolin seed`

```text
pangolin seed [--tenant ID[,ID...]] [--module NAME] [--dry-run]
```

- `--dry-run`：讀取 `pangolin.json` 的模組依賴圖並印出拓撲執行計畫與租戶清單，不修改資料庫。
- `--tenant`：指定單一或逗號分隔的多個租戶 ID（省略則為 `host`）。
- `--module`：僅執行特定模組的種子。
- 非 `--dry-run` 模式會將參數轉交給專案的 `go run ./cmd/seed`。
