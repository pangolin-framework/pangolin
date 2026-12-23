# 02　讓帳號名稱的註冊、查詢與唯一性支援區分大小寫

**已結案（9624ea1，三庫驗收通過）** · 建議版本 v0.9.0 · 破壞性 否

核對基線為 `v0.8.5`（`a791ac4`）與本機 `develop`（`9624ea1`）。[回總表](README.md)

## 背景

同租戶已有兩位使用者 `Alice` 與 `alice`。搬遷時必須保留不同 ID，登入也不能選錯帳號。此項保留作為版本差異與結案依據。

## 查證與差異

**v0.8.5 屬實。** [CreateAccount](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/identity/database/store.go#L231-L252) 用 Go 的 `strings.ToLower` 寫入 username_norm，FindAccountByIdentifier 也轉小寫。[SQLite 唯一鍵](https://github.com/pangolin-framework/pangolin/blob/v0.8.5/modules/identity/database/migrations_sqlite/4910001_identity_optional_email.sql#L24-L26) 含 unique_scope、username_norm，因此同一唯一性範圍會衝突。

**develop 的 9624ea1 已符合題述範例。** [Config](../../modules/identity/service.go#L26-L30) 新增預設為 false 的 `CaseSensitiveUsername`。[寫入與查詢](../../modules/identity/database/store.go#L230-L294) 共用 [username.Key](../../modules/identity/internal/username/username.go#L14-L21)。[政策遷移](../../modules/identity/database/username_case.go#L200-L279) 提供 InspectUsernameCase、MigrateUsernameCase 與世代檢查。

**適用界線。** 會去除首尾空白。[含 @ 的名稱](../../modules/identity/service.go#L392-L419) 只能與 email 相符，查詢走 email_norm，兩種模式都忽略郵件大小寫。任意含 @ 的舊帳號或只靠空白區分的帳號不在本次結案範圍。

## 重現方式

1. 在 v0.8.5 的同租戶用不同電子郵件、不同密碼依序註冊 `Alice`、`alice`，第二筆衝突。用 `ALICE` 與第一筆密碼登入可找到第一筆。
2. 在已套用 4930002 的測試資料庫，先驗證預設模式。離線檢查並切換政策為 true，以 `NewStoreWithUsernameCase(..., true)` 及相符的 Config 重開，再註冊第二筆。分別登入，核對 ID 及交叉密碼被拒絕。
3. 兩筆共存時嘗試切回 false，應先報衝突並保留原政策。解決碰撞後再切回，確認原帳號可用。

## 期望行為

預設維持舊比對規則。選用精確模式時，註冊、查詢、唯一鍵與既有資料重算遵循相同規則。服務設定和資料庫政策不合時拒絕啟動。

## 驗收條件

以下均已在 9624ea1 的原 worktree 執行通過。[三庫測試](../../tests/portability/username_case_test.go#L15-L225) 與 [部署角色測試](../../tests/usecases/modules/identity/username_case_test.go#L13-L39) 在 PostgreSQL、MySQL、SQLite 各跑一次，無跳過。

- [x] 預設模式拒絕大小寫重名、混合大小寫可登入。精確模式可同時註冊，大小寫或密碼不符時拒絕。
- [x] 每租戶與全域唯一性、Unicode 名稱、電子郵件規則、並發重複註冊符合預期。
- [x] 政策不符、舊世代與衝突切換被拒。失敗後保留原資料，成功後原帳號 ID、密碼雜湊、既有 session 仍有效。
- [x] App 與 Worker 依政策開啟 Store。PostgreSQL 兩種執行角色皆無法直接改寫政策。

在專用空白測試庫依 [總表的測試環境](README.md#verification) 可用以下命令重跑。

```powershell
go test -p 1 -count=1 -v -tags=integration -run '^(TestRealThreeDatabasesFullPlatformPortability|TestUsernameCaseDeploymentRoles)$' ./tests/portability ./tests/usecases/modules/identity
```

## 影響範圍

Identity Service、記憶體與 SQL Store、三庫 4930002 遷移及部署組態。跨系統保留原 ID 和憑證屬於 [第 4 項](04-account-import.md)。

## 相容性說明

完成 schema 升級後預設比對行為不變。已部署資料庫不能只改 Config。須先停止所有相關用戶端、套用政策表遷移、離線檢查與切換，再用一致的 Store 和服務設定啟動。原始資料中的兩種拼法應於精確模式生效後才匯入。自訂 Store 要支援精確模式須宣告相應能力。仍在開發版，未回補 v0.8.5。
