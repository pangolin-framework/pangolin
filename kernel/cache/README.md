# kernel/cache

零框架內部依賴（僅依賴 `kernel/clock`、`kernel/ambient`、`kernel/config` 與標準庫）的統一快取抽象層，供 `kernel/*`、`persistence/*`、`security/*`、`platform/*` 與 `modules/*` 共用。

## 核心元件

- `Store`、`SetNXStore`：統一二進位 KV／批次／`SetNX`／防擊穿 `Load` 介面（`Get`、`Set`、`Delete`、`DeleteMany`、`GetMany`、`SetMany`、`Load`）與 `LoadEpoch` 原子隨機 token 收斂輔助。
- `Key`、`NewKey`、`HostKey`、`Encode`：分區隔離鍵（租戶鍵與 Host 鍵使用內部 `host bool` 旗標與互斥編碼標記 `:t:`／`:h:`，並轉義 `:` 以確保無碰撞，禁止萬用字元；`Encode` 拒絕 `Key.ID` 內含未轉義的 `:`。自 `v0.11.1` 起，`NewKey` 允許單一租戶預設 `tenancy.DefaultHostTenantID`（`"host"`）作為租戶分區，且與 `HostKey` 在結構相等性、編碼、記憶體快取與請求 Memo 層均完全分離）。
- `Typed[T]`、`Entry[T]`：泛型 JSON 序列化包裝（支援負快取 `Found: false`）。
- `Memory`、`NewMemory`、`NewMemoryWithOptions`：O(log N) min-heap 最早過期淘汰、有界容量、值副本隔離、無常駐背景 sweeper goroutine、`KeyPrefix` 前綴支援、引用計數 Singleflight 防擊穿（`Load` 僅於單次 flight 期間啟動短生命週期 goroutine，leader 取消不毒害 waiter、Panic 喚醒 waiter 後重拋、`Set`/`Delete` fencing）且綁定 `clock.Clock` 的單機記憶體後端。
- `Nop`、`Effective`、`IsNilStore`、`BackendOf`：安全預設空操作後端與 nil/typed-nil 判斷輔助。
- `Options`、`BindOptions`、`Normalize`、`EffectiveEpochTTL`／`(Options).EffectiveEpochTTL`：解析 `cache.key_prefix`、`cache.default_ttl`、`cache.negative_ttl`、`cache.min_epoch_ttl`、`cache.memory_capacity` 與 `cache.require_distributed` 等組態選項；`Normalize()` 明確拒絕負值與衝突旗標並補齊預設值（唯有 `DisableKeyPrefix: true` 或 `cache.key_prefix=""` 會停用 `"pg"` 前綴）。`EffectiveEpochTTL` 提供溢位安全的 `max(posTTL*4, 5m)` 計算，`(Options).EffectiveEpochTTL` 供呼叫端讀取自訂 `Options.MinEpochTTL`（不會自動覆寫獨立建立之各快取模組實例）。
- 請求級 Memo（`WithRequestMemo`、`ClearRequestMemo`、`MemoGet`、`MemoSet`、`MemoDelete`）：由 HTTP `Pipeline`／`Endpoints`、`platform/jobs.Worker` 與 `events/inbox.Worker` 統一安裝；對已有活躍 Memo 的 `ctx` 呼叫 `WithRequestMemo` 會直接重用既有 Memo，並由 `uow.Detach` 與 `security/identity.Impersonate` 自動清除。

## Host DI 與交易輔助

- `kernel/di`、`kernel/runtime` 與 `kernel/app`（`WithCache`、`WithCacheOptions`）自動注入預設 `Store` 與 `Options` Singleton（套用 `KeyPrefix`）；框架模組採顯式建構子注入，缺省退化至 `Nop()`。
- 搭配 `persistence/uow` 的 `InWriteTransaction`（含 `ReadWrite` root 內之巢狀 `ReadOnly` child）、`scope.WithLiveAuthority`（root `ReadWrite` UOW `scope.Admit` 強制繞過 Memo 與分散式快取）、`AfterCommit`、`CacheReadThrough`、`CacheReadStamped` 與 `CacheInvalidateAfterCommit`（巢狀 Savepoint 延遲至最外層 Commit 成功後執行），確保寫入交易繞過快取、慢讀不污染新版本戳。
- 多實例共享 Redis 後端見獨立子模組 `platform/cache/redis`（`NewKernelCache`／`redis.Module`）。

## 測試與驗證

```bash
go test -count=1 -cover ./kernel/cache
go test -fuzz=FuzzKeyEncodeAndMemoryStore -fuzztime=5s ./kernel/cache
go test -bench=BenchmarkKeyEncodeAndMemoryStore -benchtime=1x -run=^$ ./kernel/cache
go test -bench=BenchmarkMemoryStoreAtCapacity -benchtime=1x -run=^$ ./kernel/cache
```

`Key` 的 JSON 包含 `Host` 布林值，用來區分全域鍵與名為 `host` 的租戶。零值 `Key{}` 序列化為 `null`，頂層 `null` 反序列化為無操作（保留接收端原值），以便支援結構中的選填欄位。舊資料若使用 `Partition="host"` 卻缺少標記，解碼會回傳 `ErrInvalid`。請用原始作用域重新建立鍵。後端的 `Encode` 格式維持不變。

JSON preserves the Host flag. A zero `Key{}` marshals as `null`, and top-level `null` unmarshals as a no-op so optional struct fields remain compatible. A tenant named `host` and a host-global key remain distinct through repeated round trips. Duplicate fields, contradictory host markers and an ambiguous `host` partition are rejected.
