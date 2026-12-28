# modules/oidcserver/identityadapter

本套件將既有的 `modules/identity.Service` 轉接為 `modules/oidcserver` 所需的登入、Session 驗證、撤銷與 MFA Challenge 契約，核心 `modules/identity` 與 `modules/oidcserver` 維持單向解耦。

## 主要元件

- **`Adapter`（`New(service, cfg)`／`NewWithChallenges(service, cfg, challenges)`）**：實作 `oidcserver.Identity`、`oidcserver.PasswordAuthenticator` 與 `oidcserver.MFAAuthenticator`。沿用呼叫端 `identity.Config` 的時鐘、`IdleTimeout` 與 `TTLResolver`：
  - `VerifySession`：供瀏覽器互動請求使用，並檢查 MFA 要求。
  - `CheckSession`：供委派／背景查核使用，透過唯讀清單檢查效期與閒置邊界而不觸達 `LastSeenAt`。
- **`ChallengeStore`**：以租戶綁定的 `oidcserver.Store` 在互動 UOW 內持久化 MFA Challenge，支援多節點登入續接（僅接受 insert-only revision `1` 並以條件刪除單次消耗）。

## 錯誤與清理行為

- 租戶不符、Session 過期／撤銷、上下文已取消或 Challenge 重複使用時皆回傳明確錯誤（如 `ErrFactorRequired`、`ErrInvalidFactor`、`identity.ErrSessionRevoked`、`identity.ErrInvalidCredentials`）。
- 本套件不持有背景資源；`New` 使用記憶體 Challenge 儲存，跨節點部署須改用 `NewWithChallenges` 搭配 `ChallengeStore`。

## 測試方式

```sh
go -C modules/oidcserver test -count=1 ./identityadapter
```

將 `identityadapter.WebAuthnACR{Provider: webauthn.NewACRProvider(svc)}` 接到 OP 的 `ACRProvider`。請先套用 identity 遷移 4970006，並將同一個 Identity 服務傳給 WebAuthn。只有通過 WebAuthn 且仍有效的工作階段能取得 AAL3。

`Adapter.RevokeSession` 會回傳 `identity.ErrNotFound`。批次撤銷透過 `IsSessionNotFound` 辨別已消失的工作階段，合併了其他錯誤的結果仍會使交易回滾。
