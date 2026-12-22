---
title: AI Workspace、策略解析與治理（modules/aiworkspace）
sidebar_label: AI Workspace 與策略治理
description: 透過實際衝突判定表與完整組裝範例，掌握不可變 SemVer 模板、平台硬上限優先序、引用式 MCP 連線憑證與四組治理權限邊界。
---

> **你在架構中的位置**　平台維運 (`features` / `settings`) → 企業／組織管理員 → **`modules/aiworkspace`** → 實作 `aitools.ToolPolicyStore`
>
> **前置閱讀**　[AI 模型與工具治理](overview-and-tools.md) · [設定系統](../platform/settings.mdx) · [功能開關](../platform/features.md)

:::tip[New in v0.9.0]
`modules/aiworkspace` 與 `modules/aiworkspace/database`（遷移 `4950003_aiworkspace.sql`，3 張 `ScopeAware` 表）支援 PostgreSQL `ENABLE` / `FORCE RLS`、MySQL 8.4 與 SQLite。
:::

在多租戶 SaaS 產品裡，管理需求一定會打架：**平台維運想在半夜一鍵關閉所有 AI 或 MCP、並且鎖死「高風險寫入一定要人工審批」；同時，組織 A 希望把客服助理限制在只能用 `docs.search`，組織 B 想接自己內網外的 MCP Server 但你絕不想把對方的 API Key 明文存進資料庫。**

`modules/aiworkspace` 用一條**不可逆的硬上限優先序**把這些規則一次說清楚：

```text
  [1] platform/features (Ceiling: true)         ← 最高硬上限（ai.enabled / ai.mcp.enabled）
  [2] platform/settings (IsLocked == true)      ← 維運鎖定設定，不可被下層覆寫
  [3] 程式碼安全上限                             ← AllowAutoApprove: false / OriginExternal
  ─────────────────────────────────────────────── (前三層永遠不可被 Workspace 放寬)
  [4] Workspace > Current Scope > Parent Enterprise > Tenant > Global > 未鎖定預設
```

### 實際衝突判定會怎麼算？

| 情境 | 上層／程式碼限制 | Workspace / 組織嘗試設定 | 實際結果 |
|---|---|---|---|
| 平台維運急停 MCP | `settings.IsLocked("ai.mcp.enabled") = true`（值為 `false`） | Org A 設 `enabled: true` | **拒絕（`AIWORKSPACE_POLICY_LOCKED`）**，維持關閉 |
| 高風險退款工具 | `refund.issue` 的 `AllowAutoApprove: false` | Workspace 設 `requires_approval: false` | **拒絕（`AIWORKSPACE_POLICY_LOCKED`）**，仍需審批 |
| 低風險工具預設開啟 | 未鎖定、允許自動核准 | Enterprise 停用 `docs.export`，Org A 未覆寫 | 繼承 Enterprise：**`docs.export` 停用** |
| 逐欄位獨立繼承 | Enterprise 設 `enabled: true`、`requires_approval: true` | Workspace 只改 `enabled: false` | `enabled` 為 `false`，`requires_approval` 仍繼承 `true` |

---

## 步驟 1　套用遷移 `4950003` 並註冊權限／設定／功能旗標

在部署遷移清單加入 `aiworkspacedb.MigrationsFor(d.Engine)`，並於啟動組裝期註冊：

- 權限：`aiworkspace.RegisterPermissions(policyBuilder)`
- 粗粒度設定：`aiworkspace.SettingDefinitions()`（`ai.enabled`、`ai.mcp.enabled`、`ai.tools.default_auto_approve_low_risk`）
- 硬上限旗標：`aiworkspace.FeatureDefinitions()`（`ai.enabled`、`ai.mcp.enabled`，皆標記 `Ceiling: true`）

## 步驟 2　宣告不可變模板，把 `PolicyResolver` 接進 `aitools.Executor`

`TemplateRegistry` 以 `(ID, Version)`（嚴格 SemVer）在程式碼內宣告助理藍圖，啟動時呼叫 `Seal()` 鎖定。建立好的 `PolicyResolver` 直接實作 `aitools.ToolPolicyStore`，以單次批次查詢 `ReadToolPoliciesBatch` 提供給 `aitools.ExecutorConfig.PolicyStore` 或 `mcp.ServerConfig.PolicyStore`：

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

## 步驟 3　日常維運：建立 Workspace、調整工具策略與引用式外部 MCP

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
	// 僅接受 keyring://、env://、vault:// 憑證引用，禁止明文 token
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

外部 MCP 連線安全防線：
- **合法憑證引用**：`keyring://...`、`env://...`、`vault://...`
- **直接拒絕**：含 `sk-`／`ghp_`／`xox`／`bearer`／`@`／空白的字串（`AIWORKSPACE_SECRET_PLAINTEXT_FORBIDDEN`）、內網或非 HTTPS 網址（`AIWORKSPACE_ENDPOINT_DENIED`）、Stdio 指令含 `; | & $ ` \` 等 shell 危險字元。

## 權限邊界一覽

| 權限碼 | 允許執行的操作 | **絕不**授與的能力 |
|---|---|---|
| `aiworkspace.use` | 在當前 Scope 內使用已啟用的 Workspace | 不可修改模板、策略或外部連線 |
| `aiworkspace.manage` | 建立／更新／停用 Workspace 與工具策略 | **不可**讀取他人對話紀錄、**不可**讀取明文密鑰 |
| `aiworkspace.connections.manage` | 管理引用式外部 MCP 連線設定 | **不可**繞過 SSRF 或明文憑證檢查 |
| `aitools.approval.decide` | 核准／拒絕／取消當前 Scope 的工具審批單 | **不可**放寬平台鎖定或程式碼硬上限 |

## 常見問題

| 錯誤碼 | 原因與處理方式 |
|---|---|
| `AIWORKSPACE_POLICY_LOCKED` | 試圖放寬已被 `platform/settings` 鎖定或程式碼硬限制（`AllowAutoApprove: false`／`OriginExternal`）的規則 |
| `AIWORKSPACE_SECRET_PLAINTEXT_FORBIDDEN` | `SecretRef` 含有明文密鑰特徵；改為 `keyring://`、`env://` 或 `vault://` 引用 |
| `AIWORKSPACE_ENDPOINT_DENIED` | 外部 MCP 端點指向保留／私網位址或未使用 HTTPS |
| `AIWORKSPACE_CONFLICT` | CAS 樂觀鎖 `expectedRevision` 過期；重新讀取最新 `Revision` 後再送出 |
| `AIWORKSPACE_DISABLED` | 該 Workspace 已被 `DisableWorkspace` 停用，後續請求與審批恢復皆會即時拒絕 |

## 下一步

- **[AI、工具與 MCP 總覽](index.md)**：回到全景圖檢視跨模組關係與 `go.work` 設定。
- **[多組織單一安裝 MCP 伺服器與客戶端](mcp.md)**：把這份 `PolicyResolver` 接上 `mcp.ServerConfig.PolicyStore`，讓不同組織看到各自的有效工具清單。
