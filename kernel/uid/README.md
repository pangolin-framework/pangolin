# `kernel/uid`

Optional, zero-extra-dependency injectable UUID value type, RFC 9562 generators (`NewV7`, `NewV4`), and deterministic test fakes (`NewFake`, `NewSequentialFake`).

## Responsibility

- Provides a canonical big-endian `UUID` (`[16]byte`) with strict parsing, `encoding.Text*`, `encoding/json`, and `database/sql` (`driver.Valuer` / `sql.Scanner`) support compatible across PostgreSQL, MySQL, and SQLite.
- Provides `Generator` (`NewUUID() (UUID, error)`), `Func`, `Effective`, `MustNew`, and `NewString`.
- Provides monotonic RFC 9562 §5.7 `NewV7(clk clock.Clock)` driven by `kernel/clock` to avoid random B-Tree page splits and keep timestamp prefixes deterministic in tests.
- Automatically registered as a built-in Singleton by `kernel/runtime` and `kernel/app` (`di.UIDGeneratorKey`), matching `module.Contract[uid.Generator]()`.

## Public API & Wiring

- `runtime.Options{UID: fakeGen}` or `app.WithUID(fakeGen)` overrides the built-in generator for the entire host.
- When omitted, the host resolves `di.ClockKey` and constructs `uid.NewV7(clk)`.
- Individual modules may also call `di.ReplaceUIDGenerator` during configuration if needed.

## Explicit Boundaries

- **Opt-in only**: Unlike `kernel/clock`, `tools/archguard` does **not** enforce `kernel/uid` usage.
- Existing framework `<prefix>_<hex>` identifiers remain unchanged.
- Polymorphic `object_id` columns across collaboration modules remain `string`.

## Tests

```powershell
go test -race -count=1 ./kernel/uid/... ./kernel/di/... ./kernel/runtime/... ./kernel/app/...
```
