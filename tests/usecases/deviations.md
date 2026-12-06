# panGOlin Use-Case Suite Deviations

記錄 `tests/usecases/USE_CASES.md` 與 `design/panGOlin-framework_實作規範書.md` 之間的差異（規範書為最高權威）。

| UC-ID | 清單敘述 | 規範要求 | 採取處理 |
|---|---|---|---|
| UC-AK-03 | 「principal kind 為 apikey」 | Core `tenancy.Resolver` 與資料表僅允許 `user` / `service`，`apikey.APIKey.PrincipalRef()` 實作回傳 `Kind: "service"` 與 `ID: "apikey:<keyID>"`，並於 `identity.Result.Method` 標記 `apikey` | 測試斷言 `seenPrincipal == issued.Key.PrincipalRef()`（`Kind == "service"`, `strings.HasPrefix(ID, "apikey:")`）且 `Authorizer` 限制 key 權限範圍 |
| UC-DOM-01 | 「actor 為空時依契約拒絕」 | `domain.StampCreated`/`StampUpdated`/`StampDeleted` 僅拒絕零值時間戳（`ErrInvalidTimestamp`），空字串 `actor` 允許並原樣保存 | 斷言零值時間戳回傳 `ErrInvalidTimestamp` 並驗證空字串 `actor` 之契約行為 |
| UC-DOM-04 | 「未定義的屬性被拒」 | `ExtensionManager.ValidateExtraProperties` 僅檢核已註冊的 `PropertyDefinition` 並彙整違規，`FilterAPIProperties` 過濾未定義與 `ExposeInAPI=false` 屬性 | 斷言兩個型別違規納入 `ExtensionValidationError` 且 `FilterAPIProperties` 濾除未定義屬性 `rogue` |
| UC-TDB-05 | 「批次遷移多個 tenant DB 時，BatchReport 列出部分失敗」 | `tenantdb.BatchReport` 僅含 `TargetsExecuted` 與 `Deduplicated` 欄位，`MigrateAll` 於首筆目標失敗時即中止並回傳已完成數之 `BatchReport` 與原始 `error` | 斷言失敗前已完成目標數計入 `BatchReport.TargetsExecuted`、共用 DSN 去重數正確且回傳該失敗 `error` |
