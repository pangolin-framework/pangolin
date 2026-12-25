---
title: Rate Limiting & Login Brute-Force Throttling
sidebar_label: Rate Limiting
description: Multi-dimensional layered rate limiting (Fixed Window, Sliding Window, Token Bucket, Tenant-Timezone Calendar Window) and three-dimensional atomic pre-deduction login throttling.
---

:::tip[New in v0.4.0]
`v0.4.0` introduces `platform/ratelimit` with four algorithms, layered Global/Edition/Tenant/Org/User/IP policies, standard RFC headers, and a three-dimensional login brute-force throttler with familiar-source exemption.
:::

## Multi-Dimensional Layered Rate Limiting (`ratelimit.Engine`)

`ratelimit.Engine` supports four algorithms with identical Memory and Redis Lua semantics:

- `FixedWindow`: fixed-duration bucket
- `SlidingWindow`: weighted sliding window counter
- `TokenBucket`: continuous refill rate with burst capacity
- `CalendarDay` / `CalendarMonth`: resets at local midnight or month start in the **tenant's IANA timezone**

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

The middleware exclusively trusts `transport/http.ClientFromContext` (never raw `X-Forwarded-For`), emits `RateLimit-Limit`, `RateLimit-Remaining`, and `RateLimit-Reset`, and returns HTTP `429` Problem Details with `Retry-After`.

## Three-Dimensional Atomic Login Throttling (`LoginThrottler`)

Before running expensive Argon2id verification, `ratelimit.NewLoginThrottler` atomically reserves attempts across three dimensions with capped exponential backoff:

1. **`(account, source)`**: tightest defense against targeted credential stuffing.
2. **`source`**: password spraying across many accounts from one IP/source.
3. **`account`**: distributed brute-force across many IPs against one account.

**Familiar-Source Exemption**: calling `RecordSuccess` clears the `(account, source)` failure streak and marks that source as familiar for `FamiliarTTL`. Legitimate users logging in from a familiar device are never locked out by an external distributed attack triggering the `account` dimension (while still respecting their own `(account, source)` threshold).
