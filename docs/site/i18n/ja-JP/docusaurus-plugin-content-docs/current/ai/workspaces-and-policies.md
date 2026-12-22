---
title: AI ワークスペースとポリシーガバナンス（modules/aiworkspace）
sidebar_label: AI ワークスペースとポリシー
description: 不変な SemVer ワークスペーステンプレート、参照専用の MCP 認証情報、ハード上限優先のバッチポリシー解決、3 DB 永続化。
---

:::tip[New in v0.9.0]
`0.9.0-dev` では `modules/aiworkspace` と `modules/aiworkspace/database`（マイグレーション `4950003_aiworkspace.sql`、3 つの `ScopeAware` テーブル、PostgreSQL `ENABLE` / `FORCE RLS`・MySQL 8.4・SQLite 対応）を追加しました。
:::

## 1. 不変テンプレートと参照専用 MCP 接続

- **`TemplateRegistry`**：`(ID, Version)`（厳格な SemVer）でコード宣言される不変ブループリント。起動時に `Seal()` で固定し、ワークスペースは正確なバージョンと `AllowedTools` ホワイトリストを参照します。
- **`Service`**：楽観ロック CAS を備えたワークスペースの作成・更新・無効化、ツールポリシー、外部 MCP 接続管理を提供します。
- **参照専用の機密管理（平文保存禁止）**：`MCPConnection` は `keyring://`・`env://`・`vault://` のみを受け付けます。平文シークレット・SSRF リスクのあるエンドポイント・危険なシェル文字は `ErrSecretPlaintextForbidden` / `ErrEndpointDenied` で拒否されます。

## 2. 権限コードとハード上限優先のポリシー解決

`RegisterPermissions` は 4 つの権限（`aiworkspace.use`・`aiworkspace.manage`・`aiworkspace.connections.manage`・`aitools.approval.decide`）を登録します。`PolicyResolver` は `aitools.ToolPolicyStore` を実装し、単一バッチクエリ `ReadToolPoliciesBatch` で次の優先順位を厳格に評価します。

1. **`platform/features` ハード上限**（`Ceiling: true`：`ai.enabled`・`ai.mcp.enabled`。詳細は [機能フラグ](../platform/features.md)）
2. **ロック済み `platform/settings`**（`IsLocked(key) == true`：`ai.enabled`・`ai.mcp.enabled`・`ai.tools.default_auto_approve_low_risk`。詳細は [設定システム](../platform/settings.mdx)）
3. **コード上の上限**（`AllowAutoApprove == false`・`OriginExternal` は常に維持）
4. **フィールド別の独立継承**：`Workspace > Current Scope > Parent Enterprise > Tenant > Global > 未ロック Settings / コード既定値`

可変のワークスペース設定や組織ルールが上位 3 つのハード上限を上書きすることはできません。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func WireWorkspaceGovernance(
	store aiworkspace.Store,
	cat *aitools.Catalog,
	authz policy.Authorizer,
	settingsRes aiworkspace.SettingsResolver,
	featEval aiworkspace.FeatureEvaluator,
	clk clock.Clock,
) (*aiworkspace.Service, *aiworkspace.PolicyResolver, error) {
	tpls := aiworkspace.NewTemplateRegistry()
	if err := tpls.Register(aiworkspace.Template{
		ID:           "support-assistant",
		Version:      "1.0.0",
		DisplayName:  "Support Assistant",
		DefaultModel: "gpt-4.1-mini",
		Instructions: "Answer questions using only authorized tools.",
		AllowedTools: []string{"docs.search"},
	}); err != nil {
		return nil, nil, err
	}
	tpls.Seal()

	svc, err := aiworkspace.NewService(aiworkspace.ServiceConfig{
		Store:      store,
		Templates:  tpls,
		Catalog:    cat,
		Authorizer: authz,
		Settings:   settingsRes,
		Clock:      clk,
	})
	if err != nil {
		return nil, nil, err
	}
	resolver := &aiworkspace.PolicyResolver{
		Store:     store,
		Templates: tpls,
		Catalog:   cat,
		Settings:  settingsRes,
		Features:  featEval,
	}
	return svc, resolver, nil
}
```

## 次のステップ

- [AI モデル抽象とツールガバナンス](overview-and-tools.md)
- [マルチ組織単一インストール MCP サーバー＆クライアント](mcp.md)
- [AI Agent ランタイムと SSE ストリーミング](agent-runtime.md)
