---
title: Value Object 的設計與使用
sidebar_label: 值物件入門（Value Object）
description: 從訂單與數量的差別，學會選擇 Entity 或 Value Object，並在 Go 中建立、驗證和更新不可變值。
---

:::tip[New in v0.9.0]

顧客把訂購數量從 2 件改成 3 件。訂單仍是原來那張，數量卻換成了另一個值。這個差別決定了該如何建模。

:::

## 哪些概念需要身分？

Domain 層用業務用語表達規則。數量型別可以保證單筆明細為 1 到 99 件。[訂單聚合根](aggregate-root.md)則要確保多筆明細加總後也不超過 99 件。HTTP、背景工作與事件處理器都能共用這些規則。

| 判斷問題 | Entity（實體） | Value Object（值物件，VO） |
|---|---|---|
| 怎麼認出它？ | 依穩定的身分，例如訂單編號 | 依具體型別和業務上有意義的值 |
| 內容變更時怎麼辦？ | 維持身分，依業務規則改變狀態 | 建立通過驗證的新值，保留原值 |
| 欄位相同就能互換嗎？ | 兩張內容相同的訂單仍可有不同編號 | 同樣的 2 件可以互換 |

同一個概念也可能有兩種角色。顧客通訊錄中的地址若要獨立追蹤修改歷程，可建成 Entity。訂單上的收件地址則適合保存為 VO，顧客日後搬家也不會改動舊訂單。

## 動手建立 Quantity

使用包含 `domain.ValueObject` 的 v0.9.0 開發版原始碼與專案指定的 Go 工具鏈。從倉庫根目錄建立 `playground/quantity/main.go`。若自己的 Go Module 已引用相同版本，也可直接使用。此範例不需要資料庫或 CLI。

```go
package main

import (
    "errors"
    "fmt"

    "github.com/pangolin-framework/pangolin/domain"
)

var ErrQuantity = errors.New("quantity must be between 1 and 99")

type Quantity struct {
    domain.ValueObject
    units int
}

func NewQuantity(n int) (Quantity, error) {
    q := Quantity{units: n}
    if err := domain.Check(q); err != nil {
        return Quantity{}, err
    }
    return q, nil
}

func (q Quantity) Validate() error {
    if q.units < 1 || q.units > 99 {
        return ErrQuantity
    }
    return nil
}

func (q Quantity) Units() int { return q.units }

func (q Quantity) Add(other Quantity) (Quantity, error) {
    if err := domain.Check(q); err != nil {
        return Quantity{}, err
    }
    if err := domain.Check(other); err != nil {
        return Quantity{}, err
    }
    return NewQuantity(q.units + other.units)
}

func main() {
    two, err := NewQuantity(2)
    if err != nil {
        panic(err)
    }
    one, err := NewQuantity(1)
    if err != nil {
        panic(err)
    }
    three, err := two.Add(one)
    if err != nil {
        panic(err)
    }
    fmt.Println(two.Units(), three.Units(), domain.Equal(two, three))
    _, err = NewQuantity(100)
    fmt.Println(errors.Is(err, ErrQuantity))
    fmt.Println(errors.Is(domain.Check(Quantity{}), ErrQuantity))
}
```

```sh
go run ./playground/quantity
```

```text
2 3 false
true
true
```


第一行證明 `Add` 保留了原本的 2，並建立值為 3 的新物件。後兩行分別驗證超過上限與直接建立 Go 零值都會被拒絕。試著把 2 改成 99，兩個輸入各自合法，但相加後會由 `NewQuantity` 再次檢查並回傳 `ErrQuantity`。

## 框架如何檢查不可變性

1. **型別結構**。具名 struct 的第一個欄位直接嵌入零狀態的 `domain.ValueObject`。至少再宣告一個私有欄位，使用布林、字串、有號或無號整數（不含 `uintptr`）、合法的子 VO 或框架集合。指標、一般 slice、map、浮點數和任意 struct 都會被拒絕。金額可用最小貨幣單位的整數表示。
2. **自動認證**。第一次呼叫 `domain.Check(q)` 會分析型別並快取結果，無須註冊。可用 `domain.Certify(reflect.TypeFor[Quantity]())` 提前檢查結構。傳值時使用 `q`，傳入 `&q` 會被拒絕。
3. **逐次驗證**。用值接收者實作 `Validate() error`，把業務限制寫在這裡。`domain.Check` 每次都檢查實際值，包含巢狀欄位。Go 允許跳過建構函式建立零值，因此跨套件接收資料時也要檢查。`domain.Invalid` 表示框架拒絕該值，業務錯誤可用 `errors.Is` 分辨。

同一個 Go 套件內仍能修改私有欄位。把 VO 和建構函式放在小型 Domain 套件，只公開讀取方法與回傳新值的操作。不要提供可直接改寫原值的 setter。

## 接下來的三個實例

- [商品代碼、巢狀 VO 與集合](collections.md) — 自訂相等性，處理大小寫和重複鍵。
- [用 Money 保存下單價格](../data/value-objects.md) — 產生兩版 JSON 並保護舊版資料。
- [從 Entity 建立事件快照](snapshots.md) — 實際觀察儲存點回滾前後的值與事件。

在[書店結帳實戰](checkout.mdx)查看從資料庫重建訂單時如何驗證 `Quantity`。
