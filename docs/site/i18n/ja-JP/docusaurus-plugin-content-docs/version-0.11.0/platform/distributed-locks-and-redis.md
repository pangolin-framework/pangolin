---
title: 分散ロックと Fencing Token（platform/lock）
sidebar_label: 分散ロック
description: 中立 Locker／Lease インターフェース、単調増加 Fencing Token、AcquireWait、StartAutoRenew、および Memory と PostgreSQL Advisory Lock（platform/lock/postgres）バックエンド。
---

> **関連ページ**：`cache.Typed[T]`・`HostResource`・`EphemeralStore` は **[キャッシュと短期状態](cache.md)** に統合されています。独立サブモジュール `platform/cache/redis`（Redis 分散ロックを含む）は **[Redis アダプタ](redis-adapter.md)** を参照してください。

:::tip[New in v0.4.0]
`v0.4.0` では `platform/lock`（Memory / PostgreSQL Advisory Lock `platform/lock/postgres`）を追加し、バックエンド間で一貫した `Locker`・`Lease`・Fencing Token 契約を提供します。
:::

## 分散ロックと Fencing Token（`platform/lock`）

`platform/lock` は中立 `Locker`／`Lease` ポートを定義し、取得ごとに単調増加する `FencingToken()`、`AcquireWait`、`StartAutoRenew` を提供します：

- 単一ノード／テスト：`lock.NewMemory()`
- PostgreSQL：`platform/lock/postgres`（リースごとに専用 `*sql.Conn` で `pg_try_advisory_lock` を保持；既定の `FencingToken()` カウンタは単一インスタンス限定のため、**複数ノード／再起動を跨ぐ古い書き込み防止には `postgres.WithFencingSource(postgres.TableFencing(...))` の注入が必須**）
- Redis 複数ノード：`platform/cache/redis`（Cluster Hash Tag 付き Lua スクリプトで原子取得・延長・解放と単調増加 Fencing Token を実現；詳細は **[Redis アダプタ](redis-adapter.md)** を参照）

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

## 次のステップ

- **[Redis アダプタ](redis-adapter.md)**：独立サブモジュール `platform/cache/redis` を通じて複数ノード向け Redis ロック・キャッシュ・短期状態・レート制限を有効化します。
- **[キャッシュと短期状態](cache.md)**：マルチテナント分離キャッシュ、`Typed[T]`、`HostResource`、`EphemeralStore` を確認します。
