---
title: 領域服務如何決定會員折扣
sidebar_label: 領域服務（Domain Service）
description: 用訂單和會員資格算出折扣，區分領域服務、聚合根、應用服務和儲存庫的責任。
---

:::tip[New in v0.9.0]

書店推出一項優惠。有效會員單筆消費滿新臺幣 1,000 元，折抵 100 元。訂單知道小計，會員資料知道資格，誰來判斷這張訂單能不能折抵？

:::

## 什麼時候需要領域服務？

**領域服務（Domain Service）用業務語言表達一項決策。** 當一條規則需要多個聚合的資訊，且沒有哪一個聚合自然負責整條規則，就適合抽出領域服務。這裡用 `DiscountPolicy.Quote` 回答「這位會員能折抵多少」。

| 要回答的問題 | 負責者 |
|---|---|
| 這張訂單是否已確認、還能否改價？ | [訂單聚合根](aggregate-root.md) |
| 會員資格和訂單金額是否符合活動規則？ | 領域服務 |
| 誰有權操作？何時開交易、載入、計算和保存？ | 應用服務負責編排，透過授權與交易介面執行 |
| 如何在目前租戶與擁有者範圍內讀寫訂單？ | [儲存庫](repository.md) |

如果唯一的規則是「已確認的訂單不能再修改」，留在 `Order` 內即可。同一項會員優惠若要同時用於購物車預覽和結帳，兩個入口就可以呼叫同一個 `Quote`。

## 實作一個無狀態的折扣政策

在 v0.9.0 開發版倉庫根目錄建立 `playground/pricing/main.go`。這個範例只使用 Go 標準函式庫。兩個輸入都是從已授權的訂單與會員資料取出的值，金額以新臺幣整元計算。每次呼叫只依賴本次輸入。

```go
package main

import (
	"errors"
	"fmt"
)

type OrderFacts struct {
	CustomerID string
	Subtotal   int64
}

type Membership struct {
	CustomerID string
	Active     bool
}

type DiscountPolicy struct{}

var ErrInvalidFacts = errors.New("invalid order or membership")

func (DiscountPolicy) Quote(o OrderFacts, m Membership) (int64, error) {
	if o.CustomerID == "" || m.CustomerID != o.CustomerID || o.Subtotal < 0 {
		return 0, ErrInvalidFacts
	}
	if !m.Active || o.Subtotal < 1000 {
		return 0, nil
	}
	return 100, nil
}

func main() {
	policy := DiscountPolicy{}
	order := OrderFacts{CustomerID: "C-1", Subtotal: 1000}
	member := Membership{CustomerID: "C-1", Active: true}

	discount, err := policy.Quote(order, member)
	if err != nil {
		panic(err)
	}
	fmt.Println("discount", discount, "due", order.Subtotal-discount)

	order.Subtotal = 999
	discount, err = policy.Quote(order, member)
	if err != nil {
		panic(err)
	}
	fmt.Println("below", discount)

	order.Subtotal = 1000
	member.Active = false
	discount, err = policy.Quote(order, member)
	if err != nil {
		panic(err)
	}
	fmt.Println("inactive", discount)

	member.CustomerID = "C-2"
	_, err = policy.Quote(order, member)
	fmt.Println("mismatch", errors.Is(err, ErrInvalidFacts))
}
```

```sh
go run ./playground/pricing
```

```text
discount 100 due 900
below 0
inactive 0
mismatch true
```

**零折扣和資料錯誤需要分開處理。** 消費 999 元或資格失效時，原價結帳是合法結果。若訂單與會員屬於不同顧客，代表載入的資料有問題，應停止結帳。範例會先比對身分，所以最後一筆即使會員已失效，仍會回傳錯誤。

## 在結帳流程中使用

1. 應用服務先確認操作權限，在[可寫工作單元](../data/unit-of-work.md)中載入訂單。依訂單上的顧客 ID 取得會員資格。同一模組可使用自己的儲存庫，跨模組時使用會員模組公開的查詢介面。
2. 由伺服器依最新資料呼叫 `Quote`。預覽時顯示試算結果即可。真正結帳時重新計算，避免讓前端傳來的折扣、會員狀態或舊報價直接決定應付金額。
3. 把折扣交給訂單根檢查狀態和金額。使用[儲存庫](repository.md)比對載入版本並保存，必要時將[領域事件](domain-event.md)加入佇列。版本衝突時須重新載入並評估優惠。

`DiscountPolicy` 是普通 Go 型別，無須框架基底或全域註冊。若活動有起訖日，可把判定時間作為明確參數傳入，測試開始前、開始當下及結束時的結果。若優惠改成「每人只能用一次」，另需以資料庫唯一限制或原子保留操作防止同時兌換，單次試算無法保證名額。

在[書店結帳實戰](checkout.mdx)看應用層如何取得會員資料，讓 `DiscountPolicy` 只負責計算折扣。
