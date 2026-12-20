---
title: Designing and using Value Objects
sidebar_label: Value Object basics
description: Learn when to model an entity or a value object and how to create, validate and replace immutable values in Go.
---

:::tip[New in v0.9.0]

A customer changes an order from two items to three. It is still the same order, but the quantity has changed. This distinction guides the design of both types.

:::

## Which concepts need an identity?

The domain layer expresses rules in business terms. A quantity type can enforce 1 to 99 units per line. The [order aggregate root](aggregate-root.md) checks that all lines together stay within 99 units. HTTP requests, jobs and event handlers can share these rules.

| Question | Entity | Value Object (VO) |
|---|---|---|
| How do you recognize it? | A stable identity such as an order ID | Its concrete type and meaningful values |
| What changes? | State changes while identity persists | A validated new value replaces the old one |
| Are matching values interchangeable? | Identical orders can have different IDs | Two quantities of 2 are interchangeable |

The same concept can play both roles. An address book entry with its own edit history can be an entity. The address captured on an order is a good value object. Moving house then leaves past orders unchanged.

## Build a Quantity

Use the v0.9.0 development source containing `domain.ValueObject` and the Go toolchain specified by the project. From the repository root, create `playground/quantity/main.go`. An existing Go module using the same framework version also works. No database or CLI is required.

```go
package main

import (
    "errors"
    "fmt"

    "github.com/pangolin-framework/pangolin/domain"
)

var ErrQuantity = errors.New("quantity must be between 1 and 99")

type Quantity struct {
    domain.ValueObject
    units int
}

func NewQuantity(n int) (Quantity, error) {
    q := Quantity{units: n}
    if err := domain.Check(q); err != nil {
        return Quantity{}, err
    }
    return q, nil
}

func (q Quantity) Validate() error {
    if q.units < 1 || q.units > 99 {
        return ErrQuantity
    }
    return nil
}

func (q Quantity) Units() int { return q.units }

func (q Quantity) Add(other Quantity) (Quantity, error) {
    if err := domain.Check(q); err != nil {
        return Quantity{}, err
    }
    if err := domain.Check(other); err != nil {
        return Quantity{}, err
    }
    return NewQuantity(q.units + other.units)
}

func main() {
    two, err := NewQuantity(2)
    if err != nil {
        panic(err)
    }
    one, err := NewQuantity(1)
    if err != nil {
        panic(err)
    }
    three, err := two.Add(one)
    if err != nil {
        panic(err)
    }
    fmt.Println(two.Units(), three.Units(), domain.Equal(two, three))
    _, err = NewQuantity(100)
    fmt.Println(errors.Is(err, ErrQuantity))
    fmt.Println(errors.Is(domain.Check(Quantity{}), ErrQuantity))
}
```

```sh
go run ./playground/quantity
```

```text
2 3 false
true
true
```


The first line shows that `Add` keeps the original 2 and returns a new 3. The next two lines confirm rejection of both 100 and the Go zero value. Try replacing 2 with 99. Both inputs are valid individually, but `NewQuantity` checks their sum and returns `ErrQuantity`.

## How the framework checks immutability

1. **Type structure.** Embed the stateless `domain.ValueObject` as the first field of a named struct. Add at least one private field using booleans, strings, signed or unsigned integers excluding `uintptr`, valid child VOs or framework collections. Pointers, ordinary slices, maps, floating-point fields and arbitrary structs are rejected. Represent money in integer minor units.
2. **Automatic certification.** The first `domain.Check(q)` analyzes and caches the type information without registration. To check the structure up front, use `domain.Certify(reflect.TypeFor[Quantity]())`. Pass `q` by value. Passing `&q` fails validation.
3. **Instance validation.** Implement `Validate() error` on a value receiver for business rules. Every `domain.Check` validates the actual value, including nested fields. Go permits constructing zero values outside your constructor, so check incoming values at package boundaries too. Use `errors.Is` to distinguish `domain.Invalid` from your own errors.

Code in the same Go package can still write private fields. Keep values and constructors in a small domain package. Expose getters and operations returning new values, and omit in-place setters.

## Three practical examples

- [Product codes, nested VOs and collections](collections.md) — Define equality and handle case and duplicate keys.
- [Capture a price with Money](../data/value-objects.md) — Generate two JSON formats and preserve older data.
- [Create an event snapshot from an entity](snapshots.md) — Observe values and events across a savepoint rollback.

See how [bookstore checkout](checkout.mdx) validates `Quantity` when restoring an order from storage.
