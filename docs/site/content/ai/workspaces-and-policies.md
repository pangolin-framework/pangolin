---
title: AI Workspace、策略解析與治理（modules/aiworkspace）
sidebar_label: AI Workspace 與策略治理
description: 不可變 SemVer Workspace 模板、引用式外部 MCP 連線憑證、硬上限優先的批次策略解析器，以及三資料庫持久化。
---

:::tip[New in v0.9.0]
`0.9.0-dev` 新增 `modules/aiworkspace` 與 `modules/aiworkspace/database`（遷移 `4950003_aiworkspace.sql`，3 張 `ScopeAware` 表，支援 PostgreSQL `ENABLE` / `FORCE RLS`、MySQL 8.4 與 SQLite）。
:::

## 1. 不可變模板與引用式 MCP 連線

- **`TemplateRegistry`**：以程式碼宣告 `(ID, Version)`（嚴格 SemVer）的不可變藍圖，啟動期呼叫 `Seal()` 鎖定；建立 Workspace 時綁定確切模板版本與 `AllowedTools` 白名單。
- **`Service`**：提供具備樂觀鎖 CAS 的 Workspace 建立／更新／停用，以及工具策略與外部 MCP 連線管理。
- **引用式機密（零明文儲存）**：`MCPConnection` 僅接受 `keyring://`、`env://`、`vault://` 憑證引用；明文密鑰、SSRF 風險端點與 Stdio shell 危險字元一律於寫入前拒絕（`ErrSecretPlaintextForbidden`、`ErrEndpointDenied`）。

## 2. 權限碼與硬上限優先的策略解析

`RegisterPermissions` 宣告 4 組治理權限（`aiworkspace.use`、`aiworkspace.manage`、`aiworkspace.connections.manage`、`aitools.approval.decide`）。`PolicyResolver` 實作 `aitools.ToolPolicyStore`，透過單次批次查詢 `ReadToolPoliciesBatch` 依以下不可逾越的順序計算有效策略：

1. **`platform/features` 硬上限**（`Ceiling: true`：`ai.enabled`、`ai.mcp.enabled`，詳見 [功能開關](../platform/features.md)）
2. **`platform/settings` 鎖定組態**（`IsLocked(key) == true`：`ai.enabled`、`ai.mcp.enabled`、`ai.tools.default_auto_approve_low_risk`，詳見 [設定系統](../platform/settings.mdx)）
3. **程式碼安全上限**（`AllowAutoApprove == false`、`OriginExternal` 永遠維持硬性限制）
4. **逐欄位獨立繼承**（可覆寫範圍內）：`Workspace > Current Scope > Parent Enterprise > Tenant > Global > 未鎖定 Settings / 程式碼預設`

任何可變的 Workspace 或組織規則都**無法**繞過前三層硬上限。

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

## 下一步

- [AI 模型抽象與工具治理](overview-and-tools.md)
- [多組織單一安裝 MCP 伺服器與客戶端](mcp.md)
- [AI Agent Runtime 與 SSE 串流](agent-runtime.md)
