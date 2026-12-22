---
title: AI Agent ランタイムと SSE ストリーミング（modules/aiagent）
sidebar_label: AI Agent ランタイム
description: アクティブ UOW ゼロのマルチターン Agent ループ、承認一時停止と再開、失効安全なスナップショット、3 DB 永続化と SSE HTTP ハンドラ。
---

:::tip[New in v0.9.0]
`0.9.0-dev` では `modules/aiagent`・`modules/aiagent/database`（マイグレーション `4950002_aiagent.sql`）・`modules/aiagent/http`（SSE アダプタ）を追加しました。コア `modules/aiagent` は `transport/http` を直接 import しません。
:::

## 1. アクティブ UOW ゼロと有界なマルチターン実行

`aiagent.Runner` はモデル呼び出し前に `assertNoActiveUOW` を検証し、context 上に実行中の DB トランザクションが存在する場合は即座に `uow.ErrBusy` を返します。外部モデル I/O 中に **DB トランザクションや接続を保持することは絶対にありません**。

組み込みの上限（未指定時の安全な既定値）：

| フィールド | 既定値 | 説明 |
|---|---|---|
| `MaxSteps` | `12` | 1 回の Run における最大推論ステップ数 |
| `MaxToolCalls` | `24` | 1 回の Run における最大ツール呼び出し数 |
| `MaxTokenBudget` | `200000` | 累積トークン上限 |
| `MaxToolOutputBytes` | `65536` | モデルへ戻すツール出力 1 件あたりの切り詰め上限 |

## 2. 人間承認の一時停止・再開と失効安全なスナップショット

1. **`Runner.Start`**：ターンループを実行します。ツールが `aitools.ErrApprovalRequired` を返すと、goroutine やトランザクションをブロックせずに `WaitingForApproval` を永続化してストリームを終了します。
2. **人間の判断**：権限を持つ承認者が `aitools.ApprovalService.Decide` を呼び出します。
3. **`Runner.Resume`**：`RunID`・`ApprovalID`・現在権限を再検証したうえで実行を再開します。
4. **圧縮とスナップショット整合**：`Runner.Compact` は `ai.Compactor` で履歴を圧縮します。`ContextMatches` がプロバイダースナップショットのバインディング境界一致を確認し、権限剥奪やスコープ変更後の再利用を防ぎます。

## 3. 永続化と SSE HTTP アダプタ

- **`modules/aiagent/database`**：`4950002_aiagent.sql` が 5 つの `ScopeAware` テーブル（PostgreSQL `ENABLE` / `FORCE RLS`、MySQL 8.4、SQLite）を作成します。`RequireDurable: true` ではメモリ Store を拒否します。
- **`modules/aiagent/http`**：`StreamHandler` と `ResumeHandler` を提供し、`http.ResponseController` でホストの書き込み期限を解除するとともに、SSE 開始前に必須項目（`conversation_id`、`message`、`run_id`、`approval_id`）を検証して `422 VALIDATION_FAILED` を返します。[HTTP ミドルウェアと DI バインディング](../security/http-middleware.md)（ADR24 §7）に従い、SSE エンドポイントは汎用 `SecurityHeaders` ミドルウェアの外側にマウントしてください。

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

## 次のステップ

- [AI モデル抽象とツールガバナンス](overview-and-tools.md)
- [AI ワークスペースとポリシーガバナンス](workspaces-and-policies.md)
- [HTTP ミドルウェアと DI バインディング](../security/http-middleware.md)
