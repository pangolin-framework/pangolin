---
title: 從 Entity 建立事件快照
sidebar_label: 實體快照與 UOW
description: 用 Bookstore、SQLite 和 Local Event 觀察不可變快照與 Nested 回滾。
---

:::tip[New in v0.9.0]

編輯先試改書名，放棄草稿後再送出正式書名。哪一版會被事件處理器讀到？用 Bookstore 的 `BookSnapshot` 和記憶體 SQLite 跑一次就能看見。

:::

## 先決定要保存的事實

`Book` 以 ID 追蹤同一本書。`Book.Snapshot` 複製 ID、書名、版本、租戶、Scope 類型、擁有者、操作者和狀態。快照裡的 ID 用來描述來源，快照本身沒有獨立生命週期。`snapshot.Book()` 可重建當時的版本。`NewBook` 用於新書，會從版本 1 開始。

## 執行兩個分支

從 v0.9.0 開發版倉庫根目錄建立 `playground/snapshot/main.go`。範例使用固定測試身分與單次操作專用的 Manager。SQLite 提供真實交易與儲存點，書籍狀態保存在 UOW 記憶體內。這裡不建立書籍資料表，也不需要 Broker。

```go
package main

import (
    "context"
    "errors"
    "fmt"
    "time"

    eventdb "github.com/pangolin-framework/pangolin/events/database"
    "github.com/pangolin-framework/pangolin/events/local"
    books "github.com/pangolin-framework/pangolin/examples/bookstore/domain"
    "github.com/pangolin-framework/pangolin/persistence/sqlite"
    "github.com/pangolin-framework/pangolin/persistence/uow"
    "github.com/pangolin-framework/pangolin/security/scope"
)

func must[T any](v T, err error) T {
    if err != nil {
        panic(err)
    }
    return v
}

func main() {
    resolver := scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
        return scope.PrincipalRef{ID: "editor", Kind: "user"}, "shop", true
    })
    ctx := must(resolver.Bind(context.Background(), scope.ScopeRef{
        TenantID: "shop", Kind: "tenant", ID: "shop",
    }))
    binding, ok := scope.Current(ctx)
    if !ok {
        panic(scope.ErrDenied)
    }
    capture := func(book books.Book) books.BookSnapshot {
        ref := binding.Ref
        return must(book.Snapshot(ref.TenantID, ref.Kind, ref.ID, binding.Principal.ID, "active"))
    }
    book := books.Book{ID: "b1", Title: "Original", Version: 7}
    registry := uow.NewRegistry()
    latest := must(uow.ValueResource(registry, "book", capture(book),
        func(parent, child books.BookSnapshot) (books.BookSnapshot, error) {
            return child, nil
        }))
    bus := must(local.NewBus(local.Limits{MaxEventsPerUOW: 4, MaxDispatchDepth: 4},
        local.Handler{
            Event: books.BookSnapshot{},
            Handle: func(_ context.Context, event any) error {
                b, err := event.(books.BookSnapshot).Book()
                if err == nil {
                    fmt.Println("handler", b.Title, b.Version)
                }
                return err
            },
        }))
    db := must(sqlite.Open(sqlite.Config{Path: "vo-demo", Memory: true}))
    defer db.Pool().Close()
    m := must(uow.NewManagedManager(&eventdb.Resource{Base: db, Local: bus},
        uow.DefaultOptions{
            DefaultTimeout: 5 * time.Second, CleanupTimeout: time.Second,
            HookTimeout: time.Second, MaxRequiresNewDepth: 2,
            DefaultIsolation: uow.Serializable,
        }, registry))

    discard := errors.New("discard draft")
    err := m.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(root context.Context) error {
        edit := func(title string, result error) error {
            return m.Within(root, uow.Options{Propagation: uow.Nested}, func(child context.Context) error {
                book.Title, book.Version = title, 8
                snapshot := capture(book)
                if err := latest.Store(child, snapshot); err != nil {
                    return err
                }
                if err := bus.Enqueue(child, snapshot); err != nil {
                    return err
                }
                return result
            })
        }
        err := edit("Draft", discard)
        if !errors.Is(err, uow.ErrNestedRolledBack) || !errors.Is(err, discard) {
            return errors.Join(errors.New("expected draft rollback"), err)
        }
        if err := uow.RollbackStatus(root); err != nil {
            return err
        }
        fmt.Println("memory", book.Title)
        book = must(must(latest.Load(root)).Book())
        fmt.Println("restored", book.Title, book.Version)
        if err := edit("Final", nil); err != nil {
            return err
        }
        book.Title = "Later"
        saved := must(must(latest.Load(root)).Book())
        fmt.Println("merged", saved.Title, saved.Version)
        return nil
    })
    if err != nil {
        panic(err)
    }
    fmt.Println("committed")
}
```

```sh
go run ./playground/snapshot
```

```text
memory Draft
restored Original 7
merged Final 8
handler Final 8
committed
```


## 從輸出追蹤一次修改

1. `memory Draft` — 回滾會撤銷分支寫入和事件，程式自行修改的 Go 變數仍是草稿。因此使用父層保存的快照重建 `Original 7`。
2. `merged Final 8` — 第二個分支成功後，範例的合併函式選用子值。即使後續書名改為 `Later`，已儲存的值仍為 `Final`。
3. `handler Final 8` — 根交易提交前只處理第二筆 Local Event。若 Handler 回傳錯誤，根仍可能回滾。需要可靠配送的通知請使用[版本化事件](../events/integration-events.mdx)和 [Outbox](../events/reliable-delivery.md)。

## 套用到實際服務

- VO 型別由框架自動認證。`uow.ValueResource` 註冊的是有名稱、初始值和合併規則的操作狀態。共用 Manager 的初始值會用於每個根，切勿放入某位使用者的資料。從可信任的 Scope 取得目前身分，快照內的欄位不能授權。
- 新的 Nested 分支尚未寫入時，`latest.Load(child)` 回傳 `uow.Absent`。若需要父層的值，進入分支前先讀取。離開分支後使用父 context，並依[回滾狀態](../data/nested-uow.md)決定能否繼續。
- 在測試中逐欄比對來源，特別是版本、擁有者和操作者。驗證通過只代表欄位值合法，填入另一筆合法的擁有者仍屬錯誤。
