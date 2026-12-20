---
title: Capture an entity snapshot for an event
sidebar_label: Entity snapshots and UOW
description: Use Bookstore, SQLite and a local event to observe immutable snapshots and Nested rollback.
---

:::tip[New in v0.9.0]

An editor tries a new title, discards the draft, then saves the final title. Which version reaches the event handler? Try it with Bookstore's `BookSnapshot` and in-memory SQLite.

:::

## Decide which facts to capture

A `Book` has a stable ID. `Book.Snapshot` copies the ID, title, version, tenant, scope kind, owner, actor and state. The ID identifies the source. The snapshot has no independent lifecycle. `snapshot.Book()` reconstructs the captured version. `NewBook` starts a new book at version 1.

## Run two branches

Create `playground/snapshot/main.go` at the root of the v0.9.0 development checkout. This example uses a fixed test identity and a manager dedicated to one operation. SQLite provides real transactions and savepoints. Book state lives in the UOW's memory. No books table or broker is needed.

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


## Trace the change through the output

1. `memory Draft` — Rollback discards branch writes and events. The Go variable you edited still contains the draft. Restore `Original 7` from the parent's snapshot.
2. `merged Final 8` — The second branch succeeds and the example merge function chooses the child value. Changing the book to `Later` leaves `Final` in the snapshot.
3. `handler Final 8` — Only the second local event runs before the root commits. A handler error can still roll back the root. Use [versioned events](../events/integration-events.mdx) and the [Outbox](../events/reliable-delivery.md) for reliable delivery.

## Apply this in a service

- VO types are certified automatically. `uow.ValueResource` registers operation state with a name, seed and merge rule. A shared manager uses its seed for every root. Never seed it with a user's data. Read identity from the trusted scope. Snapshot fields grant no permissions.
- Before a new Nested branch writes a value, `latest.Load(child)` returns `uow.Absent`. Read any required parent value before entering the branch. On return, use the parent context and check [rollback status](../data/nested-uow.md).
- Test the projection field by field, especially version, owner and actor. Validation can accept a well-formed but incorrect owner.
