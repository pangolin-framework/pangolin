---
title: Domain Event 與提交前的處理
sidebar_label: 領域事件（Domain Event）
description: 從訂單確認到建立收據，觀察事件如何入列、依序執行，以及 Handler 失敗如何影響交易。
---

:::tip[New in v0.9.0]

書店規定每張確認的訂單都要有收據紀錄。如果建立收據之後，另一道必要檢查失敗，資料庫裡應該留下幾筆？這一頁用兩張訂單實際驗證。

:::

## 區分要求、事實和對外通知

**Domain Event 是領域模型已發生的事實。** [訂單聚合根](aggregate-root.md)接受確認操作時回傳 `OrderConfirmed`。這個時間點，訂單在模型中已進入確認狀態，資料庫交易仍可能失敗。

| 角色 | 範例 | 責任 |
|---|---|---|
| Command | `ConfirmOrder` | 要求確認訂單，可能被拒絕 |
| Domain Event | `OrderConfirmed` | 記錄訂單 ID、確認時的版本與冊數 |
| Local Event | `bus.Enqueue(work, event)` | 讓同一個 UOW 內的 Handler 處理事實 |
| Integration Event | `order.confirmed` V1 | 經明示的版本化契約與 Outbox，提交後對外配送 |

事件用過去式命名，只攜帶處理所需的資料。避免把整個可變 Entity、HTTP Request、context 或 DB 連線放入事件。Domain 回傳事件，Application 負責入列，這樣領域模型就能獨立測試。

## 用 SQLite 觀察成功與回滾

在 v0.9.0 開發版倉庫根目錄建立 `playground/event/main.go`。這個獨立範例從聚合回傳事件後開始，直接提供兩筆測試資料。使用記憶體 SQLite、固定的測試租戶和兩個 Handler，不需要 Broker。`O-8` 會刻意在第二個 Handler 失敗。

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


## 為什麼印出 receipt，資料卻是零筆？

1. `eventdb.Resource` 把同一個 `bus` 接到 UOW。`Enqueue` 先保存快照，根在提交前按 FIFO 排空佇列。Handler 必須註冊相同的具體型別，`OrderConfirmed` 和 `*OrderConfirmed` 會分開匹配。
2. 對同一事件，`Priority` 數字小的先執行，同值依註冊順序。即使檢查器先註冊，寫收據的 10 仍先於檢查的 20。每個 Handler 都使用自己的事件副本和有效期間內的 `work`。
3. `O-8` 的收據已寫入交易，接著檢查失敗。兩筆寫入一起回滾，終端機已印出的文字仍會保留。範例只在建表及交易結束後核對結果時使用 Pool。業務寫入透過 `database.Current(work)` 取得同一筆交易的 Executor。

## 選擇正確的配送時機

- 必須隨訂單一起成功的本機寫入，放在同步 Handler 內並傳回錯誤。新事件排到佇列尾端，超過數量或深度上限會讓交易失敗。已撤銷的 [Nested 分支](../data/nested-uow.md)不會配送該分支的事件。
- 已寄出的郵件無法靠 SQL 回滾收回。需要可靠通知外部系統時，明示可公開欄位與版本，在交易內寫入 [Outbox](../events/reliable-delivery.md)。提交後再由 Worker 配送[整合事件](../events/integration-events.mdx)，消費端依事件識別去重。
- 如果只在提交後更新可遺失的本機統計，可以使用 `OnCompleted`。回呼失敗不會改寫已提交的結果。

在[書店結帳實戰](checkout.mdx)比較收據寫入成功與後續檢查失敗時，訂單和收據如何一起提交或回滾。
