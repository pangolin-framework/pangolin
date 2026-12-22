---
title: 長流程工作流引擎（modules/workflow）
sidebar_label: 長流程工作流
description: 契約先行、零重型依賴的純 Go 資料庫驅動長流程引擎，支援等待事件、定時喚醒、條件分支、單步退回與逆向補償。
---

> **相關頁面**：以 Inbox／Outbox 事件驅動的 Saga 狀態機（`modules/processmanager`）已獨立移至 **[事件驅動 Saga](process-manager-saga.md)**。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `modules/workflow`（遷移 `4800005_workflow.sql`），完整支援 PostgreSQL（含 `FORCE RLS`）、MySQL 8.4 與 SQLite，並保留未來以獨立 sub-module 橋接外部引擎的中立契約。`v0.5.1` 新增補丁遷移 `4800011_workflow_v051.sql` 補齊完整 Scope 隔離，並修補 `Suspend`/`Resume` 閘門保護、交易狀態隔離與事件競爭。
:::

## DB-Backed 長流程引擎（`modules/workflow`）

`modules/workflow` 先定義中立的 `Runtime`、`Store` 與 `Definition` 契約，並內建以 `persistence/uow` + `platform/lock` 為基礎的輕量 DB-backed `Engine`：

- **完整流程控制原語**：支援順序 `Step`、條件 `Branch`、`WaitForEvent`（持久化暫停等待外部信號）、`WaitUntil`（持久化定時喚醒）、`StepBack`（單步退回）與逆向 `Compensate` 補償。
- **併發安全與多租戶保護**：執行推進受 `lock.Locker` 與樂觀鎖版號雙重保護；租戶處於停用或暫停狀態時，排程喚醒與事件推進會自動延遲（Deferral）而非破壞資料或越權執行。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/workflow"
	wfdb "github.com/pangolin-framework/pangolin/modules/workflow/database"
	"github.com/pangolin-framework/pangolin/platform/lock"
)

func buildWorkflowEngine(store *wfdb.Store, locker lock.Locker) (*workflow.Engine, error) {
	return workflow.NewEngine(store, workflow.WithLocker(locker))
}

func startApproval(ctx context.Context, eng *workflow.Engine, initialData any) (workflow.Instance, error) {
	return eng.Start(ctx, "expense-approval", initialData)
}
```

## 下一步

- **[事件驅動 Saga](process-manager-saga.md)**：透過 `modules/processmanager` 搭配 Inbox／Outbox 與 `TimeoutJobDefinition` 驅動跨模組／跨服務 Saga。
