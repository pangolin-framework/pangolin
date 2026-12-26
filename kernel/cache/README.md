# kernel/cache

零框架內部依賴（僅依賴 `kernel/clock`、`kernel/ambient`、`kernel/config` 與標準庫）的統一快取抽象層，供 `kernel/*`、`persistence/*`、`security/*`、`platform/*` 與 `modules/*` 共用。

## 核心元件

- `Store`：統一二進位 KV／批次／防擊穿 `Load` 介面（`Get`、`Set`、`Delete`、`DeleteMany`、`GetMany`、`SetMany`、`Load`）。
- `Key`、`NewKey`、`HostKey`、`Encode`：分區隔離鍵（租戶鍵與 Host 鍵使用互斥標記 `:t:`／`:h:`，並轉義 `:` 以確保無碰撞，禁止萬用字元）。
- `Typed[T]`、`Entry[T]`：泛型 JSON 序列化包裝（支援負快取 `Found: false`）。
- `Memory`、`NewMemory`：有界容量、值副本隔離、Singleflight 防擊穿（含取消、Panic 隔離與 Delete fencing）且綁定 `clock.Clock` 的單機記憶體後端。
- `Nop`、`Effective`、`IsNilStore`、`BackendOf`：安全預設空操作後端與 nil/typed-nil 判斷輔助。
- `Options`、`BindOptions`：解析 `cache.require_distributed` 等組態選項，供 Host 啟動時進行 fail-closed 防呆。
- 請求級 Memo（`WithRequestMemo`、`ClearRequestMemo`、`MemoGet`、`MemoSet`、`MemoDelete`）：由 `uow.Detach` 自動清除避免跨操作殘留。

## Host DI 與交易輔助

- `kernel/di`、`kernel/runtime` 與 `kernel/app`（`WithCache`、`WithCacheOptions`）自動注入預設 `Store` Singleton。
- 搭配 `persistence/uow` 的 `InWriteTransaction`、`AfterCommit`、`CacheReadThrough` 與 `CacheInvalidateAfterCommit`，確保寫入交易繞過快取且僅於 Commit 後執行失效。
- 多實例共享 Redis 後端見獨立子模組 `platform/cache/redis`（`NewKernelCache`／`redis.Module`）。

## 測試與驗證

```bash
go test -count=1 -cover ./kernel/cache
go test -fuzz=FuzzKeyEncodeAndMemoryStore -fuzztime=5s ./kernel/cache
go test -bench=BenchmarkKeyEncodeAndMemoryStore -benchtime=1x -run=^$ ./kernel/cache
```
