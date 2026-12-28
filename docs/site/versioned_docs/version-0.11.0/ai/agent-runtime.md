---
title: AI Agent Runtime 與 SSE 串流（modules/aiagent）
sidebar_label: AI Agent Runtime 與串流
description: 透過循序時序圖、可編譯程式與實際 SSE 事件封包，學會組裝零持有 UOW 的多輪 AI 助理、審批暫停與續跑、對話壓縮及撤權安全快照。
---

> **你在架構中的位置**　前端（SSE）→ **`modules/aiagent/http`** → **`modules/aiagent.Runner`** → `modules/ai` + `modules/aitools`（持久化於 **`modules/aiagent/database`**）
>
> **前置閱讀**　[AI 模型與工具治理](overview-and-tools.md) · [工作單元（UOW）](../data/unit-of-work.md) · [HTTP Middleware 組裝與 DI 綁定](../security/http-middleware.md)

:::tip[New in v0.9.0]
`modules/aiagent` 核心不匯入 `transport/http`；SSE HTTP 轉接集中在 `modules/aiagent/http`，三方言持久化位於 `modules/aiagent/database`（遷移 `4950002_aiagent.sql`）。
:::

假設你要在產品右下角內嵌一個 AI 助理，它能即時打字回話（SSE）、幫使用者查文件、甚至發起高風險退款。這裡最容易踩的坑是：**如果把整個 LLM 回應（動輒 10–30 秒）包進 DB 交易，連線池幾秒就會被塞爆。**

`aiagent.Runner` 的核心紀律就是**呼叫模型前必須零持有 UOW**（偵測到外層交易直接回 `uow.ErrBusy`），並且在需要人工審批時立即釋放請求與連線，等審批核准後再從斷點續跑：

```text
  前端                     aiagent/http                 aiagent.Runner              DB / aitools
   │  POST /agent/stream        │                             │                          │
   ├───────────────────────────►│  驗證身分/Scope/JSON (422)   │                          │
   │                            ├────────────────────────────►│  assertNoActiveUOW()     │
   │◄─── event: run_started ────┤                             │  (LLM I/O 不持有 DB 連線) │
   │◄─── event: text_delta ─────┤                             ├── 短 UOW 寫入訊息/狀態 ──►│
   │◄─── event: tool_selected ──┤                             ├── 呼叫 refund.issue ────►│
   │◄─── event: waiting_approval┤ (回傳 approval_id, 結束串流) │◄─ APPROVAL_REQUIRED ─────┤
   │                            │                             │                          │
   │      (審批者於後台呼叫 ApprovalService.Decide(..., EventApprove, ...))                │
   │                            │                             │                          │
   │  POST /agent/resume        │                             │                          │
   ├───────────────────────────►├────────────────────────────►│  驗權限與快照 → 續跑      │
   │◄─── event: run_resumed ────┤                             ├── 完成寫入與回覆 ───────►│
   │◄─── event: run_completed ──┤                             │                          │
```

---

## 步驟 1　套用遷移 `4950002` 並建立三層 Store

`4950002_aiagent.sql` 建立 5 張 `ScopeAware` 資料表（PostgreSQL 自動啟用 `ENABLE` / `FORCE RLS`，並同時支援 MySQL 8.4 與 SQLite）。一個 `aiagentdb.Store` 同時提供 `ConversationStore()`、`RunStore()` 與 `ContextStore()` 三個視圖：

```go title="agent_store.go"
package example

import (
	"context"
	"database/sql"
	"io/fs"

	aiagentdb "github.com/pangolin-framework/pangolin/modules/aiagent/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
)

func MigrateAgent(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"aiagent": aiagentdb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4950002, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "aiagent", Directory: "aiagent"},
	})
}

func OpenAgentStore(db *sql.DB, d database.Dialect) (*aiagentdb.Store, error) {
	return aiagentdb.NewStore(db, d)
}
```

## 步驟 2　組裝 `Runner` 並掛載 SSE 端點

`Runner` 內建四道安全護欄（未指定時採右欄預設值），防止失控的無限迴圈或爆量 token 消耗：

| 設定欄位 | 預設值 | 保護目的 |
|---|---|---|
| `MaxSteps` | `12` | 單次 Run 最大推理步數 |
| `MaxToolCalls` | `24` | 單次 Run 最大工具呼叫次數 |
| `MaxTokenBudget` | `200000` | 累計 token 硬上限 |
| `MaxToolOutputBytes` | `65536` | 單筆工具輸出截斷上限 |

將 `StreamHandler` 與 `ResumeHandler` 掛載在一般 `SecurityHeaders` middleware **之外**（依 ADR24 §7，避免通用標頭干擾串流）：

```go title="agent_handlers.go"
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aiagent"
	aiagentdb "github.com/pangolin-framework/pangolin/modules/aiagent/database"
	agenthttp "github.com/pangolin-framework/pangolin/modules/aiagent/http"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func NewAgentHandlers(
	gen ai.Generator,
	store *aiagentdb.Store,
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
		Conversations:  store.ConversationStore(),
		Runs:           store.RunStore(),
		ContextStore:   store.ContextStore(),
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

## 步驟 3　實際 HTTP 請求與 SSE 事件格式

### 開始對話：`POST /agent/stream`

```json
{
  "conversation_id": "conv-01",
  "workspace_id": "support-bot",
  "message": "請幫我查詢訂單 ORD-1001 並申請退款 500 元"
}
```

伺服器回應 `Content-Type: text/event-stream`，每個事件皆帶有遞增 `id` 與 `owner` 標記（避免使用者快速切換組織時看到舊組織的延遲串流，亦可搭配 `aiagent.FilterEventsByOwner` 過濾）：

```text
id: 1
event: run_started
data: {"run_id":"run-01","conversation_id":"conv-01","owner":{"tenant_id":"t1","kind":"org.organization","id":"org-a"},"seq":1,"kind":"run_started","at":"2026-12-23T00:00:00Z"}

id: 2
event: tool_selected
data: {"run_id":"run-01","conversation_id":"conv-01","seq":2,"kind":"tool_selected","tool_name":"refund.issue","call_id":"call-1"}

id: 3
event: waiting_approval
data: {"run_id":"run-01","conversation_id":"conv-01","seq":3,"kind":"waiting_approval","tool_name":"refund.issue","approval_id":"ap-01J..."}
```

### 人工核准後恢復：`POST /agent/resume`

```json
{
  "run_id": "run-01",
  "approval_id": "ap-01J..."
}
```

長對話可定期呼叫 `runner.Compact(ctx, convKey, binding, "")` 交由 `ai.Compactor` 壓縮；恢復前系統會透過 `aiagent.ContextMatches` 核對快照與當前權限／組織綁定，防止撤權或跨範圍重用舊上下文。

## 常見問題

| 現象 | 原因與處理方式 |
|---|---|
| 回傳 `UOW_BUSY` | 呼叫端不小心把 `runner.Start` 或 `runner.Resume` 包進 `uow.Within` 裡面；移除外層交易，讓 Runner 自行管理短 UOW |
| 回傳 `422 VALIDATION_FAILED` | `StreamHandler` 缺 `conversation_id`／`message`，或 `ResumeHandler` 缺 `run_id`／`approval_id`（在開啟 SSE 前即攔截） |
| 啟動回傳 `AIAGENT_DURABLE_STORE_REQUIRED` | 啟用了 `RequireDurable: true` 卻傳入記憶體型 Store；改用 `aiagentdb.NewStore(db, d)` |
| 串流被中途截斷 | 確認反向代理未開啟 buffering（回應已附 `X-Accel-Buffering: no`），且 SSE 端點掛在通用 `SecurityHeaders` 之外 |

## 下一步

- **[AI Workspace 與策略治理](workspaces-and-policies.md)**：用模板限制不同組織的助理能呼叫哪些工具，並設定平台級總開關。
- **[多組織單一安裝 MCP 伺服器與客戶端](mcp.md)**：把同一套工具同步暴露給 IDE／外部 MCP 客戶端。
