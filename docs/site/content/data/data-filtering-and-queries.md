---
title: 型別安全 DataFilter 與查詢建構
sidebar_label: 過濾與查詢建構
description: 使用泛型 persistence/datafilter 管理業務濾鏡（軟刪除與自訂濾鏡），並以 EntityMeta[T] 流暢建構跨方言查詢、樂觀更新與軟刪除 SQL。
---

:::tip[New in v0.2.0]
本頁介紹 **v0.2.0** 新增功能（不包含於 `v0.1.0`）。
:::

> **前置閱讀**：請先閱讀 [Entity-First 與設定驅動跨資料庫設計](entity-first.md)，了解 `domain` 能力介面、`database.EntityMeta[T]` 與 `database.DialectFromConfig` 的整體關係。本頁專注於 **DataFilter 控制** 與 **查詢／寫入建構 API**。

## 1. 泛型 `persistence/datafilter`

`persistence/datafilter` 以 `kernel/ambient` 不可變 Copy-on-Write 鏈管理業務濾鏡，**直接以 Go 介面型別當鍵**，徹底消除字串濾鏡名稱拼錯或前後對不上的問題：

```go
package catalog

import (
	"context"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/datafilter"
)

// 管理端查詢：受控暫時關閉軟刪除濾鏡，範圍結束自動恢復
func listIncludingDeleted(ctx context.Context, listFn func(context.Context) error) error {
	return datafilter.Disable[domain.SoftDeleteEntity](ctx, listFn)
}

// 業務自訂濾鏡：只需宣告一個介面，不需註冊任何字串鍵
type ActiveOnly interface {
	IsActive() bool
}

func includeInactive(ctx context.Context, fn func(context.Context) error) error {
	return datafilter.Disable[ActiveOnly](ctx, fn)
}

func isActiveFilterOn(ctx context.Context) bool {
	return datafilter.IsEnabled[ActiveOnly](ctx)
}
```

- **可用函式**：`IsEnabled[F](ctx)`、`Disable[F](ctx, fn)`、`Enable[F](ctx, fn)`，以及回傳衍生 context 的 `WithDisabled[F](ctx)`、`WithEnabled[F](ctx)`。
- **預設啟用**：所有業務濾鏡在未顯式停用前預設為啟用（`IsEnabled[F](ctx) == true`）。
- **安全邊界不可關閉**：Tenant／Scope 隔離不暴露任何濾鏡型別給 `datafilter`；任何嘗試對 `any` 或 `scope.ScopeRef`、`database.Owner` 等安全型別呼叫 `Disable`／`WithDisabled` 一律 fail-closed 回傳 `ErrProtectedFilter`。

---

## 2. 使用 `EntityMeta[T]` 建構流暢查詢

搭配啟動期宣告的 `bookMeta`（見 [Entity-First](entity-first.md#3-宣告一次-databaseentitymetat)），呼叫 `Select`、`Where`、`OrderBy`、`Page` 與 `Build(ctx, dialect)`：

- **自動軟刪除條件**：若 `T` 實作 `domain.SoftDeleteEntity` 且 `datafilter.IsEnabled[domain.SoftDeleteEntity](ctx)` 為真，自動附加 `deleted_at IS NULL`。
- **排序白名單**：`OrderBy` 僅接受 `AllowedSorts` 內宣告的邏輯鍵，防範 SQL Injection。
- **跨三引擎自動適配**：同一段查詢程式碼依傳入的 `dialect` 自動輸出 PostgreSQL、MySQL 或 SQLite 語法。

```go
package catalog

import (
	"context"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

type Book struct {
	ID     string
	Title  string
	Status string
	domain.Audited
	domain.SoftDeletable
	domain.Versioned
}

var bookMeta = database.MustEntityMeta[*Book](database.EntityConfig{
	Table:        "books",
	Alias:        "b",
	AllowedSorts: map[string]string{"title": "title"},
})

func buildListBooksSQL(ctx context.Context, dialect database.Dialect, status string) (string, []any, error) {
	return bookMeta.Select("id", "title", "version").
		Where(func(w *database.WhereBuilder) {
			w.Eq("status", status)
		}).
		OrderBy("title", false).
		Page(20, 0).
		Build(ctx, dialect)
}

func buildCountBooksSQL(ctx context.Context, dialect database.Dialect, status string) (string, []any, error) {
	return bookMeta.BuildCount(ctx, dialect, func(w *database.WhereBuilder) {
		w.Eq("status", status)
	})
}
```

---

## 3. 寫入、樂觀鎖更新與軟刪除建構

`EntityMeta[T]` 同樣提供方言中立的寫入建構器：

- **`BuildInsert(dialect, cols, vals)`**／**`BuildInsertIgnore(dialect, cols, vals)`**：分別生成一般插入與三引擎對應的冪等插入（`ON CONFLICT DO NOTHING`／`INSERT IGNORE`／`INSERT OR IGNORE`）。
- **`BuildOptimisticUpdate(ctx, dialect, sets, whereFn, expectedVersion)`**：若 `T` 實作 `domain.VersionedEntity`，強制拒絕 `expectedVersion <= 0`（`domain.ErrInvalidVersion`），自動加上 `WHERE version = ?` 並將 `version = version + 1`。
- **`BuildSoftDelete(ctx, dialect, whereFn, deletedAt, deletedBy)`**：將 `deleted_at` 與 `deleted_by` 以 UTC 時間寫入，僅針對尚未軟刪除的資料列生效。

---

## 4. 有界 Offset 與 Keyset Cursor 分頁

- `QuerySpec` 與 `EntityMeta[T]` 內建 `DefaultMaxOffset = 10000` 上限（可透過 `MaxOffset` 調整），深層分頁請改用字典序 keyset continuation：`WhereBuilder.KeysetAfter(bounds...)` 或 `EntitySelect.After(bounds...)`。
- `KeysetAfter` 與 `Offset > 0` 互斥，且必須對應 `OrderBy` 前綴並通過 `AllowedSorts`；`time.Time` 值會自動透過 `TimestampParam` 轉為跨三庫一致的排序格式。
- 完整的分頁契約、Cursor 防重放綁定、零反射 DTO 映射與 `TypedQueryEndpoint` 教學請見 [統一分頁契約、Keyset SQL 與強型別 Query DTO](paging-and-dto.md)。
