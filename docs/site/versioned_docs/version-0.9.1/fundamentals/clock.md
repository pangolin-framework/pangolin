---
title: 時鐘與時間控制（Clock DI）
sidebar_label: 時鐘與時間控制
description: 使用零依賴 kernel/clock 介面、Runtime 內建 Singleton 自動注入與確定性 *clock.Fake，根除牆鐘耦合與不穩定時間測試。
---

:::tip[New in v0.7.1]
本頁介紹 **v0.7.1** 新增的統一可 DI 注入時鐘系統（`kernel/clock`）、Host 內建 Singleton 注入與 `tools/archguard` 反繞過檢查。
:::

> **你在架構中的位置**：`kernel/runtime（自動註冊 Host 內建 Clock Singleton）→` **`[ kernel/clock：Clock / TimerClock / System() / *Fake ]`** `→ 所有框架與業務模組建構子 → tools/archguard（靜態防繞過）`
>
> **前置建議**：先閱讀[依賴注入](dependency-injection.mdx)與[架構護欄（archguard）](../reference/archguard-and-anti-patterns.md)。

## 為什麼需要統一的 `kernel/clock`？

在企業應用中，JWT 過期、工作租約（Lease）、Outbox 重試退避、排程 Cron、速率限制、快取 TTL、審計時間戳與 API Key 期限全高度依賴時間。若各模組各自直接呼叫 `time.Now()`、`time.Sleep()` 或 SQL `NOW()`：

1. **測試脆弱且緩慢**：被迫在測試中寫死 `time.Sleep(50ms)` 或極短租約，CI 負載稍有抖動就會發生不可重現的假性失敗。
2. **無法驗證跨日／DST／過期邊界**：無法瞬間快轉 30 天或跳至日光節約時間切換點。
3. **DI 無法統一替換**：零散的 `func() time.Time` 難以由容器統一管理與稽核替換。

panGOlin 在 **`kernel/clock`**（零框架內部依賴，僅依賴 Go 標準庫 `context`、`sync`、`time`）提供雙層介面與內建 DI 注入機制，並由 **`tools/archguard`** 靜態封堵任何私下繞過。

---

## 雙層介面設計：`Clock` 與 `TimerClock`

```go
package clock

import (
	"context"
	"time"
)

// Clock 是最小單方法介面，供所有只需要當前時間戳的元件注入。
type Clock interface {
	Now() time.Time
}

// TimerClock 內嵌 Clock，擴充計時器、週期滴答與可取消等待，供排程、鎖續約與退避重試使用。
type TimerClock interface {
	Clock
	NewTimer(d time.Duration) Timer
	NewTicker(d time.Duration) Ticker
	AfterFunc(d time.Duration, fn func()) Timer
	Sleep(ctx context.Context, d time.Duration) error
}
```

| 型別／函式 | 用途 | 說明 |
|---|---|---|
| `clock.System()` | 生產預設實作 | 零配置單例，同時實作 `Clock` 與 `TimerClock` |
| `clock.NewFake(start)` | 確定性假時鐘 | 執行緒安全，同時實作 `Clock` 與 `TimerClock`；支援 `Set`、`Advance`、`WaitForWaiters` 與 DST 跳轉 |
| `clock.NewSentinelFake()` | 牆鐘洩漏偵測 | 固定於 `clock.SentinelTime`（`2099-01-01T00:00:00Z`）；任何偷偷呼叫真實 `time.Now()` 的路徑會立刻因相差 70+ 年暴露 |
| `clock.Func(fn)` | 函式轉接器 | 將既有的 `func() time.Time` 轉成 `clock.Clock` |
| `clock.Effective(clk)` / `clock.EffectiveTimer(clk)` | 防 nil 回退 | 僅用於接受可選 `clk` 參數的建構子與套件內部（含 typed-nil 安全防護） |
| `clock.Since(clk, t)` / `clock.Until(clk, t)` | 經過與剩餘時間 | 取代直接呼叫 `time.Since`／`time.Until` |

---

## 透過 Runtime DI 自動注入（零樣板 `DependsOn`）

`kernel/runtime` 在 `Start` 與 `StartRoot` 啟動階段會自動將 `clock.Clock` 與 `clock.TimerClock` 註冊為 **Host 內建 Singleton**（預設為 `clock.System()`）。

**任何業務模組的建構子都能直接宣告 `clock.Clock` 或 `clock.TimerClock` 參數，不需要在 `DependsOn()` 寫額外依賴**：

```go
package orders

import (
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/module"
)

type Service struct {
	clk clock.Clock
}

// 建構子直接注入 clock.Clock —— Runtime 會自動解析 Host 內建 Singleton。
func NewService(clk clock.Clock) *Service {
	return &Service{clk: clock.Effective(clk)}
}

func (s *Service) ExpiresAt(ttl time.Duration) time.Time {
	return s.clk.Now().UTC().Add(ttl)
}

type Module struct{}

func (*Module) ModuleMetadata() module.Metadata {
	return module.Metadata{Name: "orders", Version: "1.0.0"}
}

func (*Module) Configure(b module.RootBuilder) error {
	return module.AddSingleton(b.Services(), NewService)
}
```

### 在組裝或測試中替換時鐘

- **Root App 組裝**：使用 `app.WithClock(clk)` 與 `app.OnReady(...)`（底層設定 `runtime.Options{Clock: clk}`）：
  ```go
  package orders_test

  import (
  	"context"
  	"testing"
  	"time"

  	"github.com/pangolin-framework/pangolin/kernel/app"
  	"github.com/pangolin-framework/pangolin/kernel/clock"
  	"github.com/pangolin-framework/pangolin/kernel/module"
  )

  type emptyRoot struct{}

  func (*emptyRoot) ModuleMetadata() module.Metadata {
  	return module.Metadata{Name: "root", Version: "0.1.0"}
  }

  func TestOrderExpiry(t *testing.T) {
  	fake := clock.NewSentinelFake() // 2099-01-01T00:00:00Z
  	ctx, cancel := context.WithCancel(t.Context())
  	defer cancel()
  	if err := app.Run(ctx, &emptyRoot{}, app.WithClock(fake), app.OnReady(cancel)); err != nil {
  		t.Fatalf("app.Run: %v", err)
  	}
  	fake.Advance(15 * time.Minute)
  }
  ```
- **模組層顯式替換（需審計理由）**：模組不得再次 `Provide`／`Export` 內建時鐘，若確須覆寫應透過 `b.Services().ReplaceContract(module.Contract[clock.Clock](), ..., "reason")` 或 `di.ReplaceClock(reg, clk, "reason")`，所有替換皆會記錄於 `ReplacementLog()`。

---

## 用 `*clock.Fake` 寫出零 `time.Sleep` 的確定性測試

`*clock.Fake` 的 `Advance(d)` 會依時間軸精確順序觸發所有到期中的 `Timer`、`Ticker`、`AfterFunc` 與 `Sleep`：

```go
package orders_test

import (
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

func TestDeterministicWait(t *testing.T) {
	fake := clock.NewSentinelFake()
	done := make(chan error, 1)
	go func() {
		done <- fake.Sleep(t.Context(), 10*time.Minute)
	}()
	// 等待背景 goroutine 確實註冊完計時器（零牆鐘 sleep）
	if err := fake.WaitForWaiters(t.Context(), 1); err != nil {
		t.Fatalf("expected waiter: %v", err)
	}
	// 瞬間推進 10 分鐘，測試在毫秒內完成
	fake.Advance(10 * time.Minute)
	if err := <-done; err != nil {
		t.Fatalf("unexpected sleep error: %v", err)
	}
}
```

- **為什麼推薦 `clock.NewSentinelFake()`（2099 年）？**
  若被測元件在某條 SQL（如 `NOW()`）或某個中介層（如 `time.Until`）不小心偷用了系統牆鐘，產出的時間戳會落在真實年份而非 `2099`，測試的過期與範圍斷言會立刻失敗，第一時間揪出繞過。

---

## 靜態防繞過：`tools/archguard` 時鐘規則

`tools/archguard` 提供 `EnforceClockDiscipline: true`（生產程式碼）與 `EnforceTestClockDiscipline: true`（測試程式碼），在 `go test ./...` 階段機械式封堵所有未注入時鐘的繞過行為（包含 `import t "time"` 別名、函式值賦值、行內 `clock.System()`、SQL `NOW()` 與測試中的 `time.Sleep`）。詳細規則表與顯式逃生註解請見[架構護欄（archguard）](../reference/archguard-and-anti-patterns.md)。
