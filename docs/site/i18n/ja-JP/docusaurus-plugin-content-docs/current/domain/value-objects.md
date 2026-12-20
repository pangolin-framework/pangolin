---
title: Value Object の設計と使い方
sidebar_label: Value Object 入門
description: 注文と数量の違いから Entity と Value Object を使い分け、Go で不変の値を作成、検証、更新します。
---

:::tip[New in v0.9.0]

注文数を 2 個から 3 個に変更しても、注文そのものは同じです。一方、数量は別の値に変わります。この違いを型の設計に反映してみましょう。

:::

## 識別子が必要なのはどちらか

Domain 層は業務の言葉でルールを表現します。数量型は明細ごとに 1～99 個という制約を守り、[注文の集約ルート](aggregate-root.md)は全明細の合計が 99 個以下であることを確認します。HTTP、ジョブ、イベント処理で同じルールを使えます。

| 判断基準 | Entity（エンティティ） | Value Object（値オブジェクト、VO） |
|---|---|---|
| 何で識別するか | 注文番号などの変わらない識別子 | 具象型と業務上意味のある値 |
| 変更するとき | 識別子を保ちながら状態を変更する | 検証済みの新しい値に置き換え、元の値を保つ |
| 内容が同じなら交換できるか | 内容が同じ注文でも注文番号は異なり得る | どちらも数量 2 なら交換できる |

同じ住所でも、変更履歴を追う住所録の項目は Entity として扱えます。注文時の配送先は VO として保存すれば、引っ越した後も過去の注文の住所を保持できます。

## Quantity を作る

`domain.ValueObject` を含む v0.9.0 開発版とプロジェクト指定の Go を使います。リポジトリのルートに `playground/quantity/main.go` を作成します。同じ版を参照する別の Go Module でも実行できます。DB や CLI は不要です。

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


最初の行で `Add` が元の 2 を保ったまま新しい 3 を返すことが分かります。次の 2 行では上限超過と Go のゼロ値が拒否されます。2 を 99 に変えてみてください。入力は両方とも有効ですが、合計は `NewQuantity` の再検証で `ErrQuantity` になります。

## 不変性の検査方法

1. **型の構造**。名前付き構造体の先頭に状態を持たない `domain.ValueObject` を直接埋め込みます。非公開フィールドを 1 つ以上追加します。使える型は真偽値、文字列、`uintptr` を除く整数、検証可能な子 VO、フレームワークのコレクションです。ポインター、通常のスライス、マップ、浮動小数点数、任意の構造体は拒否されます。金額には最小通貨単位の整数を使えます。
2. **自動認証**。初回の `domain.Check(q)` で型を解析し、結果をキャッシュします。事前登録は不要です。構造だけを事前に調べるには `domain.Certify(reflect.TypeFor[Quantity]())` を使います。`&q` は拒否されるので、`q` を値で渡します。
3. **値ごとの検証**。値レシーバーの `Validate() error` に業務ルールを記述します。`domain.Check` は毎回、子を含めて実際の値を検証します。Go ではコンストラクターを経由せずゼロ値を作れるため、外部から値を受け取る際にも確認します。`errors.Is` で `domain.Invalid` と独自の業務エラーを判別できます。

同じ Go パッケージ内からは非公開フィールドも変更できます。VO とコンストラクターは小さな Domain パッケージにまとめ、読み取り用のメソッドと新しい値を返す操作だけを公開します。

## 次の 3 つの実例

- [商品コード、入れ子の VO とコレクション](collections.md) — 等価性を定義し、大小文字と重複キーを扱います。
- [Money で注文価格を保存](../data/value-objects.md) — 2 つの JSON 形式を生成して旧版を保護します。
- [Entity からイベントのスナップショットを作る](snapshots.md) — セーブポイントのロールバック前後で値とイベントを確認します。

[書店の会計](checkout.mdx)では注文の復元時に `Quantity` を検証します。
