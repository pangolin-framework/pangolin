---
title: 構造化判断とツールガバナンス（ai / aitools）
sidebar_label: AI モデルとツール
description: 問い合わせチケット分類や文書検索／返金承認の具体例を通して、modules/ai の型付き判断と、1 度定義するだけで HTTP・Agent・MCP・永続承認へ共有する手順を学びます。
---

> **アーキテクチャ上の位置**　業務フロー／API → **`modules/ai`（任意で `modules/ai/openai`）** と **`modules/aitools`（`schema`、`toolhttp`、`database`）**
>
> **前提知識**　[AI・ツール・MCP 概要](index.md) · [Unit of Work](../data/unit-of-work.md) · [権限と認可](../security/authorization.mdx)

:::tip[New in v0.9.0]
`modules/ai`・`modules/aitools`・`internal/jsonschema` はルートモジュールに配置され、新規サードパーティパッケージ追加はゼロです。`modules/ai/openai` は独立したネスト Go サブモジュール（`go get github.com/pangolin-framework/pangolin/modules/ai/openai@v0.10.0`）で、コア `transport/http/endpoints.go` は変更しません。
:::

既存のサポートシステムに 2 つの要件が増えたと想定してください。

1. **バックエンドから LLM でチケットのリスクを分類したい**：必ず正しい Go struct を受け取り、拒否・切り詰め・形式崩れ時はゼロ値 struct を返さず**明示的エラー**にしたい。
2. **HTTP API・AI Agent・MCP で同じ業務操作を共有したい**：検索や返金を 1 度だけ定義し、入力検証・権限チェック・UOW・冪等性・高リスク人間承認を統一適用したい。

```text
                       ┌──────────────────► HTTP API   (toolhttp.QueryHandler / CommandHandler)
  単一の QueryDef /    │
  CommandDef 定義  ──► Registry.Seal() ───► AI Agent   (modules/aiagent)
                       │
                       └──────────────────► MCP Server (modules/mcp)
```

---

## パート A：`modules/ai` による厳格な構造化判断

### ステップ 1　`modules/ai/openai` を追加（別プロバイダーの場合はスキップ）

ローカル開発時は `go work` でネストサブモジュールを追加します（既存の `go.work` がある場合は `go work use`）。

```sh
go work init . ../pangolin ../pangolin/modules/ai/openai
```

API キーは `keyring.NewSecretBytes` でラップし、ログや JSON への漏洩を防ぎます。`openai.Client` は SDK の型を外部へ漏らさず `ai.Generator`・`ai.Streamer`・`ai.StructuredGenerator`・`ai.Compactor` を実装します。

```go title="openai_client.go"
package example

import (
	"os"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/ai/openai"
	"github.com/pangolin-framework/pangolin/security/keyring"
)

func NewOpenAIClient(clk clock.Clock) (*openai.Client, error) {
	return openai.New(openai.Config{
		APIKey:       keyring.NewSecretBytes([]byte(os.Getenv("OPENAI_API_KEY"))),
		DefaultModel: "gpt-4.1-mini",
		Timeout:      30 * time.Second,
		Clock:        clk,
	})
}
```

### ステップ 2　起動時にスキーマをコンパイルし `ai.Decide[T]` を実行

`ai.NewDecisionSchema[T]` は起動時にタグを検証して厳格な JSON Schema を生成します。`any`・`map`・循環参照など未対応の型は本番呼び出し前に即座に拒否されます。

```go title="classify_ticket.go"
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/ai"
)

type RiskDecision struct {
	Category string `json:"category" jsonschema:"required,minLength=1"`
	Summary  string `json:"summary" jsonschema:"required"`
}

func ClassifyTicket(ctx context.Context, gen ai.StructuredGenerator, text string) (RiskDecision, error) {
	schema, err := ai.NewDecisionSchema[RiskDecision]("risk_decision", "Classify an incoming support ticket.")
	if err != nil {
		return RiskDecision{}, err
	}
	res, err := ai.Decide(ctx, gen, schema, ai.DecisionRequest{
		Model:        "gpt-4.1-mini",
		Instructions: "Return a concise risk category and summary.",
		Messages:     []ai.Message{ai.TextMessage(ai.RoleUser, text)},
	})
	if err != nil {
		return RiskDecision{}, err
	}
	return res.Value, nil
}
```

異常時は `errors.Is` で原因を明確に判定できます。

| エラー | 意味 | 推奨対応 |
|---|---|---|
| `ai.ErrRefusal` | モデルが回答を拒否 | 人間トリアージや安全なフォールバックへ分岐 |
| `ai.ErrTruncated` | 出力トークン上限で切り詰め | `MaxOutputTokens` を増やすか入力を短縮 |
| `ai.ErrIncomplete` | 正常完了以外の終了状態 | 記録のうえ状況に応じて再試行 |
| `ai.ErrSchemaMismatch` | 厳格 JSON Schema 不一致 | 出力を破棄し、ゼロ値 `T` を使わない |

---

## パート B：`modules/aitools` のツール登録と永続承認

### ステップ 3　Query / Command を 1 度定義し HTTP と `Catalog` へ投影

ツールごとに **`ExecutionMode`** を選択します。

| モード | UOW・冪等性の管理者 | 選択基準 |
|---|---|---|
| `ExecutionManaged` | `aitools.Executor`（`application.Runner` 経由） | HTTP・Agent・MCP で共有する新規操作 |
| `ExecutionSelfManaged` | 既存のユースケース自身 | 既に独自のトランザクション境界を持つ既存関数 |

以下では読み取り専用の `docs.search` と高リスク書き込み `refund.issue` を登録し、不変な `Catalog` へシールしたうえで HTTP ハンドラも生成します。

```go title="register_tools.go"
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/toolhttp"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

type SearchDocsInput struct {
	Keyword string `json:"keyword" jsonschema:"required,minLength=1"`
}

type SearchDocsOutput struct {
	Items []string `json:"items"`
}

type IssueRefundInput struct {
	OrderID string `json:"order_id" jsonschema:"required,minLength=1"`
	Amount  int64  `json:"amount" jsonschema:"required,minimum=1"`
}

type IssueRefundOutput struct {
	RefundID string `json:"refund_id"`
}

func RegisterToolsAndHTTP(ep *pghttp.Endpoints) (*aitools.Catalog, http.Handler, http.Handler, error) {
	searchDef := aitools.QueryDef[SearchDocsInput, SearchDocsOutput]{
		Name:              "docs.search",
		Version:           "1.0.0",
		Description:       "Search authorized documents inside the current scope.",
		Permission:        "docs.read",
		AllowedScopeKinds: []string{"tenant", "org.organization"},
		ExecutionMode:     aitools.ExecutionManaged,
		RiskLevel:         aitools.RiskReadOnly,
		Exposure:          aitools.ExposeAgent | aitools.ExposeMCP,
		Handler: func(_ context.Context, in SearchDocsInput) (SearchDocsOutput, error) {
			return SearchDocsOutput{Items: []string{in.Keyword}}, nil
		},
	}

	refundDef := aitools.CommandDef[IssueRefundInput, IssueRefundOutput]{
		Name:              "refund.issue",
		Version:           "1.0.0",
		Description:       "Issue a refund for an order (always requires human approval).",
		Permission:        "refund.issue",
		IdempotencyOp:     "refund.issue",
		AllowedScopeKinds: []string{"org.organization"},
		ExecutionMode:     aitools.ExecutionManaged,
		RiskLevel:         aitools.RiskHighWrite,
		AllowAutoApprove:  false,
		Exposure:          aitools.ExposeAgent | aitools.ExposeMCP,
		Handler: func(_ context.Context, in IssueRefundInput) (IssueRefundOutput, error) {
			return IssueRefundOutput{RefundID: "rf-" + in.OrderID}, nil
		},
	}

	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, searchDef); err != nil {
		return nil, nil, nil, err
	}
	if err := aitools.RegisterCommand(reg, refundDef); err != nil {
		return nil, nil, nil, err
	}
	cat, err := reg.Seal()
	if err != nil {
		return nil, nil, nil, err
	}

	searchHTTP, err := toolhttp.QueryHandler(ep, searchDef, func(_ context.Context, in pghttp.QueryInput) (SearchDocsInput, error) {
		return SearchDocsInput{Keyword: in.Request.URL.Query().Get("q")}, nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	refundHTTP, err := toolhttp.CommandHandler(ep, refundDef)
	if err != nil {
		return nil, nil, nil, err
	}
	return cat, searchHTTP, refundHTTP, nil
}
```

### ステップ 4　マイグレーション `4950001` を適用し永続承認を接続

`refund.issue` は `AllowAutoApprove: false` のため、Agent や MCP から呼ばれると DB を更新せず承認レコードを作成し、`*aitools.ApprovalRequiredError`（`ApprovalID` 付き）を返します。

```text
  Agent / MCP が refund.issue を呼び出し
              │
              ▼
         [ Pending ] ── 却下 (Reject) / キャンセル (Cancel) / 期限切れ (Expire)
              │
        承認者が許可 (Approve)
              ▼
         [ Approved ] ── 実行権取得 ──► [ Executing ] ──► [ Succeeded ] / [ Failed ]
                                              │
                                    コミット結果不明時
                                              ▼
                                         [ Unknown ] ──► 手動照合 (ReconcileUnknown)
```

`aitoolsdb.MigrationsFor(d.Engine)` をマイグレーション一覧へ追加し（PostgreSQL では `ENABLE` / `FORCE RLS`、MySQL 8.4・SQLite 対応）、`Executor` と `ApprovalService` を構築します。

```go title="approvals.go"
package example

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/application"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	aitoolsdb "github.com/pangolin-framework/pangolin/modules/aitools/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func MigrateApprovals(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"aitools": aitoolsdb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4950001, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "aitools", Directory: "aitools"},
	})
}

func WireExecutorAndApprovals(
	db *sql.DB,
	d database.Dialect,
	cat *aitools.Catalog,
	runner *application.Runner,
	mgr uow.UnitOfWorkManager,
	authz policy.Authorizer,
	auditor aitools.Auditor,
	clk clock.Clock,
) (*aitools.Executor, *aitools.ApprovalService, error) {
	store, err := aitoolsdb.NewStore(db, d)
	if err != nil {
		return nil, nil, err
	}
	exec, err := aitools.NewExecutor(aitools.ExecutorConfig{
		Catalog:                 cat,
		Runner:                  runner,
		Manager:                 mgr,
		Authorizer:              authz,
		ApprovalStore:           store,
		Audit:                   auditor,
		Clock:                   clk,
		RequireDurableApprovals: true,
	})
	if err != nil {
		return nil, nil, err
	}
	approvals, err := aitools.NewApprovalService(aitools.ApprovalServiceConfig{
		Manager:    mgr,
		Store:      store,
		Authorizer: authz,
		Audit:      auditor,
		Clock:      clk,
	})
	if err != nil {
		return nil, nil, err
	}
	return exec, approvals, nil
}

func ApproveRequest(ctx context.Context, svc *aitools.ApprovalService, approvalID string, revision int64) (aitools.ApprovalRecord, error) {
	return svc.Decide(ctx, approvalID, revision, aitools.EventApprove, "approved after review")
}
```

## トラブルシューティング

| 現象 | 原因と対処 |
|---|---|
| 起動時に `AITOOLS_DURABLE_STORE_REQUIRED` | `RequireDurableApprovals: true` なのに `NewMemoryApprovalStore()` を渡しています。本番では `aitoolsdb.NewStore(db, d)` を使用してください |
| ツール呼び出しが `APPROVAL_REQUIRED` | 正常な一時停止です。`ApprovalID` を保持し、`aitools.approval.decide` 権限者が `ApprovalService.Decide` を呼んでから再開してください |
| `NewDecisionSchema` や `RegisterQuery` が失敗 | 入出力 struct に `any`・`map`・循環ポインタが含まれていないか確認してください |
| `Seal()` で `idempotency_op` 不一致 | 既定では `IdempotencyOp` は `Permission` と一致させる必要があります。意図的に分ける場合は `aitools.WithIdempotencyOpMapping(...)` を指定します |

## 次のステップ

- **[マルチ組織単一インストール MCP サーバー＆クライアント](mcp.md)**：この `Catalog` を Cursor／Claude へ公開し、1 回のログインで全組織を操作します。
- **[AI Agent ランタイムと SSE ストリーミング](agent-runtime.md)**：アプリ内助理にツール呼び出しと承認一時停止・再開を組み込みます。
- **[AI ワークスペースとポリシーガバナンス](workspaces-and-policies.md)**：テナント／組織別の切り替えとハード上限ロックを追加します。
