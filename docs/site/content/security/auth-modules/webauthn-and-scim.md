---
title: WebAuthn / Passkeys 與 SCIM 2.0 企業目錄同步
description: panGOlin v0.12.0 純標準庫 WebAuthn / Passkeys（AAL3 防釣魚無密碼認證）與 SCIM 2.0（RFC 7643 / 7644 自動佈建與即時全鏈路撤權）整合指南。
---

# WebAuthn / Passkeys 與 SCIM 2.0 企業目錄同步

## 1. WebAuthn / Passkeys（`modules/identity/webauthn`）

100% 純 Go 標準庫實作（遷移 `4970004_identity_webauthn.sql`，支援 PostgreSQL `FORCE RLS`、MySQL 8.4 與 SQLite）：

- **嚴格 RFC 8949 CBOR / COSE 驗簽**：原生支援 `ES256`（P-256）、`EdDSA`（Ed25519）與 `RS256`（RSA `>= 2048`-bit），拒絕不定長編碼、超過 16 層巢狀、重複 Map 鍵與非法 UTF-8。
- **單次原子 Challenge 與來源圍欄**：啟動期拒絕萬用或非 HTTPS `AllowedOrigins`（除非顯式啟用 `AllowLocalhostHTTP` 測試本機），Challenge 經 `platform/cache.EphemeralStore` 單次 `GetAndDelete` 原子消耗防重放。
- **相容同步型 Passkey 之複製偵測**：遵循 WebAuthn Level 2/3，僅於 `(stored > 0 || incoming > 0) && incoming <= stored` 時凍結憑證並回傳 `ErrCloneDetected`；`0 → 0` 同步型雲端 Passkeys 可正常登入。
- **防鎖死與認證整合**：`DeleteCredential` 防止使用者移除最後一把可用驗證因子（`ErrLastFactorProtected`）；提供 `NewMFAProvider`（回傳 AMR `"webauthn"`）與解耦之 `ACRProvider`（`urn:pangolin:acr:aal3`）。

## 2. SCIM 2.0 企業目錄同步（`modules/scim`）

100% 純 Go 標準庫實作（遷移 `4970005_scim.sql` 與 `modules/scim/http`）：

- **RFC 7643 / 7644 入站端點**：掛載 `/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Groups}`，回傳 `application/scim+json`，強制驗證 `scim.provision` 權限、1 MiB Body 上限與選配限流。
- **Entra ID / Okta 互通與白名單 Filter**：
  - `ApplyUserPatch` / `ApplyGroupPatch` 支援大小寫混用 `op`、字串布林 `"True"` / `"False"` 轉型、省略 `path` 的企業 URN 擴充物件，以及 `emails[type eq "work"].value`、`members[value eq "..."]` 篩選路徑。
  - `ParseFilter` 限制長度 `<= 1024`、深度 `<= 8`，僅允許已建索引的白名單屬性，並直接編譯至 `persistence/database.WhereBuilder` 防 SQL 注入與全表掃描。
- **多來源角色精確對帳**：以 `Origin = "scim:<provider_id>"` 呼叫 `policy.GrantStore.SyncOriginRoles`，絕不誤刪手動或 `oidc:*` 角色。
- **離職／停用即時全鏈路斷流**：收到 `active=false` 或 `DELETE /Users/{id}` 時，於**單一可寫 UOW** 內原子執行：(1) `Identity.SuspendAccountSystem` 推進 Revision 並撤銷所有 Session / Refresh Token；(2) `APIKeys.RevokeCreatorBoundByUser`；(3) `OIDCRevoker.RevokeSubjectGrants`；(4) 清空該 SCIM 來源角色；(5) 寫入 `platform/audit` 紀錄。

升級前先套用 identity 遷移 `4970006`，並透過 `identityadapter.WebAuthnACR` 接入 OP。舊工作階段須重新通過 WebAuthn 才能取得 AAL3。若登入交易回滾，複製偵測會在交易釋放後另開交易凍結憑證並寫入稽核。請監控程序內回呼的錯誤。SCIM 會等交易成功後才送出成功回應，重送停用要求會再次執行撤銷。

SCIM 的使用者與群組支援在 PUT、PATCH、DELETE 傳入 `If-Match`。版本過期回傳 412，名稱重複回傳 409。停用使用者時，若未提供電子郵件且使用者名稱不是信箱，會保留原地址。

使用者的 If-Match 仍有效，但刪除時遇到群組版本衝突，會回傳 409。連結 Identity 的帳號從信箱改為一般名稱時，若未指定電子郵件，會保留原信箱作為主要地址。

直接 Passkey 登入及密碼加 WebAuthn 都會透過 `SessionAuthenticationStore` 將驗證方法、工作階段和初始 refresh token 一起提交。只有 MFA 標記或 TOTP 無法取得 AAL3。批次撤銷可略過已確認不存在的工作階段，一般登出仍會回報錯誤。
