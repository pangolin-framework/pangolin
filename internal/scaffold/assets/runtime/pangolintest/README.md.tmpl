# `pangolintest`

`pangolintest` is the public integration test harness for panGOlin applications and modules.

## What It Provides

- **Real SQLite + real Goose migrations**: Opens a temporary file-backed SQLite database (`MaxOpen: 4`) unless `Options.Database` or `Options.SQLDB` is supplied, and runs core framework migrations (`tenancy`, `scope`, `audit`, `events`, `idempotency`) plus any caller `Options.Migrations` / `Options.MigrationFS`.
- **Real transaction, identity, scope, and policy stack**: Wires `uow.UnitOfWorkManager`, `identity.Pipeline`, `scope.Registry` (with `tenant`, `org.enterprise`, `org.organization`, plus custom `Options.ScopeKinds`), `policy.MemoryGrantStore`, and `policy.GrantAuthorizer`.
- **Deterministic `Clock` and `UID`**: Defaults to `clock.NewSentinelFake()` and `uid.NewSequentialFake(1)` (overridable via `Options.Clock` and `Options.UID`).
- **Optional root-module composition**: When `Options.Modules` is non-empty, boots modules via `runtime.StartRoot` and registers bounded `Stop` cleanup on `t.Cleanup`.
- **HTTP and verification helpers**:
  - `ContextAs(t, actor)`: installs identity, seeds roles/grants/denies, and binds the exact `ScopeRef` (including `APIKeyCeiling` and opt-in `PrincipalAnonymous`).
  - `BearerFor(t, actor)` + `Endpoints(overrides...)`: builds real `*transport/http.Endpoints`.
  - `CallHTTP(t, handler, method, target, body, headers...)`: dispatches via `httptest.ResponseRecorder` and parses RFC 9457 `Problem` responses automatically.
  - `AuditRecords(t)` and `OutboxEnvelopes(t)`: inspect committed rows directly from SQL.

## Usage

```go
h := pangolintest.New(t, pangolintest.Options{
    Permissions: []policy.PermissionDefinition{
        {Code: "items.write", Group: "items"},
    },
})
ctx := h.ContextAs(t, pangolintest.ActorSpec{
    PrincipalID: "alice",
    TenantID:    "t1",
    Grants:      []string{"items.write"},
})
```
