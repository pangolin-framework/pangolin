---
title: Entity からイベントのスナップショットを作る
sidebar_label: Entity のスナップショットと UOW
description: Bookstore、SQLite、Local Event を使って不変の値と Nested のロールバックを確認します。
---

:::tip[New in v0.9.0]

編集者が書名を仮変更し、下書きを破棄して正式な書名を登録します。イベント処理にはどの版が届くでしょうか。Bookstore の `BookSnapshot` とインメモリ SQLite で試します。

:::

## 保存する情報を決める

`Book` は ID で同じ本を追跡します。`Book.Snapshot` は ID、書名、版、テナント、Scope の種類、所有者、操作者、状態をコピーします。ID は取得元を表し、スナップショット自体には独立したライフサイクルがありません。`snapshot.Book()` は取得時の版を復元します。新規作成用の `NewBook` は版 1 から始まります。

## 2 つの分岐を実行する

v0.9.0 開発版のルートに `playground/snapshot/main.go` を作成します。固定のテスト用ユーザーと 1 回の処理専用の Manager を使います。SQLite で実際のトランザクションとセーブポイントを作り、書籍の状態は UOW のメモリに保持します。書籍テーブルや Broker は不要です。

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


## 出力から変更を追う

1. `memory Draft` — ロールバックで分岐の書き込みとイベントは破棄されても、直接変更した Go 変数には下書きが残ります。親のスナップショットから `Original 7` を復元します。
2. `merged Final 8` — 2 番目の分岐が成功すると、例のマージ関数は子の値を採用します。後から書名を `Later` に変更しても、保存した値は `Final` のままです。
3. `handler Final 8` — ルートのコミット前に 2 件目の Local Event だけが処理されます。Handler が失敗すればルートはまだロールバックできます。確実な配信には[バージョン付きイベント](../events/integration-events.mdx)と [Outbox](../events/reliable-delivery.md) を使います。

## 実際のサービスでの注意点

- VO の型は自動認証されます。`uow.ValueResource` が登録するのは名前、初期値、マージ規則を持つ操作の状態です。共用 Manager の初期値はすべてのルートに使われるので、個別ユーザーの情報を設定しないでください。認可には信頼できる Scope を使います。スナップショットだけでは権限を得られません。
- 新しい Nested 分岐で書き込む前は `latest.Load(child)` が `uow.Absent` を返します。必要な親の値は分岐に入る前に取得し、戻ったら親の context で[ロールバック状態](../data/nested-uow.md)を確認します。
- テストでは取得元と各項目を照合し、特に版、所有者、操作者を確認します。形式が正しい別の所有者を設定しても検証を通る場合があります。
