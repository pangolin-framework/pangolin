---
title: 承認ガバナンス・Maker-Checker・動的ワークフロー
sidebar_label: 承認と動的ワークフロー
description: modules/workflow で不変バージョンの JSON フローを公開し、modules/approval で自己承認防止・定足数投票・スナップショット検証を実装します。
---

# 承認ガバナンス・Maker-Checker・動的ワークフロー

v0.11.0 は `modules/workflow`（マイグレーション `4960009`）を動的 JSON 定義へ拡張し、状態機械を重複させない薄層承認モジュール `modules/approval`（マイグレーション `4960010`）を追加します。

## 1. 動的ワークフロー（`modules/workflow`）

- `DefinitionSpec` は不変バージョン管理された JSON グラフ（`task`・`wait_event`・`wait_until`、`TimeoutSeconds`／`OnTimeoutStep` 対応）です。
- 各ステップは `ActivityRegistry` へ事前登録したコンパイル済み Go 関数のみ参照でき、任意スクリプトの実行を禁止します。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/workflow"
)

func registerActivities() (*workflow.ActivityRegistry, error) {
	reg := workflow.NewActivityRegistry()
	err := reg.Register("invoice.notify", func(context.Context, *workflow.StepContext) error {
		return nil
	})
	return reg, err
}
```

## 2. 承認ガバナンス（`modules/approval`）

- 承認タスク受信トレイ（`ListPendingTasksForAssignee`）および重複排除投票（`QuorumAny`・`QuorumAll`・`QuorumCustom`）を提供します。
- 代理チェーンを貫通して `Maker != Checker` を検証し（`ErrSelfApproval`）、循環委任（`ErrDelegationCycle`）を拒否します。
- 最終承認前に `ComputeSnapshotHash` で SHA-256 を照合し（`ErrSnapshotMismatch`）、必須の `platform/audit` 記録を行います。

## 3. 軽量 Maker-Checker レシピ

タスク受信トレイや代理チェーンが不要な二段階承認では、`platform/statemachine` + `approval.ComputeSnapshotHash` + `Maker != Actor` 検証 + `platform/audit` を業務サービス内に組み合わせることで、最小のスキーマで四眼原則を実現できます。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/modules/approval"
)

func snapshotDigest(payload map[string]any) (string, error) {
	return approval.ComputeSnapshotHash(payload)
}
```

### 条件分岐定義（`ConditionalDefinitionSpec`）

:::tip[New in v0.12.0]
`modules/workflow/cel` と連携し、既存の `workflow.StepSpec` 構造体形状を維持したまま宣言的な条件分岐をサポートします。
:::

分岐は `ConditionalDefinitionSpec` と `StepSpec` を埋め込んだ `ConditionalStepSpec` で定義します。`PublishConditionalDefinition` で公開し、`GetConditionalDefinition` で指定バージョンを読み込み、`CompileDefinitionSpecWithConditions` でコンパイルします。通常の定義とバージョンを共有し、通常の読み取りで分岐を検出すると `workflow.ErrInvalid` を返します。CEL 構文とルール管理は **[意思決定コア・CEL / DMN ルール・時間条件エンジン](decisions-and-rules.md)** を参照してください。

## 次のステップ

- CEL 条件分岐と決定エンジンを学ぶ：**[意思決定コア・CEL / DMN ルール・時間条件エンジン](decisions-and-rules.md)**。
- 長時間ワークフローと Saga を確認する：**[ワークフローと Saga](workflow-and-saga.md)**。
