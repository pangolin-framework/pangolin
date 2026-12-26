# platform/cache/redis

Independent Go sub-module isolating `github.com/redis/go-redis/v9` from the core panGOlin `go.mod`.

Provides Redis-backed adapters using atomic Lua scripts and Cluster-compatible hash tags:
- `KernelCache` (`NewKernelCache`) & `Module`: implements `kernel/cache.Store` and `SetNXStore` with ref-counted singleflight `Load` (`runFlight` writes via `SetNX` so slow loads never overwrite concurrent `Set`, and issues a cleanup `Del` if a concurrent `Delete` raced with `SetNX`), replacing the host's built-in DI cache singleton via audited `b.Replace` while preserving host `di.CacheOptionsKey` and inheriting its `KeyPrefix` unless `WithPrefix` was explicitly passed (including explicit `WithPrefix("")`; optionally exporting a `platform/cache.NewScoped` wrapper forwarding `ScopedOptions` when `AppName` and `AppVersion` are configured)
- `Cache`: implements `platform/cache.Store` (tenant/scope/host keys, `MGET`/`MSET`, singleflight stampede protection)
- `EphemeralStore`: implements `platform/cache.EphemeralStore` (challenges, device registrations, nonces, window counters)
- `Locker`: implements `platform/lock.Locker` (atomic acquire + monotonic fencing token, owner-checked renew & release)
- `RateLimitStore` & `LoginThrottleStore`: implement `platform/ratelimit.Store` and `platform/ratelimit.LoginThrottleStore`
