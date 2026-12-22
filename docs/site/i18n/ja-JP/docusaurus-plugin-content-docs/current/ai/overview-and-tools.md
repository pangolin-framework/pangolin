---
title: AI モデル抽象とツールガバナンス（ai / aitools）
sidebar_label: AI モデルとツール
description: プロバイダー中立な modules/ai の構造化判断と、Operation-First な modules/aitools ツール登録・シール済みカタログ・承認フロー・HTTP 単方向投影。
---

:::tip[New in v0.9.0]
`0.9.0-dev` ではオプションの `internal/jsonschema`・`modules/ai`・`modules/aitools`（`schema`、`toolhttp`、`database` を含む）、および独立したネスト Go サブモジュール `modules/ai/openai`（`go get` 用の正式タグはまだ未公開）を追加しました。ルート `go.mod` への**サードパーティ依存追加はゼロ**で、`transport/http/endpoints.go` も変更していません。
:::

## 1. 4 段階の段階的導入と分離境界

panGOlin は AI とツールガバナンスを独立した 4 つの導入プロファイルに分離しており、未使用のレイヤーが不要な SDK やテーブルを持ち込みません。

| プロファイル | 追加モジュール | ユースケース |
|---|---|---|
| `zero-ai` | なし | 既存のマルチテナントモノリスに一切影響なし |
| `decision-only` | `modules/ai`（任意で `modules/ai/openai`） | 業務フロー内での厳格な型付き構造化判断 |
| `tools-mcp-only` | `modules/aitools`（任意で `modules/mcp`） | Agent ループ無しで Operation-First ツールを MCP 公開 |
| `full-agent` | `modules/aiagent` + `modules/aiworkspace` | マルチターン Agent、SSE ストリーミング、承認再開、スコープ別ポリシー管理 |

すべての AI／MCP パッケージ間の単方向依存は `tools/archguard` の `AI_MODULE_ISOLATION` ルールで強制されます（[アーキテクチャガードレールとアンチパターン](../reference/archguard-and-anti-patterns.md) を参照）。

## 2. `modules/ai`：能力インターフェースと厳格な判断

`modules/ai` はプロバイダー中立なメッセージ IR（`Message`、`ContentPart`、`ToolCall`、`ToolResult`）と 4 つの小さな能力インターフェース（`Generator`、`Streamer`、`StructuredGenerator`、`Compactor`）を定義します。オプションの `modules/ai/openai` サブモジュールは OpenAI Responses API をラップし、SDK の型を外部境界へ漏洩させません。

`ai.NewDecisionSchema[T]` は起動時に厳格な JSON Schema をコンパイルし（`any`・`map`・循環参照などを拒否）、`ai.Decide[T]` は拒否・切り詰め・未完了・スキーマ不一致で `ErrRefusal`・`ErrTruncated`・`ErrIncomplete`・`ErrSchemaMismatch` を返します。ゼロ値 `T` を有効な判断として扱うことはありません。

## 3. `modules/aitools`：Operation-First カタログ・承認・HTTP 投影

単一の `QueryDef[In, Out]` / `CommandDef[In, Out]` 定義を Agent・MCP・HTTP のすべてで共有できます。

- **シール済み `Catalog`**：`Registry` に登録後 `Seal()` を呼ぶと、スキーマハッシュ・権限コード・`IdempotencyOp` 対応を検証した不変スナップショットが生成されます。
- **2 つの実行モード**：`ExecutionManaged` は `application.Runner` 経由で UOW をフレームワーク管理し、`ExecutionSelfManaged` は既存ユースケースがトランザクションと冪等境界を管理します。
- **単方向 HTTP 投影（`modules/aitools/toolhttp`）**：`QueryHandler` と `CommandHandler` が `ExecutionManaged` 定義を既存の `transport/http` ファクトリへ投影し、`transport/http/endpoints.go` を変更しません。
- **永続的な人間承認**：`ApprovalService` は `Pending → Approved/Rejected/Cancelled → Executing → Succeeded/Failed/Unknown` 状態機械を管理し、`modules/aitools/database` が `4950001_aitools_approvals.sql`（PostgreSQL `ENABLE` / `FORCE RLS`、MySQL 8.4、SQLite）を提供します。`RequireDurableApprovals: true` ではメモリ Store を拒否します。

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/ai"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aitools/toolhttp"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

type RiskDecision struct {
	Category string `json:"category" jsonschema:"required,minLength=1"`
	Summary  string `json:"summary" jsonschema:"required"`
}

type SearchDocsInput struct {
	Keyword string `json:"keyword" jsonschema:"required,minLength=1"`
}

type SearchDocsOutput struct {
	Items []string `json:"items"`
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

func RegisterSearchTool(ep *pghttp.Endpoints) (*aitools.Catalog, http.Handler, error) {
	def := aitools.QueryDef[SearchDocsInput, SearchDocsOutput]{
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
	reg := aitools.NewRegistry()
	if err := aitools.RegisterQuery(reg, def); err != nil {
		return nil, nil, err
	}
	cat, err := reg.Seal()
	if err != nil {
		return nil, nil, err
	}
	handler, err := toolhttp.QueryHandler(ep, def, func(_ context.Context, in pghttp.QueryInput) (SearchDocsInput, error) {
		return SearchDocsInput{Keyword: in.Request.URL.Query().Get("q")}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return cat, handler, nil
}
```

## 次のステップ

- [マルチ組織単一インストール MCP サーバー＆クライアント](mcp.md)
- [AI Agent ランタイムと SSE ストリーミング](agent-runtime.md)
- [AI ワークスペースとポリシーガバナンス](workspaces-and-policies.md)
