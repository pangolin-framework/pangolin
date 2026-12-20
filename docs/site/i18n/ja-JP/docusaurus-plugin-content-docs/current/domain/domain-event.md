---
title: Domain Event とコミット前の処理
sidebar_label: Domain Event（ドメインイベント）
description: 注文確定から領収書の作成までを追い、イベント登録、処理順序、失敗時のロールバックを確認します。
---

:::tip[New in v0.9.0]

書店では確定した注文ごとに領収書の記録が必要です。領収書の作成後に別の必須チェックが失敗したら、DB には何が残るでしょうか。2 件の注文で確認します。

:::

## 要求、事実、外部への通知を区別する

**Domain Event はドメインモデルで起きた事実を表します。** [注文の集約ルート](aggregate-root.md)は確定処理を受け入れると `OrderConfirmed` を返します。モデルは確定済みでも DB トランザクションはまだ失敗する可能性があります。

| 役割 | 例 | 責務 |
|---|---|---|
| Command | `ConfirmOrder` | 確定を依頼する。拒否される場合がある |
| Domain Event | `OrderConfirmed` | 確定時点の注文 ID、版、冊数を記録する |
| Local Event | `bus.Enqueue(work, event)` | 同じ UOW の Handler に事実を届ける |
| Integration Event | `order.confirmed` V1 | バージョン付き契約を Outbox 経由でコミット後に配信する |

イベント名には過去形を使い、処理に必要なデータだけを格納します。可変な Entity、HTTP リクエスト、context、DB 接続は含めません。Domain がイベントを返し Application がキューに登録する設計にすると、モデル単体でテストできます。

## SQLite で成功とロールバックを確認する

v0.9.0 開発版のルートに `playground/event/main.go` を作成します。この例は集約がイベントを返した時点から始め、2 件のテストデータを使います。インメモリ SQLite、固定テナント、2 つの Handler を使い、Broker は不要です。`O-8` は 2 番目の Handler で意図的に失敗させます。

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	eventdb "github.com/pangolin-framework/pangolin/events/database"
	"github.com/pangolin-framework/pangolin/events/local"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type OrderConfirmed struct {
	OrderID string
	Version int64
	Copies  int
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func insert(ctx context.Context, statement string, event OrderConfirmed) error {
	binding, ok := scope.Current(ctx)
	if !ok || binding.Ref.Kind != "tenant" {
		return scope.ErrDenied
	}
	executor, err := database.Current(ctx)
	if err != nil {
		return err
	}
	_, err = executor.Exec(ctx, statement, binding.Ref.TenantID,
		event.OrderID, event.Version, event.Copies)
	return err
}

func main() {
	db := must(sqlite.Open(sqlite.Config{Path: "order-events", Memory: true}))
	defer db.Pool().Close()
	const columns = "(tenant TEXT, id TEXT, version INTEGER, copies INTEGER, PRIMARY KEY(tenant,id))"
	must(db.Pool().Exec("CREATE TABLE confirmations " + columns))
	must(db.Pool().Exec("CREATE TABLE receipts " + columns))

	resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{ID: "clerk", Kind: "user"}, "shop", true
	})
	ctx := must(resolver.Bind(context.Background(), scope.ScopeRef{
		TenantID: "shop", Kind: "tenant", ID: "shop",
	}))

	rejected := errors.New("receipt check failed")
	bus := must(local.NewBus(local.Limits{MaxEventsPerUOW: 8, MaxDispatchDepth: 4},
		local.Handler{Event: OrderConfirmed{}, Priority: 20,
			Handle: func(_ context.Context, value any) error {
				event := value.(OrderConfirmed)
				fmt.Println("check", event.OrderID)
				if event.OrderID == "O-8" {
					return rejected
				}
				return nil
			}},
		local.Handler{Event: OrderConfirmed{}, Priority: 10,
			Handle: func(work context.Context, value any) error {
				event := value.(OrderConfirmed)
				fmt.Println("receipt", event.OrderID)
				return insert(work, "INSERT INTO receipts VALUES(?,?,?,?)", event)
			}},
	))
	m := must(uow.NewManager(&eventdb.Resource{Base: db, Local: bus}, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second,
		HookTimeout: time.Second, MaxRequiresNewDepth: 2,
		DefaultIsolation: uow.Serializable,
	}))

	for _, event := range []OrderConfirmed{
		{OrderID: "O-7", Version: 4, Copies: 99},
		{OrderID: "O-8", Version: 3, Copies: 2},
	} {
		err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			if err := insert(work, "INSERT INTO confirmations VALUES(?,?,?,?)", event); err != nil {
				return err
			}
			return bus.Enqueue(work, event)
		})
		if err != nil {
			var tx uow.Error
			if !errors.Is(err, rejected) || !errors.As(err, &tx) || tx.Outcome() != uow.RolledBack {
				panic(err)
			}
		}
		var confirmations, receipts int
		err = db.Pool().QueryRow(
			"SELECT (SELECT count(*) FROM confirmations WHERE tenant=? AND id=?), "+
				"(SELECT count(*) FROM receipts WHERE tenant=? AND id=?)",
			"shop", event.OrderID, "shop", event.OrderID,
		).Scan(&confirmations, &receipts)
		if err != nil {
			panic(err)
		}
		fmt.Println("stored", event.OrderID, confirmations, receipts)
	}
}
```

```sh
go run ./playground/event
```

```text
receipt O-7
check O-7
stored O-7 1 1
receipt O-8
check O-8
stored O-8 0 0
```


## receipt と表示されても行が残らない理由

1. `eventdb.Resource` が同じ `bus` を UOW に接続します。`Enqueue` がスナップショットを保存し、ルートがコミット前に先入れ先出しで処理します。Handler は具象型で照合するため、`OrderConfirmed` と `*OrderConfirmed` は別に扱われます。
2. 同じイベントでは `Priority` の小さい順に、同値なら登録順に実行します。チェックを先に登録しても、領収書を作る 10 がチェックの 20 より先です。各 Handler はイベントのコピーと呼び出し中だけ有効な context を受け取ります。
3. `O-8` の領収書はトランザクション内に書き込まれました。チェックが失敗すると両方の書き込みが取り消され、端末の表示だけが残ります。Pool は準備と終了後の確認だけに使い、業務の書き込みは `database.Current(work)` で同じトランザクションに参加します。

## 配信のタイミングを選ぶ

- 注文と一緒に成功させる必要がある書き込みは同期 Handler で行い、エラーを返します。新しいイベントは末尾に追加され、件数や深さの上限を超えるとトランザクションが失敗します。[取り消した Nested 分岐](../data/nested-uow.md)のイベントは配信されません。
- 送信済みのメールは SQL のロールバックで取り消せません。外部通知には公開項目と版を定め、トランザクション内で [Outbox](../events/reliable-delivery.md) に記録します。コミット後に Worker が[統合イベント](../events/integration-events.mdx)を配信し、受信側はイベント ID で重複を排除します。
- 欠損を許容できるローカル統計にはコミット後の `OnCompleted` を使えます。コールバックが失敗しても確定済みの結果は変わりません。

[書店の会計](checkout.mdx)でレシートの検査が成功した場合と失敗した場合を比べ、注文とレシートが一緒にコミットまたはロールバックされる流れを確認できます。
