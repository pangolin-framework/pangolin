---
title: Equality, nested values and immutable collections
sidebar_label: Collections & Equality
description: Define product code equality, look up bundles by value and validate nested fields.
---

:::tip[New in v0.9.0]

In one catalog, `pen` and `PEN` refer to the same product. Display names can change and another catalog may reuse a code. Decide which fields define equality so lookups and deduplication agree.

:::

## Choose the equality rule

`domain.Equal` requires the same concrete type and two valid values. It compares all data fields by default, applying each nested value's own rule. Override it with `EqualityComponents() []string` on a value receiver. Return one component per comparison field, in a stable order, with at least one component. Avoid time, locale settings and external lookups.

## Model a stationery kit

At the root of the v0.9.0 development checkout, create `playground/kit/main.go`. Packing order matters, so a `List` holds the contents. The entire kit is a `Dict` key for looking up the sales code.

```go
package main

import (
    "errors"
    "fmt"
    "strings"

    "github.com/pangolin-framework/pangolin/domain"
)

type SKU struct {
    domain.ValueObject
    catalog string
    code    string
    label   string
}

func (s SKU) Validate() error {
    if s.catalog == "" || s.code == "" || s.label == "" {
        return domain.Invalid
    }
    return nil
}

func (s SKU) EqualityComponents() []string {
    return []string{s.catalog, strings.ToUpper(s.code)}
}

type Kit struct {
    domain.ValueObject
    parts domain.List[SKU]
}

func (k Kit) Validate() error {
    if k.parts.Len() < 2 {
        return domain.Invalid
    }
    return nil
}

func must[T any](v T, err error) T {
    if err != nil {
        panic(err)
    }
    return v
}

func main() {
    old := SKU{catalog: "shop", code: "pen", label: "Blue"}
    fresh := SKU{catalog: "shop", code: "PEN", label: "Ocean"}
    pad := SKU{catalog: "shop", code: "pad", label: "A5"}
    sale := SKU{catalog: "shop", code: "kit", label: "Starter"}

    fmt.Println(domain.Equal(old, fresh), must(domain.Hash(old)) == must(domain.Hash(fresh)))
    unique := must(domain.NewSet(old, fresh))
    fmt.Println(unique.Len(), unique.Values()[0].label)

    base := must(domain.NewList(old))
    a := Kit{parts: must(base.Add(pad))}
    b := Kit{parts: must(domain.NewList(fresh, pad))}
    fmt.Println(base.Len(), a.parts.Len(), domain.Equal(a, b))

    entry := domain.Entry[Kit, SKU]{K: a, V: sale}
    index := must(domain.FromEntries(entry))
    found, ok := index.Get(b)
    fmt.Println(found.code, ok)
    _, err := domain.FromEntries(entry, domain.Entry[Kit, SKU]{K: b, V: sale})
    fmt.Println(errors.Is(err, domain.Duplicate))
}
```

The `Kit.parts` collection is private. Generate `NestedValues() []domain.Value` in the same package, then run the example. Nested accessors work even without `wire` tags.

```sh
go run ./cmd/pangolin vo -dir ./playground/kit
go run ./playground/kit
```

```text
true true
1 Blue
1 2 true
kit true
true
```


`Blue` belongs to the first item inserted. `Add` creates a two-item list while the original still has one item. Substituting `Ocean` still finds `kit`, but constructing a dictionary with both equivalent keys returns `domain.Duplicate`. Change the catalog of `fresh` to `outlet` and the two SKUs become distinct. The second kit lookup then fails.

## Choose a collection

| Purpose | Construct | Access and duplicates |
|---|---|---|
| Preserve order and repetitions | `domain.NewList` | `At`, `Values` and `Add` for a new list |
| Test membership | `domain.NewSet` | `Has`. Construction keeps the first equivalent value |
| Look up a value by another value | `domain.FromEntries` | `Get` returns the value and a presence flag. Duplicate keys fail |

Set and Dict equality ignores input order. Their iteration order is unspecified. Go's `==` and native maps ignore `EqualityComponents`. A Kit contains a collection and cannot be a native map key. Use `domain.Hash` only within one process. Matching hashes still require a full key comparison.

## Check nested values and diagnose errors

- `VO_CHILD` or `declare nested values` signals a missing accessor. Regenerate after adding or reordering fields. A handwritten `NestedValues` must return only child VOs and framework collections, in declaration order and unchanged. `domain.Check` verifies type, count and full content before recursive validation.
- ArchGuard's `VO_EQUAL` and `VO_MAP` flag native comparisons and map keys. Abstraction through `any` or generics can hide concrete types from static analysis. Test case differences, catalog boundaries, order and duplicate keys.

The label still needs validation and may need publishing even though equality ignores it. Next, [declare event fields and versions](../data/value-objects.md).
