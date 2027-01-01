---
title: 選配可 DI UUID（kernel/uid）
sidebar_label: 可注入 UUID
description: 零外部依賴的 UUIDv7/v4 與確定性測試替身介面，比照 kernel/clock 採建構子注入並由 Host 自動提供預設 Singleton。
---

# 選配可 DI UUID（`kernel/uid`）

`github.com/pangolin-framework/pangolin/kernel/uid` 提供零第三方依賴的可注入 UUID 契約、單調遞增 **RFC 9562 UUIDv7**、純隨機 UUIDv4 與測試用確定性 `Fake`，方便下游應用在需要可預測主鍵或有序索引時注入使用。

## 三大不分裂原則

1. **選配而非強制**：不設 `archguard` 強制規則；應用可自由使用 `uid.Generator`、`platform/sequence` 或自訂字串 ID。
2. **既有模組 ID 不變**：既有框架模組維持 `<prefix>_<hex>` 格式。
3. **多型參照維持 `string`**：跨模組多型目標欄位（如 `object_id`）維持 `TEXT` / `VARCHAR(128)`。

## 核心 API 與 Host 內建注入

- `type UUID [16]byte`：大端序儲存，支援 `Parse` / `MustParse`、`String()`、`Text` / `JSON`、`sql.Scanner` 與 `driver.Valuer`（預設輸出標準 36 字元字串以相容 PG / MySQL / SQLite）。
- `NewV7(clk clock.Clock)`：前 48 bits 源自注入之 `clock.Effective(clk)` 毫秒時間戳，同毫秒內單調遞增（`rand_a` 最高位清零）。
- `NewV4()`：純 `crypto/rand` RFC 9562 Version 4。
- `NewFake(seed ...UUID)` / `NewSequentialFake(prefix uint64)`：供測試固定輸出並斷言新建主鍵。
- `kernel/runtime` 與 `kernel/app`（含 `WithUID(gen)`）預設將 `uid.Generator` 註冊為 Singleton（預設 `NewV7` 並透過 `DependsOn: []di.Token{di.ClockKey}` 跟隨 `ReplaceClock`）。

```go
gen := uid.NewV7(clk)
id, err := gen.NewUUID()

// 測試替身
fake := uid.NewSequentialFake(1)
app.Run(ctx, app.WithUID(fake))
```
