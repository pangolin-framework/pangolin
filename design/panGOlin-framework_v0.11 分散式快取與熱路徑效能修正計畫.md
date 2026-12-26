# panGOlin-framework｜v0.11 分散式快取與熱路徑效能修正計畫

> **狀態**：`Planned`（納入 `v0.11.0`，現行開發版號 `0.11.0-dev`）  
> **對照基線**：分支 `feat/v0.11.0`、提交 `4683af8`、[VERSION](../VERSION) `0.11.0-dev`  
> **關聯文件**：[ADR15](../docs/adr/ADR15-injectable-clock-and-enforcement.md)、[v0.11 規劃書](panGOlin-framework_v0.11%20企業合規及業務協作與維運控制面規劃書.md)、[工程品質與防回歸驗證規範](panGOlin-framework_工程品質與防回歸驗證規範.md)  
> **檔名注意**：本檔名僅使用 ASCII 字母／數字／底線／連字號／空白／CJK 文字（無全形標點），確保 `go get` 建立 module zip 時符合路徑字元規範。

---

## 0. 定位、目標與不可妥協前提

在 `v1.0.0` 公開契約凍結之前，本計畫比照 **ABP `IDistributedCache` 理念**，替 panGOlin 建立可抽換的分散式快取抽象與 Host 內建預設實作，並系統性修復全框架熱路徑上「每請求直打 DB」、「假快取／半套快取」、「API Key 無節流 UPDATE」與「多節點停權快取不同步」等效能與一致性問題，為後續高併發擴充（如 Virtual Actor / 線上購票）先打穩框架地基。

### 硬性邊界

1. **零新增 SQL 遷移**：完全不改動既有歷史遷移與 `4960001`–`4960012` schema。
2. **根 `go.mod` 零新增第三方依賴**：Redis 持續隔離於既有獨立子模組 `platform/cache/redis`。
3. **嚴格 ABP 風格抽象注入**：
   - 模組內一律透過建構子／Config 注入抽象介面 `kernel/cache.Store`，**嚴禁在業務／安全模組內自行硬寫 `NewMemory()`**（非 DI 建構未傳 `Cache` 時預設使用 `kernel/cache.Nop()`，例外：`tenantmanagement` 保留既有單機正／負快取行為以維持既有測試相容，並在傳入 `WithCache(store)` 時改用外部注入之 `kernel/cache.Store`）。
   - 由 Host（`kernel/runtime` `ProvideBuiltIn`）統一註冊預設 Singleton `kernel/cache.Memory`（自動從容器解析 `di.ClockKey` 吃確定性時鐘，對齊 `kernel/di/uid.go` 與 `ADR15`）。
   - 部署期掛上 `platform/cache/redis.Module` 透過審計式 `b.Replace` 一行切換全系統為 Redis，不動任何模組程式碼。
   - 測試期透過 `pangolintest`／`app.WithCache` 任意抽換為獨立 `Memory`（綁定哨兵假時鐘 `clock.NewSentinelFake()`）、`Nop()` 或故障注入替身。
4. **100% 向後相容**：既有 `platform/cache` 公開 API、`A01–A104`（含 `TestA65Settings/invalidation-failure`、`TestSettingsConfigGlobalCoexistence`）、以及直接改表／雙實例整合測試全部維持通過。

### 分支隔離紀律

- **禁止直接在 `main` 或 `develop` 修改程式碼**。
- 實作方開工前先檢查 `git -C pangolin status -sb`，自 `feat/v0.11.0` 建立並切換至獨立任務分支（建議 `feat/v0.11-distributed-cache`）；保留既有未追蹤檔案（如 `.workflow/cli-library/`），不覆寫不屬於本任務的內容。
- 未經使用者明確指示，不得自行 `git push` 或操作遠端 tag。

---

## 1. 全倉熱路徑 DB 瓶頸實碼盤點總表

以下問題皆已逐檔核對實際原始碼確認（基線 `feat/v0.11.0` / `4683af8`）：

### Tier 1：核心認證／金鑰／租戶／Scope／權限／路由（每請求必經）

| 模組／套件 | 實碼位置 | 現行瓶頸 | 本計畫處置 |
|---|---|---|---|
| `tenancy` | [tenancy/database/authority.go](../tenancy/database/authority.go)、[tenancy/postgres/authority.go](../tenancy/postgres/authority.go) | 每次 `Check` 直查 `tenant_memberships`；單一 HTTP 請求經 `ResolveTenant` → `Scope.Bind` → `uow.Admit` 重複查 2–3 次（僅 `StaticHostAuthority` 不碰 DB） | **WP-C2**：新增 `NewCachedAuthority` + Per-Request Memoization |
| `security/scope` | [modules/organization/store.go](../modules/organization/store.go)、[security/scope/hierarchy/provider.go](../security/scope/hierarchy/provider.go) | `organization` 每次 `Resolve`/`snapshot` 跑 9 表 JOIN 唯讀交易；`hierarchy` 每次跑 `RepeatableRead` 交易查 `resource_scopes` + `LoadNode` + 祖先鏈 | **WP-C2**：`StoreOptions`/`ProviderConfig` 支援 `Cache` + 節點版本戳 O(1) 失效 + Per-Request Memo |
| `security/policy` | [security/policy/grants.go](../security/policy/grants.go)、[security/policy/database/store.go](../security/policy/database/store.go) | 每次授權直查 `role_assignments` + `permission_grants`（有 `Ancestry` 逐層迴圈）；UOW 外 PG `RLSEnforced` 每次另開唯讀交易並執行 `SELECT set_config(...)` | **WP-C2**：新增 `NewCachedGrantStore`（原子實體快取 + Scope Grant Epoch） |
| `security/keyring` | [security/keyring/keyring.go](../security/keyring/keyring.go)、[security/keyring/database/store.go](../security/keyring/database/store.go) | DB-backed KeyRing 完全無快取，每次 JWT、`propagation`、`tenantdb`、`pii` 加解密皆查 `keyring_keys` 並做 KEK 解密 | **WP-C2**：`WithCache`（僅進程內存明文金鑰，外部快取僅存非機密版本戳） |
| `modules/identity` | [modules/identity/service.go](../modules/identity/service.go) | `checkTokenAccountStatus`（JWT）與 `VerifySession` 每次直查 `GetAccount` + `GetSession`（Impersonation 再多查一次 `GetAccount`）；`TouchSession` 已有 30s 節流 | **WP-C2**：`Config.Cache` + 脫敏投影快照 + `uow.AfterCommit` 精準失效 |
| `modules/apikey` | [modules/apikey/apikey.go](../modules/apikey/apikey.go)、[modules/apikey/database/store.go](../modules/apikey/database/store.go) | `Verify` 查 `FindBySecretHash` + **無節流直接 `UPDATE last_used_at`（`TouchLastUsed`）**；`keyAuthorizer` 再查 `Get` 與 `CreatorAuthority` | **WP-C2**：`Config.Cache` + **`LastUsedTouchInterval`（預設 30s）節流** |
| `persistence/tenantdb` | [persistence/tenantdb/tenantdb.go](../persistence/tenantdb/tenantdb.go) | `PoolCache` 僅快取連線池，`Router.Resolve` 每次開啟頂層 UOW 仍查 `store.Get(tenantID)` + `encryptor.Decrypt`（再打 `KeyRing` DB） | **WP-C3**：快取加密 `EncryptedDSN` + 負快取 + 進程內安全解密對應 |

### Tier 2：假快取／半套快取／私有 map

| 模組／套件 | 實碼位置 | 現行瓶頸 | 本計畫處置 |
|---|---|---|---|
| `platform/settings` | [platform/settings/settings.go](../platform/settings/settings.go)、[platform/settings/management.go](../platform/settings/management.go) | 即使快取命中，`Resolve()` 與 `resolveDetailed()` 仍先打 `provider.Read` / `ReadDetailed` 比對 `Version`/`Revision`（只省重驗 JSON，未省 DB） | **WP-C3**：保留既有 `New(...)` 契約，新增 `WithDistributedCache` + 全域版本鍵 + `configDigest` |
| `platform/features` | [platform/features/editions.go](../platform/features/editions.go) | `PlanEvaluator.Resolve` 完全無快取，每次打 3 次 DB（`GetTenantEdition` + `GetEdition` + `ListTenantOverrides`） | **WP-C3**：新增 `NewCachedEditionStore` / `WithPlanCache` |
| `platform/i18n` | [platform/i18n/i18n.go](../platform/i18n/i18n.go) | 掛 DB `OverrideStore` 後，每次 `Localize()` / `T()` / `Middleware` 的 `ensureOverrides` 都直打 `store.Version(ctx)` | **WP-C3**：新增 `WithCache` / `WithClock` / `NewCachedOverrideStore` 快取版本號 |
| `modules/tenantmanagement` | [modules/tenantmanagement/tenantmanagement.go](../modules/tenantmanagement/tenantmanagement.go) | 私有 `byID`/`byName` map，多節點下 A 節點停用租戶時 B 節點快取最多落後 5 分鐘 TTL | **WP-C3**：新增 `WithCache` 改接共用 `kernel/cache.Store` |

### Tier 3：選配模組（後續或按需延展，不阻塞本輪 v0.11.0 核心收斂）

- `modules/pubkeyauth`（[pubkeyauth.go](../modules/pubkeyauth/pubkeyauth.go)）：`GetKey` 與 `checkOwnerActive` 可快取；單次 Challenge 消耗（`ConsumeChallenge`）維持 DB 原子操作不可快取。
- `modules/sharelink`（[sharelink.go](../modules/sharelink/sharelink.go)）：無上限唯讀連結可快取；有限次連結 `ConsumeUse` 不可快取。
- `modules/aiworkspace.PolicyResolver`（[policy_resolver.go](../modules/aiworkspace/policy_resolver.go)）：隨 Tier 2 的 `settings`/`features` 快取化自動受益，後續可另快取 `GetWorkspace`。
- `modules/oidcserver.verifyMCP` / `CheckMCPGrant`（[mcp.go](../modules/oidcserver/mcp.go)）：每次開唯讀 UOW 查 `keys` + `client` + `grant`。

---

## 2. 架構總覽（ABP 風格分層與單向依賴）

```mermaid
flowchart TB
  subgraph Kernel["kernel/ (零業務依賴)"]
    KC["kernel/cache<br/>Store / Key / Typed[T] / Entry[T]<br/>Options / Memory / Nop / RequestMemo"]
    KDI["kernel/di<br/>CacheKey / CacheProvider / ResolveCache"]
    KRT["kernel/runtime<br/>ProvideBuiltIn(CacheProvider)<br/>RequireDistributed 啟動檢查"]
    KAPP["kernel/app<br/>WithCache / WithCacheOptions"]
  end

  subgraph Core["基礎安全與交易層"]
    UOW["persistence/uow<br/>InWriteTransaction / AfterCommit<br/>CacheReadThrough / Detach(MemoSlot)"]
    TEN["tenancy<br/>NewCachedAuthority + Memo"]
    SCOPE["security/scope (organization / hierarchy)<br/>Node Version Stamp + Memo"]
    POL["security/policy<br/>NewCachedGrantStore (Atomic Entities + gver)"]
    KR["security/keyring<br/>Local Memory Secret + External Version Stamp"]
  end

  subgraph Platform["platform/ & modules/"]
    PC["platform/cache<br/>保留既有 API + NewScoped(kcache.Store)"]
    REDIS["platform/cache/redis (獨立 sub-module)<br/>KernelCache + redis.Module (b.Replace)"]
    SET["platform/settings<br/>WithDistributedCache + ver + configDigest"]
    FEAT["platform/features<br/>NewCachedEditionStore / WithPlanCache"]
    I18N["platform/i18n<br/>WithCache / NewCachedOverrideStore"]
    TDB["persistence/tenantdb<br/>EncryptedDSN + Negative Cache"]
    ID["modules/identity<br/>脫敏 Account/Session 快取"]
    AK["modules/apikey<br/>Hash/ID 快取 + Touch 節流"]
    TM["modules/tenantmanagement<br/>改接 kcache.Store"]
  end

  KDI --> KC
  KRT --> KDI
  KAPP --> KRT
  UOW --> KC
  TEN --> KC
  SCOPE --> KC
  POL --> KC
  KR --> KC
  PC --> KC
  REDIS --> KC
  REDIS --> KDI
  SET --> KC
  FEAT --> KC
  I18N --> KC
  TDB --> KC
  ID --> KC
  AK --> KC
  TM --> KC
```

### 全模組統一快取操作契約（鐵律）

1. **讀寫交易繞過（Read-Your-Own-Writes）**：當 `uow.InWriteTransaction(ctx)` 為 `true` 時，一律繞過快取直接讀交易內 DB 快照，且**絕不將未提交資料回填至快取**。
2. **提交後精準失效（No Rollback Poisoning）**：凡在 `uow.Within` 內修改 DB，禁止於 Commit 前刪／寫快取；一律透過 `uow.AfterCommit(ctx, ...)` 註冊，僅在 `comp.Outcome == uow.Committed` 時執行 `Delete`／`DeleteMany`（無活躍 UOW 時立即執行）。
3. **快取故障降級（Fail-Safe Read, Never Fail-Open Auth）**：Redis／外部快取讀取或寫入失敗時，記錄告警日誌並降級直查 DB；若 DB 也失敗則依原契約 Fail-Closed 拒絕，絕不因快取異常放行未授權請求，也不得讓失效錯誤蓋掉已確認提交的結果（保留 cause 或回傳明確包裝錯誤）。
4. **敏感機密絕不落外部快取**：
   - `security/keyring`：私鑰／對稱金鑰明文 `SecretBytes` 僅存進程內記憶體快取，外部 `kcache.Store` 僅存非機密版本戳。
   - `modules/identity`：快取快照不含 `PasswordHash`、`TOTPSecretEnc`、`PendingTOTPSecretEnc` 或明文 token。
   - `platform/settings`：`Definition.Encrypted == true` 持續跳過外部快取。
   - `persistence/tenantdb`：外部快取僅存已加密之 `EncryptedDSN` + `State`。
5. **1 對 N 關聯失效禁止掃描（No KEYS/SCAN）**：一律快取原子實體或使用輕量 Version/Epoch Stamp 鍵（`gver`、`ver`），使任何變更皆為 **O(1)** 精準 `Delete`／更新。

---

## 3. WP-C1：地基契約、UOW 護欄、Host Built-In DI 與 Redis Module

### 3.1 `[NEW] kernel/cache/`

**依賴限制**：僅允許 Go stdlib + `kernel/clock` + `kernel/ambient` + `kernel/config`（若有依賴順序問題，`BindOptions` 可接收最小 `Lookup(string) (string, bool)` 介面或直接依賴 `kernel/config`；**確認 `kernel/config` 不依賴 `kernel/cache`**）。嚴禁 import `security/*`、`persistence/*`、`platform/*`、`modules/*`。

#### 檔案清單與公開契約

- **`key.go`**：
  ```go
  // Key is a comparable, structured cache key immune to delimiter injection.
  type Key struct {
      Namespace string // e.g. "identity", "policy", "tenancy", "settings"
      Partition string // tenantID or "host" for explicit host-global entries
      Kind      string // e.g. "acc", "sess", "proles", "role", "ver"
      ID        string // single escaped ID or '/'-joined escaped parts
  }

  func NewKey(namespace, partition, kind string, parts ...string) (Key, error)
  func HostKey(namespace, kind string, parts ...string) (Key, error)
  func Encode(prefix string, k Key) (string, error)
  ```
  - 規則：拒絕空值、前後空白、控制字元（`< 0x20` 或 `0x7f`）與 `*` 萬用字元；`NewKey` 拒絕 `partition == "host"`（保留給 `HostKey` 防止租戶 ID 撞名 host 命名空間）或以明確區隔符編碼（如 `<prefix>:<ns>:t:<esc(partition)>:<kind>:<ID>` vs `<prefix>:<ns>:h:<kind>:<ID>`）；`parts` 各段各自 `url.PathEscape` 後以 `/` 組合，確保永無分隔符碰撞。
- **`store.go`**：
  ```go
  type Item struct {
      Key   Key
      Value []byte
  }

  type Store interface {
      Get(ctx context.Context, k Key) ([]byte, bool, error)
      Set(ctx context.Context, k Key, value []byte, ttl time.Duration) error
      Delete(ctx context.Context, k Key) error
      DeleteMany(ctx context.Context, keys ...Key) error
      GetMany(ctx context.Context, keys []Key) (map[Key][]byte, error)
      SetMany(ctx context.Context, items []Item, ttl time.Duration) error
      Load(ctx context.Context, k Key, ttl time.Duration, load func(context.Context) ([]byte, error)) ([]byte, error)
  }

  // BackendDescriber is optionally implemented by cache backends for startup
  // diagnostics and cache.require_distributed enforcement.
  type BackendDescriber interface {
      Backend() string // "memory", "redis", "nop", etc.
  }

  // Effective returns store if non-nil (including typed-nil check), else Nop().
  // It NEVER allocates a hidden private Memory cache.
  func Effective(store Store) Store
  ```
- **`typed.go`**：
  - `Codec[T]`, `JSONCodec[T]`
  - `Entry[T]{Found bool, Value T}`（負快取包裝，明確區分「DB 查無此筆」與「快取 miss」）
  - `Typed[T]`：`NewTyped[T](store Store, codecs ...Codec[T]) (*Typed[T], error)`，提供 `Get`, `Set`, `Delete`, `DeleteMany`, `GetMany`, `SetMany`, `Load`。
- **`options.go`**：
  ```go
  type Options struct {
      KeyPrefix          string
      DefaultTTL         time.Duration
      NegativeTTL        time.Duration
      MemoryCapacity     int
      NamespaceTTLs      map[string]time.Duration
      RequireDistributed bool
  }
  ```
  - 提供 `DefaultOptions()`（`KeyPrefix: "pg"`, `DefaultTTL: 30 * time.Second`, `NegativeTTL: 5 * time.Second`, `MemoryCapacity: 10000`）、`Clone()`, `Validate()`, `TTLFor(namespace string, fallback time.Duration) time.Duration`, `BindOptions(r config.Reader, o *Options) error`（鍵名：`cache.key_prefix`、`cache.default_ttl`、`cache.negative_ttl`、`cache.memory_capacity`、`cache.require_distributed`）。
- **`memory.go`**：
  - `Memory`（實作 `Store` + `BackendDescriber` 回傳 `"memory"`）：有界容量（最早過期淘汰）、回傳與寫入皆拷貝 `[]byte`、Singleflight `Load`（等待者可獨立取消、loader 取消不填快取、loader panic 喚醒等待者後重拋、`Set`/`SetMany`/`Delete`/`DeleteMany` 對進行中 flight 標記 `fenced=true` 防舊值回填）、使用注入 `clock.Clock`、零背景 goroutine、`Stats()`（無 tenant label）。
- **`nop.go`**：`Nop()`（實作 `Store` + `BackendDescriber` 回傳 `"nop"`）。
- **`memo.go`**：
  - 以 `ambient.Var[*requestMemo]` 實作單請求內記憶體去重（防止同一次 HTTP 請求內 `ResolveTenant` → `Scope.Bind` → `uow.Admit` 重複打 3 次 Redis/Memory）：
    - `WithRequestMemo(ctx context.Context) context.Context`
    - `ClearRequestMemo(ctx context.Context) context.Context`
    - `MemoSlot() ambient.Slot`
    - `MemoGet[T](ctx context.Context, k Key) (T, bool)`
    - `MemoSet[T](ctx context.Context, k Key, val T)`
  - 內部 `requestMemo` 使用 `sync.RWMutex` 保護 map（安全支援同請求下平行 goroutine 讀取），但遇 `uow.Detach` 或身份邊界轉換時必須透過 `ClearRequestMemo` 清空。
  - **注意**：只有 `WithRequestMemo` 被呼叫安裝於該請求 context 時才生效（避免對跨請求共享的 `context.Background()` 誤寫入永久記憶體）。
- **`README.md`**：記錄責任、公開契約、選項、錯誤與測試方式。
- **測試**：`cache_test.go`（覆蓋率 ≥ 90%）、`FuzzKeyEncodeAndMemoryStore`（T2）。

### 3.2 `[MODIFY] persistence/uow/policy.go`、`persistence/uow/manager.go`、`[NEW] persistence/uow/cache_helper.go`

- **`persistence/uow/policy.go`**：
  - `InWriteTransaction(ctx context.Context) bool`：若 `v := currentView(ctx); v != nil && v.options.Mode == ReadWrite` 回傳 `true`。
  - `AfterCommit(ctx context.Context, fn func(context.Context) error) error`：
    - `fn == nil` 回 `ErrOptionsInvalid`。
    - 若無活躍 UOW（`v == nil`）：立即執行 `fn(ctx)`。
    - 若有活躍 UOW：註冊 `v.OnCompleted`，僅於 `comp.Outcome == Committed` 時執行 `fn(hookCtx)`（注意：`hookCtx` 無舊 UOW Executor，但保留期限）。
- **`persistence/uow/manager.go`**：
  - `Detach(ctx)` 額外呼叫 `kcache.ClearRequestMemo(ctx)`（確保 `Detach` 開啟的新頂層操作與 Impersonation 絕不沿用舊請求 memo）。
  - 於 `init()` 搭配 `identity.RegisterContextCleaner`（既存 `identity.RegisterContextCleaner(Detach)` 已會自動觸發 `Detach`，故於 `Detach` 内清除即可同時覆蓋兩者）。
- **`persistence/uow/cache_helper.go`**：
  - 提供共用輔助函式供 WP-C2／WP-C3 複用，消除各模組重複寫交易繞過與降級樣板：
    - `CacheReadThrough[T](ctx context.Context, store kcache.Store, k kcache.Key, ttl time.Duration, load func(context.Context) (T, error)) (T, error)`
    - `CacheInvalidateAfterCommit(ctx context.Context, store kcache.Store, keys ...kcache.Key) error`
    - 行為保證：
      1. `store` 為 nil / `nop` 或 `InWriteTransaction(ctx)` 為 true → 直呼 `load(ctx)`（不讀快取、不寫快取）。
      2. 快取 `Get` / 反序列化 / `Set` 錯誤 → `slog.WarnContext` 記脫敏告警（不含 key 內個資或秘密值）並降級直呼 `load(ctx)`；`load(ctx)` 失敗不寫入快取且原樣回傳錯誤。
      3. `CacheInvalidateAfterCommit` → 呼叫 `AfterCommit(ctx, func(hctx) error { return store.DeleteMany(hctx, keys...) })`。

### 3.3 `[NEW] kernel/di/cache.go`、`[MODIFY] kernel/runtime/{contracts.go,root.go}`、`[MODIFY] kernel/app/app.go`、`[MODIFY] pangolintest/harness.go`

- **`kernel/di/cache.go`**（嚴格對齊 `kernel/di/uid.go` 風格）：
  - `CacheKey = NewKey[kcache.Store]("github.com/pangolin-framework/pangolin/kernel/cache.Store")`
  - `CacheOptionsKey = NewKey[kcache.Options]("github.com/pangolin-framework/pangolin/kernel/cache.Options")`
  - `CacheProvider(store kcache.Store, opts *kcache.Options) Provider`：
    - 若 `store` 非 nil（含 typed-nil 檢查）：直接提供該 `store` Singleton。
    - 若 `store` 為 nil：宣告 `DependsOn: []Token{ClockKey}`，Factory 解析容器中 `di.ClockKey` 建構預設有界 `kcache.Memory` Singleton。
  - `ProvideCache`, `ReplaceCache`, `ResolveCache`, `CacheOptionsProvider`。
- **`kernel/runtime/contracts.go` & `root.go`**：
  - `Options` 新增 `Cache kcache.Store` 與 `CacheOptions *kcache.Options`。
  - `host.startRoot` 比照 `Clock`/`UID` 註冊 `comp.provideBuiltIn(di.CacheOptionsProvider(...))` 與 `comp.provideBuiltIn(di.CacheProvider(h.options.Cache, h.options.CacheOptions))`。
  - 支援從設定檔讀取 `cache.*`（`BindOptions`），於 `Seal` 後、`StartupChecks` 前：
    1. 解析實際生效之 `kcache.Store` 與 `kcache.Options`。
    2. 判斷後端名稱（透過 `BackendDescriber`；未實作時記 `"custom"`）。
    3. 輸出結構化日誌 `slog.InfoContext(ctx, "cache backend initialized", "backend", backend, "require_distributed", opts.RequireDistributed)`（若為 `"memory"` 加註 `"scope", "single-node"`）。
    4. **防呆**：若 `opts.RequireDistributed == true` 且後端為 `"memory"` 或 `"nop"`，**立刻 fail-closed 回錯拒絕啟動**。
- **`kernel/app/app.go`**：
  - 新增 `WithCache(store kcache.Store) RunOption` 與 `WithCacheOptions(opts kcache.Options) RunOption`。
- **`pangolintest/harness.go`**：
  - `Options` 新增 `Cache kcache.Store`。
  - 預設建構獨立 `kcache.Memory`（綁定 `h.clk` 哨兵假時鐘），暴露 `func (h *Harness) Cache() kcache.Store`，並在啟動 `runtime.Options` 時透傳 `Cache: cacheStore`。

### 3.4 `[MODIFY] platform/cache/`（100% 向後相容）

- 保留全部既有型別、函式簽名與測試行為（`Resource`, `HostResource`, `Key`, `Store`, `Memory`, `Typed`, `EphemeralStore`, `MemoryEphemeral`, `Invalidation`, `Publisher`）。
- 新增 `scoped.go`：
  - `Scoped` 實作 `platform/cache.Store`。
  - `NewScoped(backend kcache.Store, application, version string) (*Scoped, error)`：強制從 `scope.Current(ctx)` 推導完整租戶／Owner／`Private(Principal + AuthorityRevision)` 並轉為 `kcache.Key` 委派至 `backend`。

### 3.5 `[MODIFY] platform/cache/redis/`（獨立 Go sub-module）

- **`[NEW] kernel_cache.go`**：
  - `KernelCache` 實作 `kernel/cache.Store` 與 `kernel/cache.BackendDescriber`（回傳 `"redis"`）。
  - `NewKernelCache(client goredis.UniversalClient, opts ...Option) (*KernelCache, error)`。
  - 所有操作透過 `kcache.Encode(c.prefix, k)` 編碼；`GetMany` / `SetMany` / `DeleteMany` 使用 Redis Pipeline；`Load` 保留進程內 Singleflight 與 `fenced` 保護（取消 leader 不毒害 waiter、`Set`/`Delete`/`DeleteMany` 設 `fenced=true`）。
- **`[NEW] module.go`**：
  - `redis.Module`（實作 `module.MetadataProvider` + `module.Configurer`）：
    - 欄位：`Client goredis.UniversalClient`、`Options []Option`、`CacheOptions *kcache.Options`、`AppName string`、`AppVersion string`（選配同時匯出 `platform/cache.Store`）。
    - 於 `Configure` 驗證 `Client != nil` 並建立 `KernelCache`，呼叫 `b.Replace(di.CacheProvider(kc, m.CacheOptions), "platform/cache/redis distributed cache")` 覆寫 Host 內建快取契約。
- 檢查並更新 `platform/cache/redis/go.mod`（維持 `replace github.com/pangolin-framework/pangolin => ../../..`）。

---

## 4. WP-C2：第一波核心熱路徑模組接入抽象快取

統一規則：**非 DI 建構未傳 `Cache` 時預設 `kcache.Nop()`**（確保既有直接改 SQL 測試／雙實例測試零破壞）；DI / `pangolintest`／應用層注入共用 `kcache.Store` 即刻全線啟用。

### 4.1 `security/keyring`

- **修改檔案**：`security/keyring/keyring.go`（或新增 `security/keyring/cache.go`）
- **新增選項**：`WithCache(store kcache.Store, opts ...CacheOption) ManagerOption`（預設 `CacheTTL = 60 * time.Second`）。
- **設計**：
  - **明文 `SecretBytes` 絕不寫入外部 `kcache.Store`（Redis）**。
  - 進程內 `Manager` 維護有界本機快取 `localActive[purpose]` 與 `localByID[{purpose, keyID}]`（各帶 `version` 與 `expiresAt`）。
  - 外部 `kcache.Store` 只存取非機密版本戳 `kcache.HostKey("keyring", "ver", purpose)` → `string`（例如 `rand.Text()` 或單調字串）。
  - `Active`/`Get` 流程：非 `uow.InWriteTransaction(ctx)` 時先讀外部 `kcache.Store` 的 `ver`（若 `kcache.Store` 為 `Memory`/`Nop` 幾乎零成本；為 Redis 時是單次極小字串 GET）；若本機快取存在且 `ver` 相同且未過期則回傳 `k.Clone()`（保護原件不被呼叫端 `Zero()` 或修改）；否則查 `store` 並更新本機快取。
  - `PutIfNoActive`、`Rotate`、`Revoke` 透過 `uow.AfterCommit` 清本機快取並更新/刪除 `kcache.Store` 版本戳（觸發全叢集下一請求秒級失效）。
  - **安全性確認**：即使 Redis 完整被 dump，也拿不到任何明文私鑰或對稱金鑰。

### 4.2 `modules/identity`

- **修改檔案**：`modules/identity/service.go`（可新增 `modules/identity/cache.go` 保持整潔）
- **Config 新增欄位**：
  - `Cache kcache.Store`
  - `CacheTTL time.Duration`（預設 `30 * time.Second`）
- **脫敏快照型別**（嚴禁快取 `PasswordHash`、`TOTPSecretEnc`、`PendingTOTPSecretEnc` 或明文 token）：
  ```go
  type accountAuthSnapshot struct {
      ID       string
      TenantID string
      State    AccountState
      Revision int64
  }
  type sessionAuthSnapshot struct {
      ID              string
      TenantID        string
      AccountID       string
      AccountRevision int64
      MFAVerified     bool
      Revoked         bool
      ExpiresAt       time.Time
      LastSeenAt      time.Time
  }
  ```
- **快取鍵**：
  - `NewKey("identity", tenantID, "acc", accountID)`
  - `NewKey("identity", tenantID, "sess", sessionID)`
  - `HostKey("identity", "sesshash", tokenHash)`（`tokenHash` 為 SHA-256 hex，非明文 token）
- **讀路徑**：`checkTokenAccountStatus` 與 `VerifySession` 改走 `uow.CacheReadThrough` 讀脫敏快照；完整保留 `IdleTimeout` 排他截止邊界（`now >= LastSeenAt + IdleTimeout`）與 `maybeTouchSession`。
- **失效路徑**（全部經 `uow.AfterCommit`）：
  - 帳號狀態／版號異動（`ApproveAccount`、`RejectAccount`、`SuspendAccount`、`ActivateAccount`、`DeleteAccount`、`ChangePassword`、`ResetPassword`、`ResetPasswordSystem`、任何 `Revision` 遞增）→ 刪除 `acc` 鍵（及相關被撤銷 `sess` / `sesshash` 鍵，或將 `sess` 與帳號版號核對）。
  - Session 異動（`Logout`、`RevokeSession`、`AdvanceSessionRevision`、`Refresh`、`TouchSession`）→ 刪除對應 `sess` 與 `sesshash` 鍵。
  - `RevokeAllSessions` / `RevokeAllOtherSessions` → 透過帳號層 `account.Revision` 或逐一刪除被撤銷 Session 鍵（並於帳號版號變更時刪 `acc` 鍵，確保所有舊 Session 即刻失效）。

### 4.3 `modules/apikey`

- **修改檔案**：`modules/apikey/apikey.go`（可新增 `modules/apikey/cache.go`）
- **Config 新增欄位**：
  - `Cache kcache.Store`
  - `CacheTTL time.Duration`（預設 `30 * time.Second`）
  - `LastUsedTouchInterval time.Duration`（預設 `30 * time.Second`；`< 0` 停用節流恢復每次寫入）
- **`TouchLastUsed` 節流修正**：
  - 在 `Verify` 內，僅當 `interval < 0 || k.LastUsedAt == nil || !now.Before(k.LastUsedAt.Add(interval))` 時才呼叫 `s.cfg.Store.TouchLastUsed(ctx, k.Scope, k.ID, now)`。
  - 首次使用仍立即寫入 `LastUsedAt`（不影響既有測試），連續高頻呼叫則於節流窗內省下 99%+ 的 DB `UPDATE`。
  - 成功寫入後呼叫 `uow.CacheInvalidateAfterCommit` 更新/刪除快取。
- **快取鍵**：
  - `HostKey("apikey", "hash", secretHash)` → `Entry[APIKey]`（存非明文 `SecretHash`/`PrevSecretHash` 與 metadata）
  - `NewKey("apikey", scope.TenantID, "id", scope.Kind, scope.ID, keyID)` → `Entry[APIKey]`
- **失效路徑**（`uow.AfterCommit`）：`Rotate`、`Revoke`、`RevokeWithReason` 同時刪除 `id` 與新舊 `SecretHash`/`PrevSecretHash` 對應之 `hash` 鍵。
- **安全保證**：`RevokedAt`、`ExpiresAt`、`PrevExpiresAt`、`AuthorityMode` 與 `CreatorAuthority` 檢查全部維持每次即時判定；`hash` 鍵只存雜湊值。

### 4.4 `tenancy`（`tenancy.Authority`）

- **修改檔案**：`[NEW] tenancy/cache.go`
- **公開 API**：
  ```go
  func NewCachedAuthority(inner Authority, store kcache.Store, opts ...CachedAuthorityOption) (*CachedAuthority, error)
  func WithAuthorityCacheTTL(d time.Duration) CachedAuthorityOption       // 預設 30s
  func WithAuthorityNegativeTTL(d time.Duration) CachedAuthorityOption    // 預設 5s
  func WithAuthorityClock(c clock.Clock) CachedAuthorityOption
  func (a *CachedAuthority) Invalidate(ctx context.Context, tenantID string, p scope.PrincipalRef) error
  ```
- **快取鍵**：`NewKey("tenancy", tenantID, "mem", p.Kind, p.ID)` → `kcache.Entry[string]`（`Found` + `Revision`；只有 `scope.ErrDenied` 進負快取，**`scope.ErrAuthorityUnavailable` 或 DB 連線錯誤絕不進負快取**！）。
- **Per-Request Memoization**：於 `Check` 中，若 `!uow.InWriteTransaction(ctx)` 先查 `kcache.MemoGet`；命中直接返回（使單一請求內 `ResolveTenant` → `Scope.Bind` → `uow.Admit` 從 3 次降為 1 次）；未命中走 `uow.CacheReadThrough` 並寫入 `kcache.MemoSet`。

### 4.5 `security/scope`（`modules/organization` & `security/scope/hierarchy`）

- **修改檔案**：
  - `modules/organization/store.go`（`StoreOptions` 新增 `Cache kcache.Store`、`CacheTTL time.Duration`）
  - `security/scope/hierarchy/provider.go`（`ProviderConfig` 新增 `Cache kcache.Store`、`CacheTTL time.Duration`）
- **設計**：
  - 以 `(tenantID, kind, id)` 維護輕量節點版本戳鍵：`NewKey("scope", tenantID, "ver", kind, id)` → `string`。
  - 快取已驗證的節點 Snapshot / Metadata 與 `Parents()`，鍵內帶入該節點版本戳（`ver`）。
  - 任何節點異動、父層轉移、成員／角色／限制變更，一律於 `uow.AfterCommit` 刪除受影響節點之 `ver` 鍵（O(1) 整節點失效）。
  - 結合 `kcache.MemoGet`/`MemoSet`：同請求內不重複執行 9 表 JOIN，但 `uow.Detach` 後必定重新核對。

### 4.6 `security/policy`（`CachedGrantStore` Decorator）

- **修改檔案**：`[NEW] security/policy/cache.go`
- **公開 API**：
  ```go
  func NewCachedGrantStore(inner GrantStore, store kcache.Store, opts ...CachedGrantStoreOption) (*CachedGrantStore, error)
  func WithGrantCacheTTL(d time.Duration) CachedGrantStoreOption // 預設 30s
  ```
- **原子實體鍵 + Scope Grant Epoch（徹底避免 1 對 N 掃描）**：
  - `PrincipalRoleIDs`：`NewKey("policy", target.TenantID, "proles", target.Kind, target.ID, p.Kind, p.ID)`
  - `Role`：`NewKey("policy", target.TenantID, "role", target.Kind, target.ID, roleID)`
  - `gver`：`NewKey("policy", target.TenantID, "gver", target.Kind, target.ID)`（Scope Grant Epoch）
  - `sys_gver`：`HostKey("policy", "sys_gver", "system")`（System Grant Epoch）
  - `SnapshotRules`：讀出當前 `(gver, sys_gver)` 後，以 `NewKey("policy", target.TenantID, "grants", target.Kind, target.ID, gver, sysGver, permission)` 快取該 `(scope, permission)` 的完整 grant 列表（含 system grants），再於記憶體依 `principal` 與 `roleIDs` 組合出 `Rules`。**絕不快取最終布林授權決策**。
- **失效矩陣（全部經 `uow.AfterCommit`）**：
  - `SetGrant`：`ProviderSystem` → 更新/刪除 `sys_gver`；其他 → 更新/刪除該 `g.Scope` 之 `gver`。
  - `CreateRole` / `UpdateRole` / `DeleteRole` / `DeleteRoleCascade`：刪除對應 `role` 鍵；`DeleteRole*` 另更新/刪除 `gver`；`DeleteRoleCascade` 額外清除受影響持有人之 `proles`（或將角色分配也綁入 `rver` Epoch 鍵 `NewKey("policy", tenant, "rver", kind, id)` 實現真正的 O(1) 級聯失效，免列舉持有人！）。
  - `AssignRole` / `UnassignRole` / `UnassignRoleByOrigin` / `SyncOriginRoles`：刪除對應 `proles` 鍵。
  - **推薦實作細節**：為 `PrincipalRoleIDs` 一併納入 `rver`（`DeleteRoleCascade` 只需更新/刪 1 個 `rver` 鍵，免查持有人清單），讓全部寫入嚴格保持 O(1)。
- **一致性要求**：當 `gver`/`sys_gver`/`rver` 因外部寫入被刪除時，下次讀取需透過 CAS 或生成新 token（`rand.Text()`，非固定 `"1"`）寫回，防舊讀回填撞號。

---

## 5. WP-C3：第二波假快取／半套快取修復與多節點一致化

### 5.1 `platform/settings`

- **修改檔案**：`platform/settings/settings.go`、`platform/settings/management.go`、`platform/settings/database/store.go`
- **相容性鐵律**：既有 `New(provider, platformCache, ancestry, ttl, defs...)` 行為 **100% 維持不變**（保 `TestA65Settings/invalidation-failure` 與 `TestSettingsConfigGlobalCoexistence`）。
- **新增選項**：
  - `settings.WithDistributedCache(store kcache.Store, opts ...)`（`ServiceOption`，預設 TTL `30 * time.Second`）。
  - `settings/database.Store` 新增 `Cache kcache.Store` 欄位；寫入（`Put`、`Delete`、`RunAtomic`）於 `uow.AfterCommit` 更新/刪除 `HostKey("settings", "ver", "global")`。
- **真快取命中邏輯**（僅於啟用 `WithDistributedCache` 且非 `d.Encrypted` 且非 `uow.InWriteTransaction` 時啟用）：
  - 若 `s.provider` 支援記憶體 `configDigest(key)`（新增選配介面 `ConfigDigester` 由 `ConfigurationProvider` 實作，雜湊 `found + rawVal + locked`，零 DB 讀取），把 `configDigest` 納入快取鍵。
  - 先讀 `HostKey("settings", "ver", "global")`；若命中再讀對應版本之設定結果鍵 `NewKey("settings", partition, "val", b.Ref.Kind, b.Ref.ID, b.Principal.Kind, b.Principal.ID, ver, configDigest, key)`。
  - 快取雙雙命中 → **0 次 DB 查詢**。
  - `ver` miss → 走 `provider.Read` / `ReadDetailed`，把 `snapshot.Version` 寫回 `ver` 鍵並快取結果。
  - `Definition.Encrypted == true` 維持跳過外部快取。

### 5.2 `platform/features`

- **修改檔案**：`[NEW] platform/features/cache.go`、`platform/features/editions.go`
- **公開 API**：
  - `NewCachedEditionStore(inner EditionStore, store kcache.Store, opts ...CachedEditionStoreOption) (*CachedEditionStore, error)`（實作完整 `EditionStore`，預設 TTL `60 * time.Second`）。
  - `WithPlanCache(store kcache.Store, ttl time.Duration)`（給 `PlanEvaluator` 之選配選項，內部包 `NewCachedEditionStore`）。
- **快取鍵**：
  - `HostKey("features", "edition", edID)` → `Entry[Edition]`
  - `NewKey("features", tenantID, "ted", "binding")` → `Entry[string]`
  - `NewKey("features", tenantID, "tov", "all")` → `map[string]string`
- **失效路徑**（`uow.AfterCommit`）：
  - `UpsertEdition` / `DeleteEdition` → 刪對應 `edition` 鍵（`DeleteEdition` 若需清受影響租戶之 `ted` 綁定，以全域 `HostKey("features", "edver", "global")` Epoch 鍵做 O(1) 失效）。
  - `AssignTenantEdition` → 刪 `ted` 鍵。
  - `SetTenantOverride` / `DeleteTenantOverride` → 刪 `tov` 鍵。
- **效果**：`PlanEvaluator.Resolve` 命中時從 **3 次 DB 降至 0 次 DB**。

### 5.3 `platform/i18n`

- **修改檔案**：`platform/i18n/i18n.go`、`[NEW] platform/i18n/cache.go`、`platform/i18n/database/store.go`
- **新增選項**：
  - `WithCache(store kcache.Store, ttl time.Duration) ManagerOption`（預設 `30 * time.Second`）
  - `WithClock(clk clock.Clock) ManagerOption`
  - `NewCachedOverrideStore(inner OverrideStore, store kcache.Store, opts ...)`
- **設計**：
  - `ensureOverrides` 在啟用 `store` 快取且非 `uow.InWriteTransaction(ctx)` 時，改從 `kcache.Store` 讀 `HostKey("i18n", "ver", "global")`（取代每次 `Localize()` / `T()` / `Middleware` 直打 `store.Version(ctx)`）。
  - `SetOverride`、`DeleteOverride`、`SetTenantTimezone` 寫入後於 `uow.AfterCommit` 刪除 `HostKey("i18n", "ver", "global")` 與對應 `tz` 鍵（`NewKey("i18n", tenantID, "tz", "iana")`）。

### 5.4 `persistence/tenantdb`

- **修改檔案**：`persistence/tenantdb/tenantdb.go`
- **RouterConfig 新增欄位**：
  - `RouteCache kcache.Store`（注意避免與既有 `Cache *PoolCache` 欄位撞名！）
  - `RouteCacheTTL time.Duration`（預設 `60 * time.Second`）
  - `RouteNegativeTTL time.Duration`（預設 `10 * time.Second`）
- **設計**：
  - 快取鍵：`HostKey("tenantdb", "route", tenantID)` → `kcache.Entry[Record]`（**僅存加密後之 `EncryptedDSN` + `Driver` + `State`，絕不存明文 DSN**；含負快取讓共用 DB 租戶 0 次 DB 查詢）。
  - 於 `TenantResourceRouter` 內新增受控進程內對應表（以 `(tenantID, driver, encryptedDSN)` 映射解密後 DSN 的摘要或短效快取，或以 `PoolCache` key 改用 `(tenantID, driver, sha256(encryptedDSN))` 優先查池，命中連線池即**完全免呼叫 `encryptor.Decrypt` 與 `KeyRing` DB**！）。
  - `SetTenantDatabase` / `RemoveTenantDatabase` 經 `uow.AfterCommit` 同時呼叫 `r.cache.EvictTenant(tid)` 與 `RouteCache.Delete(ctx, key)`。

### 5.5 `modules/tenantmanagement`

- **修改檔案**：`modules/tenantmanagement/tenantmanagement.go`
- **新增選項**：`WithCache(store kcache.Store) Option`
- **設計**：
  - 將私有 `byID` / `byName` map 統一改透過 `kcache.Typed[cacheEntry]` 存取 `HostKey("tenantmgmt", "id", id)` 與 `HostKey("tenantmgmt", "name", normName)`（保留既有 `posTTL = 5m` / `negTTL = 30s`）。
  - **相容性說明**：未傳 `WithCache` 時保留建構預設有界 `kcache.Memory`（使用 `s.clock`）以確保既有非 DI 呼叫端與單測不退化；DI 組裝或傳入 `WithCache(redisStore)` 時立即獲得多節點停用／改名／軟刪即時同步。
  - `Create` / `Rename` / `Suspend` / `SoftDelete` / `RotateDSN` 維持在 `uow.AfterCommit` 精準刪除對應 `id` 與新舊 `name` 鍵。

---

## 6. WP-C4：品質門檻（T1–T7）、ADR、Bundle 與文件

1. **ADR**：新增 `docs/adr/ADR27-distributed-cache-injection-and-hotpath.md`（記錄 ABP 風格 `kernel/cache` 抽象、Host `ProvideBuiltIn`、`redis.Module`、`uow.AfterCommit`/`InWriteTransaction`、KeyRing/TenantDB 機密不入 Redis、API Key Touch 節流與 `cache.require_distributed` 決策與回退方式）。
2. **ArchGuard 驗證**：確認 `kernel/cache` 零 `security/*`/`persistence/*`/`platform/*`/`modules/*` 依賴，且全倉通過 `LAYER_*`、`CLOCK_*`、`AI_MODULE_ISOLATION`、`TEST_NO_WALL_CLOCK_WAIT`。
3. **T1 覆蓋率門檻**（依 [tests/quality/standard.json](../tests/quality/standard.json)）：
   - 全倉原始 statement coverage ≥ **92.00%**。
   - `kernel/cache`、`kernel/di`、`kernel/runtime`、`kernel/app`、`persistence/uow`、`persistence/tenantdb`、`platform/cache`、`platform/cache/redis`、`platform/settings`、`platform/features`、`platform/i18n`、`security/keyring`、`security/policy`、`security/scope/hierarchy`、`tenancy`、`modules/organization`、`modules/identity`、`modules/apikey`、`modules/tenantmanagement`、`pangolintest` 逐一 ≥ **90.00%**。
4. **T2 Fuzz**：
   - 新增 `kernel/cache:FuzzKeyEncodeAndMemoryStore`（驗證非法字元／碰撞／併發讀寫刪除／TTL 邊界）。
   - 登錄至 `tests/quality/standard.json` 的 `T2_fuzz_and_property.fuzz_targets`。
5. **T3 對抗式安全測試（必修案例）**：
   - 跨租戶鍵碰撞與分隔符注入拒絕（如 `tenant = "a/b"`、`partition = "host"`、`parts` 含 `/` 或 `:` 或 `*`）。
   - Post-Commit 即時撤權（`identity` 停權／登出／改密碼、`apikey` 撤銷／輪換、`policy` 改權限／刪角色級聯、`tenancy` 失效、`tenantmanagement` 雙實例共享 Redis/Memory 同步停用）。
   - UOW `Rollback` 不污染快取；`ReadWrite` UOW 繞過快取維持 Read-Your-Own-Writes。
   - `security/keyring` 私鑰／對稱金鑰明文絕不寫入外部 `kcache.Store`（測試檢查 Mock Redis 全部 value）。
   - `modules/identity` 快取 value 不含 `PasswordHash` / `TOTPSecretEnc` / 明文 token。
   - `persistence/tenantdb` 外部 `RouteCache` value 不含明文 DSN；`EncryptedDSN` 命中連線池免重查 `KeyRing`。
   - 外部快取故障（Get/Set/Delete 回傳 error）時自動降級直查 DB；DB 亦故障時維持 Fail-Closed 拒絕。
   - `cache.require_distributed=true` 搭配 Memory / Nop 啟動即拒絕。
   - `uow.Detach` 與 `identity` Impersonation 自動清除 Per-Request Memo。
   - `modules/apikey` 連續請求於 `LastUsedTouchInterval` 內僅寫 DB 一次，首次使用立即寫入。
6. **T4 併發與 `-race`**：
   - 64 goroutine 屏障 Singleflight 擊穿測試（leader 取消不毒害 waiter；併發 `Delete`/`Set` 圍欄阻擋過期 fill）。
   - 跨模組併發 Rotate / Revoke + Verify `-race`。
   - 併發 `policy` `SetGrant` / `DeleteRoleCascade` + `Authorize` `-race`（確認無舊 Epoch 覆寫或遺漏失效）。
7. **T5 真實服務驗證**：
   - 真實 Redis 整合測試：驗證 `platform/cache/redis.KernelCache`（含 `GetMany`/`SetMany`/`DeleteMany`/`Load`）與 `redis.Module` Root DI 覆寫。
   - 既有真實三資料庫（PostgreSQL / MySQL / SQLite）與 `tests/usecases` 全量回歸。
8. **T6 契約、Bundle 與文件同步**：
   - `python scripts/contracts.py freeze-api` → `python scripts/contracts.py check`
   - `python scripts/template_bundle.py` → `python scripts/template_bundle.py --check`
   - `python scripts/release_manifest.py --check`
   - `python -m unittest discover -v -s tests/verification -p test_*.py`
   - 維護 `kernel/cache/README.md`、更新 `platform/cache/README.md`、`platform/cache/redis/README.md`、`AGENTS.md`、`docs/guides/repository-layout.md`、`ROADMAP.md` 與三語系文件站（`zh-Hant` / `en` / `ja-JP`），並執行 `python scripts/check_docs_imports.py`。

---

## 7. 驗證命令清單

### 本機快速驗證（開發過程逐包執行）

```powershell
go test -count=1 ./kernel/cache ./kernel/di ./kernel/runtime ./kernel/app ./persistence/uow ./persistence/tenantdb ./platform/cache ./platform/settings/... ./platform/features/... ./platform/i18n/... ./security/keyring/... ./security/policy/... ./security/scope/... ./tenancy/... ./modules/organization/... ./modules/identity/... ./modules/apikey/... ./modules/tenantmanagement/... ./pangolintest ./tools/archguard
go -C platform/cache/redis test -count=1 ./...
go test -fuzz=FuzzKeyEncodeAndMemoryStore -fuzztime=5s ./kernel/cache
python scripts/contracts.py check
python scripts/template_bundle.py --check
python scripts/release_manifest.py --check
python scripts/check_docs_imports.py
python -m unittest discover -v -s tests/verification -p test_*.py
```

### 遠端完整 CI（合併前由 GitHub Actions 驗證）

- Linux `-race`、真 Redis、真三庫（PostgreSQL 18.7 / MySQL 8.4 / SQLite）、覆蓋率門檻（整體 ≥ 92.00%、逐套件 ≥ 90.00%）、Bookstore E2E、SignalR E2E、5 項演練與三語系 Docusaurus 建置。

---

## 8. 執行順序總覽

1. **WP-C1**：`kernel/cache` → `persistence/uow` → `kernel/di` / `kernel/runtime` / `kernel/app` / `pangolintest` → `platform/cache` (`NewScoped`) → `platform/cache/redis` (`KernelCache` + `redis.Module`)。
2. **WP-C2**：`security/keyring` → `modules/identity` → `modules/apikey`（含 Touch 節流）→ `tenancy`（含 Request Memo）→ `security/scope`（`organization` / `hierarchy`）→ `security/policy`（`CachedGrantStore`）。
3. **WP-C3**：`platform/settings` → `platform/features` → `platform/i18n` → `persistence/tenantdb`（`RouteCache`）→ `modules/tenantmanagement`。
4. **WP-C4**：`ADR27`、T1–T6 測試與 `Fuzz*`、`contracts.py freeze-api`、`template_bundle.py`、文件與三語系同步、全量驗證報告。

---

<a id="s-cache-invariants"></a>
## 9. 核心快取不變量（INV-CACHE-001–INV-CACHE-005）

- **`INV-CACHE-001`（Host DI 與分散式啟動防呆）**：`kernel/runtime` 與 `kernel/app` 內建注入 `kernel/cache.Store` 與 `kernel/cache.Options` Singleton（`KeyPrefix` 套用至預設 `Memory`）；當 `cache.require_distributed=true` 且解析後端為 `memory` 或 `nop` 時，必須於 `StartupChecks` 前 fail-closed 拒絕啟動。
- **`INV-CACHE-002`（UOW 寫入繞過與無回滾污染）**：`uow.InWriteTransaction` 在 `ReadWrite` root 與其內巢狀 `ReadOnly` child 皆回傳 `true` 並繞過快取讀寫；`CacheInvalidateAfterCommit` 僅於交易 `Committed` 後執行，`Rollback` 或 `Unknown` 不得使快取失效或寫入髒資料。
- **`INV-CACHE-003`（並行慢讀屏障與即時撤權）**：版本戳讀取必須透過 `kcache.LoadEpoch`（`SetNX` 隨機 token 收斂）＋ `uow.CacheReadStamped`（先取戳後查 DB、寫入前核對戳記）；多層祖先快取使用 seqlock 驗證；並行慢讀絕不得於撤權／停用／刪除提交後把舊值回填進新版本戳。
- **`INV-CACHE-004`（零機密外洩與永不 Fail-Open）**：外部共享快取不得存放明文密碼雜湊、私鑰／對稱金鑰材料、TOTP 密鑰或明文 DSN；`platform/cache.NewScoped` 對 `AuthorityRevision` 做 SHA-256 摘要並以資源層 `pver` 實現 `Private` O(1) 失效；快取故障一律降級回權威來源並維持 Fail-Closed，`PurposeDSNEncryption` 金鑰撤銷於熱連線池命中時仍即刻拒絕。
- **`INV-CACHE-005`（單請求 Memo 去重與邊界清除）**：HTTP `Pipeline`、`Endpoints`、`platform/jobs.Worker` 與 `events/inbox.Worker` 入口統一安裝 `kcache.WithRequestMemo`，使同請求內 `tenancy.CachedAuthority` 去重；無 memo 的共享 `context.Background()` 永不快取；`uow.Detach` 與 `security/identity.Impersonate` 必須清除既有請求 Memo。
