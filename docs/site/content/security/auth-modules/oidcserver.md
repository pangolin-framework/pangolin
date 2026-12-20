---
title: 架設 OIDC Server
sidebar_label: OIDC Server
description: 在開發分支測試租戶專用的 OpenID Provider，選配管理 API 並以 DI 替換登入頁。
---

:::tip[New in v0.9.0]
本頁介紹 `0.9.0-dev` 分支上的開發中模組，發行版本未定。
:::

若要讓其他應用使用你的帳號系統登入，可在 Host 裡組裝 `modules/oidcserver`。若要讓使用者以外部供應商登入你的應用，請參閱[外部登入](oidc.md)。

## 先在本機完成一次登入

取得包含此子模組的原始碼與專案指定的 Go 工具鏈，在倉庫根目錄執行下列指令。

```sh
go -C modules/oidcserver test -count=1 -v ./...
```

`TestUC_OP_01_ProviderLifecycle/sqlite` 會建立暫時資料庫和 HTTPS 測試服務，透過授權碼與 PKCE 完成登入及驗證 ID Token。預設略過外部資料庫，三庫設定見子模組 README。測試用的管理員標頭僅供測試。

## 掛載服務與替換登入頁

1. 準備 [Identity](accounts.md)、KeyRing、稽核及 UOW，套用子模組遷移。每個租戶指定一個固定的 `https://host/t/{tenant}`，並以 `Config.Authorize` 檢查權限。
2. 一起註冊 `oidcserver.Module` 與 `interactionui.Module`。啟動後取得 `Server(tenant)`，掛到該租戶路徑。可讀取 `/t/{tenant}/.well-known/openid-configuration` 確認 issuer。
3. 只改登入表單時，用 `interactionui.Module.Overrides` 提供 `login.html`。整套替換時，在 `PostConfigure` 呼叫 `ReplaceContract` 替換 `InteractionUI`。保留伺服器給的表單網址與 `csrf` 欄位。可執行範例見 `interactionui/ui_test.go`。
4. 需要管理 API 時才掛載 `Server.Admin` 至 `/t/{tenant}/api/v1/oidc-admin/`。Host 負責驗證獨立管理 Session、MFA 及寫入請求的 CSRF。可先用 `GET capabilities` 查詢權限。此模組不提供管理後台頁面。

## 沿用登入並保護 MCP 服務

透過 `SessionResolver` 接入宿主的 Identity Session。確認同一租戶、登入時間及 MFA 政策後，可直接進入同意步驟。透過 `AuthenticationProvider` 可將本機帳密和 `upstreamoidc.Method` 放在同一頁。外部回呼須設為 `{issuer}/external/callback`，帳號必須完成本機綁定。組裝方式見 `bridge_test.go`。

MCP 和 DCR 都要明確啟用。設定 `Config.MCP` 的資源網址和 Scope，使用 `ProtectMCP` 包裝工具服務，另將資源探索及授權伺服器探索路徑導到同一個 Handler。若要自動註冊公開 Client，設定 `Config.DCR` 的準入、數量上限及 Scope。MCP 用戶端要把同一個資源網址用於註冊政策、授權及兌碼。可執行範例見 `mcp_test.go`。
