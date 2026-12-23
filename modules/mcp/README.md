# `modules/mcp`

選配可發布 Go 子模組，封裝 `github.com/modelcontextprotocol/go-sdk v1.9.1`（對齊 `modules/oidcserver`），提供雙向 MCP Server / Client、OIDC 委派橋接、多組織 Scope 解析、SSRF 防護與隔離式 stdio 子程序管理。

## 責任與邊界

- **單一使用者單一 MCP 安裝（1→N 組織演進）**：啟用組織模組時以 `ScopeModeMultiOrg` 為標準預設。未預綁固定組織時 `tools/list` 顯示相容的靜態系統工具（組織級工具自動附帶剝離式 `_pangolin_scope` 參數信封，隱藏 `HideWithoutScope: true` 工具，絕不洩漏組織私有 Workspace 覆寫或資料）；`ListMyOrganizations` 等租戶級工具自動綁定 `tenant` Scope；組織級寫入／查詢缺目標一律回 `SCOPE_REQUIRED`（不靜默猜測）。
- **OIDC 委派橋接**：透過 `TokenBridge` 經由 `identity.Pipeline` 安裝主體（不動既有 API Key 專用 `KeyDelegation`），以 `OAuthCeilingAuthorizer` 強制 OAuth scope 天花板與 `FixedOwner` 鎖定，並提供 `GrantRevalidator` 銜接 `oidcserver.MCPGrantChecker`。
- **傳輸與外部工具加固**：Streamable HTTP Handler 透過 `http.ResponseController` 解除預設 `WriteTimeout` 防止 SSE 腰斬；HTTP Client 對齊 `modules/webhook` dial-time SSRF 阻擋與禁重導、嚴禁轉送入站 Bearer；stdio Server 將診斷日誌導向 `stderr`，stdio Client 強制執行檔／環境變數白名單與跨平台程序樹回收；外部工具標記 `OriginExternal`、忽略 `readOnlyHint`、強制核准且禁自動轉公開。

## 測試

```powershell
go -C modules/mcp test -count=1 ./...
```
