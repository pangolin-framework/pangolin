---
title: AI ワークスペースとポリシーガバナンス（modules/aiworkspace）
sidebar_label: AI ワークスペースとポリシー
description: 実際の衝突評価表、完全な組み込みコード、参照専用 MCP 認証情報、4 つの権限境界表でマルチテナント AI ガバナンスを理解します。
---

> **アーキテクチャ上の位置**　運用チーム (`features` / `settings`) → 企業／組織管理者 → **`modules/aiworkspace`** → `aitools.ToolPolicyStore` を実装
>
> **前提知識**　[AI モデルとツール](overview-and-tools.md) · [設定システム](../platform/settings.mdx) · [機能フラグ](../platform/features.md)

:::tip[New in v0.9.0]
`modules/aiworkspace` と `modules/aiworkspace/database`（マイグレーション `4950003_aiworkspace.sql`、`ScopeAware` 3 テーブル）は PostgreSQL `ENABLE` / `FORCE RLS`・MySQL 8.4・SQLite に対応しています。
:::

マルチテナント SaaS では必ず要求が衝突します。**運用チームは障害時に AI／MCP を即停止しつつ高リスク操作の承認をロックしたい。一方で組織 A は読み取り専用ボットを作り、組織 B は平文 API キーを DB に置かずに外部 MCP サーバーを接続したい。**

`modules/aiworkspace` は次の**上書き不可能なハード上限チェーン**で一貫して解決します。

```text
  [1] platform/features (Ceiling: true)         ← 最上位ハード上限 (ai.enabled / ai.mcp.enabled)
  [2] platform/settings (IsLocked == true)      ← ロック済み設定 (下位から緩和不可)
  [3] コード上の上限                             ← AllowAutoApprove: false / OriginExternal
  ─────────────────────────────────────────────── (上位 3 層は Workspace から絶対に緩和不可)
  [4] Workspace > Current Scope > Parent Enterprise > Tenant > Global > 未ロック既定値
```

### 衝突時の実際の評価結果

| シナリオ | 上位／コード制約 | Workspace／組織の指定 | 実際の結果 |
|---|---|---|---|
| MCP の緊急停止 | `settings.IsLocked("ai.mcp.enabled") = true`（値 `false`） | 組織 A が `enabled: true` を指定 | **拒否（`AIWORKSPACE_POLICY_LOCKED`）**・停止維持 |
| 高リスク返金ツール | `refund.issue` が `AllowAutoApprove: false` | Workspace が `requires_approval: false` を指定 | **拒否（`AIWORKSPACE_POLICY_LOCKED`）**・承認必須維持 |
| 低リスクツールの制御 | 未ロック・自動承認可 | 企業が `docs.export` を無効化、組織 A は未設定 | 企業設定を継承：**`docs.export` 無効** |
| フィールド別独立継承 | 企業が `enabled: true`・`requires_approval: true` | Workspace が `enabled: false` のみ変更 | `enabled` は `false`、`requires_approval` は `true` 継承 |

---

## ステップ 1　マイグレーション `4950003` と定義登録

マイグレーション一覧へ `aiworkspacedb.MigrationsFor(d.Engine)` を追加し、起動時に次を登録します。

- 権限：`aiworkspace.RegisterPermissions(policyBuilder)`
- 粗粒度設定：`aiworkspace.SettingDefinitions()`（`ai.enabled`・`ai.mcp.enabled`・`ai.tools.default_auto_approve_low_risk`）
- ハード上限フラグ：`aiworkspace.FeatureDefinitions()`（`ai.enabled`・`ai.mcp.enabled`、ともに `Ceiling: true`）

## ステップ 2　不変テンプレート宣言と `PolicyResolver` の接続

`TemplateRegistry` に `(ID, Version)`（厳格な SemVer）でテンプレートを宣言し `Seal()` で固定します。`PolicyResolver` は単一バッチクエリ `ReadToolPoliciesBatch` で `aitools.ToolPolicyStore` を実装し、`aitools.ExecutorConfig.PolicyStore` や `mcp.ServerConfig.PolicyStore` にそのまま接続できます。

```go title="workspace_governance.go"
package example

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
	aiworkspacedb "github.com/pangolin-framework/pangolin/modules/aiworkspace/database"
	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func MigrateWorkspace(ctx context.Context, db *sql.DB, d database.Dialect) error {
	sources := migration.JoinFS(map[string]fs.FS{
		"aiworkspace": aiworkspacedb.MigrationsFor(d.Engine),
	})
	runner, err := migration.New(db, d, sources, 4950003, 5000000)
	if err != nil {
		return err
	}
	return runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "aiworkspace", Directory: "aiworkspace"},
	})
}

func WireWorkspaceGovernance(
	db *sql.DB,
	d database.Dialect,
	cat *aitools.Catalog,
	authz policy.Authorizer,
	settingsRes aiworkspace.SettingsResolver,
	featEval aiworkspace.FeatureEvaluator,
	clk clock.Clock,
) (*aiworkspace.Service, *aiworkspace.PolicyResolver, error) {
	store, err := aiworkspacedb.NewStore(db, d)
	if err != nil {
		return nil, nil, err
	}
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

## ステップ 3　運用操作：Workspace 作成・ポリシー・参照専用外部 MCP

```go title="workspace_ops.go"
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/aiworkspace"
)

func SetupSupportWorkspace(ctx context.Context, svc *aiworkspace.Service) error {
	_, err := svc.CreateWorkspace(ctx, aiworkspace.CreateWorkspaceInput{
		ID:              "support-bot",
		TemplateID:      "support-assistant",
		TemplateVersion: "1.0.0",
		Name:            "Customer Support Bot",
	})
	if err != nil {
		return err
	}
	enabled := true
	if _, err := svc.SetToolPolicy(ctx, aiworkspace.ToolPolicyRecord{
		WorkspaceID: "support-bot",
		ToolName:    "docs.search",
		Enabled:     &enabled,
	}, 0); err != nil {
		return err
	}
	// keyring://, env://, vault:// 参照のみ許可し、平文トークンは拒否
	_, err = svc.CreateMCPConnection(ctx, aiworkspace.MCPConnection{
		ID:          "partner-docs",
		WorkspaceID: "support-bot",
		Name:        "Partner Docs MCP",
		Transport:   "http",
		EndpointURL: "https://mcp.partner.example/mcp",
		SecretRef:   "vault://mcp/partner-docs/token",
		Enabled:     true,
	})
	return err
}
```

外部 MCP 接続の安全境界：
- **許可される認証情報参照**：`keyring://...`、`env://...`、`vault://...`
- **即座に拒否される値**：`sk-`／`ghp_`／`xox`／`bearer`／`@`／空白を含む平文トークン（`AIWORKSPACE_SECRET_PLAINTEXT_FORBIDDEN`）、プライベートや非 HTTPS の URL（`AIWORKSPACE_ENDPOINT_DENIED`）、シェルメタ文字を含む stdio コマンド。

## 権限境界表

| 権限コード | 許可される操作 | **絶対に許可されない**操作 |
|---|---|---|
| `aiworkspace.use` | 現在スコープ内の有効な Workspace の利用 | テンプレート・ポリシー・外部接続の変更 |
| `aiworkspace.manage` | Workspace とツールポリシーの作成・更新・無効化 | 他人の会話閲覧・平文シークレット閲覧 |
| `aiworkspace.connections.manage` | 参照専用外部 MCP 接続の管理 | SSRF や平文禁止チェックの回避 |
| `aitools.approval.decide` | スコープ内の保留中ツール承認の許可・却下・取消 | ロック済み設定やコード上限の緩和 |

## トラブルシューティング

| エラーコード | 原因と対処 |
|---|---|
| `AIWORKSPACE_POLICY_LOCKED` | ロック済み `platform/settings` またはコード上限（`AllowAutoApprove: false`／`OriginExternal`）を緩和しようとしています |
| `AIWORKSPACE_SECRET_PLAINTEXT_FORBIDDEN` | `SecretRef` に平文資格情報が含まれています。`keyring://`・`env://`・`vault://` 参照へ置き換えてください |
| `AIWORKSPACE_ENDPOINT_DENIED` | プライベート／予約 IP または HTTP 平文エンドポイントです |
| `AIWORKSPACE_CONFLICT` | CAS の `expectedRevision` が古いです。最新の `Revision` を読み直してから再送してください |
| `AIWORKSPACE_DISABLED` | `DisableWorkspace` で無効化されています。以後の呼び出しと承認再開は即座に拒否されます |

## 次のステップ

- **[AI・ツール・MCP 概要](index.md)**：全体図と `go.work` 早見表へ戻ります。
- **[マルチ組織単一インストール MCP サーバー＆クライアント](mcp.md)**：`PolicyResolver` を `mcp.ServerConfig.PolicyStore` に接続し、組織ごとの有効ツール一覧を自動反映します。
