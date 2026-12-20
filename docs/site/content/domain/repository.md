---
title: 用儲存庫載入訂單與防止覆寫
sidebar_label: 儲存庫（Repository）
description: 以訂單折扣示範如何定義儲存庫介面、限制擁有者範圍，在工作單元中以版本檢查防止舊資料覆寫。
---

:::tip[New in v0.9.0]

兩位店員都開啟了第 1 版訂單。甲套用會員折扣後，乙從舊畫面送出原價。如何避免甲剛存好的折扣消失？

:::

## 以聚合根設計儲存庫

**儲存庫（Repository）讓應用程式以業務物件為單位讀寫資料。** 結帳只需要依編號取得一張訂單，並在版本仍相符時保存變更。即使訂單與明細分散在多張表，呼叫端也只需要操作[訂單聚合根](aggregate-root.md)。

- **領域層**定義 `OrderRepository` 介面。`Load` 取得判斷規則所需的資料，`Save` 接收變更後的訂單和載入時的版本。`Order` 負責檢查折扣是否在小計範圍內。
- **應用層**在授權後使用[工作單元](../data/unit-of-work.md)，呼叫[領域服務](domain-service.md)計算折扣，請訂單套用，再交給儲存庫保存。
- **基礎設施層**實作介面，處理欄位映射、擁有者條件和版本比對。`store` 只保留 SQL 方言設定，每次操作都用 `Within` 回呼傳入的 `work`，不保存連線或交易。

## 用 SQLite 重現舊版本寫入

在 v0.9.0 開發版倉庫根目錄建立 `playground/orders/main.go`。這個獨立範例將各層放在同一檔案，只處理尚可改價的訂單。用 100 和 0 代表兩次伺服器試算的結果，實際結帳應由伺服器重新核對資格與金額。

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pangolin-framework/pangolin/domain"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type Order struct {
	domain.Versioned
	id                 string
	subtotal, discount int64
}

func (o *Order) ApplyDiscount(amount int64) error {
	if amount < 0 || amount > o.subtotal {
		return errors.New("invalid discount")
	}
	if err := o.Advance(o.Version); err != nil {
		return err
	}
	o.discount = amount
	return nil
}

var ErrNotFound = errors.New("order not found")

type OrderRepository interface {
	Load(ctx context.Context, id string) (*Order, error)
	Save(ctx context.Context, order *Order, expected int64) error
}

type store struct{ dialect database.Dialect }

var orders = database.MustEntityMeta[*Order](database.EntityConfig{
	Table: "orders", OwnerMode: database.OwnerModeScopeAware,
})

func (s store) Load(ctx context.Context, id string) (*Order, error) {
	var o Order
	err := orders.Select("id", "subtotal", "discount", "version").
		Where(func(w *database.WhereBuilder) { w.Eq("id", id) }).
		QueryRow(ctx, s.dialect).Scan(&o.id, &o.subtotal, &o.discount, &o.Version)
	if errors.Is(err, database.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (s store) Save(ctx context.Context, o *Order, expected int64) error {
	if err := domain.ValidateNextVersion(expected); err != nil {
		return err
	}
	if o.Version != expected+1 {
		return domain.ErrVersionConflict
	}
	q, args, err := orders.BuildOptimisticUpdate(ctx, s.dialect,
		[]database.ColumnValue{{Column: "discount", Value: o.discount}}, expected,
		func(w *database.WhereBuilder) { w.Eq("id", o.id) })
	if err != nil {
		return err
	}
	x, err := database.Current(ctx)
	if err != nil {
		return err
	}
	res, err := x.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if res.RowsAffected != 1 {
		return domain.ErrVersionConflict
	}
	return nil
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func tenant(id string) context.Context {
	r := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "clerk", Kind: "user"}, id, true
	})
	return must(r.Bind(context.Background(), scope.ScopeRef{TenantID: id, Kind: "tenant", ID: id}))
}

func main() {
	db := must(sqlite.Open(sqlite.Config{Path: "order-discounts", Memory: true}))
	defer db.Pool().Close()
	must(db.Pool().Exec(`CREATE TABLE orders (
    tenant_id TEXT, scope_kind TEXT, scope_id TEXT, id TEXT,
    subtotal INTEGER, discount INTEGER, version INTEGER,
    PRIMARY KEY (tenant_id, scope_kind, scope_id, id)
)`))
	must(db.Pool().Exec("INSERT INTO orders VALUES ('shop','tenant','shop','O-7',1000,0,1)"))
	m := must(uow.NewManager(db, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second,
		HookTimeout: time.Second, MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	}))
	var repo OrderRepository = store{dialect: db.Dialect()}
	load := func(ctx context.Context) (*Order, error) {
		var o *Order
		err := m.Within(ctx, uow.Options{Mode: uow.ReadOnly}, func(work context.Context) error {
			var err error
			o, err = repo.Load(work, "O-7")
			return err
		})
		if err != nil {
			return nil, err
		}
		return o, nil
	}
	ctx := tenant("shop")
	save := func(o *Order, amount int64) error {
		return m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			expected := o.Version
			if err := o.ApplyDiscount(amount); err != nil {
				return err
			}
			return repo.Save(work, o, expected)
		})
	}

	a, b := must(load(ctx)), must(load(ctx))
	fmt.Println("loaded", a.Version, b.Version)
	if err := save(a, 100); err != nil {
		panic(err)
	}
	err := save(b, 0)
	fmt.Println("conflict", errors.Is(err, domain.ErrVersionConflict))
	saved := must(load(ctx))
	fmt.Println("version", saved.Version, "discount", saved.discount)
	_, err = load(tenant("other"))
	fmt.Println("hidden", errors.Is(err, ErrNotFound))
}
```

```sh
go run ./playground/orders
```

```text
loaded 1 1
conflict true
version 2 discount 100
hidden true
```

## 如何解讀結果

1. 兩次 `Load` 都讀到第 1 版。範例刻意在兩次讀取之後才依序寫入，不需要靠 goroutine 的排程重現衝突。
2. 甲在記憶體把版本推進到 2。`BuildOptimisticUpdate` 產生一條更新指令，同時比對擁有者、訂單編號和原版本 1，寫入折扣並將資料庫版本加一。只有 `Within` 成功返回，才能報告提交成功。
3. 乙的本地版本也能升到 2，但資料庫已經沒有符合第 1 版的資料。`Save` 把影響零列視為衝突。丟棄乙的物件，重新載入後可見折扣仍為 100。若要再試，先重新評估規則，切勿直接換上新版號重送。
4. `OwnerModeScopeAware` 讓查詢依目前綁定的租戶、範圍種類與範圍 ID 篩選。另一租戶以同一編號查詢得到 `ErrNotFound`，無法據此區分資料不存在或屬於別人。

## 套用到正式專案

- `tenant` 與連線池上的建表、初始資料只供範例使用。正式環境由入口驗證身分與範圍，由遷移工具準備結構。業務讀寫一律走工作單元。
- 這個 `Save` 只支援一次變更推進一版。若聚合根一次保存前會變更多次，需明確設計最終版號的寫入方式，仍以原始版本比對，明細也要在同一交易保存。詳見 [Entity First](../data/entity-first.md)。
- 後台訂單清單可另設有排序和分頁上限的查詢介面，直接回傳畫面所需欄位。跨模組時使用對方公開的查詢介面，避免直接讀取私有資料表。

在[書店結帳實戰](checkout.mdx)對照 `OrderRepository` 與 `OrderReader`，看同一個實作如何支援結帳與查詢。
