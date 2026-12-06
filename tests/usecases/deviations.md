# panGOlin Use-Case Suite Deviations

記錄 `tests/usecases/USE_CASES.md` 與 `design/panGOlin-framework_實作規範書.md` 之間的差異（規範書為最高權威）。

| UC-ID | 清單敘述 | 規範要求 | 採取處理 |
|---|---|---|---|
| UC-AK-03 | 「principal kind 為 apikey」 | Core `tenancy.Resolver` 與資料表僅允許 `user` / `service`，`apikey.APIKey.PrincipalRef()` 實作回傳 `Kind: "service"` 與 `ID: "apikey:<keyID>"`，並於 `identity.Result.Method` 標記 `apikey` | 測試斷言 `seenPrincipal == issued.Key.PrincipalRef()`（`Kind == "service"`, `strings.HasPrefix(ID, "apikey:")`）且 `Authorizer` 限制 key 權限範圍 |
