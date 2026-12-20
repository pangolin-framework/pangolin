---
title: Entity 的身分與生命週期
sidebar_label: 實體（Entity）
description: 用書店的訂單明細示範如何保持身分、驗證狀態變更並辨識過期版本。
---

:::tip[New in v0.9.0]

兩位店員同時開啟同一筆明細。一位把書的數量從 2 改成 3，另一位還在看舊畫面。系統怎麼知道他們修改的是同一筆資料，又能避免第二次操作蓋掉第一次修改？

:::

## 先找出要追蹤的身分

**Entity 是在狀態改變後，仍需要辨識為同一個對象的領域模型。** 訂單編號和明細編號一起識別一筆明細。即使訂了同一本書、數量也相同，另一張訂單上的明細仍是另一個對象。

| 要回答的問題 | 範例 | 用途 |
|---|---|---|
| 修改哪一筆？ | `O-7`、`L-1` | 穩定的身分，修改數量時維持不變 |
| 現在訂幾本？ | `3` | 由業務方法修改的狀態 |
| 編輯時看的是哪一版？ | `1` | 用來偵測過期修改的預期版本 |

數量本身適合用 [Value Object](value-objects.md) 表達。訂單則可作為 [Aggregate Root](aggregate-root.md)，在多筆明細一起變更時維護整張訂單的規則。

## 實作能拒絕過期修改的明細

使用 v0.9.0 開發版原始碼與專案指定的 Go 工具鏈。在倉庫根目錄建立 `playground/entity/main.go`。這個獨立範例在記憶體中執行，數量限制 1 到 99 是書店的範例規則。

```go
package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pangolin-framework/pangolin/domain"
)

var ErrLine = errors.New("invalid order line")

type OrderLine struct {
	orderID, lineID, bookID string
	copies                  int
	revision                domain.Versioned
}

var _ domain.Validatable = OrderLine{}

func NewLine(orderID, lineID, bookID string, copies int) (*OrderLine, error) {
	line := &OrderLine{orderID: orderID, lineID: lineID, bookID: bookID, copies: copies}
	line.revision.StampInitial()
	if err := line.Validate(); err != nil {
		return nil, err
	}
	return line, nil
}

func (l OrderLine) Validate() error {
	if strings.TrimSpace(l.orderID) == "" || strings.TrimSpace(l.lineID) == "" ||
		strings.TrimSpace(l.bookID) == "" || l.copies < 1 || l.copies > 99 {
		return ErrLine
	}
	return domain.ValidateExpectedVersion(l.revision.CurrentVersion())
}

func (l OrderLine) Version() int64 { return l.revision.CurrentVersion() }

func (l *OrderLine) ChangeCopies(n int, expected int64) error {
	candidate := *l
	candidate.copies = n
	if err := candidate.Validate(); err != nil {
		return err
	}
	if err := candidate.revision.Advance(expected); err != nil {
		return err
	}
	*l = candidate
	return nil
}

func main() {
	line, err := NewLine("O-7", "L-1", "B-8", 2)
	if err != nil {
		panic(err)
	}
	seen := line.Version()
	if err := line.ChangeCopies(3, seen); err != nil {
		panic(err)
	}
	fmt.Println("stale", errors.Is(line.ChangeCopies(4, seen), domain.ErrVersionConflict))
	fmt.Println("invalid", errors.Is(line.ChangeCopies(0, line.Version()), ErrLine))
	fmt.Println(line.orderID, line.lineID, line.copies, line.Version())
}
```

```sh
go run ./playground/entity
```

```text
stale true
invalid true
O-7 L-1 3 2
```


第一位店員用版本 1 成功更新。第二位店員再送出版本 1 時收到 `domain.ErrVersionConflict`。數量為 0 的修改也失敗。最後一行顯示原來那筆明細仍是 3 本、版本 2。

`candidate` 讓驗證和版本檢查都成功後才替換原值。這裡所有欄位都是值。若加入 slice、map 或指標，直接複製 struct 仍會共用底層資料，請另行複製可變內容或使用[不可變集合](collections.md)。

## 從記憶體到 Repository

1. 新建時呼叫 `StampInitial()`，從 1 開始。從 Repository 載入時保留資料庫的 ID 和版本。`domain.ValidateExpectedVersion` 會拒絕 0 或負數。
2. 兩個請求可能各自載入版本 1，並各自在記憶體中通過檢查。Repository 必須在同一次更新中比對授權範圍、識別碼與**原本的預期版本**，確認只更新一筆。先保存舊版本，避免把已經加一的版本當作條件。
3. 若版本衝突，請重新取得目前授權範圍內的最新資料，請使用者確認要保留的修改。若明細屬於聚合，透過根儲存，並由根版本保護跨明細的規則。

`domain.Versioned` 也能直接嵌入 Entity，讓框架辨識 `domain.VersionedEntity`。本例把它放在私有欄位，只有明細方法能推進版本。需要稽核或軟刪除時，可選擇嵌入 `domain.Audited`、`domain.SoftDeletable`，詳見 [Entity-First](../data/entity-first.md)。

在[書店結帳實戰](checkout.mdx)看 `Line` 如何區分不同訂單內編號相同的明細。
