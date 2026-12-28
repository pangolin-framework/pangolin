---
title: 限流與登入防爆破節流
sidebar_label: 限流與防爆破
description: 多維度分層限流（固定窗、滑動窗、Token Bucket、租戶時區日曆窗）與三維度原子預扣登入防爆破節流。
---

:::tip[New in v0.4.0]
`v0.4.0` 新增 `platform/ratelimit`，提供四種限流演算法、全域／方案／租戶／組織／使用者／IP 分層策略、標準 RFC Header，以及具「熟悉來源免誤鎖」機制的三維度登入防爆破節流器。
:::

## 多維度分層限流（`ratelimit.Engine`）

`ratelimit.Engine` 支援以下四種演算法（單機 Memory 與 Redis Lua 完全同語意）：

- `FixedWindow`：固定時間窗
- `SlidingWindow`：加權滑動時間窗
- `TokenBucket`：固定速率補充＋突發容量
- `CalendarDay` / `CalendarMonth`：依**租戶 IANA 時區**（如 `Asia/Taipei`）於當地午夜或月初歸零

```go
package example

import (
	"net/http"
	"time"

	"github.com/pangolin-framework/pangolin/platform/ratelimit"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

func wrapHTTP(next http.Handler) (http.Handler, error) {
	eng, err := ratelimit.NewEngine(ratelimit.NewMemoryStore(), []ratelimit.Rule{
		{Name: "global-rps", Dimension: ratelimit.DimensionGlobal, Algorithm: ratelimit.SlidingWindow, Limit: 1000, Window: time.Minute},
		{Name: "free-daily", Dimension: ratelimit.DimensionEdition, Edition: "free", Algorithm: ratelimit.CalendarDay, Limit: 500},
		{Name: "ip-burst", Dimension: ratelimit.DimensionIP, Algorithm: ratelimit.TokenBucket, Limit: 60, Burst: 100, Window: time.Minute},
	}, ratelimit.WithFailureMode(ratelimit.FailClosed))
	if err != nil {
		return nil, err
	}
	resolver, err := pghttp.NewClientResolver([]string{"10.0.0.0/8"})
	if err != nil {
		return nil, err
	}
	return pghttp.ClientMiddleware(resolver)(ratelimit.Middleware(eng)(next)), nil
}
```

中介層只信任 `transport/http.ClientFromContext` 解析後的客戶端 IP（永不直接信任原始 `X-Forwarded-For`），自動輸出 `RateLimit-Limit`、`RateLimit-Remaining`、`RateLimit-Reset`，超限時回傳 `429` Problem Details 與 `Retry-After`。

## 登入防爆破三維度原子預扣（`LoginThrottler`）

`ratelimit.NewLoginThrottler` 在執行昂貴的 Argon2id 密碼驗證**之前**，以單一原子操作同時預扣三個維度並套用指數退避：

1. **`(account, source)`**：單一來源針對單一帳號的暴力嘗試（門檻最嚴、退避最快）。
2. **`source`**：單一來源對多個帳號的密碼噴灑攻擊（Password Spraying）。
3. **`account`**：分散式多來源針對單一帳號的撞庫攻擊。

**熟悉來源免誤鎖**：帳號從某來源登入成功呼叫 `RecordSuccess` 後，會清除該來源失敗計數並將其標記為熟悉來源（`FamiliarTTL`）。即使帳號正遭受外部 Botnet 分散式攻擊而觸發 `account` 維度鎖定，真實使用者從熟悉裝置／來源仍可正常登入（自身若連續輸錯密碼仍受 `(account, source)` 保護）。
