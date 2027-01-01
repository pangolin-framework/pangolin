---
title: 多租戶隔離快取與短期狀態（Cache & Ephemeral Store）
sidebar_label: 快取與短期狀態
description: 使用自動帶入完整 Tenant／Scope 鍵的快取與泛型 Typed[T]、顯式 HostResource、批次讀寫及原子 EphemeralStore，搭配 TTL、併發載入合併與失效通知，徹底杜絕多租戶快取串資料。
---

> **你在架構中的位置**：`Application / Platform 讀取路徑` **`[ platform/cache（自動帶 Scope Key + TTL + Load 合併 + 失效事件）]`**
>
> **前置建議**：先執行[分層設定完整範例](settings.mdx)（`go run ./platform-services`），觀察第一行輸出 `Tenant cache isolated: true`。

:::tip[New in v0.4.0]
`v0.4.0` 擴充 `platform/cache` 支援中立 `cache.Store`、泛型 `Typed[T]`、顯式 `HostResource`、批次 `GetMany`/`SetMany` 與短期認證狀態 `EphemeralStore`；多實例共用 Redis 後端請見獨立子模組 **[Redis Adapter](redis-adapter.md)**。
:::

## 為什麼多租戶系統不能直接用普通的 `map` 或手拼快取 Key？

在多租戶 Go 應用裡，自己手拼快取 Key（例如 `fmt.Sprintf("book:%s", id)`）幾乎遲早會釀成資安事故：
- 忘了把 `tenant_id` 或 `scope_id` 拼進 Key → 客戶 B 直接讀到客戶 A 的機密資料！
- 權限相關的查詢結果忘了把 `principal` 與 `authority revision` 放進 Key → 被撤權的人繼續命中舊快取！
- 高併發下快取過期瞬間，100 個請求同時打穿進資料庫（Cache Stampede）。

`platform/cache` 從設計上直接消除這三個問題。

---

## 1. 自動隔離的快取 Key 結構

建立快取時透過 `cache.NewMemory(application, version, capacity)` 明示應用名稱、資料結構版本與最大筆數上限。之後呼叫 `Get`、`Set`、`Delete`、`Load` 只需傳入**受信任的 context** 與 `cache.Resource{Module, Kind, ID}`，框架會自動組出完整隔離鍵：

```text
一般資源鍵：application / version / tenant / scope_kind / scope_id / module / kind / id
Private=true（權限相關結果）：再加上 principal_kind / principal_id / authority_revision
```

- **為什麼 `Resource` 不讓你自己填 `TenantID`？** 因為 Tenant 與 Scope 一律從驗證過的 `context.Context` 自動取得，徹底杜絕人為漏填或填錯。
- **快取命中 ≠ 跳過權限檢查**：任何業務操作在讀取或回傳快取結果前，仍應執行當前的 Permission 檢查。

---

## 2. 併發防擊穿（`Load`）與記憶體保護

- **TTL 必須大於零**：`Set` 與 `Load` 不接受零值或負數 TTL。
- **防值拷貝汙染與容量上限**：Memory Cache 只保存位元組副本（外部修改原 slice 不會汙染快取）；達到 `capacity` 上限時自動淘汰最早到期的項目。
- **併發載入合併（Coalescing）**：使用 `Load(ctx, resource, ttl, loader)` 時，若同一時間有多個請求同時 miss 同一個 Key，框架只會呼叫一次 `loader`，其餘等待者共享結果（且每個等待者都能獨立依自己的 `ctx` 取消等待）。若 `loader` 執行失敗，不會把錯誤或空值填入快取。

---

## 3. 失效通知（Invalidation）與一致性邊界

1. **防止舊載入回填**：呼叫 `Delete` 移除本機快取時，會同時攔截「在 `Delete` 之前就已經開始跑的 `loader`」，防止慢一步回來的舊資料把剛清掉的快取又覆寫回去。
2. **跨節點失效通知**：`NewMemory` 可選注入 `Publisher` 發布含 `application`／`version`／完整 `Scope` 的失效事件。接收端須先依當前服務資格重新授權該 Scope，再呼叫 `Apply`（不同應用／版本／Scope 的事件直接拒絕；`Apply` 會一併清除該資源底下的所有 `principal`/`revision` 變體且不再重複發布）。
3. **跨程序可靠通知與多節點邊界**：
   - `platform/cache` 的 Memory Adapter 本身**沒有跨程序共用或可靠配送保證**（如需跨程序可靠失效，請搭配 [Outbox](../events/reliable-delivery.md)；多實例共享快取請改用獨立子模組 `platform/cache/redis`，見 **[Redis Adapter](redis-adapter.md)**）。
   - 資料庫 Commit 後的 `cache.Delete` 失敗**不代表業務交易回滾**；對一致性高度敏感的讀取請加入來源版本核對（如 [Settings](settings.mdx) 的做法）或直接查來源資料庫。

---

## 4. 觀測指標與資源清理

- 呼叫 `Stats()` 可取得 `Hits`、`Misses`、`Loads`、`Coalesced`、`Invalidations`、`Evictions` 計數（不帶無界的 Tenant／Organization label，防止 Metrics 爆炸）。
- 本服務不啟動背景常駐 goroutine，因此不需要額外 `Close()`，由建立它的組裝模組擁有生命週期。

---

## 5. 泛型快取、批次讀寫與顯式 Host Key

`platform/cache` 透過中立 `cache.Store` 介面解耦記憶體與 Redis 後端，支援批次 `GetMany`/`SetMany` 讀寫，並以 `cache.Typed[T]` 提供型別安全與 Stampede 防護：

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

---

## 6. 短期認證狀態原子儲存（`EphemeralStore`）

登入 Challenge、Device Registration、Nonce 重放防護與節流計數共用 `cache.EphemeralStore`（`SetNX`、`GetAndDelete`、`CompareAndSwap`、`IncrementWindow`），單機使用 `cache.NewMemoryEphemeral`，多實例使用 `platform/cache/redis` 的 Lua 原子後端（見 **[Redis Adapter](redis-adapter.md)**）。

---

## 7. 統一快取抽象與 Host DI 注入（`kernel/cache`，v0.11.0）

`v0.11.0` 新增零內部依賴的 `kernel/cache` 作為全框架統一的快取 Port，並比照 `kernel/clock` 由 Host 透過 DI 內建注入：

- **鍵結構與防碰撞**：`kernel/cache.NewKey` 與 `HostKey` 使用互斥分區標記（`:t:`／`:h:`），轉義 `:`、拒絕萬用字元 `*`，且 `Encode` 拒絕 `Key.ID` 內含未轉義的 `:`。自 **`v0.11.1`** 起，`Key` 以未匯出欄位 `host bool` 區分全域鍵與租戶鍵，`NewKey` 允許分區名稱為 `"host"`（相容預設單租戶 `tenancy.DefaultHostTenantID`），編碼為 `:t:host:` 且與 `HostKey`（`:h:`）在結構相等性、`Memory` 與請求級 Memo 中完全分離（直接建構 `Key{Partition: "host"}` 無法偽造全域鍵）。
- **Host 組裝、建構子注入與啟動防呆**：`kernel/runtime` 預設註冊單機有界 `kernel/cache.Memory` Singleton（O(log N) min-heap 最早過期淘汰，無常駐背景 sweeper goroutine；`Options.Normalize()` 拒絕負值與衝突旗標並補齊預設值，唯有 `DisableKeyPrefix: true` 或 `cache.key_prefix=""` 會停用 `"pg"` 前綴，並支援 `cache.min_epoch_ttl` 與 `EffectiveEpochTTL`／`(Options).EffectiveEpochTTL`；`Options.MinEpochTTL` 供呼叫端透過 `opts.EffectiveEpochTTL(...)` 取用，不會自動覆寫獨立建立之各快取模組實例）；框架模組採顯式建構子注入（`foundation` 範本支援 `AppName`／`AppVersion`／`ScopedCacheOptions` 與環境變數 `PANGOLIN_APP_NAME`／`PANGOLIN_APP_VERSION`，匯出 `ScopedCache`、以 `policy.NewCachedGrantStore` 包裝授權儲存，並以 `kcache.Nop()` 包裝 `tenancy.CachedAuthority` 僅啟用單請求 Memo）；可透過 `app.WithCache(store)` 與 `app.WithCacheOptions(opts)` 覆蓋，並於多實例環境設定 `cache.require_distributed=true`（啟動前若後端仍為 `memory` 或 `nop`，立即 fail-closed 拒絕啟動）。
- **UOW 交易感知與版本戳慢讀防護**：`persistence/uow` 提供 `InWriteTransaction`（`ReadWrite` root 與其內巢狀 `ReadOnly` child 皆為 `true`）、`AfterCommit`、`CacheReadThrough`、`CacheReadStamped`（搭配 `kcache.LoadEpoch` 的 `SetNX` 隨機 token 收斂防止並行慢讀回填舊值）與 `CacheInvalidateAfterCommit`；失效一律延後至最外層 Commit 成功後執行（巢狀 Savepoint 亦然）。
- **單請求 Memo 入口與清除**：HTTP `Pipeline`、`Endpoints`、`platform/jobs.Worker` 與 `events/inbox.Worker` 統一安裝 `kcache.WithRequestMemo`（對已有活躍 Memo 的 `ctx` 直接重用），使同請求內 `tenancy.CachedAuthority` 去重；root `ReadWrite` UOW 呼叫 `scope.Admit` 時透過暫態 `scope.WithLiveAuthority`（隨後立即 `ClearLiveAuthority`）同時繞過 Memo 與分散式快取；`uow.Detach` 與 `security/identity.Impersonate` 同步清除既有請求 Memo。
- **橋接 Scoped Cache**：`platform/cache.NewScoped(store, appName, appVersion, opts...)` 將注入的 `kernel/cache.Store`（例如 `platform/cache/redis.KernelCache`）包裝為自動帶入完整 Tenant／Scope 鍵的 `platform/cache.Store`，對 `AuthorityRevision` 做 SHA-256 摘要，`Private: true` 冷讀取（`Get`／`GetMany` miss）維持零寫入，僅於寫入時透過 `LoadEpoch` 建立資源層 `pver`（動態 TTL `max(dataTTL*2, floor)`，預設 `24h` 可由 `WithMinPrivateVersionTTL` 調整，含溢位保護）實現 O(1) 失效。
- **跨請求權限快取邊界、Optional TTL 與零密鑰原則**：`uow.CacheReadStamped` 支援 `uow.WithEpochTTL`，12 個快取模組皆開放 Optional Epoch／Negative／Cleanup／Capacity 設定（`i18n.NewManager` 不再吞掉快取選項錯誤）。`modules/organization` 與 `security/scope/hierarchy` 的 `Admit`／`CheckMembership` 預設繞過跨請求快取，僅於顯式開啟 `AllowCrossRequestAdmitCache: true` 時啟用；外部更新 `pangolin_security.tenant_memberships` 時必須呼叫 `tenancy.InvalidateTenantMembership`（否則以 TTL 為陳舊上限）。`security/keyring`（僅存非機密版本戳，本地 `gen` 世代計數＋外部 `versionMatches` 防慢讀復活並於覆寫／淘汰／清除時 `Zero()`）、`modules/identity`（脫敏快照與 `accsessver`，負快取預設上限 5s 可由 `NegativeCacheTTL` 調整）、`platform/settings`（密文維持密文）與 `persistence/tenantdb`（僅存 `EncryptedDSN` 密文；自訂 `EnvelopeEncryptor` 包裝需轉發 `KeyRing()` 或設定 `RouterConfig.KeyRing`，搭配 `keyring.WithCache` 達成熱連線池 0 次 DB 讀取並即時偵測金鑰撤銷）皆不將明文機密寫入外部快取。

### 7.1 驗證快取一致性與 `Key` JSON 強化（v0.12.0）

:::tip[New in v0.12.0]
強化 Identity／API Key 正向快取即時查核、版本鍵失敗自動恢復清單，以及 `kernel/cache.Key` 序列化安全性。
:::

- **正向快取即時核對與自癒**：驗證快取命中時，Identity 與 API Key 會向 Store 執行一次輕量級即時查核（`SELECT 1`），確保某寫入端失去快取連線時，其他實例仍可立即拒絕已撤銷或已輪替的憑證。自訂包裝層若未轉發 `AuthSnapshotValidator` 或 `KeySnapshotValidator`，`NewService` 會輸出警告並停用快取直接查詢 Store。刪除和重寫版本鍵都失敗時，該服務實例會將漏失的鍵排入上限 4096 筆的待補清單並暫時略過快取；快取恢復後，`BypassOrRecover` 會以單一執行者自動刪除或輪替補清並恢復快取讀取（僅在待補清單超出上限時永久略過以保護記憶體）。
- **`Key` JSON 與 `host` 分區邊界**：JSON 鍵保留 `Host`，零值 `Key{}` 序列化為 `null` 且頂層 `null` 反序列化為無操作，維持結構選填欄位相容性；舊資料中缺少 `Host` 欄位的 `host` 分區鍵須從原作用域重建。全域鍵和名為 `host` 的租戶鍵可以同時存在，JSON 內重複的欄位或矛盾的 `Host` 標記會被拒絕。
- **停權帳號回查**：快取顯示帳號未啟用時，Identity 會回查目前狀態；重新啟用帳號不會恢復已撤銷的工作階段。

## 下一步

- **[分散式鎖（platform/lock）](distributed-locks-and-redis.md)**：學習 `Locker`、`Lease`、Fencing Token 與 PostgreSQL Advisory Lock 實作。
- **[Redis Adapter](redis-adapter.md)**：將 `Cache`、`EphemeralStore`、`Locker` 與限流／登入節流切換至共享 Redis Lua 後端。
- **[持久化背景工作（Jobs）](jobs.md)**：學習如何把耗時任務與業務寫入同交易接單並可靠執行。
