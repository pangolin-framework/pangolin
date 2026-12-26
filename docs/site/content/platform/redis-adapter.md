---
title: Redis Adapter（platform/cache/redis）
sidebar_label: Redis Adapter
description: 隔離 go-redis/v9 的獨立 Go sub-module，一次提供多實例 Redis Cache、EphemeralStore、Locker、RateLimitStore 與 LoginThrottleStore 的 Lua 原子後端。
---

:::tip[New in v0.4.0]
`platform/cache/redis` 為獨立 Go sub-module，將 `github.com/redis/go-redis/v9` 完整隔離於核心 `go.mod` 之外，只在需要多實例 Redis 後端時才引入。
:::

## 安裝獨立 Sub-Module

```bash
go get github.com/pangolin-framework/pangolin/platform/cache/redis@v0.10.0
```

## 涵蓋的 Redis Lua 後端

為保持核心 `go.mod` 極簡，`platform/cache/redis` 一次提供五種共享 Redis Lua 實作，讓單機與多實例部署維持完全一致的介面契約：

| 建構函式 | 對應抽象／用途 | 相關文件 |
|---|---|---|
| `NewKernelCache` / `Module` | 多實例共享 `kernel/cache.Store`／`SetNXStore`（引用計數 Singleflight，`runFlight` 以 `SetNX` 回填並以 `deleted` fence 於競態 `Delete` 後補刪）並以審計式 `b.Replace` 取代 Host 內建 DI Singleton；保留宿主既定 `di.CacheOptionsKey` 且僅在省略 `WithPrefix` 時繼承 `KeyPrefix`（明確傳入 `WithPrefix("")` 會覆蓋為空前綴；設定 `AppName`／`AppVersion` 時同步匯出 `platform/cache.NewScoped` 並轉發 `ScopedOptions`） | [快取與短期狀態](cache.md) |
| `NewCache` | 多實例共享 `cache.Store`（自動隔離 Scope 鍵與顯式 `HostResource`） | [快取與短期狀態](cache.md) |
| `NewEphemeralStore` | 短期認證狀態 `cache.EphemeralStore`（`SetNX`、`GetAndDelete`、`CompareAndSwap`、`IncrementWindow`） | [快取與短期狀態](cache.md) |
| `NewLocker` | 單一 Lua 腳本原子搶鎖＋遞增 Fencing Token（搭配 Cluster Hash Tag） | [分散式鎖](distributed-locks-and-redis.md) |
| `NewRateLimitStore` | 跨實例共用的 `RateLimitStore` 限流計數後端 | [限流與登入節流](rate-limiting.md) |
| `NewLoginThrottleStore` | 跨實例共用的 `LoginThrottleStore` 登入節流後端 | [限流與登入節流](rate-limiting.md) |

## 下一步

- **[快取與短期狀態](cache.md)**：了解 `cache.Store`、`Typed[T]`、`HostResource` 與 `EphemeralStore` 的完整用法。
- **[分散式鎖](distributed-locks-and-redis.md)**：比較 Memory、PostgreSQL Advisory Lock 與 Redis 分散式鎖的 Fencing Token 保證。
- **[限流與登入節流](rate-limiting.md)**：配置 HTTP 限流與登入防暴力破解保護。
