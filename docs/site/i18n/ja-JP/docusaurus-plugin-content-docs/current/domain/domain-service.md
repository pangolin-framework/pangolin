---
title: ドメインサービスで会員割引を決める
sidebar_label: ドメインサービス
description: 注文と会員情報を使って割引を計算し、ドメインの判断とアプリケーションの処理手順を分けます。
---

:::tip[New in v0.9.0]

書店では、有効な会員が 1 回の注文で 1,000 台湾ドル以上購入すると 100 台湾ドルを割り引きます。注文は小計を、会員情報は資格を把握しています。この注文に割引を適用できるかは、どこで判断するのがよいでしょうか。

:::

## ドメインサービスを使う場面

**ドメインサービスは業務上の判断を業務の言葉で表現します。** 複数の集約の情報が必要で、ルール全体をどれか 1 つの集約に任せるのが不自然な場合に適しています。ここでは `DiscountPolicy.Quote` が「この会員はいくら割引を受けられるか」を判断します。

| 判断や処理 | 担当 |
|---|---|
| 確定後の注文金額を変更できるか | [注文の集約ルート](aggregate-root.md) |
| 会員資格と小計がキャンペーンの条件を満たすか | ドメインサービス |
| 誰に権限があり、いつ読み込み、計算、保存するか | アプリケーションサービスが認可とトランザクションを調整 |
| 現在のテナントと所有者の範囲でどう読み書きするか | [リポジトリ](repository.md) |

「確定済みの注文は変更できない」というルールは `Order` に置けます。カートのプレビューと購入確定の両方で会員割引が必要なら、同じ `Quote` を呼び出せます。

## 状態を持たない割引ポリシーを実装する

v0.9.0 開発版のルートに `playground/pricing/main.go` を作成します。Go 標準ライブラリだけで実行できます。入力は認可済みの注文と会員情報から取り出した値で、金額は台湾ドルの整数です。判定には毎回、引数の情報だけを使います。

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

**割引額ゼロと入力の誤りは区別します。** 小計 999 や会員資格の失効なら通常価格で購入できます。別の顧客の会員情報が混ざった場合は処理を止めます。顧客の照合を先に行うため、最後の例では資格が失効していてもエラーになります。

## 購入確定時に呼び出す

1. アプリケーションサービスが権限を確認し、[書き込み可能な作業単位](../data/unit-of-work.md)で注文を読み込みます。注文の顧客 ID で会員資格を取得します。同じモジュール内なら自分のリポジトリを、別モジュールなら会員モジュールが公開する照会インターフェースを使います。
2. サーバーで現在のデータを使い `Quote` を呼びます。プレビューでは試算額を表示し、確定時には再計算します。クライアントから受け取った割引額、会員状態、古い見積もりで請求額を確定しないようにします。
3. 注文のルートで状態と金額を検証し、読み込み時の版を使って[リポジトリ](repository.md)に保存します。必要な[ドメインイベント](domain-event.md)も登録します。版が競合したら再取得し、割引を再判定します。

`DiscountPolicy` は通常の Go 型で、専用の基底型やグローバル登録は不要です。期間限定なら判定時刻を引数で受け取り、開始直前、開始時刻、終了時刻をテストできます。1 人 1 回の制限には、一意制約やアトミックな予約処理で同時利用を防ぐ仕組みも必要です。試算だけでは利用枠を確保できません。

[書店の会計](checkout.mdx)ではアプリケーション層が会員情報を取得し、`DiscountPolicy` が割引額を計算します。
