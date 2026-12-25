---
title: ワークフローエンジン（modules/workflow）
sidebar_label: ワークフロー
description: 契約ファースト・重い外部依存なしの純粋 Go DB 駆動ワークフローエンジン。Step・Branch・WaitForEvent・WaitUntil・StepBack・逆順 Compensate を備えます。
---

> **関連ページ**：Inbox／Outbox イベント駆動の Saga ステートマシン（`modules/processmanager`）は **[イベント駆動 Saga](process-manager-saga.md)** へ分離されました。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `modules/workflow`（マイグレーション `4800005_workflow.sql`）を追加し、PostgreSQL（`FORCE RLS` 含む）・MySQL 8.4・SQLite をサポートしつつ、将来の外部ワークフローエンジン連携に向けた中立契約を維持します。`v0.5.1` ではパッチマイグレーション `4800011_workflow_v051.sql` で完全な Scope 所有者分離を追加し、`Suspend`/`Resume` ゲート保護・トランザクション状態分離・イベント配送競合を強化しました。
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

## 次のステップ

- **[イベント駆動 Saga](process-manager-saga.md)**：`modules/processmanager`・Inbox／Outbox・`TimeoutJobDefinition` でモジュール／サービス間 Saga を駆動します。
