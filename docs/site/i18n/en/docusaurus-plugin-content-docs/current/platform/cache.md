---
title: Multi-Tenant Cache & Ephemeral Store
sidebar_label: Cache & Ephemeral Store
description: Use an automatically tenant/scope-isolated cache with generic Typed[T], explicit HostResource, batch GetMany/SetMany, atomic EphemeralStore, TTL, concurrent load coalescing, and invalidation notifications.
---

> **Where you are in the architecture**: `Application / Platform Read Path` **`[ platform/cache (auto-scoped Keys + TTL + Load coalescing + Invalidation events) ]`**
>
> **Recommended prerequisites**: Run the [Layered Settings complete example](settings.mdx) (`go run ./platform-services`) first and observe the first line of output: `Tenant cache isolated: true`.

:::tip[New in v0.4.0]
`v0.4.0` extends `platform/cache` with the neutral `cache.Store` interface, generic `Typed[T]`, explicit `HostResource`, batch `GetMany`/`SetMany`, and atomic `EphemeralStore`. For the shared multi-instance Redis backend, see **[Redis Adapter](redis-adapter.md)**.
:::

## Why Can't Multi-Tenant Systems Just Use a Plain `map` or Hand-Concatenated Cache Keys?

In a multi-tenant Go application, assembling cache keys by hand (for example `fmt.Sprintf("book:%s", id)`) is almost guaranteed to cause a security incident sooner or later:
- Forgetting to include `tenant_id` or `scope_id` in the key -> Customer B reads Customer A's confidential data directly!
- Forgetting to include `principal` and `authority revision` in keys for permission-dependent queries -> revoked users keep hitting stale cache entries!
- Under high concurrency when an entry expires, 100 requests simultaneously stampede straight through to the database (Cache Stampede).

`platform/cache` eliminates all three issues by design.

---

## 1. Automatically Isolated Cache Key Structure

When creating a cache via `cache.NewMemory(application, version, capacity)`, specify the application name, data structure version, and maximum entry limit. Afterward, `Get`, `Set`, `Delete`, and `Load` only take a **trusted context** and `cache.Resource{Module, Kind, ID}`—the framework builds the full isolated key automatically:

```text
Standard resource key: application / version / tenant / scope_kind / scope_id / module / kind / id
Private=true (permission-sensitive result): also appends principal_kind / principal_id / authority_revision
```

- **Why doesn't `Resource` let you specify `TenantID` yourself?** Because Tenant and Scope are always derived automatically from the verified `context.Context`, completely preventing human omissions or mistakes.
- **Cache hit ≠ skipping authorization**: Any business operation must still perform the current Permission check before reading or returning cached results.

---

## 2. Concurrent Stampede Protection (`Load`) and Memory Safety

- **TTL must be greater than zero**: `Set` and `Load` reject zero or negative TTLs.
- **Copy-on-write safety and bounded capacity**: Memory Cache stores only byte copies (mutating the caller's slice afterward cannot corrupt the cache). When `capacity` is reached, the entry closest to expiration is evicted automatically.
- **Concurrent load coalescing**: With `Load(ctx, resource, ttl, loader)`, if multiple requests miss the same key concurrently, the framework invokes `loader` only once and shares the result across waiters (each waiter can still cancel its own wait independently via its `ctx`). If `loader` fails, neither errors nor empty values are written into the cache.

---

## 3. Invalidation Notifications and Consistency Boundaries

1. **Prevent stale loads from backfilling**: Calling `Delete` to remove a local cache entry also blocks any in-flight `loader` that started *before* `Delete`, preventing slow stale results from overwriting the freshly cleared entry.
2. **Cross-node invalidation notifications**: `NewMemory` can optionally inject a `Publisher` to emit invalidation events carrying `application`/`version`/full `Scope`. Receivers must first re-authorize that Scope using current service credentials before calling `Apply` (events for a different application, version, or Scope are rejected immediately; `Apply` clears all `principal`/`revision` variants under that resource without re-publishing).
3. **Cross-process reliability and multi-node boundaries**:
   - The Memory Adapter of `platform/cache` itself provides **no cross-process sharing or reliable delivery guarantees** (for reliable cross-process invalidation, pair it with [Outbox](../events/reliable-delivery.md); for shared multi-instance caching, use the isolated `platform/cache/redis` sub-module covered in **[Redis Adapter](redis-adapter.md)**).
   - A `cache.Delete` failure after database commit **does not roll back the business transaction**. For consistency-critical reads, add source version verification (as in [Settings](settings.mdx)) or query the source database directly.

---

## 4. Observability Metrics and Resource Cleanup

- Call `Stats()` to obtain `Hits`, `Misses`, `Loads`, `Coalesced`, `Invalidations`, and `Evictions` counters (without unbounded Tenant/Organization labels, preventing metric cardinality explosion).
- This service starts no background goroutines, so it requires no separate `Close()`; its lifecycle belongs to the assembling module that created it.

---

## 5. Typed Cache, Batch Reads/Writes & Explicit Host Keys

`platform/cache` decouples memory and Redis backends behind `cache.Store` with batch `GetMany`/`SetMany` support, while `cache.Typed[T]` provides type-safe serialization and singleflight stampede protection:

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/platform/cache"
)

type PlanSummary struct {
	Code  string `json:"code"`
	Quota int64  `json:"quota"`
}

func useTypedCache(ctx context.Context, store cache.Store) (PlanSummary, error) {
	typed, err := cache.NewTyped[PlanSummary](store)
	if err != nil {
		return PlanSummary{}, err
	}
	// Explicit Host keys require no tenant binding and are structurally disjoint from scoped keys.
	res := cache.HostResource("editions", "plan", "pro")
	return typed.Load(ctx, res, 5*time.Minute, func(context.Context) (PlanSummary, error) {
		return PlanSummary{Code: "pro", Quota: 1000}, nil
	})
}
```

---

## 6. Atomic Ephemeral Auth State (`EphemeralStore`)

Login challenges, device registrations, replay nonces, and window counters share `cache.EphemeralStore` (`SetNX`, `GetAndDelete`, `CompareAndSwap`, `IncrementWindow`) with identical Memory (`cache.NewMemoryEphemeral`) and Redis Lua (`platform/cache/redis`) implementations. See **[Redis Adapter](redis-adapter.md)** for multi-instance deployment.

---

## 7. Unified Cache Port & Host DI Injection (`kernel/cache`, v0.11.0)

`v0.11.0` introduces `kernel/cache` as the zero-internal-dependency unified cache port injected by the Host DI container (following the same pattern as `kernel/clock`):

- **Collision-free partitioned keys**: `kernel/cache.NewKey` and `HostKey` emit disjoint partition markers (`:t:` / `:h:`), escape colons, reject wildcard `*` characters, and `Encode` rejects unescaped `:` in `Key.ID`. Starting in **`v0.11.1`**, `Key` tracks host-global keys with an unexported `host bool` flag, allowing `partition == "host"` (matching default single-tenant `tenancy.DefaultHostTenantID`) while keeping `:t:host:` and `HostKey` (`:h:`) completely disjoint in equality, `Memory`, and request memoization (struct literal `Key{Partition: "host"}` cannot forge a host key).
- **Host assembly, constructor DI & startup guard**: `kernel/runtime` registers a bounded single-node `kernel/cache.Memory` singleton (O(log N) min-heap earliest-expiry eviction with zero persistent background sweeper goroutines; `Options.Normalize()` rejects negative values and conflicting flags while filling zero defaults, keeping `"pg"` unless `DisableKeyPrefix: true` or `cache.key_prefix=""`, and binds `cache.min_epoch_ttl` with shared `EffectiveEpochTTL` and `(Options).EffectiveEpochTTL` — `Options.MinEpochTTL` is consumed via `opts.EffectiveEpochTTL(...)` and does not automatically override independently constructed module cache instances). Framework modules use explicit constructor injection (`foundation` exposes `AppName`, `AppVersion`, and `ScopedCacheOptions` with `PANGOLIN_APP_NAME`/`PANGOLIN_APP_VERSION` fallbacks, exports `ScopedCache`, wraps policy grants with `policy.NewCachedGrantStore`, and wraps `tenancy.CachedAuthority` with `kcache.Nop()` for memo-only deduplication). Override via `app.WithCache(store)` and `app.WithCacheOptions(opts)`. Setting `cache.require_distributed=true` rejects startup before `StartupChecks` if the active backend is still `memory` or `nop`.
- **UOW-aware helpers & version-stamped reads**: `persistence/uow` provides `InWriteTransaction` (`true` for both `ReadWrite` roots and nested `ReadOnly` children), `AfterCommit`, `CacheReadThrough`, `CacheReadStamped` (paired with `kcache.LoadEpoch` `SetNX` convergence to block slow-reader poisoning), and `CacheInvalidateAfterCommit`. Invalidations execute only after the outermost commit (including nested savepoints).
- **Request-memo entrypoints & boundary clearing**: HTTP `Pipeline`, `Endpoints`, `platform/jobs.Worker`, and `events/inbox.Worker` install `kcache.WithRequestMemo` (reusing any active memo on `ctx`) so `tenancy.CachedAuthority` deduplicates within a request; root `ReadWrite` UOW admission applies transient `scope.WithLiveAuthority` (immediately cleared via `ClearLiveAuthority`) to bypass both memo and distributed caches; `uow.Detach` and `security/identity.Impersonate` clear any active memo.
- **Scoped bridge**: `platform/cache.NewScoped(store, appName, appVersion, opts...)` adapts an injected `kernel/cache.Store` (such as `platform/cache/redis.KernelCache`) into an auto-scoped `platform/cache.Store`, hashing `AuthorityRevision` with SHA-256, performing zero writes on cold `Private: true` `Get`/`GetMany` misses, and initializing resource-level `pver` only on writes with dynamic TTL `max(dataTTL*2, floor)` (default `24h`, overridable via `WithMinPrivateVersionTTL`, overflow-safe) for O(1) invalidation.
- **Cross-request admission boundary, optional TTLs & zero secrets**: `uow.CacheReadStamped` accepts `uow.WithEpochTTL`, and all 12 cached modules expose optional epoch/negative/cleanup/capacity controls (`i18n.NewManager` no longer swallows cache option errors). `Admit` and `CheckMembership` in `modules/organization` and `security/scope/hierarchy` bypass cross-request caching unless `AllowCrossRequestAdmitCache: true` is opted in; external updates to `pangolin_security.tenant_memberships` must call `tenancy.InvalidateTenantMembership` (otherwise TTL bounds staleness). `security/keyring` (version stamps only, local `gen` fence plus external `versionMatches`, zeroing key material on overwrite/eviction/clear), `modules/identity` (redacted snapshots plus `accsessver`, negative cache capped at 5s by default and overridable via `NegativeCacheTTL`), `platform/settings` (ciphertext only), and `persistence/tenantdb` (encrypted DSN only; custom `EnvelopeEncryptor` wrappers must forward `KeyRing()` or set `RouterConfig.KeyRing`, pairing with `keyring.WithCache` for zero DB reads and immediate revocation on warm pool hits) never expose plaintext secrets to shared caches.

### 7.1 Auth Cache Consistency & `Key` JSON Hardening (v0.12.0)

:::tip[New in v0.12.0]
Hardens Identity/API Key positive cache live checks, automatic epoch recovery queuing, and `kernel/cache.Key` JSON serialization safety.
:::

- **Live checks & self-healing invalidation**: Positive cache hits in Identity and API Key still run one lightweight live check (`SELECT 1`) against the store so revoked or rotated credentials are rejected immediately across instances even when a writer loses cache access. Wrappers that omit `AuthSnapshotValidator` or `KeySnapshotValidator` emit a startup warning and disable caching (direct store reads). If both epoch deletion and replacement fail, the instance queues missed keys (up to 4096) and temporarily bypasses the cache; once the backend recovers, `BypassOrRecover` single-flight flushes every pending epoch key and resumes cached reads automatically (bypassing permanently only if the pending cap is exceeded to bound memory).
- **`Key` JSON & `host` partition isolation**: JSON keys include `Host`; a zero `Key{}` marshals as `null` and top-level `null` unmarshals as a no-op to stay compatible with optional struct fields. Rebuild legacy keys with the ambiguous `host` partition from their original scope. Host-global keys and keys for a tenant named `host` can coexist; duplicate JSON fields and contradictory `Host` flags are rejected.
- **Inactive account recheck**: Identity rechecks cached inactive accounts against the store; reactivating an account does not restore revoked sessions.

## Next Steps

- **[Distributed Locks (`platform/lock`)](distributed-locks-and-redis.md)**: Learn `Locker`, `Lease`, fencing tokens, and PostgreSQL advisory locks.
- **[Redis Adapter](redis-adapter.md)**: Switch `Cache`, `EphemeralStore`, `Locker`, rate limiting, and login throttling to the shared Redis Lua backend.
- **[Persistent Background Jobs](jobs.md)**: Learn how to enqueue long-running tasks atomically in the same transaction as business writes and execute them reliably.
