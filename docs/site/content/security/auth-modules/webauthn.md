---
title: WebAuthn / Passkeys 無密碼認證（modules/identity/webauthn）
sidebar_label: WebAuthn / Passkeys
description: panGOlin v0.12.0 純標準庫 WebAuthn / Passkeys（AAL3 防釣魚無密碼認證）整合指南，涵蓋嚴格 CBOR/COSE、單次 Challenge、複製偵測與 SessionAuthenticationStore 原子提交。
---

:::tip[New in v0.12.0]
`modules/identity/webauthn` 與 `modules/identity/webauthn/database` 為 **v0.12.0** 新增的 100% 純 Go 標準庫無密碼認證模組（遷移 `4970004_identity_webauthn.sql`，搭配 `modules/identity/database` 遷移 `4970006_identity_session_webauthn.sql`），支援 **PostgreSQL `FORCE RLS`、MySQL 8.4 與 SQLite**。
:::

## 1. 核心能力與純標準庫 CBOR / COSE

`modules/identity/webauthn` 不引入任何第三方 CBOR／COSE 套件，完整在 Go 標準庫內實作 WebAuthn 驗證核心：

- **嚴格 RFC 8949 CBOR 與 COSE 驗簽**：原生支援 `ES256`（`-7`，P-256）、`EdDSA`（`-8`，Ed25519）與 `RS256`（`-257`，RSA `>= 2048`-bit），拒絕不定長編碼、超過 16 層巢狀、超過 256 項元素、重複 Map 鍵與非法 UTF-8。
- **AuthenticatorData 與 AttestationObject 解析**：嚴格解析驗證器資料與註冊證明物件。
- **單次原子 Challenge 與來源圍欄**：啟動期拒絕萬用字元或非 HTTPS `AllowedOrigins`（除非顯式啟用 `AllowLocalhostHTTP` 測試本機）；Challenge 經 `platform/cache.EphemeralStore` 單次 `GetAndDelete` 原子消耗，防止重放攻擊。

## 2. 複製偵測與防誤鎖保護

- **相容同步型 Passkey 之複製偵測**：遵循 WebAuthn Level 2/3，僅於 `(stored > 0 || incoming > 0) && incoming <= stored` 時將憑證視為異常複製並回傳 `ErrCloneDetected`；`0 → 0` 的同步型雲端 Passkeys 可正常登入。
- **回滾後獨立凍結與稽核**：若登入交易回滾，複製偵測會在根 UOW 釋放資源後另開獨立寫入交易凍結憑證並寫入稽核紀錄。由於該掛鉤於程序內執行，**請監控觀察器回呼的失敗紀錄**。
- **最後因子防鎖死保護**：`DeleteCredential` 會拒絕移除使用者最後一把可用驗證因子（回傳 `ErrLastFactorProtected`）。

## 3. 與 Identity Session 及 OIDC Server AAL3 整合

- **先套用遷移 `4970006` 並實作 Store 契約**：升級前須先套用 `modules/identity/database` 遷移 `4970006_identity_session_webauthn.sql`。注入的 Identity Store 必須實作 `identity.SessionAuthenticationStore`。
- **同交易提交驗證證據**：直接 Passkey 登入與「密碼＋WebAuthn」皆會透過 `SessionAuthenticationStore` 將驗證方法、工作階段（Session）與初始 Refresh Token **在同一筆交易內原子提交**。
- **MFA 與 AAL3 語意**：
  - 提供 `NewMFAProvider`（回傳 AMR `"webauthn"`）與解耦之 `ACRProvider`（`urn:pangolin:acr:aal3`），可透過 `identityadapter.WebAuthnACR` 接入 `modules/oidcserver`。
  - 未通過使用者驗證（User Verification）的 Passkey 僅記錄驗證方法，**不會**授予 MFA 保證。
  - 僅具備 MFA 標記或 TOTP **無法**取得 AAL3；`ACRProvider` 要求同一租戶與帳號具備即時有效的 WebAuthn 驗證工作階段與啟用中的憑證。
  - `4970006` 遷移前已存在的舊工作階段必須重新通過 WebAuthn 驗證才能取得 AAL3。
- **撤銷與登出行為**：批次撤銷可略過已確認不存在的工作階段，一般登出仍會將錯誤往上回報。

## 下一步

- 回顧帳號、Session 與 `SessionAuthenticationStore` 基礎：**[帳號與登入（`modules/identity`）](accounts.md)**。
- 了解如何接入 OpenID Provider（OP）與 AAL3 步驟：**[OIDC Server（登入與授權）](oidcserver.md)**。
- 需要企業目錄自動佈建與離職即時斷流？繼續閱讀 **[SCIM 2.0 目錄同步（`modules/scim`）](scim.md)**。
