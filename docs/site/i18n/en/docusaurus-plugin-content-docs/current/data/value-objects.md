---
title: Capture an order price with a Value Object
sidebar_label: Money and versioned codecs
description: Build immutable money values, compare them and generate versioned event codecs.
---

:::tip[New in v0.9.0]

A product can change price tomorrow. Today's receipt must still show the price at checkout. Copy the amount and currency from the entity into an immutable value before queuing an event.

:::

If you are new to this topic, start with [Value Object basics](../domain/value-objects.md).

## Build a validated money value

Create `model/money.go` at the root of the v0.9.0 development checkout. Embed `domain.ValueObject` directly as the first field and keep the data private. Validate each instance so zero cents is valid but an empty currency is rejected.

```go
package example

import "github.com/pangolin-framework/pangolin/domain"

type Money struct {
    domain.ValueObject
    cents    int64  `wire:"cents"`
    currency string `wire:"currency"`
    label    string `wire:"label" since:"2"`
}

func NewMoney(cents int64, currency, label string) (Money, error) {
    m := Money{cents: cents, currency: currency, label: label}
    if err := domain.Check(m); err != nil {
        return Money{}, err
    }
    return m, nil
}

func (m Money) Validate() error {
    if m.cents < 0 || m.currency != "USD" {
        return domain.Invalid
    }
    return nil
}

func (m Money) Cents() int64 { return m.cents }
```

## Generate and check both versions

Run these commands from the v0.9.0 development checkout root. The first writes `model/zz_pangolin_vo.gen.go`. The second only checks for missing or stale output. With a matching CLI installed, replace `go run ./cmd/pangolin` with `pangolin`.

```sh
go run ./cmd/pangolin vo -dir ./model -versions 2
go run ./cmd/pangolin vo -dir ./model -versions 2 -check
```

After `NewMoney(0, "USD", "Gift")` succeeds, call these methods on the returned value.

| Method | JSON |
|---|---|
| `EncodeV1()` | `{"cents":0,"currency":"USD"}` |
| `EncodeV2()` | `{"cents":0,"currency":"USD","label":"Gift"}` |

Pass the encoded bytes as `json.RawMessage` to `distributed.NewEnvelope` with the matching schema version. The registry's `Validate` function can call `ReadV1` or `ReadV2` on a temporary `Money`. Passing a VO directly returns `ErrSchemaUnsupported`. See [event contracts](../events/integration-events.mdx).

## Test version changes and rejected input

Save the test as `model/money_test.go`. Read V1 into a fresh value, then verify that a V2 payload missing `label` cannot overwrite the original. Comparing the exact encoded fields catches accidental renames and additions.

```go title="model/money_test.go"
package example

import "testing"

func TestMoneyVersions(t *testing.T) {
    gift, err := NewMoney(0, "USD", "Gift")
    if err != nil {
        t.Fatal(err)
    }
    v1, err := gift.EncodeV1()
    if err != nil || string(v1) != `{"cents":0,"currency":"USD"}` {
        t.Fatalf("V1: %s %v", v1, err)
    }
    var previous Money
    if err := previous.ReadV1(v1); err != nil {
        t.Fatal(err)
    }
    if previous.Cents() != 0 || previous.currency != "USD" || previous.label != "" {
        t.Fatal("incorrect V1 defaults")
    }
    if err := gift.ReadV2(v1); err == nil {
        t.Fatal("missing V2 label accepted")
    }
    v2, err := gift.EncodeV2()
    if err != nil || string(v2) != `{"cents":0,"currency":"USD","label":"Gift"}` {
        t.Fatalf("original value changed: %s %v", v2, err)
    }
}
```

```sh
go test -v ./model -run TestMoneyVersions
```

After `PASS`, remove `since:"2"` from the `label` tag, regenerate and run the test again. The field now appears in V1 too, so the first format check fails. Restore the tag and regenerate after this exercise.

## Preserve published formats

- Tag only fields intended for publication. `since` and `until` specify inclusive positive version numbers. New fields have their Go zero values when reading older versions. Use an explicit upgrade when another default is required.
- A missing V2 `label`, duplicate key or invalid Unicode causes `ReadV2` to fail and preserve the receiver. If two Dict keys collapse into one on downgrade, encoding fails. Define an explicit business conversion for that case.

## Equal values can still need a new event

By default, `domain.Equal` compares all value fields of the same concrete type. If only currency and cents matter, implement `EqualityComponents() []string` on a value receiver returning the currency and decimal cents. A new `label` can then change the V2 payload while the amounts remain equal. Verify entity projections and event fields individually. Always store content changes even if `Equal` returns true.

`domain.NewList` keeps order. `domain.NewSet` keeps the first equivalent value. `domain.FromEntries` accepts keys containing collections and rejects duplicates. Both Set and Dict reject duplicates on decode. Native `==` and `map` ignore custom equality. Use `domain.Hash` only within a process.
