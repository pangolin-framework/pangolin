# 離線匯入帳號與憑證

使用 `accountimport.RegisterPermissions` 註冊 `identity.accounts.import`，僅授予受信任的部署管理員。用通過驗證的 tenant binding 執行，拒絕 impersonation、API key 和已有 UOW 的呼叫。此權限可授予角色及建立憑證，請勿開放為公開的註冊 API。

將同一個資料庫與部署的 Manager、Authorizer、Registry、Accounts、Roles、Keys、Devices 注入 `accountimport.Config`。設定與註冊相同的 `Uniqueness` 和 `AllowOptionalEmail`。各 store 必須加入同一 callback 的交易。帳號大小寫政策由 Accounts 提供。

```go
svc, err := accountimport.New(cfg)
if err != nil { return err }
rows, err := svc.Run(bound, batch, true) // dry-run
if err != nil { return err }
for _, row := range rows {
    if row.Status != accountimport.Ready && row.Status != accountimport.Exists {
        return fmt.Errorf("%s row %d: %s (%s)", row.Section, row.Row, row.Status, row.Field)
    }
}
_, err = svc.Run(bound, batch, false)
return err
```

`Batch.Roles` 宣告欲指派的角色及其 grants，`Batch.Accounts` 逐筆附指定 ID、Argon2id PHC、RoleIDs、使用者 grants、金鑰與裝置。API key 輸入為 64 位十六進位 SHA-256、authority mode 與權限上限，裝置輸入指定 key ID 與原始 32 bytes Ed25519 公鑰。密碼與金鑰雜湊請以 Go 欄位傳入，不序列化到 JSON。無法由其他演算法的雜湊推回原密碼，需另走重設流程。停權等非 active 帳號不能同時啟用新憑證。

匯入的 Argon2id PHC 至少需要 8 bytes 的 salt、16 bytes 的摘要，記憶體參數須達每個平行通道 8 KiB。裝置公鑰必須是標準編碼的 Ed25519 曲線點，拒絕小階點。請於離線維護時執行，避免其他程序在匯入期間修改權限。目標租戶內若帳號 ID 仍綁有角色、授權、API key 或裝置公鑰，或角色 ID 仍有殘留授權，匯入器會回報衝突。正式指派前會再比對角色及其授權。

每個角色是一筆交易，每個帳號連同指派、授權與憑證是另一筆交易。`exists` 僅代表角色名稱與授權相符，或帳號 ID 和識別欄位相符，既有資料不會被覆寫或補掛憑證。預檢只讀，不保留名額。正式匯入仍應逐列檢查回報。衝突、輸入錯誤與相依失敗會跳過該組並繼續。權威或基礎設施失敗會停止，先前提交仍有效。`commit_unknown` 必須依 OperationID 與指定 ID 對帳，勿直接重跑。

SQLite 多程序同時預檢後可能遇到寫入競爭。只有該列已確認回滾且明確收到 `database.ErrWriteContention` 時，匯入器才會等待 10、20、40、80 ms，最多重試四次。每次重新建立根交易並重驗授權與唯一性。取消、提交結果未知或仍無法取得寫入權時停止批次，回傳已處理列及原因。請勿在注入的 store 內自行送出交易外的副作用。
