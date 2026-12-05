---
title: 發號機與里程表序號（Sequence & SerialNumber）
description: 跨三資料庫原子序列計數器、程式定義靜態編碼產生器，以及租戶自組混合進位里程表發號機（含多層 OverflowTiers 與零停機擴容）。
---

:::tip[New in v0.5.0]
`v0.5.0` 新增 `platform/sequence`（遷移 `4800002_sequence.sql`）、`modules/serialnumber` 與管理端 `modules/serialnumber/http`，全程零新第三方依賴且支援 PostgreSQL、MySQL 8.4 與 SQLite。
:::

## 層一：跨三資料庫原子計數器與靜態編碼（`platform/sequence`）

`platform/sequence` 提供隨呼叫端 UOW 交易原子提交或回滾的單調計數器：

- **三庫原子遞增**：PostgreSQL 與 SQLite 採單語句 `INSERT ... ON CONFLICT DO UPDATE ... RETURNING`；MySQL 8.4 採交易內列鎖 `INSERT IGNORE` + `UPDATE` + `SELECT`，確保高併發不重複且交易回滾即回收號碼。
- **單筆與批次配號**：支援 `Next`、`NextBatch`（租戶隔離）與 `NextBatchHost`（Host 層全域批次）。
- **程式定義格式（`CodeGenerator`）**：支援如 `M-{yyyy}-{seq:4}` 的範本；期間重置範圍由最細日期欄位（`{yyyy}`／`{MM}`／`{dd}`）自動推導，並透過 `platform/i18n.Manager.ResolveTenantTimezone` 依租戶時區切期；溢位策略可選 `OverflowWiden` 或 `OverflowReject`。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/sequence"
)

func nextMemberCode(ctx context.Context, store *sequence.Store) (string, error) {
	gen, err := sequence.NewCodeGenerator(store, sequence.CodeSpec{
		Key:      "member.code",
		Template: "M-{yyyy}-{seq:4}",
		Overflow: sequence.OverflowReject,
	})
	if err != nil {
		return "", err
	}
	return gen.Next(ctx)
}
```

## 層二：租戶自組里程表發號機（`modules/serialnumber`）

`modules/serialnumber` 讓租戶透過管理介面或設定自由組裝文件編號規則，並複用 `platform/settings`（Host G 層／Tenant T 層整棵取代，零新增資料表）：

- **結構化片段（`Segment`）**：支援 `const`、`date`、`source`（`CodeSet` 枚舉與 `ContextValue` 上下文欄位）以及 `wheel`（數字／英文字母／自訂符號盤），JSON 反序列化支援鍵序無關與大小寫不敏感 camelCase。
- **混合進位里程表引擎**：多個符號盤（含中間分隔字元）等價於單一 `int64` 計數器，自動進位並保留格式可讀性；內建 D7 日期階層檢核避免非法重置週期組合。
- **多層 `OverflowTiers` 與不交集證明**：主進位空間用盡時無縫切換至下一個溢位層（支援同寬異符號或不同寬度），建構期以 `O(m * |Σ|)` 演算法靜態證明各層字元輸出集合兩兩互斥，杜絕跨層撞號；以 `StructureHash` + `TierEpoch` 區分結構變更與尾端追加新溢位層，線上追加溢位層**免切期、免重設計數器**。
- **容量預警事件**：當空間使用率跨越設定門檻時，於同交易發出 `CapacityWarningEvent` Local Event。
- **管理端 HTTP API（`modules/serialnumber/http`）**：提供 `/serial-numbers/catalog`、`/serial-numbers/sources/{source}/values`、`/serial-numbers/validate` 與 `/serial-numbers/dispensers[/{name}]`。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/serialnumber"
	snhttp "github.com/pangolin-framework/pangolin/modules/serialnumber/http"
)

func dispenseOrderNumber(ctx context.Context, svc *serialnumber.Service, values map[string]string) (string, error) {
	res, err := svc.Dispense(ctx, "sales.order", values)
	if err != nil {
		return "", err
	}
	return res.Code, nil
}

func mountSerialNumberRoutes(svc *serialnumber.Service) *snhttp.Handler {
	return snhttp.NewHandler(svc)
}
```
