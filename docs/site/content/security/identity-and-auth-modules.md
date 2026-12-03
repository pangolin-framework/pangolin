---
title: 內建認證模組（帳號、TOTP、OIDC、API Key、Device Login）
description: 開箱即用涵蓋「人、裝置、系統」三類主體的可選認證模組，全部支援 PostgreSQL、MySQL 與 SQLite 並對接統一的 security/identity.Pipeline。
---

:::tip[New in v0.3.0]
本頁介紹 **v0.3.0** 交付的完整身分認證生態：`security/authn.KeyRingJWT`、`security/identity.Impersonator`、`modules/identity`（含 TOTP 與 Impersonation）、獨立子模組 `modules/identity/oidc`、`modules/apikey` 與 `modules/deviceauth`。
:::

## 1. 帳號與登入模組（`modules/identity`）

`modules/identity` 提供完整的使用者帳號生命週期與認證管線（資料庫遷移 `4400001_identity.sql`，透過 `modules/identity/database.MigrationsFor(engine)` 取得）：

- **Argon2id 密碼雜湊**：採用 `golang.org/x/crypto/argon2` 標準 PHC 格式與常數時間比對。
- **雙軌憑證簽發**：
  - **自簽短效 Access JWT**（`security/authn.KeyRingJWT`）：純 stdlib 支援 `HS256`、`EdDSA`、`ES256`、`RS256`，並於每次請求執行 `AccountChecker` 核對帳號狀態、Revision 與 Session，實現**停權即時生效**。
  - **有狀態瀏覽器 Session 與 Opaque Refresh Token**：每次 `Refresh` 原子輪替 Token；若偵測到已使用 Token 遭重放，**立即撤銷整個 Token Family 與對應 Session**（`ErrRefreshReplay`）。
- **帳號治理與自助管理**：
  - 帳號唯一性可設定 `UniquenessPerTenant`（租戶內唯一）或 `UniquenessGlobal`（全域唯一）。
  - 支援新帳號待審核佇列（`pending` → `approve`／`reject`）、密碼變更自動撤銷其餘 Session、安全事件記錄（`ListSecurityEvents`），以及現成的 `modules/identity/http` 管理與 `/me` 端點。
- **雙因素驗證（RFC 6238 TOTP）與管理員代入（Impersonation）**：
  - 純 stdlib TOTP 綁定（`EnrollTOTP`／`ConfirmTOTP`）、防重放步進檢查、一次性雜湊復原碼與依租戶強制 MFA 策略。
  - `security/identity.Impersonator` 與 `Service.Impersonate` 在執行強制稽核後簽發同時攜帶 `Subject` 與 `Actor`（`identity.Actor(ctx)`）的短效 JWT，並嚴格禁止鏈式代入或自我代入。

---

## 2. 外部登入 OIDC（獨立子模組 `modules/identity/oidc`）

為保持根 `go.mod` 精簡，外部 OIDC 登入（Google／通用 OIDC）獨立在 `modules/identity/oidc` Go sub-module（封裝 `golang.org/x/oauth2` 與 `github.com/coreos/go-oidc/v3`，遷移檔 `4400002_identity_oidc.sql`）：

- **Auth-Code + PKCE (S256)** 與一次性 `state`／`nonce` 驗證。
- **動態 Provider 管理**：支援依租戶動態新增／停用 OIDC Provider，`client_secret` 一律透過 `security/keyring.EnvelopeEncryptor`（`PurposeOIDCSecret`）加密儲存。
- **未綁定帳號引導流程**：首次登入的外部主體會取得短效 `LinkTicket`（`CallbackUnbound`），由前端引導使用者選擇建立新帳號（`CompleteUnboundCreate`）或綁定既有帳號（`CompleteUnboundBind`）。
- **群組角色同步**：於每次登入依據 Provider 的 `GroupRoleMap` 自動同步 `security/policy.GrantStore` 角色指派。

---

## 3. 系統對系統認證：API Key（`modules/apikey`）

`modules/apikey`（遷移檔 `4500001_apikey.sql`）提供純 stdlib 的 S2S 認證與權限封頂保護：

- **建立者權限天花板**：`Create` 會逐一驗證建立者目前是否持有所有請求權限，若越權立即以 `ErrPermissionEscalation` 拒絕；`Service.Authorizer` 確保 API Key 呼叫絕不逾越其核發集合。
- **零中斷輪換與即時撤銷**：`Rotate(ctx, authz, id, gracePeriod)` 在寬限期內同時接受新舊密鑰；`Revoke` 立即失效並觸發 `OnRevoked` Hook（可連動中斷 `modules/realtime` 即時連線）。
- **到期提醒**：`NotifyExpiring` 掃描即將到期且未通知的金鑰並觸發 `OnExpiring` 回呼。

---

## 4. 裝置金鑰登入：Device Key Login（`modules/deviceauth`）

借鏡 `porthole` 模式，`modules/deviceauth`（遷移檔 `4600001_deviceauth.sql`）於 Server 端 100% 採用標準庫 `crypto/ed25519`：

- **瀏覽器核准流程**：裝置本機產生 Ed25519 金鑰對後呼叫 `StartRegistration` 取得 SHA-256 公鑰指紋、核准 URL 與可選確認碼，由使用者在瀏覽器核准（`ApproveRegistration`）。
- **Challenge-Response 驗證**：`IssueChallenge` + `SignChallenge` 實作 `security/identity.Verifier`（`DeviceKind`）。
- **管理 API HTTP 請求簽章**：以同一把裝置私鑰呼叫 `deviceauth.SignHTTPRequest` 對 `Method + URI + Body + Timestamp + Nonce` 簽章，Server 端透過 `VerifyHTTPRequest` 檢查時間窗與資料庫級 Nonce 防重放後安裝可信身分。
- **安全輪換與即時撤銷**：支援裝置公鑰寬限期輪換與即時撤銷。
