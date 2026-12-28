---
title: Redis アダプタ（platform/cache/redis）
sidebar_label: Redis アダプタ
description: go-redis/v9 を隔離した独立 Go サブモジュール。複数インスタンス向けの Redis Cache・EphemeralStore・Locker・RateLimitStore・LoginThrottleStore の Lua 原子バックエンドを一括提供します。
---

:::tip[New in v0.4.0]
`platform/cache/redis` は `github.com/redis/go-redis/v9` をコア `go.mod` の外に完全隔離した独立 Go サブモジュールであり、複数インスタンスで Redis バックエンドが必要な場合にのみ導入します。
:::

## サブモジュールのインストール

```bash
go get github.com/pangolin-framework/pangolin/platform/cache/redis@v0.11.0
```

## 提供される Redis Lua バックエンド

コア `go.mod` を最小に保つため、`platform/cache/redis` は単一ノード向けと同一インターフェースで動作する 5 種類の共有 Redis Lua 実装を提供します：

| コンストラクタ | 対応ポート／用途 | 関連ドキュメント |
|---|---|---|
| `NewKernelCache` / `Module` | 複数インスタンス共有の `kernel/cache.Store`／`SetNXStore`（参照カウント付き Singleflight；`runFlight` は `SetNX` で書き戻し、競合 `Delete` 時は `deleted` フラグで `Del` 掃除）を提供し、監査付き `b.Replace` で Host 標準の DI シングルトンを置換。ホストの `di.CacheOptionsKey` を保持し、`WithPrefix` 省略時のみ `KeyPrefix` を継承（明示的な `WithPrefix("")` は空プレフィックスを保持；`AppName`／`AppVersion` 指定時は `ScopedOptions` を転送して `platform/cache.NewScoped` もエクスポート） | [キャッシュと短期状態](cache.md) |
| `NewCache` | 複数インスタンス共有の `cache.Store`（自動 Scope キーと明示的 `HostResource`） | [キャッシュと短期状態](cache.md) |
| `NewEphemeralStore` | 短期認証状態 `cache.EphemeralStore`（`SetNX`・`GetAndDelete`・`CompareAndSwap`・`IncrementWindow`） | [キャッシュと短期状態](cache.md) |
| `NewLocker` | Cluster Hash Tag 付き Lua スクリプトで原子ロック取得＋単調増加 Fencing Token を実現 | [分散ロック](distributed-locks-and-redis.md) |
| `NewRateLimitStore` | 複数インスタンス共有の `RateLimitStore` バックエンド | [レート制限とログインスロットリング](rate-limiting.md) |
| `NewLoginThrottleStore` | 複数インスタンス共有の `LoginThrottleStore` バックエンド | [レート制限とログインスロットリング](rate-limiting.md) |

## 次のステップ

- **[キャッシュと短期状態](cache.md)**：`cache.Store`・`Typed[T]`・`HostResource`・`EphemeralStore` の使い方を学びます。
- **[分散ロック](distributed-locks-and-redis.md)**：Memory・PostgreSQL Advisory Lock・Redis 分散ロックの Fencing 保証を比較します。
- **[レート制限とログインスロットリング](rate-limiting.md)**：HTTP レート制限とログイン総当たり防御を設定します。
