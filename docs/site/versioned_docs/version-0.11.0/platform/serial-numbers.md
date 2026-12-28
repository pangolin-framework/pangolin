---
title: 發號機與里程表序號（Sequence & SerialNumber）
sidebar_label: 序號與發號機
description: 跨三資料庫原子序列計數器、程式定義靜態編碼產生器，以及租戶自組混合進位里程表發號機（含多層 OverflowTiers 與零停機擴容）。
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `platform/sequence`（遷移 `4800002_sequence.sql`）、`modules/serialnumber` 與管理端 `modules/serialnumber/http`，全程零新第三方依賴且支援 PostgreSQL、MySQL 8.4 與 SQLite。`v0.5.1` 新增補丁遷移 `4800009_sequence_v051.sql`（PostgreSQL Host 層 RLS 支援與 MySQL 大小寫敏感校對序），並修補自訂多字元符號盤靜態唯一性證明、回溯式 `Start` 解析、定長前綴 `CounterKey`、96-bit `StructureHash`、三庫 `int64` 溢位保護、MySQL 單語句無死鎖遞增、`PermissionManageGlobal` 全域權限與分頁溢位防護。
:::

## 層一：跨三資料庫原子計數器與靜態編碼（`platform/sequence`）

`platform/sequence` 提供隨呼叫端 UOW 交易原子提交或回滾的單調計數器：

- **三庫原子遞增與溢位防護**：PostgreSQL 與 SQLite 採單語句 `INSERT ... ON CONFLICT DO UPDATE ... WHERE value <= ? RETURNING`（SQLite 另驗 `typeof(value) = 'integer'` 防止浮點提升）；MySQL 8.4 採單語句 `INSERT ... ON DUPLICATE KEY UPDATE value = IF(value <= ?, LAST_INSERT_ID(value + ?), ...)` 並於同一 UOW 交易連線讀取 `SELECT CAST(LAST_INSERT_ID() AS SIGNED)`，消除 InnoDB 1213 死鎖、交易回滾即回收號碼，且觸達 `int64` 上限時一致回傳 `sequence.ErrOverflow`。
- **單筆與批次配號**：支援 `Next`、`NextBatch`（租戶隔離）與 `NextBatchHost`（Host 層全域批次）。
- **程式定義格式（`CodeGenerator`）**：透過 `Define` 註冊如 `M-{yyyy}-{seq:4}` 的範本；期間重置範圍由最細日期欄位（`{yyyy}`／`{MM}`／`{dd}`）自動推導，並透過 `platform/i18n.Manager.ResolveTenantTimezone` 依租戶時區切期；溢位策略可選 `OverflowWiden` 或 `OverflowReject`。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/sequence"
)

func nextMemberCode(ctx context.Context, store *sequence.Store) (string, error) {
	gen, err := sequence.NewCodeGenerator(store)
	if err != nil {
		return "", err
	}
	if err := gen.Define(
		"member-code",
		"M-{yyyy}-{seq:4}",
		sequence.WithOverflow(sequence.OverflowReject),
	); err != nil {
		return "", err
	}
	return gen.Next(ctx, "member-code")
}
```

## 層二：租戶自組里程表發號機（`modules/serialnumber`）

`modules/serialnumber` 讓租戶透過管理介面或設定自由組裝文件編號規則，並複用 `platform/settings`（Host G 層／Tenant T 層整棵取代，零新增資料表）：

- **結構化片段（`Segment`）**：支援 `literal`（固定常值）、`date`（日期格式）、`field`（`CodeSet` 枚舉與 `ContextValue` 上下文欄位）以及 `disk`（`digit` 數字／`alpha` 英文字母／`custom` 自訂符號盤），JSON 反序列化支援鍵序無關與大小寫不敏感 camelCase。
- **混合進位里程表引擎**：多個符號盤（含中間分隔字元）等價於單一 `int64` 計數器，自動進位並保留格式可讀性；編譯期靜態驗證層內符號盤單射唯一性（杜絕變長自訂符號串接撞號）、採動態規劃回溯解析 `Start` 起始值，並內建 D7 日期階層檢核避免非法重置週期組合。
- **多層 `OverflowTiers` 與不交集證明**：主進位空間用盡時無縫切換至下一個溢位層（支援同寬異符號或不同寬度），建構期靜態證明各層字元輸出集合兩兩互斥，杜絕跨層撞號；以 24 字元（96-bit）`StructureHash` + `TierEpoch` 搭配定長前綴 `CounterKey` 雜湊區分結構變更與尾端追加新溢位層，線上尾端追加溢位層**免切期、免重設計數器**（修改或縮減既有 `OverflowTiers` 會遞增 `TierEpoch` 開啟新計數空間，建議於切期點操作並為業務表加上 `UNIQUE` 約束）。
- **唯一性範圍與 `v0.5.0` 升級**：發號機於單一 `(tenant, dispenser, period, counter-key)` 空間內保證單射唯一；若要求人類可讀字串跨不同 `ContextValue.Key` 全域唯一，呼叫端須確保 `Key ↔ Text` 一對一對應並於業務表設置 `UNIQUE` 約束。自 `v0.5.0` 跨版升級之既有資料庫可於停寫視窗呼叫 `serialnumber.DetectLegacyV050Counters` 與 `serialnumber.MigrateV050CountersStrict`（`v0.8.0` 新增，支援 `V050MigrationOptions{DryRun: true, Strict: true}` 預檢與 PostgreSQL `BYPASSRLS` 角色檢查；另保留 `MigrateV050Counters`）延續舊 8-hex 計數高水位。
- **容量預警事件**：當空間使用率跨越設定門檻時，於同交易發出 `CapacityWarningEvent` Local Event。
- **管理端 HTTP API（`modules/serialnumber/http`）**：提供 `/serial-numbers/catalog`、`/serial-numbers/sources/{source}/values`、`/serial-numbers/validate` 與 `/serial-numbers/dispensers[/{name}]`。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func dispenseOrderNumber(ctx context.Context, svc *serialnumber.Service, inputs map[string]string) (string, error) {
	return svc.Next(ctx, "sales-order", inputs)
}

func mountSerialNumberRoutes(svc *serialnumber.Service, auth policy.Authorizer) (*snhttp.Handler, error) {
	return snhttp.NewHandler(svc, auth)
}
```
