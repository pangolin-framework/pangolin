---
title: 分散キャッシュ・分散ロックと Redis Adapter
description: 型安全な Typed Cache、一括 GetMany/SetMany、明示的 Host Key、短期認証状態 EphemeralStore、Fencing Token 付き分散ロックおよび独立した platform/cache/redis サブモジュール。
---

:::tip[New in v0.4.0]
`v0.4.0` では `platform/cache` にジェネリック `Typed[T]`・明示的 `HostResource`・一括 `GetMany`/`SetMany`・原子的な `EphemeralStore` を追加し、`platform/lock`（Memory / PostgreSQL Advisory Lock）と独立 Go サブモジュール `platform/cache/redis` を提供します。
:::

## 型安全キャッシュ・一括読み書き・明示的 Host Key

`platform/cache` は中立インターフェース `cache.Store` でメモリと Redis を抽象化し、`cache.Typed[T]` で型安全なシリアライズと Stampede 防止を提供します：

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
	// 明示的 Host Key はテナント束縛を必要とせず、テナントキーと構造上衝突しません
	res := cache.HostResource("editions", "plan", "pro")
	return typed.Load(ctx, res, 5*time.Minute, func(context.Context) (PlanSummary, error) {
		return PlanSummary{Code: "pro", Quota: 1000}, nil
	})
}
```

## 短期認証状態の原子的ストア（`EphemeralStore`）

ログイン Challenge、Device Registration、Nonce リプレイ防止、スロットリングカウンタは共通インターフェース `cache.EphemeralStore`（`SetNX`、`GetAndDelete`、`CompareAndSwap`、`IncrementWindow`）を利用し、単一ノードでは `cache.NewMemoryEphemeral`、複数ノードでは `platform/cache/redis` の Lua バックエンドを同一契約で切り替えられます。

## 分散ロックと Fencing Token（`platform/lock`）

`platform/lock` は中立 `Locker`／`Lease` ポートを定義し、取得ごとに単調増加する `FencingToken()`、`AcquireWait`、`StartAutoRenew` を提供します：

- 単一ノード／テスト：`lock.NewMemory()`
- PostgreSQL：`platform/lock/postgres`（リースごとに専用 `*sql.Conn` で `pg_try_advisory_lock` を保持；既定の `FencingToken()` カウンタは単一インスタンス限定のため、**複数ノード／再起動を跨ぐ古い書き込み防止には `postgres.WithFencingSource(postgres.TableFencing(...))` の注入が必須**）
- Redis 複数ノード：`platform/cache/redis`（Cluster Hash Tag 付き Lua スクリプトで原子取得・延長・解放と単調増加 Fencing Token を実現）

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/platform/lock"
)

func runExclusive(ctx context.Context, locker lock.Locker) error {
	lease, err := lock.AcquireWait(ctx, locker, "billing:reconcile", 30*time.Second)
	if err != nil {
		return err
	}
	defer lease.Release(context.WithoutCancel(ctx))
	stop, _ := lock.StartAutoRenew(ctx, lease, 30*time.Second, 10*time.Second)
	defer stop()
	_ = lease.FencingToken()
	return nil
}
```

## 独立した `platform/cache/redis` サブモジュール

コア `go.mod` を最小に保つため、`github.com/redis/go-redis/v9` は独立サブモジュール `platform/cache/redis` に隔離され、`NewCache`・`NewEphemeralStore`・`NewLocker`・`NewRateLimitStore`・`NewLoginThrottleStore` を一括提供します：

```bash
go get github.com/pangolin-framework/pangolin/platform/cache/redis@v0.8.1
```
