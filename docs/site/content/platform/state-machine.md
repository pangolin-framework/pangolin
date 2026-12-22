---
title: 宣告式狀態機（State Machine）
sidebar_label: 宣告式狀態機
description: 零外部依賴泛型狀態機：啟動期圖形驗證、Mermaid 匯出、UOW 交易邊界與租戶檢查、同步／非同步 Guard、權限檢查、狀態事件與三資料庫遷移歷史。
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `platform/statemachine` 與三資料庫歷史儲存 `platform/statemachine/database`（遷移 `4800001_statemachine_history.sql`），完整支援 PostgreSQL（含 `FORCE RLS`）、MySQL 8.4 與 SQLite。`v0.5.1` 強化 `CanFire`／`PermittedTriggers` 租戶核對、Authorizer 錯誤 fail-closed 傳遞與轉換中途 Hook 失敗自動標記 UOW rollback-only。
:::

## 核心設計與 UOW 交易邊界

`platform/statemachine` 提供純標準庫、型別安全的泛型狀態機 `Definition[E, S, T]`，將狀態轉換嚴格約束於 panGOlin 的工作單元與多租戶安全邊界內：

- **啟動期圖形驗證**：`Build()` 自動檢查空初始狀態、未宣告目標狀態與非可達狀態（`UnreachableStates()`），並支援 `Mermaid()` 匯出標準 `stateDiagram-v2` 狀態圖。
- **嚴格 UOW 與租戶邊界**：`Runner.Fire` 必須在可寫入的 `uow.Within` 交易內執行，`Fire`、`CanFire` 與 `PermittedTriggers` 一律核對受保護實體的 Tenant 擁有權，絕不允許交易外裸改狀態或跨租戶越權觸發。
- **同步／非同步 Guard 與權限守衛**：支援 `Permit`、`PermitDynamic`、`InternalTransition`、`Ignore`、`OnEntry`／`OnExit`、`GuardFunc` 以及 `RequirePermission`；非法轉換回傳結構化原因碼而非模糊字串。
- **反查可執行動作**：`CanFire` 與 `PermittedTriggers` 讓前端表單與 API 能依當前狀態、權限與 Guard 動態呈現可用操作按鈕。
- **同交易事件與遷移歷史**：每次成功轉換於同一 UOW 交易內發佈 `StateChangedEvent`，並可透過 `platform/statemachine/database.HistoryRecorder`（`WithOnTransition` Hook 或 `LocalHandler`）與業務變更原子寫入遷移歷史表。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/platform/statemachine"
	smdb "github.com/pangolin-framework/pangolin/platform/statemachine/database"
)

type Order struct {
	ID       string
	TenantID string
	Status   string
}

func buildOrderMachine(store *smdb.HistoryStore) (*statemachine.Runner[*Order, string, string], error) {
	b := statemachine.NewBuilder[*Order, string, string](
		"order",
		func(o *Order) string { return o.Status },
		func(o *Order, next string) { o.Status = next },
	).
		Initial("draft").
		WithEntityID(func(o *Order) string { return o.ID }).
		WithTenantID(func(o *Order) string { return o.TenantID })

	b.State("draft").
		Permit("submit", "pending", statemachine.RequirePermission[*Order, string, string]("orders.submit"))
	b.State("pending").
		Permit("approve", "approved", statemachine.RequirePermission[*Order, string, string]("orders.approve")).
		Permit("reject", "rejected", statemachine.RequirePermission[*Order, string, string]("orders.approve"))
	b.State("approved")
	b.State("rejected")

	def, err := b.Build()
	if err != nil {
		return nil, err
	}
	recorder := smdb.NewHistoryRecorder[*Order, string, string](store)
	return statemachine.NewRunner(def, statemachine.WithOnTransition(recorder.OnTransition))
}

func submitOrder(ctx context.Context, runner *statemachine.Runner[*Order, string, string], order *Order) error {
	_, err := runner.Fire(ctx, order, "submit")
	return err
}
```
