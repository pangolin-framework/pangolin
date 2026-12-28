---
title: イベント駆動 Saga（modules/processmanager）
sidebar_label: イベント駆動 Saga
description: Inbox／Outbox と同一トランザクションで進行する永続 Saga ステートマシン。TimeoutJobDefinition・timeout_token による Effectively-Once タイムアウト保護と自動逆順補償を備えます。
---

> **関連ページ**：DB 駆動ワークフローエンジン（`modules/workflow`）は **[ワークフロー](workflow-and-saga.md)** を参照してください。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `modules/processmanager`（マイグレーション `4800006_processmanager.sql`）を追加し、PostgreSQL（`FORCE RLS` 含む）・MySQL 8.4・SQLite に対応しました。`v0.5.1` ではパッチマイグレーション `4800012_processmanager_v051.sql` で完全な Scope 所有者分離を追加し、`ScheduleTimeout` の `jobs/database.Store` 連携を強化しました。
:::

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

## 次のステップ

- **[ワークフロー](workflow-and-saga.md)**：`persistence/uow` と `platform/lock` の上に構築された DB 駆動 `modules/workflow` エンジンを確認します。
- **[信頼できるイベント配送（Outbox／Inbox）](../events/reliable-delivery.md)**：`processmanager` と同一トランザクションで連携するメッセージング基盤を学びます。
- **[永続化バックグラウンドジョブ（Jobs）](../platform/jobs.md)**：`TimeoutJobDefinition` を実行する `jobs/database.Store` の仕組みを確認します。
