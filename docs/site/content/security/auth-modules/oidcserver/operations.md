---
title: SSO、擴充與排錯
sidebar_label: SSO、擴充與排錯
description: 調整 Claims、外部登入、MCP、DCR 與多節點設定，排查常見錯誤。
---

:::tip[New in v0.9.0]
本篇對應 **v0.10.0**。OIDC Server 為獨立 Go 子模組，可透過 `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` 安裝。
:::

## 需要 SSO、登出或額外 Claims 時

- **同意與登出**　預設每次詢問同意。非 MCP 的互動式 Client 可設定 `reuseConsent: true`，只沿用同一 Session、帳號、Client 版本、資源權限、MFA 狀態、回呼和相同順序的 Scope。登出由同一 Session 確認。沒有 `id_token_hint` 時省略 `post_logout_redirect_uri`，本機登出成功回傳 HTTP 204。
- **Token 與 UserInfo**　ID Token 預設省略 `tenant_id`。需要時為非 MCP 互動式 Client 開啟 `includeTenantID`。要取得姓名，設定 `userInfoClaims` 為 `["name"]`、提供 `UserInfoClaimsProvider`，授權請求的 `claims` 傳 `{"userinfo":{"name":{"essential":true}}}`。經同意後用 `Authorization: Bearer` 呼叫 UserInfo。也可用 POST 表單傳 `access_token`，不要混用或放入網址。
- **機密 Client**　預設 `client_secret_basic`。Token 端點若需表單認證，可明確註冊 `client_secret_post`，內省和撤銷仍使用 Basic。公開 Client 與 MCP 必須使用 S256，其他機密 Client 也建議使用。需要立即確認授權是否撤銷時，請用內省端點。

## 需要外部登入、MCP 或多節點部署時

- **[外部登入](../oidc.md)**　透過 `AuthenticationProvider` 加入 `upstreamoidc.Method`。上游回呼為 `{issuer}/external/callback`，須完成本機帳號綁定。多節點將 `upstreamoidc.NewStateStore(tenant, manager, store)` 傳入上游的 `Config.StateStore`，每個節點使用自己的 UOW Manager。
- **MCP 與動態註冊**　兩者預設關閉。以 `Config.MCP` 設定資源網址和 Scope，將探索路徑交給同一 Handler，並用 `ProtectMCP` 保護工具。以 `Config.DCR` 限定公開 Client 的註冊資格、數量和 Scope。註冊、授權及兌碼使用相同的資源網址。多組織單一安裝 MCP 整合（`TokenBridge` 與 `CheckMCPGrant`）詳見 [多組織單一安裝 MCP 伺服器與客戶端](../../../ai/mcp.md)。
- **稽核與清理**　設定 `Config.AuditReader` 並授予 `audit.read` 後，可用 `GET audit?action=oidc.login` 查詢登入。`Config.SecurityLog` 可獨立記錄拒絕與重播。以 `Server.RunCleanup` 執行清理，或分批呼叫 `Server.Cleanup`，從空的 `Cursor` 開始，沿用 `Next` 直到 `Next.Kind` 為空。緊急撤鑰時也要處理驗證端的 JWKS 快取。

## 常見問題

| 現象 | 先檢查 |
|---|---|
| Discovery 回 404 | 檢查 HTTPS、Host 及 `/t/acme/` 路徑有沒有被反向代理移除 |
| 註冊回 401 或 403 | 確認使用目前服務的管理 Session、同源 Origin 和 Client 建立權限 |
| 註冊回 409 | 該 ID 已存在。範例可直接執行 `login` |
| 換碼出現 `invalid_grant` | 授權碼只能使用一次。重新登入，核對同一次請求的 `code_verifier` 和回呼網址 |
| 多節點補驗失敗 | 確認節點共用 Challenge 儲存區、資料庫與租戶金鑰，並確認互動尚未逾時 |
