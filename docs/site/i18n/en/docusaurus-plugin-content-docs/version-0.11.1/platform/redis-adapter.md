---
title: Redis Adapter (platform/cache/redis)
sidebar_label: Redis Adapter
description: Isolated Go sub-module encapsulating go-redis/v9 to provide atomic Lua Redis backends for Cache, EphemeralStore, Locker, RateLimitStore, and LoginThrottleStore.
---

:::tip[New in v0.4.0]
`platform/cache/redis` is an independent Go sub-module that isolates `github.com/redis/go-redis/v9` outside the root `go.mod`, so applications only pull it in when deploying multi-instance Redis backends.
:::

## Installing the Sub-Module

```bash
go get github.com/pangolin-framework/pangolin/platform/cache/redis@v0.11.1
```

## Included Redis Lua Backends

To keep the root `go.mod` minimal, `platform/cache/redis` provides five shared Redis Lua implementations behind the same interfaces used for single-node deployments:

| Constructor | Backing Port / Purpose | Related Documentation |
|---|---|---|
| `NewKernelCache` / `Module` | Multi-instance shared `kernel/cache.Store` / `SetNXStore` (ref-counted singleflight; `runFlight` writes via `SetNX` and cleans up via `Del` if `Delete` raced) replacing the host's built-in DI singleton via audited `b.Replace`; preserves host `di.CacheOptionsKey` and inherits `KeyPrefix` unless `WithPrefix` was explicitly passed (including `WithPrefix("")`; also exports `platform/cache.NewScoped` forwarding `ScopedOptions` when `AppName` and `AppVersion` are set) | [Cache & Ephemeral Store](cache.md) |
| `NewCache` | Multi-instance shared `cache.Store` (auto-scoped keys and explicit `HostResource`) | [Cache & Ephemeral Store](cache.md) |
| `NewEphemeralStore` | Atomic auth state `cache.EphemeralStore` (`SetNX`, `GetAndDelete`, `CompareAndSwap`, `IncrementWindow`) | [Cache & Ephemeral Store](cache.md) |
| `NewLocker` | Single Lua script for atomic lock acquire + monotonic fencing counter with Cluster hash tags | [Distributed Locks](distributed-locks-and-redis.md) |
| `NewRateLimitStore` | Multi-instance shared `RateLimitStore` backend | [Rate Limiting & Login Throttling](rate-limiting.md) |
| `NewLoginThrottleStore` | Multi-instance shared `LoginThrottleStore` backend | [Rate Limiting & Login Throttling](rate-limiting.md) |

## Next Steps

- **[Cache & Ephemeral Store](cache.md)**: Learn how to use `cache.Store`, `Typed[T]`, `HostResource`, and `EphemeralStore`.
- **[Distributed Locks](distributed-locks-and-redis.md)**: Compare Memory, PostgreSQL advisory locks, and Redis locking fencing guarantees.
- **[Rate Limiting & Login Throttling](rate-limiting.md)**: Configure HTTP rate limits and login brute-force throttling.
