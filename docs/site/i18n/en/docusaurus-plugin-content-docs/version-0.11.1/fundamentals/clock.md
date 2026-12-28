---
title: Clock & Deterministic Time (Clock DI)
sidebar_label: Clock & Time
description: Use the zero-dependency kernel/clock interfaces, host built-in Singleton DI injection, and deterministic *clock.Fake to eliminate wall-clock coupling and flaky time-based tests.
---

:::tip[New in v0.7.1]
This page introduces the unified DI-injectable clock system (`kernel/clock`), host built-in Singleton injection, and `tools/archguard` anti-bypass enforcement added in **v0.7.1**.
:::

> **Where You Are in the Architecture**: `kernel/runtime (auto-registers built-in Clock Singleton) ->` **`[ kernel/clock: Clock / TimerClock / System() / *Fake ]`** `-> All Framework & Business Module Constructors -> tools/archguard (static anti-bypass)`
>
> **Recommended Prerequisite**: Read [Dependency Injection](dependency-injection.mdx) and [Architecture Guardrails (archguard)](../reference/archguard-and-anti-patterns.md).

## Why a Unified `kernel/clock`?

Enterprise systems depend heavily on time: JWT expiry, job leases, Outbox retry backoff, cron scheduling, rate limiting, cache TTLs, audit timestamps, and API key expiration. Calling `time.Now()`, `time.Sleep()`, or SQL `NOW()` directly inside modules causes three recurring failures:

1. **Slow, flaky tests**: Tests rely on real wall-clock waits (`time.Sleep(50ms)`) and tight timeouts that fail unpredictably under CI load.
2. **Untestable boundaries**: Advancing 30 days or jumping across DST transitions becomes impractical.
3. **Fragmented DI**: Ad-hoc `func() time.Time` callbacks cannot be resolved uniformly from the DI container or audited on replacement.

panGOlin solves this with **`kernel/clock`** (zero internal framework dependencies; stdlib `context`, `sync`, `time` only), built-in Runtime Singleton injection, and static bypass prevention in **`tools/archguard`**.

---

## Dual-Layer Interfaces: `Clock` & `TimerClock`

```go
package clock

import (
	"context"
	"time"
)

// Clock is the minimal single-method interface for components that only need timestamps.
type Clock interface {
	Now() time.Time
}

// TimerClock embeds Clock and adds controllable timers, tickers, and cancellable sleeps.
type TimerClock interface {
	Clock
	NewTimer(d time.Duration) Timer
	NewTicker(d time.Duration) Ticker
	AfterFunc(d time.Duration, fn func()) Timer
	Sleep(ctx context.Context, d time.Duration) error
}
```

| Symbol | Purpose | Notes |
|---|---|---|
| `clock.System()` | Production singleton | Zero-allocation default implementing both `Clock` and `TimerClock` |
| `clock.NewFake(start)` | Deterministic fake clock | Concurrency-safe; implements both `Clock` and `TimerClock` with chronological `Advance`, `Set`, `WaitForWaiters`, and DST jump helpers |
| `clock.NewSentinelFake()` | Wall-clock leak detector | Starts at `clock.SentinelTime` (`2099-01-01T00:00:00Z`) so any accidental fallback to real `time.Now()` stands out immediately by 70+ years |
| `clock.Func(fn)` | Function adapter | Adapts an existing `func() time.Time` closure to `clock.Clock` |
| `clock.Effective(clk)` / `clock.EffectiveTimer(clk)` | Nil-safe fallback | Guards against nil and typed-nil interfaces inside constructors accepting optional clocks |
| `clock.Since(clk, t)` / `clock.Until(clk, t)` | Elapsed / remaining time | Drop-in replacements for direct `time.Since` / `time.Until` |

---

## Automatic Runtime DI Injection (Zero `DependsOn` Boilerplate)

During `Start` and `StartRoot`, `kernel/runtime` automatically registers both `clock.Clock` and `clock.TimerClock` as **host built-in Singletons** (defaulting to `clock.System()`).

**Any module constructor can request `clock.Clock` or `clock.TimerClock` directly without adding boilerplate entries to `DependsOn()`**:

```go
package orders

import (
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

type Service struct {
	clk clock.Clock
}

// Constructors inject clock.Clock directly — Runtime resolves the host built-in Singleton automatically.
func NewService(clk clock.Clock) *Service {
	return &Service{clk: clock.Effective(clk)}
}

func (s *Service) ExpiresAt(ttl time.Duration) time.Time {
	return s.clk.Now().UTC().Add(ttl)
}

type Module struct{}

func (*Module) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "orders", Version: "1.0.0"}
}

func (*Module) Configure(b module.RootBuilder) error {
	return module.AddSingleton(b.Services(), NewService)
}
```

### Replacing the Clock in Composition or Tests

- **Root App composition**: Pass `app.WithClock(clk)` and `app.OnReady(...)` (backed by `runtime.Options{Clock: clk}`):
  ```go
  package orders_test

  import (
  	"context"
  	"testing"
  	"time"

  	"github.com/pangolin-framework/pangolin/kernel/app"
  	"github.com/pangolin-framework/pangolin/kernel/clock"
  	"github.com/pangolin-framework/pangolin/kernel/module"
  )

  type emptyRoot struct{}

  func (*emptyRoot) ModuleMetadata() module.Metadata {
  	return module.Metadata{Name: "root", Version: "0.1.0"}
  }

  func TestOrderExpiry(t *testing.T) {
  	fake := clock.NewSentinelFake() // 2099-01-01T00:00:00Z
  	ctx, cancel := context.WithCancel(t.Context())
  	defer cancel()
  	if err := app.Run(ctx, &emptyRoot{}, app.WithClock(fake), app.OnReady(cancel)); err != nil {
  		t.Fatalf("app.Run: %v", err)
  	}
  	fake.Advance(15 * time.Minute)
  }
  ```
- **Audited module-level replacement**: Modules cannot silently re-`Provide` or `Export` the built-in clock contracts. Explicit overrides use `b.Services().ReplaceContract(module.Contract[clock.Clock](), ..., "reason")` or `di.ReplaceClock(reg, clk, "reason")`, recorded in `ReplacementLog()`.

---

## Zero-`time.Sleep` Deterministic Tests with `*clock.Fake`

Calling `fake.Advance(d)` fires all pending `Timer`, `Ticker`, `AfterFunc`, and `Sleep` waiters in strict chronological order:

```go
package orders_test

import (
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

func TestDeterministicWait(t *testing.T) {
	fake := clock.NewSentinelFake()
	done := make(chan error, 1)
	go func() {
		done <- fake.Sleep(t.Context(), 10*time.Minute)
	}()
	// Synchronize until the background goroutine registers its timer (zero wall-clock sleep)
	if err := fake.WaitForWaiters(t.Context(), 1); err != nil {
		t.Fatalf("expected waiter: %v", err)
	}
	// Instantly fast-forward 10 minutes — completes in sub-millisecond wall time
	fake.Advance(10 * time.Minute)
	if err := <-done; err != nil {
		t.Fatalf("unexpected sleep error: %v", err)
	}
}
```

- **Why prefer `clock.NewSentinelFake()` (year 2099)?**
  If any code path or SQL query (`NOW()`) quietly falls back to the OS wall clock, timestamps land in the current year instead of `2099`, causing expiry and ordering assertions to fail immediately.

---

## Static Anti-Bypass Enforcement (`tools/archguard`)

`tools/archguard` enforces `EnforceClockDiscipline: true` (production code) and `EnforceTestClockDiscipline: true` (test code) directly in `go test ./...`, catching aliased `time` imports, function-value aliases, inline `clock.System()`, SQL wall-clock functions (`NOW()`, `CURRENT_TIMESTAMP`), and unannotated `time.Sleep` in tests. See [Architecture Guardrails (archguard)](../reference/archguard-and-anti-patterns.md) for the complete rule matrix and escape directives.
