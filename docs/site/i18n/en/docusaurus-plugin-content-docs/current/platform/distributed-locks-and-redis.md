---
title: Distributed Locks & Fencing Tokens (platform/lock)
sidebar_label: Distributed Locks
description: Neutral Locker and Lease interfaces, strictly monotonic fencing tokens, AcquireWait, StartAutoRenew, and Memory plus PostgreSQL advisory lock (platform/lock/postgres) backends.
---

> **Related pages**: `cache.Typed[T]`, `HostResource`, and `EphemeralStore` now live on **[Cache & Ephemeral Store](cache.md)**. The isolated `platform/cache/redis` sub-module (including Redis locking) is documented on **[Redis Adapter](redis-adapter.md)**.

:::tip[New in v0.4.0]
`v0.4.0` adds `platform/lock` (Memory and PostgreSQL advisory lock `platform/lock/postgres`) with a unified `Locker`, `Lease`, and fencing token contract across backends.
:::

## Distributed Locks & Fencing Tokens (`platform/lock`)

`platform/lock` defines neutral `Locker` and `Lease` ports returning strictly monotonic `FencingToken()` values, plus `AcquireWait` and `StartAutoRenew`:

- Single-node / tests: `lock.NewMemory()`
- PostgreSQL: `platform/lock/postgres` (dedicated `*sql.Conn` per lease with `pg_try_advisory_lock`; the default `FencingToken()` counter is per-instance only — **multi-node/restart stale-write protection MUST inject `postgres.WithFencingSource(postgres.TableFencing(...))`**)
- Redis cluster/multi-instance: `platform/cache/redis` (atomic Lua acquire + monotonic fencing counter with Cluster hash tags; see **[Redis Adapter](redis-adapter.md)**)

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/platform/lock"
)

func runExclusive(ctx context.Context, locker lock.Locker) error {
	lease, err := lock.AcquireWait(ctx, locker, "billing:reconcile", 30*time.Second)
	if err != nil {
		return err
	}
	defer lease.Release(context.WithoutCancel(ctx))
	stop, _ := lock.StartAutoRenew(ctx, lease, 30*time.Second, 10*time.Second)
	defer stop()
	_ = lease.FencingToken()
	return nil
}
```

## Next Steps

- **[Redis Adapter](redis-adapter.md)**: Enable multi-instance Redis locking, caching, ephemeral state, and rate limiting via the isolated `platform/cache/redis` sub-module.
- **[Cache & Ephemeral Store](cache.md)**: Explore tenant-isolated caching, `Typed[T]`, `HostResource`, and `EphemeralStore`.
