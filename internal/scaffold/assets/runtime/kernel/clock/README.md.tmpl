# kernel/clock

`kernel/clock` is panGOlin Framework's zero-dependency injectable clock and controllable timer primitive (only Go stdlib `context`, `reflect`, `sort`, `sync`, and `time`).

## Contracts

- **`Clock`**: minimal 1-method interface (`Now() time.Time`) returning UTC timestamps.
- **`TimerClock`**: embeds `Clock` and adds `NewTimer`, `NewTicker`, `AfterFunc`, and context-aware `Sleep` for infrastructure loops (worker polling, lock renewal, keepalive, backoff).
- **`System()`**: singleton OS wall-clock `TimerClock`, wired automatically by `kernel/runtime` and `kernel/app` as a built-in DI singleton (overridable via `runtime.Options{Clock}`, `app.WithClock`, or explicit `Replace` with a recorded reason).
- **`Fake` (`NewFake` / `NewSentinelFake`)**: concurrency-safe deterministic virtual clock implementing both `Clock` and `TimerClock`, with `Advance`, `Set`, `WaitForWaiters`, and DST transition helpers.
- **`Effective` / `EffectiveTimer` / `Since` / `Until` / `Func` / `NowFunc`**: nil-safe helpers for standalone constructors and caller adapters.

## Anti-Bypass Enforcement

Direct calls to `time.Now`, `time.Since`, `time.Until`, `time.Sleep`, `time.NewTimer`, `time.NewTicker`, `time.After`, `time.AfterFunc`, inline `clock.System()` outside composition roots, and SQL wall-clock functions (`NOW()`, `CURRENT_TIMESTAMP`, `datetime('now')`) in DML queries are statically blocked by `tools/archguard` when `EnforceClockDiscipline` is enabled.
