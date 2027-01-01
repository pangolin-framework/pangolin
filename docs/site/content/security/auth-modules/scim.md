---
title: SCIM 2.0 企業目錄同步（modules/scim）
sidebar_label: SCIM 2.0 目錄同步
description: panGOlin v0.12.0 純標準庫 SCIM 2.0（RFC 7643 / 7644）入站佈建指南，涵蓋 Entra ID / Okta PATCH 相容、白名單 Filter、If-Match 樂觀鎖與單一 UOW 離職即時斷流。
---

:::tip[New in v0.12.0]
`modules/scim`、`modules/scim/database`（遷移 `4970005_scim.sql`）與 `modules/scim/http` 為 **v0.12.0** 新增的 100% 純 Go 標準庫 RFC 7643 / 7644 企業目錄佈建模組，支援 **PostgreSQL `FORCE RLS`、MySQL 8.4 與 SQLite**。
:::

## 1. RFC 7643 / 7644 入站端點

掛載 `modules/scim/http` 後提供以下標準入站佈建端點：

- **路由**：`/scim/v2/{ServiceProviderConfig,Schemas,ResourceTypes,Users,Groups}`
- **回應格式**：`application/scim+json`
- **安全防護**：強制驗證 `scim.provision` 權限、1 MiB Request Body 上限與選配限流。
- **預設帳號狀態**：`CreateUser` 會顯式帶入 `InitialState: identity.StateActive`（配合 `identity.Service.ActivateAccountSystem` 僅允許從 `StateSuspended` 復權的嚴格狀態機）。

## 2. Entra ID / Okta PATCH 相容、白名單 Filter 與樂觀鎖

- **Entra ID / Okta PATCH 語法互通**：`ApplyUserPatch`／`ApplyGroupPatch` 支援大小寫混用 `op`、字串布林 `"True"`／`"False"` 轉型、省略 `path` 的企業 URN 擴充物件，以及 `emails[type eq "work"].value`、`members[value eq "..."]` 篩選路徑。
- **白名單 Filter 編譯**：`ParseFilter` 限制長度 `<= 1024`、深度 `<= 8`、運算子不分大小寫，僅允許已建索引的白名單屬性，並直接編譯至參數化 `persistence/database.WhereBuilder`，防範 SQL 注入與全表掃描。
- **`If-Match` 樂觀並發控制**：
  - 透過 `Service.WithIfMatch` 套用於單次請求的 `PUT`、`PATCH` 與 `DELETE`（使用者與群組皆支援）。
  - 版本過期回傳 **`412 Precondition Failed`**；名稱重複回傳 **`409 Conflict`**。
  - 刪除使用者時若使用者的 `If-Match` 仍有效，但遭遇群組版本衝突，會回傳 **`409 Conflict`**（`Store.DeleteUser` 僅於取得預期版本後才執行撤銷回呼）。
- **電子郵件保留規則**：
  - 顯式主要電子郵件優先於信箱格式的使用者名稱。
  - 停用使用者或對連結帳號執行 `PUT` 且未提供 `emails`（且使用者名稱不是信箱）時，保留原有電子郵件。
  - 將連結 Identity 的帳號從信箱改名為一般名稱且未指定 `emails` 時（含 `PATCH`），仍保留原信箱作為主要地址。

## 3. 多來源角色對帳與離職即時全鏈路斷流

- **來源隔離角色同步**：以 `Origin = "scim:<provider_id>"` 呼叫 `policy.GrantStore.SyncOriginRoles`，絕不誤刪手動指派或 `oidc:*` 來源角色。
- **單一可寫 UOW 原子撤權**：收到 `active=false` 或 `DELETE /Users/{id}` 時，在跨佈建 Store 的**單一可寫 UOW** 內原子執行：
  1. `Identity.SuspendAccountSystem`（推進帳號 `Revision` 並撤銷所有 Session / Refresh Token）
  2. `APIKeys.RevokeCreatorBoundByUser`
  3. `OIDCRevoker.RevokeSubjectGrants`
  4. 清空該 SCIM 來源角色
  5. 寫入 `platform/audit` 紀錄
- **失敗回滾與重試相容**：任一撤銷步驟失敗即標記交易回滾；SCIM 僅於交易提交成功後才送出成功回應。重複送出停用要求會再次執行撤銷，因此各撤銷配接器必須容許重試。

## 下一步

- 檢視帳號狀態機與 `ActivateAccountSystem` 規則：**[帳號與登入（`modules/identity`）](accounts.md)**。
- 了解 `Origin` 多來源角色同步機制：**[權限定義、角色、四層授權與多來源同步](../permissions/definitions-and-grants.md)**。
- 搭配防釣魚無密碼驗證：**[WebAuthn / Passkeys（`modules/identity/webauthn`）](webauthn.md)**。
