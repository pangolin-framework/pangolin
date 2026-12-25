---
title: レート制限とログイン総当たり防御
sidebar_label: レート制限と総当たり防御
description: 多次元階層レート制限（固定窓・スライディング窓・Token Bucket・テナントタイムゾーン暦窓）と 3 次元原子的ログインスロットリング。
---

:::tip[New in v0.4.0]
`v0.4.0` では `platform/ratelimit` を追加し、4 種のアルゴリズム、Global／Edition／Tenant／Org／User／IP 階層ポリシー、標準 RFC ヘッダー、および「既知ソース誤ロック防止」を備えた 3 次元ログイン総当たり防御を提供します。
:::

## 多次元階層レート制限（`ratelimit.Engine`）

`ratelimit.Engine` は Memory と Redis Lua で同一セマンティクスの 4 アルゴリズムをサポートします：

- `FixedWindow`：固定時間窓
- `SlidingWindow`：重み付きスライディング窓
- `TokenBucket`：連続補充＋バースト容量
- `CalendarDay` / `CalendarMonth`：**テナントの IANA タイムゾーン**基準で日次・月次リセット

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

ミドルウェアは `transport/http.ClientFromContext` で検証済みのクライアント IP のみを信頼し、`RateLimit-Limit`・`RateLimit-Remaining`・`RateLimit-Reset` を出力し、超過時は `429` Problem Details と `Retry-After` を返します。

## 3 次元原子的ログインスロットリング（`LoginThrottler`）

`ratelimit.NewLoginThrottler` は Argon2id 検証の**前**に 3 次元を単一の原子操作で事前消費し、指数バックオフを適用します：

1. **`(account, source)`**：単一ソースから特定アカウントへの集中的な試行防御。
2. **`source`**：単一 IP から複数アカウントへのパスワードスプレー防御。
3. **`account`**：複数 IP からの分散総当たり攻撃防御。

**既知ソース誤ロック防止**：ログイン成功時に `RecordSuccess` を呼ぶと `(account, source)` カウンタをリセットし、`FamiliarTTL` の間そのソースを既知ソースとして記録します。外部ボットネット攻撃により `account` 次元が発動しても、正規ユーザーは既知端末・IP から継続してログインできます。
