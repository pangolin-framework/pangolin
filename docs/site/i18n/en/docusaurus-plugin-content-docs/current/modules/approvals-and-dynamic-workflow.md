---
title: Approvals, Maker-Checker & Dynamic Workflows
sidebar_label: Approvals & Dynamic Flow
description: Publish immutable JSON workflow graphs with modules/workflow and enforce anti-self-approval, quorum voting, and snapshot hashing with modules/approval.
---

# Approvals, Maker-Checker & Dynamic Workflows

v0.11.0 extends `modules/workflow` (migration `4960009`) with immutable dynamic workflow graphs and adds `modules/approval` (migration `4960010`) as a thin governance layer without duplicating state machines.

## 1. Dynamic Workflows (`modules/workflow`)

- `DefinitionSpec` stores versioned, immutable JSON workflow graphs (`task`, `wait_event`, `wait_until` with `TimeoutSeconds` / `OnTimeoutStep`).
- Step activities must be pre-registered compiled Go functions in `ActivityRegistry`; arbitrary script execution is forbidden.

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

## 2. Approval Governance (`modules/approval`)

- Provides approver task inboxes (`ListPendingTasksForAssignee`) and deduplicated voting modes: `QuorumAny`, `QuorumAll`, and `QuorumCustom` (N-of-M).
- Enforces `Maker != Checker` across delegation chains (`ErrSelfApproval`) and rejects delegation cycles (`ErrDelegationCycle`).
- Verifies immutable payload digests with `ComputeSnapshotHash` before final approval (`ErrSnapshotMismatch`) and writes mandatory `platform/audit` records.

## 3. Lightweight Maker-Checker Recipe

For simple two-step review flows that do not need task inboxes or delegation chains, combine `platform/statemachine`, `approval.ComputeSnapshotHash`, a `Maker != Actor` guard, and `platform/audit` directly inside your domain service to enforce four-eyes review with minimal schema overhead.

```go
package example

import (
	"github.com/pangolin-framework/pangolin/modules/approval"
)

func snapshotDigest(payload map[string]any) (string, error) {
	return approval.ComputeSnapshotHash(payload)
}
```

### Conditional Branches (`ConditionalDefinitionSpec`)

:::tip[New in v0.12.0]
Pairs with `modules/workflow/cel` to support declarative branch conditions while keeping the existing `workflow.StepSpec` struct shape unchanged.
:::

Define branches with `ConditionalDefinitionSpec` and a `ConditionalStepSpec` embedding `StepSpec`. Publish with `PublishConditionalDefinition`, load a pinned version with `GetConditionalDefinition`, and compile with `CompileDefinitionSpecWithConditions`. Both graph types share a version sequence; ordinary readers return `workflow.ErrInvalid` for a branch. See **[Decisions Core, CEL / DMN Rules & Stateful Engine](decisions-and-rules.md)** for CEL syntax and governance.

## Next Steps

- Learn CEL branch conditions and decision engines: **[Decisions Core, CEL / DMN Rules & Stateful Engine](decisions-and-rules.md)**.
- Review long-running workflows and Sagas: **[Workflow & Saga](workflow-and-saga.md)**.
