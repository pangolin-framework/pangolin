---
title: 任意 DI UUID（kernel/uid）
sidebar_label: DI 対応 UUID
description: kernel/clock に準拠した外部依存ゼロの UUIDv7/v4 生成器と決定論的テストダブル。
---

# 任意 DI UUID（`kernel/uid`）

`github.com/pangolin-framework/pangolin/kernel/uid` は、単調増加 **RFC 9562 UUIDv7**・UUIDv4・決定論的 `Fake` を提供する任意の DI 注入可能な UUID 契約です。

## 3 つの非分裂原則

1. **強制ではない**：`archguard` で UUID の利用を強制しません。
2. **既存モジュール ID は不変**：既存モジュールの `<prefix>_<hex>` 形式を維持します。
3. **多相参照は `string` を維持**：`object_id` などは `TEXT` / `VARCHAR(128)` のままです。

## 主な API と組み込み DI

- `type UUID [16]byte`：ビッグエンディアン格納、`Parse` / `MustParse`、Text/JSON、`sql.Scanner`、`driver.Valuer` 対応。
- `NewV7(clk clock.Clock)`：`clock.Effective(clk)` に連動する単調増加 UUIDv7。
- `NewV4()`：`crypto/rand` による UUIDv4。
- `NewFake(seed ...UUID)` / `NewSequentialFake(prefix uint64)`：テスト用決定論的 Fake。
- `kernel/runtime` および `kernel/app`（`WithUID(gen)`）が既定 Singleton を自動登録します。

```go
gen := uid.NewV7(clk)
id, err := gen.NewUUID()

// テスト用 Fake
fake := uid.NewSequentialFake(1)
app.Run(ctx, app.WithUID(fake))
```
