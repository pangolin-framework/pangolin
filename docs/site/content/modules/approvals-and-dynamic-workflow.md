---
title: 簽核治理、Maker-Checker 與動態工作流
sidebar_label: 簽核與動態工作流
description: 使用 modules/workflow 動態發布不可變版本流程圖，並以 modules/approval 實作防自簽、快照雜湊校驗與會簽/多數決。
---

# 簽核治理、Maker-Checker 與動態工作流

v0.11.0 擴充 `modules/workflow`（遷移 `4960009`）以支援 JSON 動態流程圖定義，並新增薄層治理模組 `modules/approval`（遷移 `4960010`），不重複實作狀態機。

## 1. 動態工作流（`modules/workflow`）

- `DefinitionSpec` 為不可變版本化的 JSON 流程圖（支援 `task`、`wait_event`、`wait_until` 與 `TimeoutSeconds` / `OnTimeoutStep`）。
- 節點處理函式必須在啟動時預先註冊至 `ActivityRegistry` 的已編譯 Go 函式，嚴格禁止執行任意腳本。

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

## 2. 簽核模組（`modules/approval`）

- 提供待辦收件匣（`ListPendingTasksForAssignee`）、或簽（`QuorumAny`）、會簽（`QuorumAll`）與 N-of-M（`QuorumCustom`）。
- 內建代理鏈穿透檢查，防止申請人經由代理人核准自己的案件（`ErrSelfApproval`）與偵測代理迴圈（`ErrDelegationCycle`）。
- 決行前以 `ComputeSnapshotHash` 比對不可變快照 SHA-256，防止審核期間竄改內容（`ErrSnapshotMismatch`），並強制寫入 `platform/audit`。

## 3. 輕量 Maker-Checker 配方

若單純只需要兩段式「建立 → 核准」而不需完整簽核待辦匣與代理鏈，可直接在業務服務內結合 `platform/statemachine` + `approval.ComputeSnapshotHash` + 比較 `Maker != Actor` + `platform/audit`，以最小資料表成本滿足四眼原則。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/modules/approval"
)

func snapshotDigest(payload map[string]any) (string, error) {
	return approval.ComputeSnapshotHash(payload)
}
```

### 條件分支定義（`ConditionalDefinitionSpec`）

:::tip[New in v0.12.0]
搭配 `modules/workflow/cel` 支援宣告式條件分支，維持既有 `workflow.StepSpec` 結構形狀相容。
:::

使用 `ConditionalDefinitionSpec` 和內嵌 `StepSpec` 的 `ConditionalStepSpec` 定義分支。用 `PublishConditionalDefinition` 發布，再用 `GetConditionalDefinition` 載入指定版本，交給 `CompileDefinitionSpecWithConditions` 編譯。兩種定義共用版本序列，一般讀取入口遇到條件分支會回傳 `workflow.ErrInvalid`。條件運算式語法與規則治理詳見 **[決策核心、CEL / DMN 規則與狀態化條件引擎](decisions-and-rules.md)**。

## 下一步

- 學習 CEL 分支條件與決策引擎：**[決策核心、CEL / DMN 規則與狀態化條件引擎](decisions-and-rules.md)**。
- 回顧長流程與 Saga 編排：**[工作流與 Saga](workflow-and-saga.md)**。
