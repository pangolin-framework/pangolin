---
title: 宣言的ステートマシン（State Machine）
sidebar_label: 宣言的ステートマシン
description: 外部依存ゼロのジェネリックステートマシン：起動時グラフ検証、Mermaid 出力、厳格な UOW／テナント境界、同期・非同期 Guard、権限チェック、イベント、および 3 DB 遷移履歴。
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` では `platform/statemachine` と 3 データベース対応の履歴ストア `platform/statemachine/database`（マイグレーション `4800001_statemachine_history.sql`）を追加し、PostgreSQL（`FORCE RLS` 含む）・MySQL 8.4・SQLite を完全サポートします。`v0.5.1` では `CanFire`／`PermittedTriggers` のテナント所有者チェック、Authorizer エラーの fail-closed 伝播、および遷移フック失敗時の UOW rollback-only マーキングを強化しました。
:::

## コア設計と UOW トランザクション境界

`platform/statemachine` は純粋な標準ライブラリのみで構築された型安全なジェネリックステートマシン `Definition[E, S, T]` を提供し、panGOlin の Unit of Work とマルチテナント境界に厳格に統合されます：

- **起動時グラフ検証**：`Build()` が空の初期状態や未定義の遷移先を拒否し、`UnreachableStates()` で到達不能状態を検出します。`Mermaid()` により標準の `stateDiagram-v2` 図を出力できます。
- **厳格な UOW とテナント境界**：`Runner.Fire` は書き込み可能な `uow.Within` トランザクション内でのみ実行可能で、`Fire`・`CanFire`・`PermittedTriggers` のすべてで対象エンティティの Tenant 所有権を検証し、トランザクション外の変更やクロステナント操作を防止します。
- **同期／非同期 Guard と権限ガード**：`Permit`、`PermitDynamic`、`InternalTransition`、`Ignore`、`OnEntry`／`OnExit`、`GuardFunc`、`RequirePermission` をサポートし、不正遷移時は構造化された理由コードを返却します。
- **実行可能アクションの逆引き**：`CanFire` と `PermittedTriggers` により、現在状態・権限・Guard に基づいて API や UI で許可された操作を動的に取得できます。
- **同一トランザクションイベントと遷移履歴**：成功した遷移ごとに同一 UOW 内で `StateChangedEvent` を発行し、`platform/statemachine/database.HistoryRecorder`（`WithOnTransition` フックまたは `LocalHandler`）で業務更新と原子的に遷移履歴を永続化します。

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
