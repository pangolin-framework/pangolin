---
title: Optional DI UUID (kernel/uid)
sidebar_label: Injectable UUID
description: Zero-dependency injectable UUIDv7/v4 generator and deterministic test fake following the kernel/clock DI pattern.
---

# Optional DI UUID (`kernel/uid`)

`github.com/pangolin-framework/pangolin/kernel/uid` provides an optional, zero-dependency UUID generator contract with monotonic **RFC 9562 UUIDv7**, random UUIDv4, and deterministic test fakes.

## Three Non-Splitting Rules

1. **Optional, not mandatory**: No `archguard` rule forces UUID usage; applications may use `uid.Generator`, `platform/sequence`, or custom string IDs.
2. **Existing module IDs unchanged**: Built-in modules keep their `<prefix>_<hex>` identifiers.
3. **Polymorphic IDs remain `string`**: Polymorphic target keys (such as `object_id`) remain `TEXT` / `VARCHAR(128)`.

## Core API & Built-In Host DI

- `type UUID [16]byte`: Big-endian storage implementing `Parse` / `MustParse`, `String()`, Text/JSON codecs, `sql.Scanner`, and `driver.Valuer`.
- `NewV7(clk clock.Clock)`: Monotonic RFC 9562 §5.7 UUIDv7 driven by `clock.Effective(clk)`.
- `NewV4()`: Pure `crypto/rand` RFC 9562 Version 4.
- `NewFake(seed ...UUID)` / `NewSequentialFake(prefix uint64)`: Deterministic test doubles.
- `kernel/runtime` and `kernel/app` (via `WithUID(gen)`) automatically register a default Singleton `uid.Generator` bound to the container's `ClockKey`.

```go
gen := uid.NewV7(clk)
id, err := gen.NewUUID()

// Deterministic fake in tests
fake := uid.NewSequentialFake(1)
app.Run(ctx, app.WithUID(fake))
```
