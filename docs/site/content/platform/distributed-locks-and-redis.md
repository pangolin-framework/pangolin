---
title: 分散式快取、鎖與 Redis Adapter
description: 泛型 Typed Cache、批次操作、顯式 Host Key、短期認證狀態原子儲存、分散式鎖與獨立 platform/cache/redis sub-module。
---

:::tip[New in v0.4.0]
`v0.4.0` 擴充 `platform/cache` 支援泛型 `Typed[T]`、顯式 `HostResource`、批次 `GetMany`/`SetMany` 與短期認證狀態 `EphemeralStore`；新增 `platform/lock`（Memory 與 PostgreSQL Advisory Lock）及獨立 Go sub-module `platform/cache/redis`。
:::

## 泛型快取、批次讀寫與顯式 Host Key

`platform/cache` 透過中立 `cache.Store` 介面解耦記憶體與 Redis 後端，並以 `cache.Typed[T]` 提供型別安全與 Stampede 防護：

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
	// 顯式 Host Key 不依賴租戶綁定，且與租戶鍵在結構上永不碰撞
	res := cache.HostResource("editions", "plan", "pro")
	return typed.Load(ctx, res, 5*time.Minute, func(context.Context) (PlanSummary, error) {
		return PlanSummary{Code: "pro", Quota: 1000}, nil
	})
}
```

## 短期認證狀態原子儲存（`EphemeralStore`）

登入 Challenge、Device Registration、Nonce 重放防護與節流計數共用 `cache.EphemeralStore`（`SetNX`、`GetAndDelete`、`CompareAndSwap`、`IncrementWindow`），單機使用 `cache.NewMemoryEphemeral`，多實例使用 `platform/cache/redis` 的 Lua 原子後端。

## 分散式鎖與 Fencing Token（`platform/lock`）

`platform/lock` 定義中立 `Locker` 與 `Lease` 介面，每次搶鎖回傳嚴格遞增的 `FencingToken()` 供下游儲存拒絕過期持有者，並提供 `AcquireWait` 與 `StartAutoRenew`：

- 單機開發與測試：`lock.NewMemory()`
- PostgreSQL 環境：`platform/lock/postgres`（每條 Lease 獨占一條 `*sql.Conn` 執行 `pg_try_advisory_lock`；預設 `FencingToken()` 僅為單實例原子遞增，**跨實例／重啟防過期寫入必須注入 `postgres.WithFencingSource(postgres.TableFencing(...))`**）
- Redis 多實例：`platform/cache/redis`（單一 Lua 腳本原子搶鎖＋遞增 Fencing Token，搭配 Cluster Hash Tag）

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

## 獨立 `platform/cache/redis` Sub-Module

為保持核心 `go.mod` 極簡，`github.com/redis/go-redis/v9` 完全隔離在 `platform/cache/redis` 獨立 Go sub-module 中，一次提供四種 Redis Lua 實作：`NewCache`、`NewEphemeralStore`、`NewLocker`、`NewRateLimitStore` 與 `NewLoginThrottleStore`：

```bash
go get github.com/pangolin-framework/pangolin/platform/cache/redis@v0.8.5
```
