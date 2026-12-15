---
title: Distributed Cache, Locks & Redis Adapter
description: Typed Cache, batch GetMany/SetMany, explicit Host Keys, atomic EphemeralStore, distributed locking with fencing tokens, and the isolated platform/cache/redis sub-module.
---

:::tip[New in v0.4.0]
`v0.4.0` extends `platform/cache` with generic `Typed[T]`, explicit `HostResource`, batch `GetMany`/`SetMany`, and atomic `EphemeralStore`; adds `platform/lock` (Memory + PostgreSQL Advisory Lock) and the independent Go sub-module `platform/cache/redis`.
:::

## Typed Cache, Batch Reads/Writes & Explicit Host Keys

`platform/cache` decouples memory and Redis backends behind `cache.Store`, while `cache.Typed[T]` provides type-safe serialization and singleflight stampede protection:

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

## Atomic Ephemeral Auth State (`EphemeralStore`)

Login challenges, device registrations, replay nonces, and window counters share `cache.EphemeralStore` (`SetNX`, `GetAndDelete`, `CompareAndSwap`, `IncrementWindow`) with identical Memory (`cache.NewMemoryEphemeral`) and Redis Lua (`platform/cache/redis`) implementations.

## Distributed Locks & Fencing Tokens (`platform/lock`)

`platform/lock` defines neutral `Locker` and `Lease` ports returning strictly monotonic `FencingToken()` values, plus `AcquireWait` and `StartAutoRenew`:

- Single-node / tests: `lock.NewMemory()`
- PostgreSQL: `platform/lock/postgres` (dedicated `*sql.Conn` per lease with `pg_try_advisory_lock`; the default `FencingToken()` counter is per-instance only — **multi-node/restart stale-write protection MUST inject `postgres.WithFencingSource(postgres.TableFencing(...))`**)
- Redis cluster/multi-instance: `platform/cache/redis` (atomic Lua acquire + monotonic fencing counter with Cluster hash tags)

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

## Isolated `platform/cache/redis` Sub-Module

To keep the root `go.mod` minimal, `github.com/redis/go-redis/v9` is isolated in `platform/cache/redis`, providing `NewCache`, `NewEphemeralStore`, `NewLocker`, `NewRateLimitStore`, and `NewLoginThrottleStore`:

```bash
go get github.com/pangolin-framework/pangolin/platform/cache/redis@v0.8.2
```
