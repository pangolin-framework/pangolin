---
title: ワークフローとイベント駆動 Saga（Workflow & ProcessManager）
description: 契約ファースト・重い外部依存なしの純粋 Go DB 駆動ワークフローエンジン（WaitForEvent・WaitUntil・Branch・StepBack・Compensate）とイベント駆動 Process Manager（Saga）。
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `modules/workflow`（マイグレーション `4800005_workflow.sql`）と `modules/processmanager`（マイグレーション `4800006_processmanager.sql`）を追加し、PostgreSQL（`FORCE RLS` 含む）・MySQL 8.4・SQLite をサポートしつつ、将来の外部ワークフローエンジン連携に向けた中立契約を維持します。`v0.5.1` ではパッチマイグレーション `4800011_workflow_v051.sql` と `4800012_processmanager_v051.sql` で完全な Scope 所有者分離を追加し、`Suspend`/`Resume` ゲート保護・トランザクション状態分離・イベント配送競合・`ScheduleTimeout` の `jobs/database.Store` 連携を強化しました。
:::

## DB 駆動ワークフローエンジン（`modules/workflow`）

`modules/workflow` は中立契約 `Runtime`・`Store`・`Definition` に加え、`persistence/uow` と `platform/lock` の上に構築した軽量 DB-backed `Engine` を標準提供します：

- **永続制御プリミティブ**：逐次 `Step`、条件 `Branch`、`WaitForEvent`（外部シグナル待機）、`WaitUntil`（指定時刻再開）、単一ステップ巻き戻し `StepBack`、および逆順 `Compensate` 補償を備えます。
- **同時実行安全性とテナント保護**：`lock.Locker` と楽観ロック版番号で状態遷移を保護し、テナント停止・休止中のイベントやタイマー再開は安全に遅延（Deferral）されます。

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

## イベント駆動 Process Manager / Saga（`modules/processmanager`）

モジュール間またはサービス間の分散オーケストレーションには、`modules/processmanager` が Inbox イベントと Outbox コマンドによる永続 Saga を提供します：

- **Inbox／Outbox との原子的進行**：`HandleInboxEvent` が `CorrelationID` でインスタンスを特定し、同一 UOW トランザクション内で状態進行・次ステップ Outbox 発行・タイムアウト登録を行います。
- **Effectively-Once タイムアウト保護**：タイムアウト登録ごとに一意な `timeout_token` を発行して `TimeoutJobDefinition` へ引き渡し、`HandleTimeout` が古いトークンを確実に破棄します。
- **自動逆順補償**：失敗やタイムアウト発生時に実行済みステップを逆順で `Compensate` し、サービス間の結果整合性を保ちます。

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
