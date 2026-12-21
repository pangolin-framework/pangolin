---
title: 架設 OIDC Server
sidebar_label: OIDC Server
description: 在開發分支測試租戶專用的 OpenID Provider，選配管理 API 並以 DI 替換登入頁。
---

:::tip[New in v0.9.0]
本頁介紹 `0.9.0-dev` 分支上的開發中模組，發行版本未定。
:::

若要讓其他應用使用你的帳號系統登入，可在 Host 裡組裝 `modules/oidcserver`。若要讓使用者以外部供應商登入你的應用，請參閱[外部登入](oidc.md)。

## 只需要原有 JWT 時

單一應用或封閉網路可繼續使用 [Identity](accounts.md)。沿用原本的簽章金鑰、Issuer、Audience 與 Session 儲存區，使用 `Service.Login` 和 `Service.Refresh` 取得本機 JWT，透過 `Service.AccessTokenVerifier()` 驗證。只需 Identity 遷移，不需安裝 OIDC Server、設定外部 IdP、建立 OAuth Client 或開放探索端點。

若同時啟用 OIDC，原 API 仍走既有 JWT 驗證器。OP 另用 `oidc.<tenant>` 簽章用途及獨立的 Issuer 和 Audience。由路由指定驗證器，憑證不符時直接拒絕。

## 先在本機完成一次登入

取得包含此子模組的原始碼與專案指定的 Go 工具鏈，在倉庫根目錄執行下列指令。

```sh
go -C modules/oidcserver test -count=1 -v ./...
```

`TestUC_OP_01_ProviderLifecycle/sqlite` 會建立暫時資料庫和 HTTPS 測試服務，透過授權碼與 PKCE 完成登入及驗證 ID Token。預設略過外部資料庫，三庫設定見子模組 README。測試用的管理員標頭僅供測試。

## 掛載服務與替換登入頁

由宿主將既有 Identity 服務與建立它的同一份組態交給 `identityadapter.New(svc, cfg)`，結果設為 `Config.Identity`。自訂來源可直接實作 `oidcserver.Identity`。只使用外部登入時可省略 `PasswordAuthenticator`。內建 Organization 跨節點授權使用 `database.CatalogMembership`。

1. 準備 [Identity](accounts.md)、KeyRing、稽核及 UOW，套用子模組遷移。每個租戶指定一個固定的 `https://host/t/{tenant}`，並以 `Config.Authorize` 檢查權限。
2. 只註冊 `oidcserver.Module` 時採用 JSON 互動。需要預設 HTML 頁面時，另從 `pangolin-ui/modules/oidcserver` 匯入 `oidcui` 並一同註冊 `oidcui.Module`。啟動後取得 `Server(tenant)`，掛到該租戶路徑。可讀取 `/t/{tenant}/.well-known/openid-configuration` 確認 issuer。
3. 只改登入表單時，用 `oidcui.Module.Overrides` 提供 `login.html`。整套替換時，在 `PostConfigure` 呼叫 `ReplaceContract` 替換 `InteractionUI`。保留伺服器給的表單網址與 `csrf` 欄位。可執行範例見 `pangolin-ui/modules/oidcserver/ui_test.go`。
4. 需要管理 API 時才掛載 `Server.Admin` 至 `/t/{tenant}/api/v1/oidc-admin/`。Host 負責驗證獨立管理 Session、MFA 及寫入請求的 CSRF。可先用 `GET capabilities` 查詢權限。此模組不提供管理後台頁面。

## 設定 Client 認證、同意和登出

公開與 MCP Client 必須使用 PKCE，其他機密 Client 建議使用。使用時，授權請求傳送 `code_challenge_method=S256` 和對應的 `code_challenge`，換碼時送出原始 `code_verifier`。互動式機密 Client 預設用 `client_secret_basic`。若需在 Token 端點用表單傳送密鑰，將 `tokenEndpointAuthMethod` 設為 `client_secret_post`。每次只用登記的方式，內省與撤銷仍使用 Basic。禁止記錄表單密鑰。

預設逐次確認同意。非 MCP 的互動式 Client 可啟用 `reuseConsent`。此後 `prompt=none` 只會沿用相同 Session、帳號、Client 版本、owner 權限、MFA 狀態、回呼及相同 Scope 順序的有效同意。收到 `login_required` 或 `consent_required` 時請重新啟動互動流程。撤銷原同意後，OP 會拒絕衍生授權。需要即時撤權的資源端應使用內省。

登出時一律要求同一個 Session 確認。未帶 `id_token_hint` 時請省略 `post_logout_redirect_uri`。本機登出成功時 HTML 顯示 `signed-out`，JSON 介面回傳 HTTP 204。自訂 `InteractionUI` 需支援這個無表單步驟。

## 設定 ID Token 與 UserInfo 的資料揭露

升級前先確認既有 RP 是否讀取 ID Token 的 `tenant_id`。預設會省略該欄位。互動式非 MCP Client 可用 `includeTenantID: true` 明確開啟。Access Token 仍保留租戶欄位。調整政策會更新 Client 版本，既有授權需重新取得。

在 Root 的 `PostConfigure` 分別以 `ReplaceContract` 替換 `ACRProvider` 和 `UserInfoClaimsProvider`。直接使用 `New` 時改用 `Config.ACR`、`Config.UserInfo`。兩者預設不提供額外資料。

- ACR 只能來自已驗證的 Session。所有節點應公告一致的支援值。不可照抄 `acr_values` 或推測上游驗證強度。必要的 `acr` 條件無法滿足時會拒絕授權。
- 要讀取姓名，將 Client 的 `userInfoClaims` 設為 `["name"]`，並在授權請求的 `claims` 參數傳入 `{"userinfo":{"name":{"essential":true}}}`。經使用者同意後，以 `Authorization: Bearer` 標頭呼叫 UserInfo。OP 重新檢查授權和 `claim.issue`。也可使用 `application/x-www-form-urlencoded` 的 POST 表單傳送 `access_token`。請勿混用兩種方式或把 Token 放在網址中。

自訂同意頁應顯示 `View.IncludeTenantID` 和 `View.UserInfoClaims` 所代表的揭露項目。登出錯誤頁按 `View.LogoutError` 顯示固定原因，避免輸出 Token 或回呼網址。

## 沿用登入並保護 MCP 服務

透過 `SessionResolver` 接入宿主的 Identity Session。確認同一租戶、登入時間及 MFA 政策後，可直接進入同意步驟。透過 `AuthenticationProvider` 可將本機帳密和 `upstreamoidc.Method` 放在同一頁。外部回呼須設為 `{issuer}/external/callback`，帳號必須完成本機綁定。組裝方式見 `bridge_test.go`。

MCP 和 DCR 都要明確啟用。設定 `Config.MCP` 的資源網址和 Scope，使用 `ProtectMCP` 包裝工具服務，另將資源探索及授權伺服器探索路徑導到同一個 Handler。若要自動註冊公開 Client，設定 `Config.DCR` 的準入、數量上限及 Scope。MCP 用戶端要把同一個資源網址用於註冊政策、授權及兌碼。可執行範例見 `mcp_test.go`。

## 設定登入外觀、稽核及清理

預設頁面採用晨光藍砂（`dawn`）與 `mist` 背景。先以 `Config.Brand` 設定租戶的 `Language`（`zh-Hant`、`en`、`ja`）、`Palette`（`dawn`）和 `Background`（`plain`、`mist`）。例如 `Logo` 設為 `portal` 時，宿主需提供同源檔案 `/oidc-brand/portal.svg`。請保留 `{issuer}/login.css` 路由。

`oidcserver.AdminOpenAPI()` 回傳管理 API 的 OpenAPI 3.0.3 JSON。需要查詢稽核事件時，依序套用 `audit.MigrationsFor`、`audit.ChainMigrationsFor`，再將 `audit.NewManager` 建立的服務傳入 `Config.AuditReader`。使用有 `audit.read` 權限的管理 Session 呼叫 `GET audit?action=oidc.login`。未設定讀取服務時此端點回 404。

`Config.Lifetimes` 使用秒數，零值採預設設定。由宿主排程呼叫 `Server.Cleanup`，從空的 `Cursor` 開始，每次成功後沿用 `Next`，直到 `Next.Kind` 為空。也可以在宿主工作程序執行 `Server.RunCleanup`，以取消 context 停止。

多節點部署時，將 `upstreamoidc.NewStateStore(tenant, manager, store)` 建立的物件傳給 Identity OIDC 的 `Config.StateStore`。各節點共用同一租戶的資料庫、紀錄加密金鑰及簽章金鑰。每個實例使用自己的 UOW Manager。上游狀態只能從已綁定的 OP 服務情境讀寫，呼叫前必須先結束外層交易。可參考 `keycloak_test.go` 的組裝方式。

將 `audit.NewSecurityLog` 建立的服務傳入 `Config.SecurityLog`，可在請求交易結束後獨立記錄登入失敗、同意拒絕和 Refresh Token 重播。請為日誌配置可靠的寫入與告警。

緊急撤鑰時，先撤銷受影響的金鑰，確認 JWKS 只列出可用公鑰，並使驗證端的舊金鑰快取失效。已載入公鑰的驗證端可能繼續接受舊 Token。要求立即生效的路由應每次重新取鑰，取鑰失敗時拒絕請求。
