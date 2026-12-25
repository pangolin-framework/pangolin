---
title: 多組織單一安裝 MCP 伺服器與客戶端（modules/mcp）
sidebar_label: 多組織 MCP 伺服器與客戶端
description: 以員工 Alice（台北組織 Admin、高雄組織 Viewer）為實例，一次安裝、一次登入自動對應 1→N 個組織權限，含實際 JSON 請求回應、OIDC grant_id 橋接與外部 MCP SSRF 防護。
---

> **你在架構中的位置**　IDE / Claude / Cursor → **`oidcserver.ProtectMCP`** → **`modules/mcp`（`TokenBridge` + `ScopeSelector`）** → `aitools.Executor`
>
> **前置閱讀**　[AI 模型與工具治理](overview-and-tools.md) · [企業與組織治理](../security/organizations.md) · [SSO、擴充與排錯](../security/auth-modules/oidcserver/operations.md)

:::tip[New in v0.9.0]
`modules/mcp` 為獨立選用嵌套 Go 子模組，封裝 `github.com/modelcontextprotocol/go-sdk v1.9.1`，不新增根模組 `go.mod` 第三方套件（安裝指令：`go get github.com/pangolin-framework/pangolin/modules/mcp@v0.10.0`）。
:::

假設員工 **Alice** 同時屬於兩個組織：在台北總部（`org-a`）是 **Admin**（可搜尋也可退款），在高雄分部（`org-b`）只是 **Viewer**（只能搜尋、不能退款）。

**使用者體驗上，Alice 絕不可能安裝兩個 MCP Server、維護兩組登入憑證。** `modules/mcp` 預設使用 `ScopeModeMultiOrg`，讓 Alice **安裝一次、登入一次 OIDC**，每次呼叫都能依目標組織即時套用她在 panGOlin 的真實權限：

```text
  Alice 的 IDE (單一 MCP 安裝 + 一次 OIDC 登入)
        │  Authorization: Bearer <access_token (含 client_id, grant_id, scopes)>
        ▼
  oidcserver.ProtectMCP        ── 驗 JWT 簽章、aud/resource 與 grant_id
        ▼
  mcp.TokenBridge              ── 橋接進 security/identity.Pipeline (不動 KeyDelegation)
        ▼
  mcp.ScopeSelector            ── 解析 Header / _meta / _pangolin_scope
        │                         • 多來源不一致 → 立即回 SCOPE_HINT_CONFLICT
        │                         • 剝離 _pangolin_scope 後才交給業務 Handler
        ▼
  mcp.OAuthCeilingAuthorizer   ── 有效權限 = OAuth Scopes ∩ 即時 panGOlin 組織權限
        ▼
  aitools.Executor             ── org-a Admin 放行 (或進審批) / org-b Viewer 拒絕
```

---

## 步驟 1　加入子模組並與 `oidcserver` 串接

開發期間在應用目錄用 `go work` 加入 `modules/mcp`：

```sh
go work init . ../pangolin ../pangolin/modules/mcp ../pangolin/modules/oidcserver
```

在組裝層建立 `TokenBridge`、`Server`，再用 `opServer.ProtectMCP` 包住 `StreamableHTTPHandler`；同時準備 `GrantRevalidator`，確保延後執行的核准指令仍會檢查授權是否被撤銷：

```go title="mcp_server.go"
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	pmcp "github.com/pangolin-framework/pangolin/modules/mcp"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func MountMultiOrgMCP(
	resourceURL string,
	opServer *op.Server,
	cat *aitools.Catalog,
	exec *aitools.Executor,
	scopeReg *scope.Registry,
	authz policy.Authorizer,
	clk clock.Clock,
) (http.Handler, pmcp.GrantRevalidator, error) {
	bridge, err := pmcp.NewTokenBridge(resourceURL)
	if err != nil {
		return nil, pmcp.GrantRevalidator{}, err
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
		return nil, pmcp.GrantRevalidator{}, err
	}
	protected, err := opServer.ProtectMCP(srv.StreamableHTTPHandler(nil), "read", "write")
	if err != nil {
		return nil, pmcp.GrantRevalidator{}, err
	}
	revalidator := pmcp.GrantRevalidator{
		Resource: resourceURL,
		Check:    opServer.CheckMCPGrant,
	}
	return protected, revalidator, nil
}
```

> **提示**：若你要部署本機 CLI／Stdio MCP Server，改呼叫 `srv.ServeStdio(ctx, transport)` 並設定 `ServerConfig.StdioIdentity`；日誌預設寫往 `os.Stderr`，不會污染 JSON-RPC `stdout` 通道。

## 步驟 2　選擇 Scope 模式與開啟能力探索工具

| 模式 | 適用情境 | 目標 Scope 來源 |
|---|---|---|
| `ScopeModeMultiOrg`（建議預設） | 啟用組織模組，單一使用者管理 1→N 個組織 | 逐呼叫解析 Header / `_meta` / `_pangolin_scope` |
| `ScopeModeTenantOnly` | 未啟用組織模組的單純多租戶應用 | 自動綁定呼叫者的 Tenant Scope |
| `ScopeModeFixedOwner` | 專用服務機器人或只授權單一組織的 OAuth Client | 嚴格鎖定於 token `Extra["owner"]` |

若希望客戶端能主動查詢「Alice 在 `org-a` 能用哪些工具、哪些需要人工審批？」，可在註冊 `Catalog` 前多加一支唯讀查詢 `mcp.capabilities`：

```go
capDef := pmcp.NewCapabilityDiscoveryDef(cat, authz, policyStore, []string{"org.organization"})
// 將 capDef 交給 aitools.RegisterQuery(reg, capDef) 後重新 Seal()
```

## 步驟 3　實際呼叫流程（請求與回應範例）

同一條連線、同一張 Token，Alice 在不同狀況下會收到明確且可操作的回應：

### 情況 A：漏傳目標組織 → 回傳 `SCOPE_REQUIRED`

```json
// 呼叫 docs.search，未帶任何 scope 提示
{ "keyword": "SLA" }

// 回應（isError: true）
{ "code": "SCOPE_REQUIRED", "message": "target organization scope required; call organization discovery tool first" }
```

### 情況 B：指定台北組織 `org-a`（Admin）→ 成功或進入審批

```json
// 呼叫 refund.issue，以 _pangolin_scope 指定 org-a（進業務 Handler 前會自動剝離）
{
  "order_id": "ORD-1001",
  "amount": 500,
  "_pangolin_scope": { "kind": "org.organization", "id": "org-a" }
}

// 若為高風險寫入，回應（isError: true）
{
  "code": "APPROVAL_REQUIRED",
  "message": "tool execution paused pending human approval; not executed yet",
  "approval_id": "ap-01J..."
}
```

### 情況 C：同一連線改打高雄組織 `org-b`（Viewer）→ 回傳 `PERMISSION_DENIED`

```json
{
  "order_id": "ORD-2002",
  "amount": 300,
  "_pangolin_scope": { "kind": "org.organization", "id": "org-b" }
}

// 回應（isError: true）
{ "code": "PERMISSION_DENIED", "message": "permission denied for target scope" }
```

### 情況 D：Header 與參數指定不同組織 → 回傳 `SCOPE_HINT_CONFLICT`

若 HTTP Header 帶 `X-Scope-ID: org-a`，但參數 `_pangolin_scope.id` 帶 `org-b`，系統立即拒絕，絕不替使用者猜測要操作哪一個組織。

## 步驟 4　安全串接外部 MCP Server（Client 端）

當你的應用要反向連線外部合作夥伴的 MCP Server 時，務必透過內建防護元件建立轉接器：

- **HTTPS 與 SSRF 防護**：呼叫 `pmcp.ValidateTargetURL(rawURL, false, false)` 驗證網址，並使用 `pmcp.NewSSRFProtectedHTTPClient(timeout, false)`——在連線階段釘住解析後的 IP，阻擋私網／保留位址、內部網域、`userinfo`、IPv6 zone ID、DNS rebinding 與跨網域 redirect。
- **Stdio 子程序隔離**：使用 `pmcp.BuildStdioCommand(ctx, cfg)` 限制 `AllowedBinaries` 與 `EnvAllowlist`，並在 `ctx` 取消時連同整個子程序樹一併清除。
- **Schema 漂移偵測**：`pmcp.NewExternalToolAdapter(sourceID, clientSession)` 若發現遠端工具的描述或 Schema 突然改變，立即拒絕執行避免遭暗中替換。

## 常見問題

| 現象 | 原因與處理方式 |
|---|---|
| Streamable HTTP 連線約 6 秒就被切斷 | 宿主 `http.Server.WriteTimeout` 截斷了 SSE；確認使用 `srv.StreamableHTTPHandler(...)`（內部已呼叫 `http.ResponseController` 清除 write deadline） |
| Stdio MCP 無法解析 JSON-RPC | 有套件把 log 寫進 `os.Stdout`；請確保日誌輸出至 `os.Stderr`（`NewServer` 預設即為 `os.Stderr`） |
| 核准後恢復執行仍被拒絕 | 檢查 `GrantRevalidator` 是否連向正確的 `opServer.CheckMCPGrant`，以及使用者在審批期間是否已在 OIDC 端撤銷授權 |
| `SCOPE_HINT_CONFLICT` | 檢查客戶端是否同時送出不一致的 `X-Scope-Kind`/`X-Scope-ID`、`_meta["pangolin/scope"]` 與 `_pangolin_scope` |

## 下一步

- **[AI Agent Runtime 與 SSE 串流](agent-runtime.md)**：在產品內嵌支援串流與審批續跑的多輪助理。
- **[AI Workspace 與策略治理](workspaces-and-policies.md)**：用 `ai.mcp.enabled` 總開關與逐工具策略統一控管所有組織的 MCP 行為。
