---
title: Aggregate Root と整合性の境界
sidebar_label: Aggregate Root（集約ルート）
description: 注文が明細、合計冊数、確定状態を管理する仕組みと、集約ルート単位の Repository を設計します。
---

:::tip[New in v0.9.0]

書店では 1 注文につき 99 冊までとします。ある本を 60 冊、別の本を 40 冊注文すると、明細ごとには有効でも合計は上限を超えます。誰が 2 件目を拒否できるでしょうか。

:::

## 同時に守るべきルールから境界を決める

**集約**は、変更後に一緒に整合性を保つ必要があるオブジェクトのまとまりです。**集約ルート**はその中で外部から操作を受け付ける Entity です。ここでは `Order` がすべての明細を管理し、呼び出し側は `AddLine` と `Confirm` を通じて注文を変更します。通常の Go 構造体とメソッドで表現でき、登録や専用の基底型は不要です。

| 配置 | 書店のモデル | 理由 |
|---|---|---|
| ルート | `Order` | 合計冊数、確定の可否、版を管理 |
| ルートの内部 | 明細番号、書籍 ID、冊数 | 明細の変更が注文全体に影響する |
| 別の集約 | `Book` | 書名や販売状態には別のライフサイクルがあり、注文からは ID で参照する |

## 上限超過と確定後の変更を拒否する

v0.9.0 開発版のルートに `playground/aggregate/main.go` を作成します。この例は単独で動作します。明細のキーは注文内で一意な番号です。すべての変更にルートの版を使います。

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


- 40 冊の追加が拒否されても、合計は 60 冊、版は 2 のままです。失敗し得る検査はマップへの書き込み前に完了し、パッケージ外からはマップを直接変更できません。
- 39 冊の追加で版は 3 になり、確定で 4 に進み、`OrderConfirmed` が生成されます。最初の `AddLine` より前に `Confirm` を呼ぶと `ErrEmpty` を確認できます。

## リポジトリで注文全体を保存する

例では `OrderRepository` のインターフェースを定義しています。実装は Infrastructure が担当し、Application は[書き込み可能な UOW](../data/unit-of-work.md) 内で次の順に処理します。

1. `Load` で認可範囲内のルートとルールの判定に必要な全明細を取得し、読み込み時の版を `expected` として保持します。
2. ルートのメソッドを呼びます。例では変更の成功ごとに版を進めます。`Advance(o.Version())` が進めるのはメモリ上の版だけで、他のリクエストによる DB 更新は検出できません。
3. `Save` は同じトランザクションで元の `expected`、所有者、注文 ID を照合し、ルートの最終版と明細を保存します。1 回の処理で版が 2 から 4 に進んでも更新条件は 2 です。競合時はエラーを返し、変更全体を取り消します。
4. 保存後に `Confirm` が返した[ドメインイベント](domain-event.md)をキューに登録します。注文の成功を顧客に伝えるのは UOW のコミット後です。

明細の冊数だけを書き換える経路を作ると 99 冊の制約を回避できてしまいます。照会画面は専用の読み取りモデルを使い、変更はルートに集約します。

次に、[ドメインサービス](domain-service.md)で会員割引を計算し、[リポジトリ](repository.md)で注文の更新競合を再現してみましょう。

[書店の会計](checkout.mdx)では `Order.Confirm` が二重確定を拒否し、注文のバージョンを維持します。
