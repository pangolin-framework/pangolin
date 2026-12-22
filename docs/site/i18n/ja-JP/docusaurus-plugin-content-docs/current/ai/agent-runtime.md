---
title: AI Agent ランタイムと SSE ストリーミング（modules/aiagent）
sidebar_label: AI Agent ランタイム
description: シーケンス図・コンパイル可能な組み込みコード・実際の SSE イベント例で、UOW を保持しないマルチターン助理と承認一時停止・再開を学びます。
---

> **アーキテクチャ上の位置**　ブラウザ (SSE) → **`modules/aiagent/http`** → **`modules/aiagent.Runner`** → `modules/ai` + `modules/aitools`（永続化は **`modules/aiagent/database`**）
>
> **前提知識**　[AI モデルとツール](overview-and-tools.md) · [Unit of Work](../data/unit-of-work.md) · [HTTP ミドルウェアと DI バインディング](../security/http-middleware.md)

:::tip[New in v0.9.0]
コア `modules/aiagent` は `transport/http` を import しません。SSE HTTP ハンドラは `modules/aiagent/http`、3 DB 永続化は `modules/aiagent/database`（マイグレーション `4950002_aiagent.sql`）にあります。
:::

アプリ内に SSE ストリーミング対応のチャット助理を組み込む際、最も危険なのは **10〜30 秒かかる LLM 呼び出しを DB トランザクションで囲んでしまい、接続プールを枯渇させること** です。

`aiagent.Runner` は**モデル I/O 前にアクティブ UOW ゼロを強制**（外側にトランザクションがあれば即 `uow.ErrBusy`）し、承認待ちでは接続を解放して後から再開します。

```text
  ブラウザ                  aiagent/http                 aiagent.Runner              DB / aitools
   │  POST /agent/stream        │                             │                          │
   ├───────────────────────────►│  認証/Scope/JSON検証(422)   │                          │
   │                            ├────────────────────────────►│  assertNoActiveUOW()     │
   │◄─── event: run_started ────┤                             │  (DB 接続を保持しない)    │
   │◄─── event: text_delta ─────┤                             ├── 短 UOW 保存 ──────────►│
   │◄─── event: tool_selected ──┤                             ├── refund.issue 実行 ────►│
   │◄─── event: waiting_approval┤ (approval_id, ストリーム終了)│◄─ APPROVAL_REQUIRED ─────┤
   │                            │                             │                          │
   │       (承認者が別リクエストで ApprovalService.Decide(..., EventApprove, ...) を実行)   │
   │                            │                             │                          │
   │  POST /agent/resume        │                             │                          │
   ├───────────────────────────►├────────────────────────────►│  権限とスナップショット再確認│
   │◄─── event: run_resumed ────┤                             ├── 結果保存・回答返却 ───►│
   │◄─── event: run_completed ──┤                             │                          │
```

---

## ステップ 1　マイグレーション `4950002` と 3 層 Store

`4950002_aiagent.sql` は 5 つの `ScopeAware` テーブル（PostgreSQL `ENABLE` / `FORCE RLS`、MySQL 8.4、SQLite）を作成します。1 つの `aiagentdb.Store` から `ConversationStore()`・`RunStore()`・`ContextStore()` を取得できます。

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

## ステップ 2　`Runner` の組み立てと SSE エンドポイントのマウント

無限ループやトークン暴走を防ぐ 4 つの既定上限が組み込まれています。

| フィールド | 既定値 | 保護対象 |
|---|---|---|
| `MaxSteps` | `12` | 1 Run あたりの最大推論ステップ数 |
| `MaxToolCalls` | `24` | 1 Run あたりの最大ツール呼び出し数 |
| `MaxTokenBudget` | `200000` | 累積トークン上限 |
| `MaxToolOutputBytes` | `65536` | ツール出力 1 件あたりの切り詰め上限 |

`StreamHandler` と `ResumeHandler` は汎用 `SecurityHeaders` ミドルウェアの**外側**にマウントします（ADR24 §7）。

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

## ステップ 3　HTTP リクエストと SSE イベントの実例

### 実行開始：`POST /agent/stream`

```json
{
  "conversation_id": "conv-01",
  "workspace_id": "support-bot",
  "message": "Look up order ORD-1001 and issue a 500 refund."
}
```

レスポンスは `Content-Type: text/event-stream` で返り、各イベントに連番 `id` と `owner` が付与されます（組織切り替え時の遅延ストリーム混入防止に `aiagent.FilterEventsByOwner` も利用できます）。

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

### 承認後の再開：`POST /agent/resume`

```json
{
  "run_id": "run-01",
  "approval_id": "ap-01J..."
}
```

長い会話は `runner.Compact(ctx, convKey, binding, "")` と `ai.Compactor` で圧縮します。スナップショット再利用前に `aiagent.ContextMatches` がバインディング境界一致と失効状態を検証します。

## トラブルシューティング

| 現象 | 原因と対処 |
|---|---|
| `UOW_BUSY` が返る | `runner.Start` / `runner.Resume` を `uow.Within` 内で呼んでいます。外側のトランザクションを外してください |
| `422 VALIDATION_FAILED` | `StreamHandler` の `conversation_id`／`message`、または `ResumeHandler` の `run_id`／`approval_id` が空です（SSE 開始前に検証） |
| `AIAGENT_DURABLE_STORE_REQUIRED` | `RequireDurable: true` ではメモリ Store を使用できません。`aiagentdb.NewStore(db, d)` を渡してください |
| ストリームが途中で切れる | リバースプロキシのバッファリング無効化（`X-Accel-Buffering: no` を自動付与）と、汎用 `SecurityHeaders` の外側にマウントしているか確認してください |

## 次のステップ

- **[AI ワークスペースとポリシーガバナンス](workspaces-and-policies.md)**：組織ごとに利用可能ツールを制限し、全体キルスイッチを設定します。
- **[マルチ組織単一インストール MCP サーバー＆クライアント](mcp.md)**：同じツールカタログを IDE の MCP クライアントにも公開します。
