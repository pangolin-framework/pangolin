---
title: Entity identity and lifecycle
sidebar_label: Entity
description: Model a bookstore order line, validate changes and detect stale versions while preserving identity.
---

:::tip[New in v0.9.0]

Two clerks open the same order line. One changes the quantity from 2 to 3 while the other still sees 2. How can the system recognize the same line and prevent a stale edit from overwriting the first change?

:::

## Decide what needs an identity

**An entity represents something you need to recognize across changes to its state.** The order ID and line ID together identify a line. A line on a different order has a separate identity even if both the book and the quantity match.

| Question | Example | Purpose |
|---|---|---|
| Which line? | `O-7`, `L-1` | Stable identity across edits |
| How many copies? | `3` | State changed through domain methods |
| Which revision did the clerk see? | `1` | Expected version used to detect stale edits |

The quantity itself is a good [Value Object](value-objects.md). The order can act as the [Aggregate Root](aggregate-root.md) to enforce rules across lines.

## Implement a line that rejects stale edits

Use the v0.9.0 development checkout and its Go toolchain. Create `playground/entity/main.go` at the repository root. This example runs in memory. The bookstore sets its own limit of 1 to 99 copies per line.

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


The first clerk updates version 1 successfully. The second submits version 1 again and receives `domain.ErrVersionConflict`. The zero quantity also fails. The original line still holds 3 copies at version 2.

The candidate replaces the original only after validation and the version check succeed. All fields here are values. A struct copy shares underlying data for slices, maps and pointers. Copy mutable contents explicitly or use [immutable collections](collections.md).

## From memory to the repository

1. Call `StampInitial()` for a new entity to start at 1. When loading an existing entity, retain the persisted ID and version. `domain.ValidateExpectedVersion` rejects zero and negative versions.
2. Two requests may load version 1 and both pass the in-memory check. The repository must match the authorized scope, identity and **original expected version** in the same update, and verify that exactly one row changed. Save the original version before advancing it.
3. On conflict, reload within the current authorization scope and let the user review the changes. When the line belongs to an aggregate, save through the root and protect cross-line rules with the root version.

Embedding `domain.Versioned` directly exposes the `domain.VersionedEntity` capability. This example keeps it private so the line controls version changes. For auditing or soft deletion, see `domain.Audited` and `domain.SoftDeletable` in [Entity-First](../data/entity-first.md).

See how `Line` distinguishes identically numbered lines in different orders in [bookstore checkout](checkout.mdx).
