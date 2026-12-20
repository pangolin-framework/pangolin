---
title: Value Object で注文時の価格を保存する
sidebar_label: Money とバージョン別コーデック
description: 不変の金額を定義し、値を比較してバージョン別のイベント形式を生成します。
---

:::tip[New in v0.9.0]

明日商品が値上がりしても、今日の領収書には注文時の金額が必要です。イベントを登録する前に Entity から金額と通貨を取得し、独立した値にします。

:::

初めての方は [Value Object 入門](../domain/value-objects.md)からお読みください。

## 検証可能な金額を作る

v0.9.0 開発版のルートに `model/money.go` を作成します。先頭に `domain.ValueObject` を直接埋め込み、データは非公開にします。インスタンスごとに検証し、金額の 0 は許可して空の通貨は拒否します。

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

## 2 つの形式を生成して確認する

v0.9.0 開発版のルートで実行します。1 行目は `model/zz_pangolin_vo.gen.go` を生成し、2 行目は生成物の不足や更新漏れだけを検査します。同じ版の CLI があれば `go run ./cmd/pangolin` を `pangolin` に置き換えられます。

```sh
go run ./cmd/pangolin vo -dir ./model -versions 2
go run ./cmd/pangolin vo -dir ./model -versions 2 -check
```

`NewMoney(0, "USD", "Gift")` の戻り値に次のメソッドを呼びます。

| メソッド | JSON |
|---|---|
| `EncodeV1()` | `{"cents":0,"currency":"USD"}` |
| `EncodeV2()` | `{"cents":0,"currency":"USD","label":"Gift"}` |

エンコードしたバイト列を `json.RawMessage` として `distributed.NewEnvelope` に渡し、同じスキーマバージョンを指定します。Registry の `Validate` では一時的な `Money` に対して `ReadV1` または `ReadV2` を呼べます。VO を直接渡すと `ErrSchemaUnsupported` になります。[イベント契約](../events/integration-events.mdx)も参照してください。

## バージョン変更と失敗時の動作をテストする

次のテストを `model/money_test.go` として保存します。V1 を新しい値に読み込み、`label` を欠く V2 データでは元の値が上書きされないことを確認します。出力項目を厳密に比較して、意図しない改名や追加も検出します。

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

`PASS` を確認したら、`label` の `since:"2"` を外して再生成し、テストを実行します。V1 にも項目が追加され、最初の形式チェックが失敗します。練習後はタグを戻して再生成してください。

## 公開済みの形式を守る

- 公開可能な項目だけにタグを付けます。`since` と `until` は両端を含む正のバージョン番号です。旧版から読み込むと追加項目は Go のゼロ値になります。別の既定値が必要なら明示的に変換します。
- V2 の `label` の欠落、キーの重複、不正な Unicode があると `ReadV2` は元の値を保って失敗します。旧版で Dict のキーが同じになる場合、エンコードは失敗します。その場合は業務上の変換規則を明示します。

## 等しい値でも再配信が必要な場合

`domain.Equal` は既定で同じ具象型の全項目を比較します。通貨と金額だけを比較する場合は、値レシーバーで `EqualityComponents() []string` を実装し、通貨とセント数の 10 進文字列を返します。この場合、`label` が変わると金額は等しくても V2 の内容は変わります。Entity の投影とイベントを項目ごとに確認し、`Equal` が真でも変更を `Store` してください。

`domain.NewList` は順序を保ち、`domain.NewSet` は同値のうち最初の値を採用します。`domain.FromEntries` はコレクションを含むキーも扱い、重複を拒否します。デコード時は Set と Dict の両方が重複を拒否します。Go の `==` と `map` は独自の比較規則を使いません。`domain.Hash` はプロセス内でのみ使用してください。
