---
title: 相等性、巢狀值與不可變集合
sidebar_label: 不可變集合與相等性
description: 用商品代碼和套組實作自訂比較、語意鍵查找及巢狀驗證。
---

:::tip[New in v0.9.0]

同一目錄裡的 `pen` 和 `PEN` 代表同一件商品。陳列名稱可以改，另一個目錄卻可能重用相同代碼。要讓查找與去重一致，先決定哪些欄位決定相等。

:::

## 先決定相等的條件

`domain.Equal` 要求兩邊具體型別相同且驗證通過。預設比較所有資料欄位，子值沿用自己的規則。`EqualityComponents() []string` 可用值接收者覆寫預設規則。每個比較欄位回傳一項，順序固定，且至少一項。避免依賴時間、語系設定或外部服務。

## 實作一個文具套組

在 v0.9.0 開發版倉庫根目錄建立 `playground/kit/main.go`。套組的包裝順序有意義，因此內容用 `List` 表示。整個套組可當成 `Dict` 的鍵來查出銷售代碼。

```go
package main

import (
    "errors"
    "fmt"
    "strings"

    "github.com/pangolin-framework/pangolin/domain"
)

type SKU struct {
    domain.ValueObject
    catalog string
    code    string
    label   string
}

func (s SKU) Validate() error {
    if s.catalog == "" || s.code == "" || s.label == "" {
        return domain.Invalid
    }
    return nil
}

func (s SKU) EqualityComponents() []string {
    return []string{s.catalog, strings.ToUpper(s.code)}
}

type Kit struct {
    domain.ValueObject
    parts domain.List[SKU]
}

func (k Kit) Validate() error {
    if k.parts.Len() < 2 {
        return domain.Invalid
    }
    return nil
}

func must[T any](v T, err error) T {
    if err != nil {
        panic(err)
    }
    return v
}

func main() {
    old := SKU{catalog: "shop", code: "pen", label: "Blue"}
    fresh := SKU{catalog: "shop", code: "PEN", label: "Ocean"}
    pad := SKU{catalog: "shop", code: "pad", label: "A5"}
    sale := SKU{catalog: "shop", code: "kit", label: "Starter"}

    fmt.Println(domain.Equal(old, fresh), must(domain.Hash(old)) == must(domain.Hash(fresh)))
    unique := must(domain.NewSet(old, fresh))
    fmt.Println(unique.Len(), unique.Values()[0].label)

    base := must(domain.NewList(old))
    a := Kit{parts: must(base.Add(pad))}
    b := Kit{parts: must(domain.NewList(fresh, pad))}
    fmt.Println(base.Len(), a.parts.Len(), domain.Equal(a, b))

    entry := domain.Entry[Kit, SKU]{K: a, V: sale}
    index := must(domain.FromEntries(entry))
    found, ok := index.Get(b)
    fmt.Println(found.code, ok)
    _, err := domain.FromEntries(entry, domain.Entry[Kit, SKU]{K: b, V: sale})
    fmt.Println(errors.Is(err, domain.Duplicate))
}
```

`Kit.parts` 是私有的集合。執行下列指令，讓產生器在相同套件建立 `NestedValues() []domain.Value`，再執行範例。沒有 `wire` 標籤也可以產生巢狀存取方法。

```sh
go run ./cmd/pangolin vo -dir ./playground/kit
go run ./playground/kit
```

```text
true true
1 Blue
1 2 true
kit true
true
```


`Blue` 是先放入集合的名稱。`Add` 產生兩件的新清單，原清單仍只有一件。換成 `Ocean` 後仍能找到 `kit`，但再次建表放入兩個等價鍵會收到 `domain.Duplicate`。把 `fresh` 的目錄改為 `outlet`，兩個 SKU 就會分開，第二個套組的查找也會失敗。

## 依需求選集合

| 用途 | 建立 | 讀取與重複值 |
|---|---|---|
| 保留順序與重複項目 | `domain.NewList` | `At`、`Values`，用 `Add` 建立新清單 |
| 判斷某個值是否存在 | `domain.NewSet` | `Has`，建構時保留第一個等價值 |
| 依值查找另一個值 | `domain.FromEntries` | `Get` 回傳值與是否找到，重複鍵會失敗 |

Set 和 Dict 的相等性與輸入順序無關，請勿依賴其列舉順序。Go 的 `==` 與原生 `map` 不會呼叫 `EqualityComponents`。上例的 Kit 內含集合，無法作為 Go 原生 map 的鍵。`domain.Hash` 只適合程序內使用，相同雜湊仍須比對完整鍵。

## 檢查巢狀值與常見錯誤

- `VO_CHILD` 或 `declare nested values` 表示缺少子值存取方法。新增或重排欄位後需重新產生。手寫 `NestedValues` 時只列出子 VO 和框架集合，按宣告順序回傳原值。`domain.Check` 會比對型別、數量與完整內容，再遞迴驗證。
- ArchGuard 的 `VO_EQUAL` 與 `VO_MAP` 提醒你檢查原生比較和鍵。經過 `any` 或泛型封裝時，靜態檢查可能看不到具體型別。請測試大小寫、跨目錄、排序及重複鍵。

名稱雖然不參與比較，仍須通過 `Validate`，也可能需要配送。接著看[如何明示事件欄位與版本](../data/value-objects.md)。
