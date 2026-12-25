---
title: OIDC 登入與授權（modules/oidcserver）
sidebar_label: OIDC Server（登入與授權）
description: 用既有的 Identity 帳號讓報表系統登入。從啟動 HTTPS、註冊 Client、授權碼與 PKCE 換票，到驗證 ID Token、串接 MFA 與掛載管理 API。
---

> **你在架構中的位置**　報表系統（RP）→ **`modules/oidcserver`（OP）** → `modules/identity` 驗證帳號 → 報表系統取得授權碼
>
> **前置閱讀**　[帳號與登入](accounts.md) · [持久化金鑰庫](../keyring.md) · [權限與資源政策](../authorization.mdx)

:::tip[New in v0.9.0]
本篇對應 **v0.10.0**。OIDC Server 為獨立 Go 子模組，可透過 `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` 安裝。
:::

假設公司已有員工帳號，現在要讓另一套報表系統也能用員工帳號登入。**誰負責核對密碼？報表系統怎麼知道登入的是誰？**

員工在 panGOlin 完成登入。報表系統取得一次性的授權碼，用它換回 Token，再驗證 ID Token 的簽章、簽發者與收件者。報表系統用 `(iss, sub)` 辨識員工，呼叫報表 API 時則使用 Access Token。整個流程可以只用本機 Identity 帳號。

| 你要解決的問題 | 從哪裡開始 |
|---|---|
| 讓報表系統、工單系統共用你的登入服務 | 本篇。panGOlin 負責簽發 Token |
| 讓員工用 Google 或企業帳號登入你的應用 | [外部登入（OIDC Client）](oidc.md) |
| 既有 API 只需要本機 JWT，或部署環境無法使用 OIDC | [帳號與登入](accounts.md)。保留 `Service.Login`、`Refresh` 和 `AccessTokenVerifier()`，無須安裝本模組 |

## 依工作選擇章節

OIDC Server 只提供協定和 Headless API。各應用程式自行決定如何顯示登入流程。

- **[本機登入與兌碼](oidcserver/quickstart.md)**　從 SQLite 和 HTTPS 開始，註冊報表系統，確認同意、拒絕和 Token 驗證。
- **[接入既有 Go 專案](oidcserver/host.md)**　設定資料庫、金鑰、Identity、授權政策、管理 API 和 Root DI。
- **[最小登入 UI](oidcserver/login.md)**　在宿主用 Go 表單處理登入、MFA、同意與登出，保留 JSON 客戶端。
- **[SSO、擴充與排錯](oidcserver/operations.md)**　調整 Claims、外部登入、MCP、DCR 與多節點設定，排查常見錯誤。
