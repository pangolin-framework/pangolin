---
title: Decide a member discount with a Domain Service
sidebar_label: Domain Service
description: Combine order and membership facts to calculate a discount and separate domain decisions from application orchestration.
---

:::tip[New in v0.9.0]

The bookstore offers active members NT$100 off a single order of NT$1,000 or more. The order knows the subtotal and the membership knows its status. Who decides whether the order qualifies?

:::

## When do you need a domain service?

**A domain service expresses a decision in business terms.** It is useful when a rule needs information from several aggregates and no single aggregate naturally owns the whole rule. Here `DiscountPolicy.Quote` answers “How much discount does this member qualify for?”

| Question | Responsibility |
|---|---|
| Can the price still change after confirmation? | [Order aggregate root](aggregate-root.md) |
| Do membership status and subtotal qualify for the promotion? | Domain service |
| Who may act, and when should the transaction load, calculate and save? | The application service coordinates authorization and the transaction |
| How do we load and save within the current tenant and owner scope? | [Repository](repository.md) |

A rule that locks a confirmed order belongs on `Order` itself. When cart previews and checkout both need the membership discount, both entry points can call the same `Quote` method.

## Implement a stateless discount policy

Create `playground/pricing/main.go` at the root of the v0.9.0 development checkout. This example uses only the Go standard library. Both inputs are values taken from authorized order and membership records. Amounts are whole Taiwan dollars. Each call depends only on its inputs.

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

**Handle a zero discount and invalid input separately.** Charging full price is valid for an inactive member or a subtotal of 999. A membership from another customer indicates inconsistent data and checkout must stop. Identity is checked first, so the last example returns an error even though the membership is inactive.

## Use the policy at checkout

1. The application service checks permissions and loads the order in a [writable unit of work](../data/unit-of-work.md). Look up membership using the customer ID on the order. Use a local repository within the module or the membership module's public query interface across modules.
2. Call `Quote` on the server with current data. A preview can display the estimate. Recalculate at checkout so a client-supplied discount, membership flag or old quote cannot determine the amount due.
3. Let the order root check its state and the amount. Save through the [repository](repository.md) using the loaded version and enqueue any [domain events](domain-event.md). A version conflict requires reloading and reassessing the discount.

`DiscountPolicy` is an ordinary Go type with no required base type or global registration. For a time-limited offer, pass in the evaluation time and test just before opening, at opening and at expiry. A one-use offer also needs a unique constraint or an atomic reservation to prevent concurrent redemptions. A quote alone reserves nothing.

See how [bookstore checkout](checkout.mdx) looks up membership in the application layer so `DiscountPolicy` can focus on discounts.
