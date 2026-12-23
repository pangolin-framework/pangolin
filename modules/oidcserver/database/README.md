# modules/oidcserver/database

本套件實作 `modules/oidcserver` 的資料庫儲存層與中立組織成員版本配接器，所有讀寫均依附於當前 UOW 與 Tenant Binding。

## 主要元件

- **`MigrationsFor(engine)`**：依 `database.Engine`（PostgreSQL、MySQL、SQLite）回傳內嵌遷移 `4940001_oidc_records.sql`。
- **`Store`（`New(dialect, box)`）**：以 `keyring.EnvelopeEncryptor` 依租戶與紀錄類別／ID／版本組出 AAD 分別加密 OIDC 紀錄，並提供 `Lock`、`Read`、`Write`、`Delete`。PostgreSQL／MySQL 使用列鎖序列化併發寫入；SQLite 透過更新保留單一 writer。
- **`CatalogMembership`**：結合 `scope.MembershipChecker`、`tenancy.Authority` 與中立 `pangolin.resource_scopes` 版本號（於會員查核前後雙讀版本），供跨節點 durable grant 驗證成員資格並防止並發重新加入時綁定過期版本。

## 錯誤與清理行為

- 缺少有效 `tenant` scope binding、未配置 `EnvelopeEncryptor` 或不支援的資料庫方言時一律 fail-closed 回傳錯誤。
- 套件本身不持有連線池或背景 goroutine，所有查詢與鎖皆使用 `database.Current(ctx)` 的交易連線。

## 測試方式

```sh
go -C modules/oidcserver test -count=1 ./...
```

設定 `OIDC_TEST_THREE=1` 與對應 DSN 環境變數時，會一併執行真實 PostgreSQL、MySQL 整合驗證（詳見上層 [modules/oidcserver/README.md](../README.md)）。
