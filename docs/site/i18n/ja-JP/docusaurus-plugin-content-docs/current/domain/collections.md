---
title: 等価性、入れ子の値、不変コレクション
sidebar_label: 不変コレクションと等価性
description: 商品コードの比較規則を定義し、セット商品の検索と子の検証を実装します。
---

:::tip[New in v0.9.0]

同じカタログの `pen` と `PEN` は同じ商品を指します。表示名は変わることがあり、別のカタログでは同じコードを再利用できます。検索と重複排除を一致させるため、まず等価性を決める項目を選びます。

:::

## 等しいとみなす条件を選ぶ

`domain.Equal` は具象型が同じで、両方が検証を通ることを要求します。既定では全項目を比較し、子の値にはその型の規則を使います。値レシーバーで `EqualityComponents() []string` を実装すると規則を変更できます。比較する項目ごとに 1 要素、全体で 1 要素以上を一定の順序で返します。時刻、ロケール、外部サービスへの依存は避けます。

## 文具セットを作る

v0.9.0 開発版のルートに `playground/kit/main.go` を作成します。梱包順が重要なので中身を `List` に格納します。セット全体を `Dict` のキーにして販売コードを検索できます。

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

`Kit.parts` は非公開のコレクションです。同じパッケージに `NestedValues() []domain.Value` を生成してから実行します。`wire` タグがなくても子を取得するメソッドは生成できます。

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


`Blue` は最初に追加した商品の名前です。`Add` が 2 件のリストを作成しても元のリストは 1 件のままです。`Ocean` に置き換えても `kit` が見つかりますが、同値のキーを両方登録すると `domain.Duplicate` が返ります。`fresh` のカタログを `outlet` に変えると別商品になり、2 番目のセットの検索は失敗します。

## コレクションの選び方

| 用途 | 作成 | 取得と重複 |
|---|---|---|
| 順序と重複を保持 | `domain.NewList` | `At`、`Values`、`Add` で新しいリストを作成 |
| 要素の有無を確認 | `domain.NewSet` | `Has`。構築時は最初の同値要素を保持 |
| 値をキーに検索 | `domain.FromEntries` | `Get` は値と有無を返す。重複キーは拒否 |

Set と Dict の等価性は入力順に依存せず、列挙順も保証されません。Go の `==` や標準の map は `EqualityComponents` を呼びません。コレクションを含む Kit は標準の map のキーにできません。`domain.Hash` はプロセス内だけで使い、ハッシュが一致してもキー全体を比較します。

## 子の検証とよくある間違い

- `VO_CHILD` や `declare nested values` は子を取得するメソッドの不足を示します。項目の追加や並べ替え後には再生成します。`NestedValues` を手書きする場合、子 VO と専用コレクションだけを宣言順にそのまま返します。`domain.Check` は型、数、全内容を照合してから再帰的に検証します。
- ArchGuard の `VO_EQUAL` と `VO_MAP` は標準の比較やキーの使用を警告します。`any` やジェネリック関数を通すと静的解析で型を特定できないことがあります。大小文字、カタログの違い、順序、重複をテストしてください。

表示名は比較対象外でも検証が必要で、配信対象になる場合があります。次に[イベントの項目とバージョンを指定](../data/value-objects.md)します。
