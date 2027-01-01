---
title: Public Integration Test Harness (pangolintest)
sidebar_label: Testing Harness
description: Zero-boilerplate public test harness running real SQLite, Goose migrations, UOW, identity.Pipeline, and GrantAuthorizer.
---

# Public Integration Test Harness (`pangolintest`)

`github.com/pangolin-framework/pangolin/pangolintest` replaces hand-rolled no-op test stubs with a real panGOlin stack usable by any downstream Go module.

## Real Components Wired Automatically

- **Real SQLite (`MaxOpen: 4`)**: Temporary file DB by default (override via `Options.Database` or `Options.SQLDB`).
- **Real Goose Migrations**: Applies `tenancy`, `scope`, `audit`, `events`, and `idempotency` plus optional `Options.Migrations` / `Options.MigrationFS`.
- **Real UOW, Identity, Scope & Policy**: Wires `uow.UnitOfWorkManager`, `identity.Pipeline`, `scope.Registry` (`tenant`, `org.enterprise`, `org.organization`, plus custom `Options.ScopeKinds`), `policy.MemoryGrantStore`, and `policy.GrantAuthorizer`.
- **Deterministic Clock & UID**: Defaults to `clock.NewSentinelFake()` and `uid.NewSequentialFake(1)`.
- **Optional Root Modules**: Starts `Options.Modules` via `runtime.StartRoot` with bounded `Stop` in `t.Cleanup`.

## Helper Methods

- `ContextAs(t, ActorSpec{...})`: Installs identity, grants/denies/roles, optional `APIKeyCeiling` or anonymous principal, and binds `ScopeRef`.
- `BearerFor(t, actor)` + `Endpoints(overrides...)`: Builds real `*transport/http.Endpoints`.
- `CallHTTP(t, handler, method, target, body, headers...)`: Dispatches HTTP requests and decodes RFC 9457 `Problem` bodies automatically.
- `AuditRecords(t)` / `OutboxEnvelopes(t)`: Inspect persisted audit and outbox rows directly from SQL.

```go
h := pangolintest.New(t, pangolintest.Options{
    Permissions: []policy.PermissionDefinition{{Code: "items.write", Group: "items"}},
})
ctx := h.ContextAs(t, pangolintest.ActorSpec{
    PrincipalID: "alice",
    TenantID:    "t1",
    Grants:      []string{"items.write"},
})
```
