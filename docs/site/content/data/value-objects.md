---
title: 用 Value Object 保存下單時的價格
sidebar_label: 金額與版本化編解碼
description: 建立不可變金額、定義比較語意、產生版本化事件格式。
---

:::tip[New in v0.9.0]

商品明天可以改價，今天的收據仍要顯示下單金額。從 Entity 讀出金額與幣別，建成獨立的值，讓後續事件保有當下的內容。

:::

初次接觸 VO 時，建議先讀 [Value Object 入門](../domain/value-objects.md)。

## 建立一個可驗證的金額

在 v0.9.0 開發版倉庫根目錄建立 `model/money.go`。第一個欄位直接嵌入 `domain.ValueObject`，其他欄位保持私有。建構時驗證每個實例，讓零元有效並拒絕空幣別。

```go
package example

import "github.com/pangolin-framework/pangolin/domain"

type Money struct {
    domain.ValueObject
    cents    int64  `wire:"cents"`
    currency string `wire:"currency"`
    label    string `wire:"label" since:"2"`
}

func NewMoney(cents int64, currency, label string) (Money, error) {
    m := Money{cents: cents, currency: currency, label: label}
    if err := domain.Check(m); err != nil {
        return Money{}, err
    }
    return m, nil
}

func (m Money) Validate() error {
    if m.cents < 0 || m.currency != "USD" {
        return domain.Invalid
    }
    return nil
}

func (m Money) Cents() int64 { return m.cents }
```

## 產生並檢查兩版格式

從 v0.9.0 開發版倉庫根目錄執行。第一行寫入 `model/zz_pangolin_vo.gen.go`，第二行只檢查檔案是否缺漏或過期。若已安裝同版本 CLI，可用 `pangolin` 取代 `go run ./cmd/pangolin`。

```sh
go run ./cmd/pangolin vo -dir ./model -versions 2
go run ./cmd/pangolin vo -dir ./model -versions 2 -check
```

`NewMoney(0, "USD", "Gift")` 成功後，對回傳值呼叫下列方法。

| 方法 | JSON |
|---|---|
| `EncodeV1()` | `{"cents":0,"currency":"USD"}` |
| `EncodeV2()` | `{"cents":0,"currency":"USD","label":"Gift"}` |

將編碼成功的位元組作為 `json.RawMessage` 傳給 `distributed.NewEnvelope`，讓 Schema 版本與方法一致。Registry 的 `Validate` 可在暫存的 `Money` 上呼叫 `ReadV1` 或 `ReadV2`。直接傳入 VO 會收到 `ErrSchemaUnsupported`。詳見[事件契約](../events/integration-events.mdx)。

## 用測試確認升版與失敗行為

把下列測試存成 `model/money_test.go`。先把 V1 資料讀進新的值，再確認缺少 `label` 的 V2 資料無法覆寫原值。測試只比較對外欄位，讓意外更名或新增欄位也會造成失敗。

```go title="model/money_test.go"
package example

import "testing"

func TestMoneyVersions(t *testing.T) {
    gift, err := NewMoney(0, "USD", "Gift")
    if err != nil {
        t.Fatal(err)
    }
    v1, err := gift.EncodeV1()
    if err != nil || string(v1) != `{"cents":0,"currency":"USD"}` {
        t.Fatalf("V1: %s %v", v1, err)
    }
    var previous Money
    if err := previous.ReadV1(v1); err != nil {
        t.Fatal(err)
    }
    if previous.Cents() != 0 || previous.currency != "USD" || previous.label != "" {
        t.Fatal("incorrect V1 defaults")
    }
    if err := gift.ReadV2(v1); err == nil {
        t.Fatal("missing V2 label accepted")
    }
    v2, err := gift.EncodeV2()
    if err != nil || string(v2) != `{"cents":0,"currency":"USD","label":"Gift"}` {
        t.Fatalf("original value changed: %s %v", v2, err)
    }
}
```

```sh
go test -v ./model -run TestMoneyVersions
```

看到 `PASS` 後，試著把 `label` 標籤中的 `since:"2"` 移除，重新產生程式碼再執行測試。V1 的 JSON 也會多出該欄位，第一個格式檢查會攔下這項變更。練習後請還原標籤並再次產生。

## 保護已發布的格式

- 只標記可公開的欄位。`since` 和 `until` 使用包含端點的正整數版本。舊版讀入時，新增欄位會保留 Go 零值。業務需要其他預設時，請明確做版本轉換。
- V2 缺少 `label`、鍵重複或 Unicode 非法時，`ReadV2` 會回傳錯誤並保留接收者原值。降版若讓兩個不同的 Dict 鍵變成同一個鍵，編碼就會失敗，應先決定業務轉換規則。

## 相等的值也可能需要重新配送

`domain.Equal` 預設比較相同型別的所有值欄位。若金額只看幣別與分，另以值接收者實作 `EqualityComponents() []string`，回傳幣別與分的十進位字串。此時即使 `label` 改變，金額仍相等，V2 的內容卻已改變。請逐欄檢查 Entity 的投影與事件內容，別用 `Equal` 決定跳過 `Store`。

`domain.NewList` 保留順序，`domain.NewSet` 對等價值保留第一筆。`domain.FromEntries` 可接受含集合的鍵，拒絕重複鍵。解碼時 Set 和 Dict 都拒絕重複。原生 `==` 與 `map` 不會套用自訂比較，`domain.Hash` 僅適合在程序內使用。
