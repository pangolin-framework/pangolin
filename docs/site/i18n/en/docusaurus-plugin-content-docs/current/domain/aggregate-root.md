---
title: Aggregate Roots and consistency boundaries
sidebar_label: Aggregate Root
description: Let an order control its lines, quantity limit and confirmation state, then design a repository around the root.
---

:::tip[New in v0.9.0]

A bookstore limits each order to 99 copies. A line for 60 copies and another for 40 are each valid on their own, yet together they exceed the limit. Who can reject the second line?

:::

## Draw the boundary around a business rule

An **aggregate** groups objects whose rules must hold together after a change. Its **aggregate root** is the entity that accepts operations from outside. Here `Order` controls all lines. Callers change the order through `AddLine` and `Confirm`. Ordinary Go structs and methods express these roles without registration or a required base type.

| Location | Bookstore model | Reason |
|---|---|---|
| Root | `Order` | Controls total copies, confirmation and version |
| Inside the root | Line ID, book ID and quantity | Any line can affect the order total |
| Another aggregate | `Book` | Title and availability change independently. Reference the book by ID |

## Reject oversized orders and edits after confirmation

Create `playground/aggregate/main.go` in the v0.9.0 development checkout. This standalone model keys each line by an ID unique within the order. One root version covers all changes.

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


- When 40 copies are rejected, the total stays at 60 and the version stays at 2. All checks finish before writing to the map. Callers outside the package cannot mutate it directly.
- Adding 39 copies advances the version to 3. Confirmation advances it to 4 and produces `OrderConfirmed`. Try calling `Confirm` before the first `AddLine` to see `ErrEmpty`.

## Save the whole order through a repository

The example declares the `OrderRepository` port. Infrastructure implements it. Application code performs the following steps in a [writable UOW](../data/unit-of-work.md).

1. `Load` the authorized root and all lines needed to enforce its rules. Capture the loaded version as `expected`.
2. Call methods on the root. This model advances the version on each successful change. `Advance(o.Version())` advances the local version only. It cannot detect a concurrent database write.
3. In one transaction, `Save` matches the original `expected` version, owner and order ID, then persists the final root version and lines. If one request advances from version 2 to 4, the update must still match 2. Return an error on conflict so the entire change rolls back.
4. After saving, enqueue the [domain event](domain-event.md) returned by `Confirm`. Tell the customer the order succeeded only after the UOW commits.

A separate write endpoint for line quantities could bypass the 99-copy limit. A screen may use a separate read model while the root retains control over writes.

Next, calculate a member discount with a [domain service](domain-service.md) and reproduce a stale order update with a [repository](repository.md).

See how `Order.Confirm` rejects repeated confirmations and protects the order version in [bookstore checkout](checkout.mdx).
