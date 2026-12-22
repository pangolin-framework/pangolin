---
title: 多組織單一安裝 MCP 伺服器與客戶端（modules/mcp）
sidebar_label: 多組織 MCP 伺服器與客戶端
description: 單一 MCP 安裝與單次登入自動對應 1→N 個異質權限組織、OIDC grant_id 橋接、能力探索工具、SSRF 防護與隔離 Stdio 客戶端。
---

:::tip[New in v0.9.0]
`modules/mcp` 是獨立的選用嵌套 Go 子模組，封裝 `github.com/modelcontextprotocol/go-sdk v1.9.1`，不汙染根模組 `go.mod`（目前尚無可供 `go get` 的正式發行 tag）。
:::

## 1. 單一安裝、單次登入、自動對應多組織

在真實使用情境中，使用者無法為了不同組織重複安裝多個 MCP Server 或維護多組登入狀態。因此 `modules/mcp` 預設以 **`ScopeModeMultiOrg`** 運作：

- **一次安裝、一次登入**：使用者在 IDE／AI 客戶端只需設定一個 MCP 端點並完成一次 OIDC 登入。
- **逐呼叫即時授權**：若該使用者在 Org A 是 Admin、在 Org B 是 Viewer，每次工具呼叫都會依目標組織透過 `security/scope` 與 `OAuthCeilingAuthorizer` 即時計算交集權限：**有效權限 = OAuth Scopes ∩ 即時 panGOlin 組織權限**。
- **三種 Scope 模式**：
  - `ScopeModeMultiOrg`：啟用組織模式時的預設值，動態切換 1→N 個組織。
  - `ScopeModeTenantOnly`：鎖定於呼叫者的 Tenant Scope。
  - `ScopeModeFixedOwner`：專用 OAuth Client 嚴格鎖定於 token `Extra["owner"]`。

## 2. 三個 Scope 提示管道與衝突拒絕

`ScopeSelector` 支援三種目標組織提示來源；若多個來源同時存在且指向不同組織，或與 `FixedOwner` 衝突，立即回傳 `SCOPE_HINT_CONFLICT` 拒絕執行：

1. HTTP Headers：`X-Scope-Kind` 與 `X-Scope-ID`
2. MCP `_meta`：`pangolin/scope`
3. 工具參數信封：`_pangolin_scope`（驗證並綁定 Scope 後，在進入業務 Handler 前自動剝離）

可選掛載 `NewCapabilityDiscoveryDef` 註冊 `mcp.capabilities` 查詢工具，讓客戶端在單一連線內探詢該使用者於特定組織中實際啟用的工具與審批門檻。

## 3. OIDC 整合與權限重驗

搭配 `modules/oidcserver` 的 MCP 保護流程（詳見 [SSO、擴充與排錯](../security/auth-modules/oidcserver/operations.md)）：

- `oidcserver.ProtectMCP` 驗證 Token 後附帶 `grant_id`，並提供 `CheckMCPGrant` 即時確認授權未被撤銷。
- `mcp.TokenBridge` 將驗證結果橋接進標準 `security/identity.Pipeline`，不更動 API Key 既有的 `security/identity.KeyDelegation`。
- `mcp.GrantRevalidator` 在延後執行的審批恢復階段重新核對 OIDC 授權狀態。

## 4. 傳輸與外部 MCP 客戶端安全防護

- **HTTP 串流（`StreamableHTTPHandler`）**：透過 `http.ResponseController` 清除回應 write deadline，避免宿主預設 `WriteTimeout` 切斷長連線 SSE。
- **Stdio 伺服器（`ServeStdio`）**：日誌預設寫入 `os.Stderr`，隔離 JSON-RPC `stdout` 通道。
- **外部 MCP Client（`NewExternalToolAdapter`）**：
  - `ValidateTargetURL` 與 `NewSSRFProtectedHTTPClient` 阻擋私網／保留 IP、內部網域、`userinfo`、IPv6 zone ID、DNS rebinding 與跨網域 redirect。
  - `BuildStdioCommand` 強制執行檔白名單、環境變數 allowlist，並於取消時清理整個子程序樹。
  - 工具描述或 Schema 發生未預期漂移時直接拒絕呼叫。

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func NewMultiOrgMCPHandler(
	resourceURL string,
	cat *aitools.Catalog,
	exec *aitools.Executor,
	scopeReg *scope.Registry,
	authz policy.Authorizer,
	clk clock.Clock,
) (http.Handler, error) {
	bridge, err := pmcp.NewTokenBridge(resourceURL)
	if err != nil {
		return nil, err
	}
	srv, err := pmcp.NewServer(pmcp.ServerConfig{
		Name:       "pangolin-mcp",
		Version:    "1.0.0",
		Catalog:    cat,
		Executor:   exec,
		Registry:   scopeReg,
		Bridge:     bridge,
		Authorizer: authz,
		Selector:   pmcp.ScopeSelector{Mode: pmcp.ScopeModeMultiOrg},
		Clock:      clk,
	})
	if err != nil {
		return nil, err
	}
	return srv.StreamableHTTPHandler(nil), nil
}
```

## 下一步

- [AI 模型抽象與工具治理](overview-and-tools.md)
- [AI Workspace、策略解析與治理](workspaces-and-policies.md)
- [SSO、擴充與排錯（OIDC Server MCP 設定）](../security/auth-modules/oidcserver/operations.md)
