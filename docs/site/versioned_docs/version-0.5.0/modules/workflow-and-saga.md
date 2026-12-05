---
title: 長流程工作流與事件驅動 Saga（Workflow & ProcessManager）
description: 契約先行、零重型依賴的純 Go 資料庫驅動長流程引擎（等待事件／時間／分支／單步退回／補償）與事件驅動 Process Manager（Saga）。
---

:::tip[New in v0.5.0]
`v0.5.0` 新增 `modules/workflow`（遷移 `4800005_workflow.sql`）與 `modules/processmanager`（遷移 `4800006_processmanager.sql`），完整支援 PostgreSQL（含 `FORCE RLS`）、MySQL 8.4 與 SQLite，並保留未來以獨立 sub-module 橋接外部引擎的中立契約。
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

func buildWorkflowEngine(store *wfdb.Store, locker lock.Locker) *workflow.Engine {
	return workflow.NewEngine(store, workflow.WithLocker(locker))
}

func startApproval(ctx context.Context, eng *workflow.Engine, req workflow.StartRequest) (workflow.Instance, error) {
	return eng.Start(ctx, req)
}
```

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

func buildProcessRunner(store *pmdb.Store) *processmanager.Runner {
	return processmanager.NewRunner(store)
}

func onPaymentTimeout(ctx context.Context, runner *processmanager.Runner, instanceID, token string) error {
	return runner.HandleTimeout(ctx, instanceID, token)
}
```
