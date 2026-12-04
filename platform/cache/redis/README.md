# platform/cache/redis

Independent Go sub-module isolating `github.com/redis/go-redis/v9` from the core panGOlin `go.mod`.

Provides four Redis-backed adapters using atomic Lua scripts and Cluster-compatible hash tags:
- `Cache`: implements `platform/cache.Store` (tenant/scope/host keys, `MGET`/`MSET`, singleflight stampede protection)
- `EphemeralStore`: implements `platform/cache.EphemeralStore` (challenges, device registrations, nonces, window counters)
- `Locker`: implements `platform/lock.Locker` (atomic acquire + monotonic fencing token, owner-checked renew & release)
- `RateLimitStore` & `LoginThrottleStore`: implement `platform/ratelimit.Store` and `platform/ratelimit.LoginThrottleStore`
