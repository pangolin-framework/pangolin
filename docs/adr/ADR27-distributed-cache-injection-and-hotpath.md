# ADR27：分散式快取統一抽象、Host 內建 DI 注入與熱路徑效能修正

- 狀態：Accepted（v0.11.0-dev，`feat/v0.11-distributed-cache`）
- 責任角色：panGOlin maintainers
- 關聯文件：`design/panGOlin-framework_v0.11 分散式快取與熱路徑效能修正計畫.md`、ADR15（可注入時鐘與 Host 內建 Singleton）

## 背景與問題

在多實例部署下，過去各基礎設施與安全熱路徑各自實作私有記憶體 `map` 快取或每請求重複查詢資料庫：

1. 缺乏跨層共用且零第三方依賴的中立快取 Port，導致 `kernel/*`、`security/*`、`persistence/*` 無法在不產生反向依賴的前提下共用外部快取（如 Redis）。
2. 缺乏統一的交易感知契約：若直接在寫入交易中讀取或回填快取，容易破壞 Read-Your-Own-Writes 或將未提交資料寫入共享快取；若在 Commit 前失效，則可能遭到並行讀取回填舊值。
3. 密碼雜湊、私鑰／對稱金鑰材料、TOTP 密鑰與明文 DSN 絕對不可寫入外部共享快取。

## 決策

1. **新增零內部依賴的 `kernel/cache` 統一 Port**：
   - 定義 `Store`、`Key`（具 `NewKey`／`HostKey` 分區隔離與 `Encode` 無碰撞轉義，取代 `url.PathEscape` 未轉義冒號的缺口，禁止萬用字元）、`Typed[T]`、`Entry[T]`、`Options`、`Memory`（有界容量＋Singleflight＋Fencing＋`clock.Clock`）、`Nop` 與請求級 Memo（`WithRequestMemo`／`MemoGet`／`MemoSet`／`MemoDelete`）。
2. **ABP 式 Host 內建 DI 注入（比照 ADR15 `kernel/clock`）**：
   - 於 `kernel/di`、`kernel/runtime`（`Start` 與 `startRoot`）與 `kernel/app`（`WithCache`、`WithCacheOptions`）內建註冊 `kcache.Store` Singleton（預設單機 `Memory`，受 `Options` 控制）。
   - 提供 `cache.require_distributed` 啟動防呆：在 `StartupChecks` 之前若要求分散式快取但目前後端為單機 `memory` 或 `nop`，立即 fail-closed 拒絕啟動。
   - **禁止業務與安全模組暗自 `NewMemory()`**：缺省時一律透過 `kcache.Effective(store)` 退化為 `Nop()`；唯一向後相容例外為 `modules/tenantmanagement`（省略 `WithCache` 時維持預設有界 `kcache.Memory(4096, s.clock)`，傳入 `WithCache(store)` 後切換至外部 `kcache.Store`）。
3. **隔離 Redis 依賴於 `platform/cache/redis`**：
   - 核心 `go.mod` 與 `go.sum` 維持零新增第三方依賴。
   - `platform/cache/redis` 提供 `NewKernelCache` 與 `redis.Module`，以審計式 `b.Replace` 覆蓋 Host 內建 `kcache.Store`，並可選同步匯出基於 `platform/cache.NewScoped` 的租戶隔離 `platform/cache.Store`。
4. **統一 UOW 交易感知與故障降級契約**：
   - `persistence/uow` 提供 `InWriteTransaction`、`AfterCommit`、`CacheReadThrough` 與 `CacheInvalidateAfterCommit`，且 `uow.Detach` 清除請求級 Memo。
   - 處於 `ReadWrite` UOW 時繞過快取讀寫；失效動作一律延後至 `AfterCommit`（Rollback 或 Unknown 絕不執行）。
   - 快取故障時降級回權威資料庫（寫入警告日誌），絕不因快取故障而放行授權（fail-open）。
5. **外部快取零密鑰不變量**：
   - `security/keyring`：金鑰材料嚴格僅存於程序記憶體（讀取深拷貝），外部 `kcache.Store` 僅保存非機密隨機版本戳 `HostKey("keyring", "ver", purpose)` 進行叢集 O(1) 失效。
   - `modules/identity`：使用脫敏快照 `accountAuthSnapshot`／`sessionAuthSnapshot`，不含 `PasswordHash`、`TOTPSecretEnc`、`TokenHash`；改密保留當前 Session 與 Refresh Replay 皆主動反查 `sess.TokenHash` 立即清除 `sesshash`。
   - `modules/apikey`：使用內部 `cachedAPIKey` 保留雜湊用於常數時間比對（不存明文金鑰），負快取採短 TTL（`negCacheTTL`），`LastUsedAt` 寫入節流（預設 30s），`LockRow: true` 強制繞過快取走 `GetForShare`。
   - `persistence/tenantdb`：`RouteCache` 僅序列化密文 `EncryptedDSN` 與狀態（含負快取），`PoolCache.byEncHash` 於熱連線池命中時跳過解密與 KeyRing 查詢。
   - `platform/settings`：僅於 `WithDistributedCache` 啟用分散式快取，密文維持密文不落地明文。
6. **O(1) Epoch／版本戳失效（禁 `KEYS`/`SCAN`）**：
   - `security/policy`（`gver`、`sys_gver`、`rver`）、`platform/features`（`edver`）、`platform/i18n`（`ver/global`）、`modules/organization`（節點 `ver` 與父企業 `ver` 驗證）、`security/scope/hierarchy`（節點 `ver` 與批次 `GetMany` 祖先驗證）全面以隨機版本戳／Epoch 實現 O(1) 級聯失效，且不快取最終布林授權決策。

## 涵蓋工作包

- WP-C1：`kernel/cache`、`kernel/di`、`kernel/runtime`、`kernel/app`、`persistence/uow`、`pangolintest`、`platform/cache.NewScoped`、`platform/cache/redis`（`NewKernelCache`／`Module`）。
- WP-C2：`security/keyring`、`modules/identity`、`modules/apikey`、`tenancy`、`modules/organization`、`security/scope/hierarchy`、`security/policy`。
- WP-C3：`platform/settings`、`platform/features`、`platform/i18n`、`modules/tenantmanagement`、`persistence/tenantdb`。
- WP-C4：本 ADR、`tests/quality/standard.json`、三語系文件、API 契約凍結與模板 bundle 同步。

## 後果與驗證邊界

- 零新增 SQL 遷移（不修改 `4960001`–`4960012` 與任何歷史遷移檔）。
- 零新增根 `go.mod`／`go.sum` 依賴。
- 單機與分散式模式共用同一契約；真實多節點 Redis Cluster、三資料庫（PG/MySQL/SQLite）整合與 Linux `-race` 由遠端 CI 執行完整驗證。
