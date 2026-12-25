---
title: 事件驅動 Saga（modules/processmanager）
sidebar_label: 事件驅動 Saga
description: 透過 Inbox／Outbox 同交易推進的持久化 Saga 狀態機，支援 TimeoutJobDefinition、timeout_token Effectively-Once 逾時保護與自動逆向補償。
---

> **相關頁面**：單流程 DB-backed 長流程工作流引擎（`modules/workflow`）請見 **[長流程工作流](workflow-and-saga.md)**。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `modules/processmanager`（遷移 `4800006_processmanager.sql`），完整支援 PostgreSQL（含 `FORCE RLS`）、MySQL 8.4 與 SQLite。`v0.5.1` 新增補丁遷移 `4800012_processmanager_v051.sql` 補齊完整 Scope 隔離，並強化 `ScheduleTimeout` 與真實 `jobs/database.Store` 的整合。
:::

## 事件驅動流程管理／Saga（`modules/processmanager`）

跨模組或跨服務協作時，`modules/processmanager` 透過 Inbox 事件與 Outbox 指令驅動持久化 Saga 狀態機：

- **與 Inbox／Outbox 同交易推進**：`HandleInboxEvent` 依 `CorrelationID` 載入或建立流程實例，於同一 UOW 交易內推進狀態、寫入下一步 Outbox 事件與逾時排程。
- **Effectively-Once 逾時保護**：每次排程逾時皆產生唯一 `timeout_token` 並交由 `TimeoutJobDefinition` 觸發；`HandleTimeout` 驗證 `timeout_token` 是否仍為當前有效階段，避免過期逾時 Job 誤觸補償。
- **自動逆向補償**：任一步驟失敗或逾時後，依已執行步驟逆序執行 `Compensate` 動作，確保跨服務最終一致性。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/processmanager"
	pmdb "github.com/pangolin-framework/pangolin/modules/processmanager/database"
)

func buildProcessRunner(store *pmdb.Store) (*processmanager.Runner, error) {
	return processmanager.NewRunner(store)
}

func onPaymentTimeout(ctx context.Context, runner *processmanager.Runner, correlationID, jobID string) (bool, error) {
	return runner.HandleTimeout(ctx, "order-saga", correlationID, jobID)
}
```

## 下一步

- **[長流程工作流](workflow-and-saga.md)**：了解以 `persistence/uow` + `platform/lock` 驅動的 DB-backed `modules/workflow` 引擎。
- **[可靠事件投遞（Outbox／Inbox）](../events/reliable-delivery.md)**：掌握與 `processmanager` 同交易協作的事件投遞機制。
- **[持久化背景工作（Jobs）](../platform/jobs.md)**：檢視 `TimeoutJobDefinition` 所仰賴的 `jobs/database.Store` 背景執行架構。
