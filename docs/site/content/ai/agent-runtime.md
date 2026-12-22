---
title: AI Agent Runtime 與 SSE 串流（modules/aiagent）
sidebar_label: AI Agent Runtime 與串流
description: 零持有 UOW 的多輪 Agent 執行迴圈、工具審批暫停與續跑、撤權安全快照、三方言持久化與 SSE HTTP 轉接層。
---

:::tip[New in v0.9.0]
`0.9.0-dev` 新增 `modules/aiagent`、`modules/aiagent/database`（遷移 `4950002_aiagent.sql`）與 `modules/aiagent/http`（SSE 轉接層）。核心 `modules/aiagent` 不直接依賴 `transport/http`。
:::

## 1. 零持有 UOW 與有界多輪執行

`aiagent.Runner` 在呼叫模型前後嚴格遵守 `assertNoActiveUOW`：若呼叫端 context 上仍掛有執行中的資料庫交易，立即回傳 `uow.ErrBusy`。外部模型 I/O **絕不占住資料庫連線或交易**，所有對話狀態讀寫皆在短範圍 UOW 內完成。

內建執行邊界（未指定時採安全預設值）：

| 設定欄位 | 預設值 | 說明 |
|---|---|---|
| `MaxSteps` | `12` | 單次 Run 的最大推理步驟數 |
| `MaxToolCalls` | `24` | 單次 Run 的最大工具呼叫總數 |
| `MaxTokenBudget` | `200000` | 累計 token 上限 |
| `MaxToolOutputBytes` | `65536` | 回填模型的單筆工具輸出截斷上限 |

## 2. 人機審批暫停、續跑與撤權安全快照

1. **`Runner.Start`**：執行對話迴圈；當工具依策略或風險等級回傳 `aitools.ErrApprovalRequired` 時，Run 持久化轉入 `WaitingForApproval` 並結束本次串流，不阻塞任何 goroutine 或交易。
2. **人工審批**：審批者透過 `aitools.ApprovalService.Decide` 完成核准／拒絕／取消。
3. **`Runner.Resume`**：核驗原 `RunID`、`ApprovalID` 與即時權限後恢復執行。
4. **快照與壓縮**：`Runner.Compact` 可搭配 `ai.Compactor` 壓縮長對話；`ContextMatches` 確保恢復或延續執行時，Provider context snapshot 仍符合當前綁定邊界，防止跨租戶／跨組織或撤權後誤用舊快照。

## 3. 持久化與 SSE HTTP 轉接

- **`modules/aiagent/database`**：遷移 `4950002_aiagent.sql` 建立 5 張 `ScopeAware` 資料表（PostgreSQL 啟用 `ENABLE` / `FORCE RLS`，並支援 MySQL 8.4 與 SQLite）。設定 `RequireDurable: true` 時拒絕記憶體型 Store。
- **`modules/aiagent/http`**：提供 `StreamHandler` 與 `ResumeHandler`，於回應前使用 `http.ResponseController` 清除宿主 write deadline，並在開啟 SSE 前嚴格驗證必填欄位（缺 `conversation_id` / `message` / `run_id` / `approval_id` 直接回 `422 VALIDATION_FAILED`）。依 [HTTP Middleware 組裝指南](../security/http-middleware.md)（ADR24 §7），請將 SSE 端點掛載於一般 `SecurityHeaders` middleware 之外。

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	agenthttp "github.com/pangolin-framework/pangolin/modules/aiagent/http"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func NewAgentHandlers(
	gen ai.Generator,
	convs aiagent.ConversationStore,
	runs aiagent.RunStore,
	cat *aitools.Catalog,
	exec *aitools.Executor,
	mgr uow.UnitOfWorkManager,
	authz policy.Authorizer,
	authenticate func(context.Context, string) (context.Context, error),
	resolveTenant func(context.Context, *http.Request) (context.Context, error),
	resolveScope func(context.Context, *http.Request) (context.Context, error),
) (stream http.Handler, resume http.Handler, err error) {
	runner, err := aiagent.NewRunner(aiagent.RunnerConfig{
		Generator:      gen,
		Conversations:  convs,
		Runs:           runs,
		Catalog:        cat,
		Executor:       exec,
		Manager:        mgr,
		Authorizer:     authz,
		RequireDurable: true,
	})
	if err != nil {
		return nil, nil, err
	}
	cfg := agenthttp.HandlerConfig{
		Runner:        runner,
		Permission:    "aiworkspace.use",
		Authenticate:  authenticate,
		ResolveTenant: resolveTenant,
		ResolveScope:  resolveScope,
		Authorize:     func(ctx context.Context, perm string) error { return authz.Authorize(ctx, perm) },
	}
	stream, err = agenthttp.StreamHandler(cfg)
	if err != nil {
		return nil, nil, err
	}
	resume, err = agenthttp.ResumeHandler(cfg)
	if err != nil {
		return nil, nil, err
	}
	return stream, resume, nil
}
```

## 下一步

- [AI 模型抽象與工具治理](overview-and-tools.md)
- [AI Workspace、策略解析與治理](workspaces-and-policies.md)
- [HTTP Middleware 組裝與 DI 綁定](../security/http-middleware.md)
