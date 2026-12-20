---
title: Aggregate Root 與一致性邊界
sidebar_label: 聚合根（Aggregate Root）
description: 讓訂單統一控制明細、總數上限與確認狀態，並設計以聚合根為單位的 Repository。
---

:::tip[New in v0.9.0]

書店規定一張訂單最多 99 本。一本書訂 60 本，另一本訂 40 本，各自都在限制內，合計卻超過上限。誰有足夠的資訊拒絕第二筆？

:::

## 從必須一起成立的規則畫出邊界

**Aggregate（聚合）** 把一次修改中必須維持一致的物件放在一起。**Aggregate Root（聚合根）** 是其中負責對外接收操作的 Entity。這裡由 `Order` 控制所有明細，呼叫端只能透過 `AddLine` 和 `Confirm` 改變訂單。一般的 Go struct 與方法就能表達這個角色，無須註冊或嵌入特定基底。

| 放在哪裡 | 書店的設計 | 理由 |
|---|---|---|
| 根 | `Order` | 控制總量、確認時機與版本 |
| 根的內部 | 明細編號、書號與數量 | 修改任一筆都可能影響整單 |
| 另一個聚合 | `Book` | 書名和上架狀態有獨立生命週期，訂單用 ID 引用 |

## 讓訂單拒絕超量和確認後的修改

在 v0.9.0 開發版倉庫根目錄建立 `playground/aggregate/main.go`。這是可獨立執行的簡化模型。明細以訂單內唯一的編號為鍵，所有修改共用一個根版本。

```go
package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/pangolin-framework/pangolin/domain"
)

var (
	ErrLine   = errors.New("invalid or duplicate line")
	ErrLimit  = errors.New("order exceeds 99 copies")
	ErrEmpty  = errors.New("empty order")
	ErrClosed = errors.New("order already confirmed")
)

type line struct {
	bookID string
	copies int
}

type Order struct {
	id        string
	lines     map[string]line
	confirmed bool
	revision  domain.Versioned
}

type OrderConfirmed struct {
	OrderID string
	Version int64
	Copies  int
}

type OrderRepository interface {
	Load(ctx context.Context, id string) (*Order, error)
	Save(ctx context.Context, order *Order, expected int64) error
}

func NewOrder(id string) (*Order, error) {
	if id == "" {
		return nil, errors.New("missing order ID")
	}
	o := &Order{id: id, lines: make(map[string]line)}
	o.revision.StampInitial()
	return o, nil
}

func (o *Order) Version() int64 { return o.revision.CurrentVersion() }

func (o *Order) Total() int {
	n := 0
	for _, item := range o.lines {
		n += item.copies
	}
	return n
}

func (o *Order) AddLine(id, bookID string, copies int) error {
	if o.confirmed {
		return ErrClosed
	}
	if _, exists := o.lines[id]; exists || id == "" || bookID == "" || copies < 1 {
		return ErrLine
	}
	if copies > 99-o.Total() {
		return ErrLimit
	}
	if err := o.revision.Advance(o.Version()); err != nil {
		return err
	}
	o.lines[id] = line{bookID: bookID, copies: copies}
	return nil
}

func (o *Order) Confirm() (OrderConfirmed, error) {
	if o.confirmed {
		return OrderConfirmed{}, ErrClosed
	}
	if len(o.lines) == 0 {
		return OrderConfirmed{}, ErrEmpty
	}
	if err := o.revision.Advance(o.Version()); err != nil {
		return OrderConfirmed{}, err
	}
	o.confirmed = true
	return OrderConfirmed{OrderID: o.id, Version: o.Version(), Copies: o.Total()}, nil
}

func main() {
	o, err := NewOrder("O-7")
	if err != nil {
		panic(err)
	}
	if err := o.AddLine("L-1", "B-8", 60); err != nil {
		panic(err)
	}
	rejected := o.AddLine("L-2", "B-9", 40)
	fmt.Println("limit", errors.Is(rejected, ErrLimit), o.Total(), o.Version())
	if err := o.AddLine("L-2", "B-9", 39); err != nil {
		panic(err)
	}
	event, err := o.Confirm()
	if err != nil {
		panic(err)
	}
	fmt.Println("confirmed", event.OrderID, event.Copies, event.Version)
	fmt.Println("closed", errors.Is(o.AddLine("L-3", "B-1", 1), ErrClosed))
}
```

```sh
go run ./playground/aggregate
```

```text
limit true 60 2
confirmed O-7 99 4
closed true
```


- 第二筆 40 本被拒絕時，總數仍為 60，版本仍為 2。所有可能失敗的檢查都在寫入 map 前完成。外部也拿不到可直接修改的 map。
- 改為 39 本後版本升到 3，確認時升到 4，並產生 `OrderConfirmed`。可以在第一次 `AddLine` 之前呼叫 `Confirm`，驗證空訂單會回傳 `ErrEmpty`。

## 儲存庫如何保存整張訂單

上例只定義 `OrderRepository` 介面。實際應用由 Infrastructure 實作，Application 在[可寫 UOW](../data/unit-of-work.md) 內依序執行以下操作。

1. `Load` 載入授權範圍內的根與維持規則所需的明細。先記住載入時的版本 `expected`。
2. 呼叫根的方法。範例每次成功變更都推進版本，`Advance(o.Version())` 只推進本地版本。它無法偵測另一個請求已改過資料庫。
3. `Save` 要在同一交易核對原本的 `expected`、擁有者和訂單 ID，寫入根的最終版本和明細。若同一請求從版本 2 連續修改到版本 4，更新條件仍是版本 2。版本衝突時回傳錯誤，撤銷整筆變更。
4. 儲存成功後，將 `Confirm` 回傳的事實加入[領域事件佇列](domain-event.md)。整個 UOW 提交成功後才告知顧客訂單已成立。

若另開一個只更新明細數量的寫入入口，就可能繞過 99 本上限。查詢畫面可以使用獨立的讀取模型，寫入仍由根把關。

接著試試用[領域服務](domain-service.md)計算會員折扣，並用[儲存庫](repository.md)重現兩位店員同時編輯訂單時的版本衝突。

在[書店結帳實戰](checkout.mdx)看 `Order.Confirm` 如何拒絕重複結帳並保護訂單版本。
