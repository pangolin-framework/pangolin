---
title: 分散式鎖與 Fencing Token（platform/lock）
sidebar_label: 分散式鎖
description: 中立 Locker 與 Lease 介面、單調遞增 Fencing Token、AcquireWait、StartAutoRenew，以及 Memory 與 PostgreSQL Advisory Lock（platform/lock/postgres）後端。
---

> **相關頁面**：`cache.Typed[T]`、`HostResource` 與 `EphemeralStore` 已收斂至 **[快取與短期狀態](cache.md)**；獨立 `platform/cache/redis` 子模組（含 Redis 分散式鎖）請見 **[Redis Adapter](redis-adapter.md)**。

:::tip[New in v0.4.0]
`v0.4.0` 新增 `platform/lock`（Memory 與 PostgreSQL Advisory Lock `platform/lock/postgres`），提供跨後端一致的 `Locker`、`Lease` 與 Fencing Token 契約。
:::

## 分散式鎖與 Fencing Token（`platform/lock`）

`platform/lock` 定義中立 `Locker` 與 `Lease` 介面，每次搶鎖回傳嚴格遞增的 `FencingToken()` 供下游儲存拒絕過期持有者，並提供 `AcquireWait` 與 `StartAutoRenew`：

- 單機開發與測試：`lock.NewMemory()`
- PostgreSQL 環境：`platform/lock/postgres`（每條 Lease 獨占一條 `*sql.Conn` 執行 `pg_try_advisory_lock`；預設 `FencingToken()` 僅為單實例原子遞增，**跨實例／重啟防過期寫入必須注入 `postgres.WithFencingSource(postgres.TableFencing(...))`**）
- Redis 多實例：`platform/cache/redis`（單一 Lua 腳本原子搶鎖＋遞增 Fencing Token，搭配 Cluster Hash Tag；見 **[Redis Adapter](redis-adapter.md)**）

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

## 下一步

- **[Redis Adapter](redis-adapter.md)**：透過獨立 `platform/cache/redis` 子模組啟用多實例 Redis 鎖、快取、短期狀態與限流。
- **[快取與短期狀態](cache.md)**：了解多租戶隔離快取、`Typed[T]`、`HostResource` 與 `EphemeralStore`。
