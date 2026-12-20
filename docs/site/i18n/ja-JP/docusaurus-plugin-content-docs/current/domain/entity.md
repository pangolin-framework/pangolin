---
title: Entity の識別とライフサイクル
sidebar_label: Entity（エンティティ）
description: 書店の注文明細を例に、同一性を保ちながら変更を検証し、古いバージョンを検出します。
---

:::tip[New in v0.9.0]

2 人の店員が同じ注文明細を開きました。1 人が冊数を 2 から 3 に変更しても、もう 1 人の画面には 2 と表示されています。同じ明細を識別し、古い画面からの上書きを防ぐにはどうすればよいでしょうか。

:::

## 何を識別するか決める

**Entity は、状態が変わっても同じ対象として追跡する必要があるものです。** 注文番号と明細番号の組み合わせで明細を識別します。同じ本を同じ冊数注文しても、別の注文に属する明細は別の対象です。

| 確認したいこと | 例 | 用途 |
|---|---|---|
| どの明細か | `O-7`、`L-1` | 数量を変更しても変わらない識別子 |
| 現在の冊数は | `3` | 業務メソッドで変更する状態 |
| 編集開始時の版は | `1` | 古い更新を検出するための期待バージョン |

数量自体は [Value Object](value-objects.md) に適しています。注文を [Aggregate Root](aggregate-root.md) とすると、複数の明細にまたがるルールを守れます。

## 古い更新を拒否する明細を作る

v0.9.0 開発版と指定の Go を使い、リポジトリのルートに `playground/entity/main.go` を作成します。この例はメモリ内で動作します。1 明細につき 1～99 冊という制約はこの書店のルールです。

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


最初の店員は版 1 で更新に成功します。次の店員が版 1 で再度更新すると `domain.ErrVersionConflict` が返ります。0 冊への変更も失敗し、元の明細には 3 冊、版 2 が残ります。

検証とバージョン確認の両方が成功してから `candidate` で元の値を置き換えます。この例のフィールドはすべて値です。スライス、マップ、ポインターを含む構造体のコピーは内部データを共有するので、明示的に複製するか[不変コレクション](collections.md)を使います。

## メモリ上の変更を永続化する

1. 新規作成時は `StampInitial()` で版を 1 に設定します。既存データの読み込み時は保存済みの ID と版を保持します。`domain.ValidateExpectedVersion` は 0 以下を拒否します。
2. 2 つのリクエストが版 1 を読み込み、メモリ上の検証に両方成功する場合があります。Repository は同じ更新で認可範囲、識別子、**変更前の期待バージョン**を照合し、更新が 1 行であることを確認します。変更前の版を保持してください。
3. 版が競合したら現在の認可範囲で最新データを取得し、利用者に変更内容を確認してもらいます。集約内の明細はルート経由で保存し、明細間のルールはルートの版で保護します。

`domain.Versioned` を直接埋め込むと `domain.VersionedEntity` として扱えます。この例では版の更新を明細のメソッドに限定するため非公開フィールドにしています。監査や論理削除には [Entity-First](../data/entity-first.md) の `domain.Audited` と `domain.SoftDeletable` を参照してください。

[書店の会計](checkout.mdx)では、異なる注文に同じ明細番号があるときに `Line` がどのように識別されるかを確認できます。
