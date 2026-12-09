# ADR15：可 DI 注入統一時鐘（`kernel/clock`）、反繞過靜態檢查與兩段式發版硬鎖

- 狀態：已定案（於 `v0.7.1` 實作並通過全倉自檢與跨三資料庫驗證）
- 關聯規範：`design/panGOlin-framework_實作規範書.md` §3、§13、`tools/archguard`、`scripts/local_ci.py`

## 背景與問題

在 `v0.7.0` 之前，框架內部的時間來源呈現三種分裂狀態：

1. **零散函式簽名**：約 30 個組件各自定義 `WithClock(func() time.Time)` 或 `Clock func() time.Time`，沒有統一介面，無法直接經由 DI 容器自動注入。
2. **隱藏硬寫與半套注入**：17 個關鍵組件（含 `platform/jobs`、`events/database`、`events/postgres`、`platform/jobs/postgres`、`persistence/idempotency`、`platform/audit`、`platform/cache`、`platform/cache/redis`、`platform/ratelimit.Middleware`、`security/authn.Validator`、`security/keyring`、`security/policy/database`、`modules/realtime`、`observability` 等）在生產程式碼或 SQL 中直接呼叫 `time.Now()`、`time.Sleep()`、`time.After()`、`time.NewTimer()` 或 PostgreSQL `now()`，導致測試被迫使用真實等待（如 `40ms` 租約 + `time.Sleep(50ms)`），在 CI 負載抖動下頻繁發生假性逾時／競態失敗。
3. **發版流程缺乏不可變 Tag 防呆**：舊流程允許把 `main` 與 release tag 一起推送、允許刪除或搬動既有遠端 release tag，且一次推送 5 個 tag（根模組 + 4 子模組）會觸發 GitHub Actions「單次推送 > 3 個 tag 靜默略過 `on: push: tags:` workflow」限制，並破壞 Go Module Checksum Database（`sum.golang.org`）不可變性。

## 決策

### 1. 雙層零依賴 `kernel/clock` 套件（D1 + D2）

建立零框架內部依賴的 `kernel/clock`（僅依賴 Go 標準庫 `context`、`sync`、`time`）：

- **`Clock`（單方法最小介面）**：`Now() time.Time`，供所有僅需時間戳的業務與框架組件注入；提供 `clock.Func` 轉接器與 `clock.Effective(clk)` / `clock.NowFunc(clk)` 防 nil（含 typed-nil）輔助函式。
- **`TimerClock`（擴充介面，內嵌 `Clock`）**：`NewTimer(d)`、`NewTicker(d)`、`AfterFunc(d, fn)`、`Sleep(ctx, d)`，供需要排程、重試退避、租約續約或超時控制的組件使用。
- **`System()`**：零配置生產單例，同時實作 `Clock` 與 `TimerClock`。
- **`*Fake`**：執行緒安全確定性假時鐘，同時實作 `Clock` 與 `TimerClock`，支援 `Set`、`Advance`（依時間順序精確觸發所有到期 Timer/Ticker/AfterFunc/Sleep，Ticker 採 $O(1)$ 快轉不漏滴答且不阻塞）、`WaitForWaiters` 與 DST 跳轉輔助，並提供哨兵時間 `clock.SentinelTime`（`2099-01-01T00:00:00Z`）供執行期驗證「絕無任何路徑偷偷回退至牆鐘 `time.Now()`」。

### 2. Host 內建 DI Singleton 自動注入（D3）

- `kernel/di` 提供 `ClockKey`、`TimerClockKey`、`ProvideClock`、`ReplaceClock`、`ResolveClock`、`ResolveTimerClock`（與 `module.Contract[clock.Clock]()` / `module.Contract[clock.TimerClock]()` 精確同鍵）。
- `kernel/module.Composition` 新增 `ProvideBuiltIn(...)`：由 `kernel/runtime`（`Options.Clock`，亦透出為 `app.WithClock`）於 `Start`／`StartRoot` 階段自動註冊為 Host 內建 Singleton，**所有模組建構子可直接注入 `clock.Clock` 或 `clock.TimerClock`，無需樣板 `DependsOn`**。
- 模組不得重複 `Provide`/`Export` 內建時鐘；測試與特殊部署須透過具審計理由的 `Replace`／`ReplaceContract`（或 `Options.Clock`／`app.WithClock`）覆寫，並記錄於 `ReplacementLog()`。

### 3. 全倉統一介面與 SQL `now()` 參數化（D1 + D4）

- 框架內所有既有的 `func() time.Time` 選項／欄位統一升級為 `clock.Clock`，所有硬寫或半套組件補齊可注入 `clock.Clock` / `clock.TimerClock`。
- `events/postgres`（14 處）與 `platform/jobs/postgres`（9 處）全部 DML SQL 的 `now()` 全面參數化為 `s.clock.Now().UTC()`，確保 PostgreSQL 與 MySQL／SQLite 在時間語意上完全一致且可被哨兵時鐘（2099）端到端驗證。

### 4. `tools/archguard` 五條反繞過規則（框架自檢 + 生成專案預設啟用）

於 `tools/archguard` 新增 5 條零外部依賴 `go/ast` 靜態規則：

1. `CLOCK_NO_DIRECT_WALL_CLOCK`：禁止生產碼直接呼叫 `time.Now`、`time.Since`、`time.Until`（含 `import t "time"` 別名與函式值繞過）。
2. `CLOCK_NO_DIRECT_SLEEP_OR_TIMER`：禁止生產碼直接呼叫 `time.Sleep`、`time.After`、`time.AfterFunc`、`time.NewTimer`、`time.NewTicker`、`time.Tick`。
3. `CLOCK_NO_INLINE_SYSTEM_CLOCK`：禁止在業務函式內私建 `clock.System()` 或對字面 `nil` 呼叫 `clock.Effective(nil)`／`clock.EffectiveTimer(nil)`／`clock.Func(nil)`（組裝層 `cmd/`、`bootstrap/`、預設回退 `clock.Effective(cfg.Clock)` 與 `kernel/clock` 自身例外）。
4. `CLOCK_NO_SQL_WALL_CLOCK`：掃描 Go 內嵌 SQL 字串中的 `NOW()`、`CURRENT_TIMESTAMP`、`DATETIME('now')`、`UNIXEPOCH()` 等 SQL 牆鐘函式（排除 DDL `DEFAULT` 定義）。
5. `TEST_NO_WALL_CLOCK_WAIT`：於 `*_test.go` 偵測未標註的 `time.Sleep`／`time.After`，強制改用 `*clock.Fake` 或通道同步。

- 明確逃生口皆須附非空理由：`//archguard:allow-wall-clock reason=...`、`//archguard:allow-sql-wall-clock reason=...`、`//archguard:allow-test-wait reason=...`。
- 透過 `DiscoverNestedGoModules` 動態掃描全倉所有嵌套 Go 子模組（零硬寫清單），框架自檢與 `pangolin new` 生成專案皆預設開啟。

### 5. 發版兩段式硬鎖與 `retract v0.7.0`

- `scripts/local_ci.py`（`.githooks/pre-push`）強制四條硬鎖：禁止刪除或搬動遠端 `v*` / `<submod>/v*` tag、禁止 `main` 與 release tag 同次推送、要求 tag 指向的 commit 已存在於遠端 `origin/main`、禁止根 tag 與超過 3 個 tag 同次推送（避開 GitHub Actions 3-tag 觸發上限）。
- `v0.7.1` 於根模組與全部 4 個可發布子模組 `go.mod` 加上 `retract v0.7.0` 取代早期搬動 tag 所致的 `sum.golang.org` 雜湊漂移。

## 後果

- **正面**：全框架與使用者模組的時間相依邏輯 100% 可確定性測試，徹底根除 CI 牆鐘抖動測試；靜態護欄機械式防止未來的私下繞過；發版流程從工具層根絕誤刪／誤搬 tag 與略過 workflow 的事故。
- **取捨**：從 `v0.6.0`/`v0.7.0` 升級且先前直接呼叫 `WithClock(fn)` 的呼叫端須將 `func() time.Time` 改為傳入 `clock.Clock`（或以 `clock.Func(fn)` 一行轉接）；作為 `v0.x` 前置演進且 `v0.7.0` 已宣告 `retract`，統一單一簽名遠優於長期維護雙套 API。
