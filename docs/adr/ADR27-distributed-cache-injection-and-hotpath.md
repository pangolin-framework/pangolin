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
   - 定義 `Store`、`SetNXStore`（供 `LoadEpoch` 原子 `SetNX` 隨機 token 收斂）、`Key`（具 `NewKey`／`HostKey` 分區隔離與 `Encode` 無碰撞轉義，禁止萬用字元並拒絕 `Key.ID` 內含未轉義的 `:`）、`Typed[T]`、`Entry[T]`、`Options`（新增 `DisableKeyPrefix`、`MinEpochTTL` 與 `cache.min_epoch_ttl`，由統一的 `Normalize()` 拒絕負值與衝突旗標並補齊預設值；唯有明確 `DisableKeyPrefix: true` 或 `cache.key_prefix=""` 才會停用 `"pg"` 前綴；共用 `EffectiveEpochTTL(posTTL, explicit)` 計算安全 `max(posTTL*4, 5m)`，而 `(Options).EffectiveEpochTTL` 供呼叫端套用自訂 `Options.MinEpochTTL`，不會自動覆寫獨立建立之各快取模組實例）、`Memory`（O(log N) min-heap 最早過期淘汰＋無常駐背景 sweeper goroutine＋引用計數 Singleflight `Load`，於單次 flight 期間啟動短生命週期 goroutine 以 `context.WithoutCancel` 防 leader 取消毒害 waiter＋Panic 喚醒 waiter 後重拋＋Fencing＋`clock.Clock`）、`Nop` 與請求級 Memo（`WithRequestMemo` 於已有活躍 Memo 時直接重用／`ClearRequestMemo`／`MemoGet`／`MemoSet`／`MemoDelete`）。
2. **ABP 式 Host 內建 DI 注入與顯式建構子模式（比照 ADR15 `kernel/clock`）**：
   - 於 `kernel/di`、`kernel/runtime`（`Start` 與 `startRoot`）與 `kernel/app`（`WithCache`、`WithCacheOptions`）內建註冊 `kcache.Store` 與 `kcache.Options` Singleton（預設單機 `Memory`，套用 `opts.KeyPrefix`）。
   - 提供 `cache.require_distributed` 啟動防呆：在 `StartupChecks` 之前若要求分散式快取但目前後端為單機 `memory` 或 `nop`，立即 fail-closed 拒絕啟動。
   - **禁止業務與安全模組暗自 `NewMemory()`**：框架模組採顯式建構子注入，缺省時透過 `kcache.Effective(store)` 退化為 `Nop()`；`internal/scaffold` `foundation` 範本於建構子 DI 注入 `kcache.Store`／`kcache.Options`，匯出 `ScopedCache`（`platform/cache.Store`）、以 `policy.NewCachedGrantStore` 包裝授權儲存，並於 `tenancy` 以 `kcache.Nop()` 包裝 `CachedAuthority`（僅啟用單請求 Memo，避免外部 `tenant_memberships` 投影寫入造成陳舊）。唯一向後相容例外為 `modules/tenantmanagement`（省略 `WithCache` 時維持預設有界 `kcache.Memory(4096, s.clock)`，傳入 `WithCache(store)` 後切換至外部 `kcache.Store`）。
3. **隔離 Redis 依賴於 `platform/cache/redis`**：
   - 核心 `go.mod` 與 `go.sum` 維持零新增第三方依賴。
   - `platform/cache/redis` 提供 `NewKernelCache`（支援 `SetNX` 與引用計數 Singleflight，`runFlight` 以 `SetNX` 回填避免覆蓋並行 `Set`，並追蹤 `deleted` fence 旗標於 `Delete` 競態時補執行 `Del` 清理）與 `redis.Module`，以審計式 `b.Replace` 覆蓋 Host 內建 `kcache.Store`；區分明確傳入 `WithPrefix("")` 與省略 `WithPrefix`（未指定時繼承宿主 `di.CacheOptionsKey` 的 `KeyPrefix`），可選同步匯出基於 `platform/cache.NewScoped` 的 `platform/cache.Store`。
4. **統一 UOW 交易感知、版本戳慢讀防護與單請求 Memo 入口**：
   - `persistence/uow` 提供 `InWriteTransaction`（對 `ReadWrite` root 與其內巢狀 `ReadOnly` child 皆回傳 `true`）、`AfterCommit`、`CacheReadThrough`、`CacheReadStamped`（先透過 `LoadEpoch` 取戳再查 DB，防止並行慢讀回填舊值）與 `CacheInvalidateAfterCommit`，且 `uow.Detach` 與 `security/identity.Impersonate` 清除請求級 Memo。
   - HTTP `Pipeline`、`Endpoints`、`platform/jobs.Worker` 與 `events/inbox.Worker` 入口統一安裝 `kcache.WithRequestMemo`，使同請求內 `ResolveTenant -> Scope.Bind -> uow.Admit`（`ReadOnly`）共享去重；root `ReadWrite` UOW 呼叫 `scope.Admit` 前以暫態 `scope.WithLiveAuthority`（隨後立即 `scope.ClearLiveAuthority`）強制同時繞過 per-request Memo 與分散式快取，確保即時權威撤銷生效；巢狀 Savepoint（`uow.Nested`）下 `CacheInvalidateAfterCommit` 僅於最外層 Commit 成功後執行。
   - 快取故障時降級回權威資料庫（寫入警告日誌），絕不因快取故障而放行授權（fail-open）。
5. **外部快取零密鑰不變量與熱連線池撤銷保護**：
   - `platform/cache.NewScoped` 對 `AuthorityRevision` 做 SHA-256 摘要防止大型 HMAC 膨脹 Redis 鍵長，冷啟動讀取（`Get`／`GetMany` miss）維持零寫入（僅於寫入路徑透過 `LoadEpoch` 初始化 `pver`），並以動態 TTL `max(dataTTL*2, floor)`（預設 `floor=24h`，可由 `WithMinPrivateVersionTTL`／`redis.Module.ScopedOptions` 調整，含溢位保護）避免長 TTL 資料因 `pver` 提早過期而無法以 O(1) 失效。
   - **組態治理與 Optional TTL（Round 4）**：`uow.CacheReadStamped` 支援 `uow.WithEpochTTL`，12 個快取模組（`tenancy`、`persistence/tenantdb`、`security/keyring`、`security/policy`、`security/scope/hierarchy`、`modules/organization`、`modules/identity`、`modules/apikey`、`modules/tenantmanagement`、`platform/settings`、`platform/features`、`platform/i18n`）皆暴露 Optional Epoch／Negative／Cleanup／Capacity 設定（且修正 `i18n.NewManager` 不再吞掉 `NewCachedOverrideStore` 錯誤）；`platform/settings.Service.ResolveTenant` 支援無 `scope.Current(ctx)` 認證流程的租戶層策略解析（強制 `DisallowUserLayer: true`），並將 `apikeys.last_used_touch_interval` 與 7 項 `identity.*` 執行期策略（`access_ttl`、`refresh_ttl`、`session_ttl`、`idle_timeout`、`session_touch_interval`、`impersonation_ttl`、`require_approval`）接入 `platform/settings`。
   - `security/keyring`：金鑰材料嚴格僅存於程序記憶體（讀取深拷貝，覆寫／淘汰／清除時即刻 `Zero()`），外部 `kcache.Store` 僅保存非機密隨機版本戳 `HostKey("keyring", "ver", purpose)`；另以本地 `gen` 世代計數搭配外部 `versionMatches` 驗證防止外部 `Delete` 失敗時慢讀將已撤銷金鑰復活回本地快取；提供 `(*AESGCMEncryptor).KeyRing()` 與 `EnvelopeKeyID`。
   - `modules/identity`：使用脫敏快照 `accountAuthSnapshot`／`sessionAuthSnapshot`（含 `accsessver` 帳號級 Session Epoch，立即失效舊式 `AccountRevision == 0` Session），不含 `PasswordHash`、`TOTPSecretEnc`、`TokenHash`；`maybeTouchSession` 主動補查並清除 `sesshashver`；`ChangePassword`／`ResetPasswordSystem`／`SuspendAccount` 於帳號更新完成後立即失效帳號快取，並於 Session 撤銷完成後（Refresh Token 撤銷前）立即失效 `accsessver` 以防部分失敗殘留舊快照；負快取 TTL 限制於 `min(CacheTTL, 5s)`。
   - `modules/apikey`：使用內部 `cachedAPIKey` 保留雜湊用於常數時間比對（不存明文金鑰），負快取採短 TTL（`negCacheTTL`），`LastUsedAt` 寫入節流（預設 30s），`LockRow: true` 強制繞過快取走 `GetForShare`；`NotifyExpiring` 於 `MarkExpiryNotified` 及 hook 失敗釋放 claim 後皆即時失效快取。
   - `persistence/tenantdb`：`RouteCache` 僅序列化密文 `EncryptedDSN` 與狀態（含負快取），`Resolve` 於熱連線池 `byEncHash` 命中時仍檢查 `PurposeDSNEncryption` 金鑰狀態（自訂 `EnvelopeEncryptor` 包裝需轉發 `KeyRing()` 或設定 `RouterConfig.KeyRing`，搭配 `keyring.WithCache` 即可在熱連線池命中時達成 0 次 DB 讀取），遭撤銷即刻 evict 並 fail-closed。
   - `modules/tenantmanagement`：以內部 `cachedTenant` 保留密文 `DSNCiphertext`（命中／未命中欄位一致），並以 `idver`／`namever` 版本戳同步改名／停用／軟刪除。
   - `platform/settings`：僅於 `WithDistributedCache` 啟用分散式快取，密文維持密文不落地明文。
6. **O(1) Epoch／版本戳失效、Seqlock 與 `AllowCrossRequestAdmitCache` 邊界（禁 `KEYS`/`SCAN`）**：
   - `security/policy`（`gver`、`sys_gver`、`rver`、`prver`、`rolever` 搭配 `PermissionGrantLister.ListGrantsForPermission` 單句查詢，含 PG FORCE RLS 系統授權相容）、`platform/features`（`edver`、`editemver`、`tedver`、`tovver`）、`platform/i18n`（`verepoch`、`tzver`）、`modules/organization` 與 `security/scope/hierarchy`（節點 `ver` 與父／祖先 hints 一併失效、冷發現 `confirmParentState`／`confirmAncestors` Seqlock 驗證、跨租戶 ctx 檢查前置）全面以隨機版本戳／Epoch 實現 O(1) 級聯失效，且不快取最終布林授權決策。
   - `organization` 與 `hierarchy` 的 `Admit`／`CheckMembership` 預設繞過跨請求快取，僅於顯式設定 `AllowCrossRequestAdmitCache: true` 時啟用；外部寫入 `pangolin_security.tenant_memberships` 時必須呼叫 `tenancy.InvalidateTenantMembership`（未呼叫時以 TTL 為最終陳舊邊界）。

## 涵蓋工作包

- WP-C1：`kernel/cache`、`kernel/di`、`kernel/runtime`、`kernel/app`、`persistence/uow`、`pangolintest`、`platform/cache.NewScoped`、`platform/cache/redis`（`NewKernelCache`／`Module`）。
- WP-C2：`security/keyring`、`modules/identity`、`modules/apikey`、`tenancy`、`modules/organization`、`security/scope/hierarchy`、`security/policy`。
- WP-C3：`platform/settings`、`platform/features`、`platform/i18n`、`modules/tenantmanagement`、`persistence/tenantdb`。
- WP-C4：本 ADR、`tests/quality/standard.json`、三語系文件、API 契約凍結與模板 bundle 同步。

## 後果與驗證邊界

- 零新增 SQL 遷移（不修改 `4960001`–`4960012` 與任何歷史遷移檔）。
- 零新增根 `go.mod`／`go.sum` 依賴。
- 單機與分散式模式共用同一契約；真實多節點 Redis Cluster、三資料庫（PG/MySQL/SQLite）整合與 Linux `-race` 由遠端 CI 執行完整驗證。
